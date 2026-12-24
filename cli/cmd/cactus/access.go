package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/cactus-platform/cactus/cli/client"
)

// command is a subcommand with a fixed number of arguments.
type command struct {
	args string // for the usage, one word per argument
	run  func(pos []string) error
}

// dispatch runs one of the subcommands of name.
func (a *app) dispatch(name string, args []string, commands map[string]command, flags func(sub string, fs flagSet)) error {
	var names []string
	for _, n := range []string{"list", "create", "give", "show", "set", "check", "add", "disable", "enable", "tokens", "token", "revoke", "remove", "reset", "delete"} {
		if _, ok := commands[n]; ok {
			names = append(names, n)
		}
	}
	if len(args) == 0 {
		return usageErr("usage: cactus %s %s", name, strings.Join(names, "|"))
	}
	c, ok := commands[args[0]]
	if !ok {
		return usageErr("unknown %s command %q (%s)", name, args[0], strings.Join(names, ", "))
	}
	fs := a.flags(name + " " + args[0])
	if flags != nil {
		flags(args[0], fs)
	}
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	want := strings.Fields(c.args)
	optional := strings.Count(c.args, "[")
	many := strings.HasSuffix(c.args, "...")
	if len(pos) < len(want)-optional || len(pos) > len(want) && !many {
		return usageErr("usage: cactus %s %s %s", name, args[0], c.args)
	}
	return c.run(pos)
}

type flagSet interface {
	StringVar(p *string, name, value, usage string)
	BoolVar(p *bool, name string, value bool, usage string)
}

func (a *app) userCmd(ctx context.Context, cl *client.Client, args []string) error {
	var email, name, expires string
	at := func(user string) string { return "/users/" + url.PathEscape(user) }
	disable := func(off bool) func([]string) error {
		return func(pos []string) error {
			var u client.User
			if err := cl.Do(ctx, "PATCH", at(pos[0]), map[string]bool{"disabled": off}, &u); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s is %s\n", u.Name, map[bool]string{true: "disabled", false: "active"}[off])
			return nil
		}
	}
	return a.dispatch("user", args, map[string]command{
		"list": {"", func([]string) error {
			var users []client.User
			if err := cl.Do(ctx, "GET", "/users", nil, &users); err != nil {
				return err
			}
			for _, u := range users {
				state := "active"
				if u.DisabledAt != nil {
					state = "disabled"
				}
				fmt.Fprintf(a.out, "%-24s %-8s %s\n", u.Name, state, u.Email)
			}
			return nil
		}},
		"create": {"<name>", func(pos []string) error {
			if err := cl.Do(ctx, "POST", "/users", map[string]string{"name": pos[0], "email": email}, nil); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s created; give rights with: cactus role give --user %s <role> <project>\n", pos[0], pos[0])
			return nil
		}},
		"disable": {"<name>", disable(true)},
		"enable":  {"<name>", disable(false)},
		"token": {"<user>", func(pos []string) error {
			return a.createPersonal(ctx, cl, at(pos[0])+"/tokens", name, expires)
		}},
		"tokens": {"<user>", func(pos []string) error { return a.listPersonal(ctx, cl, at(pos[0])+"/tokens") }},
		"revoke": {"<user> <token-id>", func(pos []string) error {
			return cl.Do(ctx, "DELETE", at(pos[0])+"/tokens/"+url.PathEscape(pos[1]), nil, nil)
		}},
	}, func(sub string, fs flagSet) {
		switch sub {
		case "create":
			fs.StringVar(&email, "email", "", "email address, for your own records")
		case "token":
			fs.StringVar(&name, "name", "token", "what the token is for")
			fs.StringVar(&expires, "expires-in", "", "lifetime, e.g. 720h (default: never)")
		}
	})
}

func (a *app) createPersonal(ctx context.Context, cl *client.Client, path, name, expires string) error {
	var t client.PersonalToken
	if err := cl.Do(ctx, "POST", path, map[string]string{"name": name, "expires_in": expires}, &t); err != nil {
		return err
	}
	fmt.Fprintf(a.err, "token %s created; this is the only time its secret is shown\n", t.ID)
	fmt.Fprintln(a.out, t.Token)
	return nil
}

func (a *app) listPersonal(ctx context.Context, cl *client.Client, path string) error {
	var list []client.PersonalToken
	if err := cl.Do(ctx, "GET", path, nil, &list); err != nil {
		return err
	}
	for _, t := range list {
		state := "active"
		if t.Revoked {
			state = "revoked"
		}
		fmt.Fprintf(a.out, "%s  %-8s %-24s %s...\n", t.ID, state, t.Name, t.Prefix)
	}
	return nil
}

// me manages the caller's own tokens, or says who they are.
func (a *app) me(ctx context.Context, cl *client.Client, args []string) error {
	if len(args) == 0 {
		var who struct {
			User   string
			Rights []string
		}
		if err := cl.Do(ctx, "GET", "/me", nil, &who); err != nil {
			return err
		}
		fmt.Fprintln(a.out, who.User)
		for _, r := range who.Rights {
			fmt.Fprintf(a.out, "  %s\n", r)
		}
		return nil
	}
	var name, expires string
	return a.dispatch("me", args, map[string]command{
		"tokens": {"", func([]string) error { return a.listPersonal(ctx, cl, "/me/tokens") }},
		"token":  {"", func([]string) error { return a.createPersonal(ctx, cl, "/me/tokens", name, expires) }},
		"revoke": {"<token-id>", func(pos []string) error {
			return cl.Do(ctx, "DELETE", "/me/tokens/"+url.PathEscape(pos[0]), nil, nil)
		}},
	}, func(sub string, fs flagSet) {
		if sub == "token" {
			fs.StringVar(&name, "name", "token", "what the token is for")
			fs.StringVar(&expires, "expires-in", "", "lifetime, e.g. 720h (default: never)")
		}
	})
}

