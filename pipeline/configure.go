package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/source/projectconfig"
)

const configFile = "cactus.yaml"

// settings combines what the code declares with cactus.yaml.
type settings struct {
	cfg *projectconfig.Config
	// projectID turns the name of a project into its permanent id.
	projectID func(name string) (string, error)
	project   string         // the permanent id of the project being deployed
	limit     []access.Grant // what an admin allows it, nil when not known
	diags     []lookup.Diagnostic
}

// configure completes the specs with the settings of cactus.yaml. What the code
// declares wins, except over a block with "precedence: override".
func (c *settings) configure(specs []lookup.Spec) []lookup.Diagnostic {
	cfg := c.cfg
	known := map[string]bool{}
	for i := range specs {
		s := &specs[i]
		known[s.Name] = true
		if len(cfg.ForFunction(s.Name).Middlewares) > 0 {
			// Skipping them silently would deploy a function without its checks.
			c.report(lookup.SeverityError, "CFG130", "middlewares of %s: middlewares can only be declared in code", s.Name)
		}
		c.function(s)
	}
	var unknown []string
	for name := range cfg.Functions {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(unknown)
	for _, name := range unknown {
		c.report(lookup.SeverityWarning, "CFG131", "functions.%s: the project has no function of that name", name)
	}
	return c.diags
}

func (c *settings) report(severity lookup.Severity, code, format string, args ...any) {
	c.diags = append(c.diags, lookup.Diagnostic{Severity: severity, Code: code, File: configFile, Message: fmt.Sprintf(format, args...)})
}

func (c *settings) function(s *lookup.Spec) {
	text := func(v string) bool { return v != "" }
	list := func(v []string) bool { return v != nil }
	type config = projectconfig.FunctionConfig

	pick(c, s, "network", &s.Network, text(s.Network), func(f config) (string, bool) { return f.Network, text(f.Network) })
	pick(c, s, "isolation", &s.Isolation, text(s.Isolation), func(f config) (string, bool) { return f.Isolation, text(f.Isolation) })
	pick(c, s, "optimize", &s.Optimize, text(s.Optimize), func(f config) (string, bool) { return f.Optimize, text(f.Optimize) })
	r := &s.Resources
	pick(c, s, "resources.cpu", &r.CPU, text(r.CPU), func(f config) (string, bool) { return f.Resources.CPU, text(f.Resources.CPU) })
	pick(c, s, "resources.memory", &r.Memory, text(r.Memory), func(f config) (string, bool) { return f.Resources.Memory, text(f.Resources.Memory) })
	pick(c, s, "resources.timeout", &r.Timeout, text(r.Timeout), func(f config) (string, bool) { return f.Resources.Timeout, text(f.Resources.Timeout) })
	pick(c, s, "resources.max_concurrency", &r.MaxConcurrency, r.MaxConcurrency != 0, func(f config) (int, bool) {
		return f.Resources.MaxConcurrency, f.Resources.MaxConcurrency != 0
	})
	pick(c, s, "warm", &s.Warm, s.Warm != 0 || s.WarmDeclared, func(f config) (int, bool) {
		if f.Warm == nil {
			return 0, false
		}
		return *f.Warm, true
	})
	inherited := s.Cache == ""
	pick(c, s, "cache", &s.Cache, text(s.Cache), func(f config) (string, bool) { return f.Cache, text(f.Cache) })
	pick(c, s, "vary", &s.Vary, list(s.Vary), func(f config) ([]string, bool) { return f.Vary, list(f.Vary) })
	pick(c, s, "visibility", &s.Visibility, list(s.Visibility), func(f config) ([]string, bool) { return f.Visibility, list(f.Visibility) })
	pick(c, s, "scopes", &s.Scopes, list(s.Scopes), func(f config) ([]string, bool) { return f.Scopes, list(f.Scopes) })

	if err := c.attributes(s); err != nil {
		c.report(lookup.SeverityError, "CFG133", "%s: %v", s.Name, err)
	}
	if err := cache(s); err != nil {
		if inherited && c.cfg.Functions[s.Name].Cache == "" { // defaults are for the functions they fit
			c.report(lookup.SeverityWarning, "CFG143", "%s is not cached: %v", s.Name, err)
			s.Cache, s.Vary = "", nil
		} else {
			c.report(lookup.SeverityError, "CFG142", "cache of %s: %v", s.Name, err)
		}
	}
	if err := socket(s); err != nil {
		c.report(lookup.SeverityError, "CFG144", "%s: %v", s.Name, err)
	}
	if err := c.visibility(s); err != nil {
		c.report(lookup.SeverityError, "CFG134", "visibility of %s: %v", s.Name, err)
	}
	if err := c.scopes(s); err != nil {
		c.report(lookup.SeverityError, "CFG135", "scopes of %s: %v", s.Name, err)
	}
}

// pick sets one setting to the strongest value given for it. declared says that
// the code has one, get reads the one of a layer.
func pick[T any](c *settings, s *lookup.Spec, name string, value *T, declared bool, get func(projectconfig.FunctionConfig) (T, bool)) {
	layers := c.cfg.Layers(s.Name)
	for _, l := range layers {
		if v, ok := get(l.FunctionConfig); ok && l.Override {
			if declared && !reflect.DeepEqual(v, *value) {
				c.report(lookup.SeverityWarning, "CFG132", "%s.%s overrides the code of %s: %v instead of %v", l.Where, name, s.Name, v, *value)
			}
			*value = v
			return
		}
	}
	if declared {
		return
	}
	for _, l := range layers {
		if v, ok := get(l.FunctionConfig); ok && !l.Override {
			*value = v
			return
		}
	}
}

// attributes merges key by key, from the weakest to the strongest.
func (c *settings) attributes(s *lookup.Spec) error {
	coded, err := lookup.NormalizeAttributes(s.Attributes)
	if err != nil {
		return err
	}
	layers := c.cfg.Layers(s.Name)
	slices.Reverse(layers)
	var out map[string]any
	merge := func(override bool) error {
		for _, l := range layers {
			if l.Override != override {
				continue
			}
			in, err := lookup.NormalizeAttributes(l.Attributes)
			if err != nil {
				return fmt.Errorf("%s: %w", l.Where, err)
			}
			out = lookup.MergeAttributes(out, in)
		}
		return nil
	}
	if err := merge(false); err != nil {
		return err
	}
	out = lookup.MergeAttributes(out, coded)
	if err := merge(true); err != nil {
		return err
	}
	s.Attributes = out
	return nil
}

// cache checks what the function wants cached, and puts it in its canonical form.
func cache(s *lookup.Spec) error {
	if s.Cache == "" {
		if len(s.Vary) > 0 {
			return errors.New("vary says nothing without cache")
		}
		return nil
	}
	d, err := time.ParseDuration(s.Cache)
	if err != nil || d < 0 {
		return fmt.Errorf("%q is not a duration such as 5m", s.Cache)
	}
	if d == 0 { // turned off
		s.Cache, s.Vary = "", nil
		return nil
	}
	if !slices.ContainsFunc(s.Entries, func(b lookup.Binding) bool {
		return b.Kind == "http" && slices.Contains([]string{"", "GET", "HEAD", "ANY"}, strings.ToUpper(b.Params["method"]))
	}) {
		return errors.New("only replies to GET and HEAD are cached, and the function has no such route")
	}
	// Both run inside the function, which a cached reply does not reach.
	if s.Auth != "" || len(s.Middlewares) > 0 {
		return errors.New("auth and middlewares would not run for a cached reply; use visibility to choose who may call")
	}
	for i, name := range s.Vary {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || strings.ContainsFunc(name, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
		}) {
			return fmt.Errorf("vary: %q is not the name of a header", name)
		}
		s.Vary[i] = name
	}
	slices.Sort(s.Vary)
	s.Vary = slices.Compact(s.Vary)
	return nil
}

