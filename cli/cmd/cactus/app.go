package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/cli/client"
)

const usage = `cactus deploys projects to Cactus and watches them run.

Usage:
  cactus [--api URL] [--token TOKEN] <command> [options]

Commands:
  deploy [dir]            zip a directory, upload it and follow the build (--name for a new project)
  status                  show the build status of the project
  list                    show the environments of the project and their functions
  project list|create|edit|delete  manage projects (delete needs an admin token)
  logs                    show function logs (-f to follow live)
  invoke <alias> <path>   call a function (alias: prod, a tag, or preview/<owner>/<name>/<pr>)
  bind <owner>/<repo>     bind the project to a GitHub repository, so pushes deploy it
  env list|set|unset|retire  manage an environment's variables and secrets (values are never shown)
  token create|list|revoke   manage API tokens for programs (needs an admin token)
  me [token|tokens|revoke]   show who you are, or manage your personal tokens

Commands for administrators:
  user list|create|disable|enable|token|tokens|revoke   manage people and their tokens
  group list|create|add|remove|delete                   manage groups
  role list|give|remove   give roles, e.g. role give --user ada viewer shop
  limit show|set|reset    what the functions of a project may do at most
  settings list|set|reset  timeouts, sizes and other numbers, for all or one --project
  access check            whether something is allowed, and why

The project is remembered in a .cactus-project file after the first deploy, or
given with --project. The API defaults to $CACTUS_API or http://localhost:8080,
and the API token comes from $CACTUS_TOKEN or --token.
`

type app struct {
	out, err io.Writer
	stdin    io.Reader
	getenv   func(string) string
	// newClient is replaced in tests.
	newClient func(base, token string) *client.Client
}

func (a *app) client(base, token string) *client.Client {
	if a.newClient != nil {
		return a.newClient(base, token)
	}
	return &client.Client{BaseURL: base, Token: token}
}

func (a *app) run(ctx context.Context, args []string) int {
	root := flag.NewFlagSet("cactus", flag.ContinueOnError)
	root.SetOutput(a.err)
	root.Usage = func() { fmt.Fprint(a.err, usage) }
	apiURL := root.String("api", firstNonEmpty(a.getenv("CACTUS_API"), "http://localhost:8080"), "API base URL")
	token := root.String("token", a.getenv("CACTUS_TOKEN"), "API token")
	if err := root.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if root.NArg() == 0 {
		fmt.Fprint(a.err, usage)
		return 2
	}
	cl := a.client(*apiURL, *token)
	cmd, rest := root.Arg(0), root.Args()[1:]

	var err error
	switch cmd {
	case "deploy":
		err = a.deploy(ctx, cl, rest)
	case "list":
		err = a.list(ctx, cl, rest)
	case "project":
		err = a.projectCmd(ctx, cl, rest)
	case "status":
		err = a.status(ctx, cl, rest)
	case "logs":
		err = a.logs(ctx, cl, rest)
	case "invoke":
		err = a.invoke(ctx, cl, rest)
	case "bind":
		err = a.bind(ctx, cl, rest)
	case "token":
		err = a.token(ctx, cl, rest)
	case "env":
		err = a.env(ctx, cl, rest)
	case "user":
		err = a.userCmd(ctx, cl, rest)
	case "group":
		err = a.groupCmd(ctx, cl, rest)
	case "role":
		err = a.roleCmd(ctx, cl, rest)
	case "settings":
		err = a.settingsCmd(ctx, cl, rest)
	case "limit":
		err = a.limitCmd(ctx, cl, rest)
	case "access":
		err = a.accessCmd(ctx, cl, rest)
	case "me":
		err = a.me(ctx, cl, rest)
	case "help", "-h", "--help":
		fmt.Fprint(a.out, usage)
		return 0
	default:
		fmt.Fprintf(a.err, "cactus: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprintf(a.err, "cactus %s: %v\n", cmd, err)
		return 2
	default:
		fmt.Fprintf(a.err, "cactus %s: %v\n", cmd, err)
		return 1
	}
}

var errUsage = errors.New("invalid usage")

func usageErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.err)
	return fs
}

// project resolves the project id: the flag, else the remembered one in dir.
func project(flagValue, dir string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if id := client.ReadProject(dir); id != "" {
		return id, nil
	}
	return "", usageErr("no project: deploy first, or pass --project")
}