func (a *app) groupCmd(ctx context.Context, cl *client.Client, args []string) error {
	member := func(method string) func([]string) error {
		return func(pos []string) error {
			return cl.Do(ctx, method, "/groups/"+url.PathEscape(pos[0])+"/members/"+url.PathEscape(pos[1]), nil, nil)
		}
	}
	return a.dispatch("group", args, map[string]command{
		"list": {"", func([]string) error {
			var groups []client.Group
			if err := cl.Do(ctx, "GET", "/groups", nil, &groups); err != nil {
				return err
			}
			for _, g := range groups {
				fmt.Fprintf(a.out, "%-24s %s\n", g.Name, strings.Join(g.Members, ", "))
			}
			return nil
		}},
		"create": {"<name>", func(pos []string) error {
			return cl.Do(ctx, "POST", "/groups", map[string]string{"name": pos[0]}, nil)
		}},
		"delete": {"<name>", func(pos []string) error {
			return cl.Do(ctx, "DELETE", "/groups/"+url.PathEscape(pos[0]), nil, nil)
		}},
		"add":    {"<group> <user>", member("PUT")},
		"remove": {"<group> <user>", member("DELETE")},
	}, nil)
}

func (a *app) roleCmd(ctx context.Context, cl *client.Client, args []string) error {
	var in client.Role
	return a.dispatch("role", args, map[string]command{
		"list": {"", func([]string) error {
			var roles []client.Role
			if err := cl.Do(ctx, "GET", "/roles", nil, &roles); err != nil {
				return err
			}
			for _, r := range roles {
				who := "user " + r.User
				if r.Group != "" {
					who = "group " + r.Group
				}
				fmt.Fprintf(a.out, "%s  %-24s %-10s %s\n", r.ID, who, r.Role, r.On)
			}
			return nil
		}},
		"give": {"<role> [project-or-pattern]", func(pos []string) error {
			if (in.User == "") == (in.Group == "") {
				return usageErr("say who gets the role: --user or --group")
			}
			in.Role = pos[0]
			if len(pos) > 1 {
				in.On = pos[1]
			}
			var out client.Role
			if err := cl.Do(ctx, "POST", "/roles", in, &out); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s%s is %s %s\n", out.User, out.Group, out.Role, strings.TrimSpace("on "+out.On))
			return nil
		}},
		"remove": {"<id>", func(pos []string) error {
			return cl.Do(ctx, "DELETE", "/roles/"+url.PathEscape(pos[0]), nil, nil)
		}},
	}, func(sub string, fs flagSet) {
		if sub == "give" {
			fs.StringVar(&in.User, "user", "", "the user who gets the role")
			fs.StringVar(&in.Group, "group", "", "the group that gets the role")
		}
	})
}

func (a *app) limitCmd(ctx context.Context, cl *client.Client, args []string) error {
	at := func(project string) string { return "/limits/" + url.PathEscape(project) }
	show := func(method string) func([]string) error {
		return func(pos []string) error {
			var in any
			if method == "PUT" {
				in = map[string][]string{"allow": append([]string{}, pos[1:]...)}
			}
			var l client.Limit
			if err := cl.Do(ctx, method, at(pos[0]), in, &l); err != nil {
				return err
			}
			switch {
			case l.Default:
				fmt.Fprintf(a.out, "functions of %s may at most (default):\n", l.Project)
			case len(l.Allow) == 0:
				fmt.Fprintf(a.out, "functions of %s may do nothing on Cactus\n", l.Project)
			default:
				fmt.Fprintf(a.out, "functions of %s may at most:\n", l.Project)
			}
			for _, s := range l.Allow {
				fmt.Fprintf(a.out, "  %s\n", s)
			}
			return nil
		}
	}
	return a.dispatch("limit", args, map[string]command{
		"show":  {"<project>", show("GET")},
		"set":   {"<project> [action@pattern]...", show("PUT")},
		"reset": {"<project>", show("DELETE")},
	}, nil)
}

func (a *app) accessCmd(ctx context.Context, cl *client.Client, args []string) error {
	var user, as string
	return a.dispatch("access", args, map[string]command{
		"check": {"<action> [project-or-function]", func(pos []string) error {
			q := url.Values{"action": {pos[0]}}
			if len(pos) > 1 {
				q.Set("on", pos[1])
			}
			if user != "" {
				q.Set("user", user)
			}
			if as != "" {
				q.Set("as", as)
			}
			var d struct {
				Allowed bool
				Reason  string
			}
			if err := cl.Do(ctx, "GET", "/access?"+q.Encode(), nil, &d); err != nil {
				return err
			}
			fmt.Fprintf(a.out, "%s: %s\n", map[bool]string{true: "allowed", false: "refused"}[d.Allowed], d.Reason)
			return nil
		}},
	}, func(_ string, fs flagSet) {
		fs.StringVar(&user, "user", "", "the user who asks")
		fs.StringVar(&as, "as", "", "the function that asks, as project/environment/function")
	})
}