// socket checks a function that serves WebSockets.
func socket(s *lookup.Spec) error {
	is := func(b lookup.Binding) bool { return b.Kind == "websocket" }
	switch {
	case !slices.ContainsFunc(s.Entries, is):
		if s.Stateful {
			return errors.New("stateful is for WebSockets, and the function has none")
		}
		return nil
	case slices.ContainsFunc(s.Entries, func(b lookup.Binding) bool { return !is(b) }):
		return errors.New("a WebSocket function has no other entries: its input is not that of a request")
	case len(s.Middlewares) > 0:
		return errors.New("middlewares run around requests, and would not run for a WebSocket")
	}
	return nil
}

// visibility checks who may call the function, and replaces names by ids.
func (c *settings) visibility(s *lookup.Spec) error {
	if s.Visibility == nil {
		return nil
	}
	if len(s.Visibility) == 0 {
		return errors.New(`an empty list says nothing: write "private" or "public"`)
	}
	v, err := access.ParseVisibility(s.Visibility)
	if err != nil {
		return err
	}
	for _, p := range v.Callers {
		if p.Project == access.Anywhere.Project {
			c.report(lookup.SeverityWarning, "CFG136", "%s can be called by functions of every project (%s)", s.Name, p)
		}
	}
	if v, err = v.Resolve(c.projectID); err != nil {
		return err
	}
	s.Visibility = v.Strings()
	return nil
}

