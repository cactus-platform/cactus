package envconn

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/cactus-platform/cactus/source/projectconfig"
)

// Entry is one environment variable of a function: a literal or a reference.
type Entry struct {
	Name    string
	Literal string // used when Ref is nil
	Ref     *Ref
	Secret  bool // the value must never appear in logs or debug output
}

// Manifest is the resolved list of variables for one environment of a project.
// It holds references only, so it is safe to persist and to show.
type Manifest struct {
	Project string
	Env     string
	Entries []Entry
	// Restricted says that debug calls are refused in this environment.
	Restricted bool `json:",omitempty"`
}

// FromConfig builds the manifest of environment env from cactus.yaml. An entry
// with no value and no connector uses the default connector at
// <project>/<env>/<NAME>, key "value".
func FromConfig(project, env string, vars projectconfig.EnvVars) Manifest {
	m := Manifest{Project: project, Env: env}
	names := make([]string, 0, len(vars))
	for n := range vars {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		v := vars[name]
		if !v.IsRef() {
			m.Entries = append(m.Entries, Entry{Name: name, Literal: v.Literal})
			continue
		}
		ref := Ref{Connector: v.From, Path: v.Path, Key: v.Key, Name: v.Name}
		if ref.Connector == "" {
			ref.Connector = DefaultConnector
		}
		if ref.Path == "" {
			ref.Path = project + "/" + env + "/" + name
		}
		if ref.Name == "" {
			ref.Name = name
		}
		m.Entries = append(m.Entries, Entry{Name: name, Ref: &ref, Secret: v.Secret})
	}
	return m
}

// Problem describes a variable that cannot be resolved. It never contains values.
type Problem struct {
	Name string
	Err  error
}

func (p Problem) Error() string { return fmt.Sprintf("%s: %v", p.Name, p.Err) }

func (p Problem) Unwrap() error { return p.Err }

// ErrOutsideProject is returned for a reference into the platform's own stores
// that points outside the project that declares it.
var ErrOutsideProject = errors.New("envconn: path is outside the project")

// ProjectScoped lists the connectors that hold every project's data side by
// side (the platform store, GitHub through the project's own binding). A
// reference through one of them must stay under <project>/, so a project cannot
// name another project's values. Connectors that point at the customer's own
// systems (a Vault they run) are not listed: their paths are theirs to choose.
var ProjectScoped = map[string]bool{DefaultConnector: true, "github": true}

// inProject reports whether path is <project>/... with no way to climb out.
func inProject(project, path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] != project {
		return false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return true
}

// connector returns the connector of an entry after checking the project boundary.
func (m Manifest) connector(reg Registry, e Entry) (Connector, error) {
	name := e.Ref.Connector
	if name == "" {
		name = DefaultConnector
	}
	if ProjectScoped[name] && !inProject(m.Project, e.Ref.Path) {
		return nil, ErrOutsideProject
	}
	return reg.Get(name)
}

// Check does a dry run: every reference must resolve, but no value is kept. The
// platform runs it before moving an alias, so a missing secret blocks the
// deploy instead of failing the first request.
func Check(ctx context.Context, reg Registry, m Manifest) []Problem {
	var out []Problem
	for _, e := range m.Entries {
		if e.Ref == nil {
			continue
		}
		c, err := m.connector(reg, e)
		if err != nil {
			out = append(out, Problem{e.Name, err})
			continue
		}
		if _, err := c.Resolve(ctx, *e.Ref); err != nil {
			out = append(out, Problem{e.Name, err})
		}
	}
	return out
}

// Resolved holds fetched values. Treat it as sensitive: keep it in memory for
// the life of an instance and never serialize it.
type Resolved struct {
	Env      map[string]string
	Secrets  []string          // values of secret entries, for redaction
	Versions map[string]string // variable name -> version it was read at
}

// Resolve fetches every value of the manifest.
func Resolve(ctx context.Context, reg Registry, m Manifest) (Resolved, error) {
	r := Resolved{Env: map[string]string{}, Versions: map[string]string{}}
	var errs []error
	for _, e := range m.Entries {
		if e.Ref == nil {
			r.Env[e.Name] = e.Literal
			continue
		}
		c, err := m.connector(reg, e)
		if err != nil {
			errs = append(errs, Problem{e.Name, err})
			continue
		}
		v, err := c.Resolve(ctx, *e.Ref)
		if err != nil {
			errs = append(errs, Problem{e.Name, err})
			continue
		}
		r.Env[e.Name] = v.Data
		r.Versions[e.Name] = v.Version
		if e.Secret {
			r.Secrets = append(r.Secrets, v.Data)
		}
	}
	if len(errs) > 0 {
		return Resolved{}, errors.Join(errs...)
	}
	return r, nil
}

// Redactor masks secret values in text. Values shorter than minSecretLen are
// ignored so a secret like "1" cannot blank out every digit in the logs.
func Redactor(secrets []string) func(string) string {
	const minSecretLen = 4
	seen := map[string]bool{}
	var list []string
	for _, s := range secrets {
		if len(s) >= minSecretLen && !seen[s] {
			seen[s] = true
			list = append(list, s)
		}
	}
	if len(list) == 0 {
		return func(s string) string { return s }
	}
	// Longest first so a secret that contains another is masked as a whole.
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	pairs := make([]string, 0, len(list)*2)
	for _, s := range list {
		pairs = append(pairs, s, "***")
	}
	return strings.NewReplacer(pairs...).Replace
}
