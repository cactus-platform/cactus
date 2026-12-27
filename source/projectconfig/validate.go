package projectconfig

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

// Diagnostic is a validation message, same shape as build/lookup.Diagnostic.
type Diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	File     string `json:"file,omitempty"`
}

var (
	isolations = set("pod", "warm-pool", "microvm")
	networks   = set("isolated", "none", "scoped", "cactus", "full")
	optimizers = set("disable", "observe", "suggest", "auto")
	routings   = set(RoutePath, RouteSubdomain, RouteBoth)
	connTypes  = set("openbao", "vault", "github")
)

func set(v ...string) map[string]bool {
	m := map[string]bool{}
	for _, s := range v {
		m[s] = true
	}
	return m
}

// Validate checks the config and returns all problems found.
func (c *Config) Validate(file string) []Diagnostic {
	var ds []Diagnostic
	errf := func(code, f string, a ...any) {
		ds = append(ds, Diagnostic{Severity: "error", Code: code, Message: fmt.Sprintf(f, a...), File: file})
	}
	unused := func(field, instead string) {
		ds = append(ds, Diagnostic{Severity: "warning", Code: "CFG114", Message: field + ": this has no effect, " + instead, File: file})
	}
	const domains = "domains are given to an environment with cactus domain add"
	if c.Routing.Mode != RoutePath || c.Routing.BaseDomain != "" {
		unused("routing", "an admin sets a domain for all environments, and "+domains)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Environments)) {
		if e := c.Environments[name]; e.Domain != "" || e.Routing != nil {
			unused("domain or routing of environments."+name, domains)
		}
	}
	if c.Version != 1 {
		errf("CFG101", "unsupported version %d (want 1)", c.Version)
	}
	if !routings[c.Routing.Mode] {
		errf("CFG102", "routing.mode %q must be path, subdomain or both", c.Routing.Mode)
	}
	if (c.Routing.Mode == RouteSubdomain || c.Routing.Mode == RouteBoth) && c.Routing.BaseDomain == "" {
		errf("CFG103", "routing.base_domain is required for mode %q", c.Routing.Mode)
	}
	if d, err := time.ParseDuration(c.Previews.TTL); err != nil || d <= 0 {
		errf("CFG104", "previews.ttl %q is not a positive duration", c.Previews.TTL)
	}
	if c.Previews.EnvFrom != "" {
		if _, ok := c.Environments[c.Previews.EnvFrom]; !ok {
			errf("CFG105", "previews.env_from %q is not a declared environment", c.Previews.EnvFrom)
		}
	}
	branches := map[string]string{}
	for _, name := range sortedKeys(c.Environments) {
		e := c.Environments[name]
		if name == "preview" || strings.ContainsAny(name, "/ ") {
			errf("CFG111", "environment name %q is not allowed (\"preview\" is reserved for pull request previews; names cannot contain '/' or spaces)", name)
		}
		if e.Branch != "" {
			if other, dup := branches[e.Branch]; dup {
				errf("CFG106", "branch %q maps to both %q and %q", e.Branch, other, name)
			}
			branches[e.Branch] = name
		}
		if e.Optimize != "" && !optimizers[e.Optimize] {
			errf("CFG107", "environments.%s.optimize %q is invalid", name, e.Optimize)
		}
	}
	stages := map[string]bool{}
	for _, name := range c.Stages {
		if _, ok := c.Environments[name]; !ok {
			errf("CFG112", "stages: %q is not a declared environment", name)
		}
		if stages[name] {
			errf("CFG113", "stages: %q comes twice", name)
		}
		stages[name] = true
	}
	ds = append(ds, c.validateFunction("defaults", c.Defaults, file)...)
	for _, name := range sortedKeys(c.Functions) {
		ds = append(ds, c.validateFunction("functions."+name, c.Functions[name], file)...)
	}
	for _, name := range sortedKeys(c.Connectors) {
		if t := c.Connectors[name].Type; !connTypes[t] {
			errf("CFG109", "env_connectors.%s.type %q must be openbao, vault or github", name, t)
		}
	}
	for _, envName := range sortedKeys(c.Env) {
		for _, key := range sortedKeys(c.Env[envName]) {
			v := c.Env[envName][key]
			if v.From == "" {
				continue
			}
			if _, ok := c.Connectors[v.From]; !ok && v.From != "default" {
				errf("CFG110", "env.%s.%s uses unknown connector %q", envName, key, v.From)
			}
		}
	}
	return ds
}

func (c *Config) validateFunction(where string, f FunctionConfig, file string) []Diagnostic {
	var ds []Diagnostic
	bad := func(code, field, val, want string) {
		ds = append(ds, Diagnostic{Severity: "error", Code: code, File: file,
			Message: fmt.Sprintf("%s.%s %q must be %s", where, field, val, want)})
	}
	if f.Isolation != "" && !isolations[f.Isolation] {
		bad("CFG120", "isolation", f.Isolation, "pod, warm-pool or microvm")
	}
	if f.Network != "" && !networks[f.Network] {
		bad("CFG121", "network", f.Network, "isolated, cactus or full")
	}
	if p := f.Precedence; p != "" && p != PrecedenceDefault && p != PrecedenceOverride {
		bad("CFG125", "precedence", p, "default or override")
	}
	if f.Optimize != "" && !optimizers[f.Optimize] {
		bad("CFG122", "optimize", f.Optimize, "disable, observe, suggest or auto")
	}
	if f.Warm != nil && *f.Warm < 0 {
		bad("CFG123", "warm", fmt.Sprint(*f.Warm), "zero or more")
	}
	if t := f.Resources.Timeout; t != "" {
		if d, err := time.ParseDuration(t); err != nil || d <= 0 {
			bad("CFG124", "resources.timeout", t, "a positive duration")
		}
	}
	return ds
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