// scopes checks what the function asks for, and replaces names by ids.
func (c *settings) scopes(s *lookup.Spec) error {
	for i, scope := range s.Scopes {
		resolved, err := access.ResolveScope(scope, c.projectID)
		if err != nil {
			return err
		}
		s.Scopes[i] = resolved
		g, err := access.ParseScope(resolved, access.InProject(c.project))
		if err != nil {
			return err
		}
		if beyond := access.Beyond(g, c.limit); c.limit != nil && len(beyond) > 0 {
			c.report(lookup.SeverityWarning, "CFG137", "%s asks for %s, which the limit of the project does not fully allow: %s. An admin can raise it", s.Name, scope, join(beyond))
		}
	}
	return nil
}

func join(actions []access.Action) string {
	const most = 3
	var out []string
	for _, a := range actions[:min(len(actions), most)] {
		out = append(out, string(a))
	}
	if n := len(actions) - most; n > 0 {
		out = append(out, fmt.Sprintf("and %d more", n))
	}
	return strings.Join(out, ", ")
}

// versionHash identifies a function version. A release reuses the version with
// the same hash, settings included, and cactus.yaml may lie outside the source
// root, so its settings have to be part of it. The image is reused either way.
func versionHash(content string, c projectconfig.FunctionConfig, s lookup.Spec) string {
	// These depend on more than the two files: names are resolved to ids.
	resolved := struct {
		Visibility, Scopes []string
		Attributes         map[string]any
		Overridden         *lookup.Spec `json:",omitempty"`
	}{Visibility: s.Visibility, Scopes: s.Scopes, Attributes: s.Attributes}
	if c.Precedence != "" {
		resolved.Overridden = &lookup.Spec{Network: s.Network, Isolation: s.Isolation, Optimize: s.Optimize, Warm: s.Warm, Resources: s.Resources, Cache: s.Cache, Vary: s.Vary}
	}
	plain := reflect.ValueOf(resolved).IsZero()
	if reflect.ValueOf(c).IsZero() && plain {
		return content
	}
	h := sha256.New()
	h.Write([]byte(content))
	add := func(v any) {
		b, err := json.Marshal(v)
		if err != nil { // plain strings and numbers
			panic(err)
		}
		h.Write(b)
	}
	add(c)
	if !plain {
		add(resolved)
	}
	return hex.EncodeToString(h.Sum(nil))
}