func (a *app) deploy(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("deploy")
	name := fs.String("name", "", "name of a new project (default: the directory name)")
	proj := fs.String("project", "", "project id (default: the one remembered in the directory)")
	wait := fs.Bool("wait", true, "wait for the build to finish")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	dir := "."
	if len(pos) > 1 {
		return usageErr("usage: cactus deploy [dir]")
	}
	if len(pos) == 1 {
		dir = pos[0]
	}
	abs, err := absDir(dir)
	if err != nil {
		return err
	}
	id := *proj
	if id == "" {
		id = client.ReadProject(abs)
	}
	if id == "" && *name == "" {
		*name = baseName(abs)
	}
	archive, err := client.ZipDir(abs)
	if err != nil {
		return fmt.Errorf("packing %s: %w", dir, err)
	}
	fmt.Fprintf(a.out, "uploading %s (%d bytes)\n", dir, len(archive))
	p, err := cl.Upload(ctx, *name, id, bytesReader(archive))
	if err != nil {
		return err
	}
	if err := client.WriteProject(abs, p.ID); err != nil {
		fmt.Fprintf(a.err, "warning: could not remember the project id: %v\n", err)
	}
	fmt.Fprintf(a.out, "project %s\n", p.ID)
	if !*wait {
		return nil
	}
	return cl.WaitReady(ctx, p.ID, 2*time.Second, func(s string) { fmt.Fprintf(a.out, "status: %s\n", s) })
}

func (a *app) status(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("status")
	proj := fs.String("project", "", "project id")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	p, err := cl.Status(ctx, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%s  %s  %s\n", p.ID, p.Name, p.Status)
	return nil
}

func (a *app) logs(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("logs")
	proj := fs.String("project", "", "project id")
	fn := fs.String("function", "", "only this function")
	inv := fs.String("invocation", "", "only this invocation")
	env := fs.String("env", "", "only this environment")
	level := fs.String("level", "", "only this level, such as error, for lines that are JSON")
	since := fs.String("since", "", "a time, or how long ago such as 2h: also reads the lines that were kept")
	until := fs.String("until", "", "like --since")
	grep := fs.String("grep", "", "only lines containing this text")
	follow := fs.Bool("f", false, "follow: keep streaming new lines")
	fs.BoolVar(follow, "follow", false, "follow: keep streaming new lines")
	lines := fs.Int("n", 50, "how many past lines to show first")
	asJSON := fs.Bool("json", false, "print one JSON object per line")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	show := func(l client.LogLine) {
		if *asJSON {
			b, _ := json.Marshal(l)
			fmt.Fprintln(a.out, string(b))
			return
		}
		inv := l.Invocation
		if len(inv) > 8 {
			inv = inv[len(inv)-8:]
		}
		fmt.Fprintf(a.out, "%s %-12s %-8s %s\n", l.Time.Local().Format("15:04:05.000"), l.Function, inv, l.Message)
	}
	if *since != "" || *until != "" {
		if *follow {
			return usageErr("--since and --until cannot follow")
		}
		past, err := cl.Lines(ctx, client.Past{Project: id, Environment: *env, Function: *fn, Invocation: *inv, Contains: *grep, Level: *level, Since: *since, Until: *until, Limit: *lines})
		for _, l := range past {
			show(l)
		}
		return err
	}
	return cl.Logs(ctx, client.LogFilter{Project: id, Environment: *env, Function: *fn, Invocation: *inv, Contains: *grep, Level: *level, Backlog: *lines}, *follow, 800*time.Millisecond, show)
}

func (a *app) invoke(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("invoke")
	proj := fs.String("project", "", "project id")
	method := fs.String("method", "", "HTTP method (default: POST with --data, otherwise GET)")
	data := fs.String("data", "", "JSON payload, or @file, or @- for stdin")
	debug := fs.Bool("debug", false, "show everything about the call (the environment must not be restricted, and telemetry.debug_keep must be set)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("usage: cactus invoke <alias> [path]")
	}
	alias, path := pos[0], ""
	if len(pos) > 1 {
		path = pos[1]
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	payload, err := a.payload(*data)
	if err != nil {
		return err
	}
	m := strings.ToUpper(*method)
	if m == "" {
		m = "GET"
		if len(payload) > 0 {
			m = "POST"
		}
	}
	out := &lines{w: a.out}
	r, err := cl.Invoke(ctx, id, alias, m, path, payload, *debug, out)
	out.end()
	if err != nil {
		return err
	}
	if r.InvocationID != "" {
		fmt.Fprintf(a.err, "invocation %s, status %d\n", r.InvocationID, r.Status)
	}
	if *debug && !r.Xray {
		fmt.Fprintln(a.err, "this call was not a debug call: the environment is restricted, the setting telemetry.debug_keep is 0s, or you may not read its logs")
	}
	if r.Xray {
		soon, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if x, err := cl.Xray(soon, r.InvocationID); err != nil {
			fmt.Fprintf(a.err, "its X-ray cannot be read: %v\n", err)
		} else {
			printXray(a.err, x, "")
		}
	}
	if r.Status/100 != 2 {
		return fmt.Errorf("the function answered %d", r.Status)
	}
	return nil
}

// lines writes through, and ends a text that has no newline of its own.
type lines struct {
	w    io.Writer
	last byte
}

func (l *lines) Write(p []byte) (int, error) {
	if len(p) > 0 {
		l.last = p[len(p)-1]
	}
	return l.w.Write(p)
}

func (l *lines) end() {
	if l.last != 0 && l.last != '\n' {
		fmt.Fprintln(l.w)
	}
}

func (a *app) payload(v string) ([]byte, error) {
	switch {
	case v == "":
		return nil, nil
	case v == "@-":
		return io.ReadAll(io.LimitReader(a.stdin, 1<<20))
	case strings.HasPrefix(v, "@"):
		return os.ReadFile(v[1:])
	}
	return []byte(v), nil
}

func (a *app) bind(ctx context.Context, cl *client.Client, args []string) error {
	fs := a.flags("bind")
	proj := fs.String("project", "", "project id")
	provider := fs.String("provider", "github", "git provider")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageErr("usage: cactus bind <owner>/<repo>")
	}
	owner, repo, ok := strings.Cut(pos[0], "/")
	if !ok || owner == "" || repo == "" {
		return usageErr("usage: cactus bind <owner>/<repo>")
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	if err := cl.Bind(ctx, id, *provider, owner, repo); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "bound %s to %s:%s/%s\n", id, *provider, owner, repo)
	fmt.Fprintf(a.out, "store the webhook secret at %s/sync/webhook-secret (and an access token at %s/sync/token) in the secret store, then add a webhook for push and pull request events pointing at <api>/api/v1/hooks/%s\n", id, id, *provider)
	return nil
}

// parse allows flags after positional arguments, like most CLIs do, and
// returns the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func absDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return abs, nil
}

func baseName(abs string) string { return filepath.Base(abs) }

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func (a *app) token(ctx context.Context, cl *client.Client, args []string) error {
	if len(args) == 0 {
		return usageErr("usage: cactus token create|list|revoke")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		fs := a.flags("token create")
		name := fs.String("name", "", "what the token is for (required)")
		scopes := fs.String("scopes", "deploy", "comma separated: admin, deploy, logs, invoke")
		proj := fs.String("project", "", "restrict the token to one project id")
		exp := fs.String("expires-in", "", "lifetime, e.g. 720h (default: never)")
		if _, err := parse(fs, rest); err != nil {
			return err
		}
		if *name == "" {
			return usageErr("--name is required")
		}
		t, err := cl.CreateToken(ctx, client.TokenRequest{Name: *name, Scopes: splitList(*scopes), Project: *proj, ExpiresIn: *exp})
		if err != nil {
			return err
		}
		fmt.Fprintf(a.err, "token %s created; this is the only time its secret is shown\n", t.ID)
		fmt.Fprintln(a.out, t.Secret)
		return nil
	case "list":
		ts, err := cl.ListTokens(ctx)
		if err != nil {
			return err
		}
		for _, t := range ts {
			state := "active"
			if t.Revoked {
				state = "revoked"
			}
			scope := strings.Join(t.Scopes, ",")
			if t.Project != "" {
				scope += " (project " + t.Project + ")"
			}
			fmt.Fprintf(a.out, "%s  %-8s %-24s %s...  %s\n", t.ID, state, t.Name, t.Prefix, scope)
		}
		return nil
	case "revoke":
		if len(rest) != 1 {
			return usageErr("usage: cactus token revoke <id>")
		}
		if err := cl.RevokeToken(ctx, rest[0]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "revoked %s\n", rest[0])
		return nil
	}
	return usageErr("unknown token command %q (create, list or revoke)", sub)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *app) env(ctx context.Context, cl *client.Client, args []string) error {
	if len(args) == 0 {
		return usageErr("usage: cactus env list|set|unset|retire [--env prod] ...")
	}
	sub, rest := args[0], args[1:]
	fs := a.flags("env " + sub)
	proj := fs.String("project", "", "project id")
	environment := fs.String("env", "prod", "environment")
	purge := fs.Bool("secrets", false, "retire: also delete the environment's secrets")
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	id, err := project(*proj, ".")
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		names, err := cl.EnvNames(ctx, id, *environment)
		if err != nil {
			return err
		}
		for _, n := range names {
			fmt.Fprintln(a.out, n)
		}
		return nil
	case "set":
		if len(pos) != 1 {
			return usageErr("usage: cactus env set NAME[=value|=@file] (without a value, it is read from stdin)")
		}
		name, raw, hasValue := strings.Cut(pos[0], "=")
		var value []byte
		switch {
		case !hasValue:
			value, err = io.ReadAll(io.LimitReader(a.stdin, 64<<10+1))
			value = []byte(strings.TrimRight(string(value), "\r\n"))
		case strings.HasPrefix(raw, "@"):
			value, err = os.ReadFile(raw[1:])
		default:
			value = []byte(raw)
		}
		if err != nil {
			return err
		}
		v, err := cl.SetEnv(ctx, id, *environment, name, string(value))
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s set in %s (version %s)\n", name, *environment, v)
		return nil
	case "retire":
		n, err := cl.RetireEnv(ctx, id, *environment, *purge)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s retired (%d secrets removed); deploy its branch again to bring it back\n", *environment, n)
		return nil
	case "unset":
		if len(pos) != 1 {
			return usageErr("usage: cactus env unset NAME")
		}
		if err := cl.UnsetEnv(ctx, id, *environment, pos[0]); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "%s removed from %s\n", pos[0], *environment)
		return nil
	}
	return usageErr("unknown env command %q (list, set, unset or retire)", sub)
}
