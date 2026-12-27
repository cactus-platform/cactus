package endpoint

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

// Target is a function version that can serve routes.
type Target struct {
	Version crn.CRN
	// Function stays the same across versions and renames.
	Function crn.CRN
	Spec     lookup.Spec
	Image    string // image to run; empty for providers that do not use images
}

// Route is one compiled HTTP route.
type Route struct {
	Method   string
	Pattern  string // normalized, e.g. "/orders/{id}"
	segments []string
	mount    int // number of segments of the function's route prefix
	Target   Target
	Raw      bool // the function takes the raw request
	// Webhook is set when the request starts a Run, once its signature is checked.
	Webhook *lookup.Binding
}

// Table is what one release serves, and does not change: every function, whatever
// starts it, and an index of those that requests reach.
type Table struct {
	functions []Target
	names     map[string]int // of functions
	routes    []Route
}

// Conflict is returned when two functions claim the same method and path shape.
type Conflict struct {
	Method, Pattern string
	A, B            string
}

func (c Conflict) Error() string {
	return fmt.Sprintf("endpoint: %s %s is declared by both %s and %s", c.Method, c.Pattern, c.A, c.B)
}

// Compile builds the table of a release. Routes are
// /<controller prefix>/<entry path>; module-level functions use their name as
// prefix. Conflicting routes are an error so a bad release never goes live.
func Compile(targets []Target) (*Table, error) {
	var routes []Route
	shapes := map[string]string{}
	names := map[string]int{}
	for i, t := range targets {
		names[t.Spec.Name] = i
		for _, e := range t.Spec.Entries {
			method := strings.ToUpper(e.Params["method"])
			var hook *lookup.Binding
			switch {
			case e.Kind == EntryWebSocket:
				method = MethodWebSocket
			case e.Kind == EntryWebhook:
				method, hook = "POST", &e
			case e.Kind != EntryHTTP:
				continue
			case method == "":
				method = "GET"
			}
			prefix := t.Spec.Prefix
			if prefix == "" {
				prefix = t.Spec.Name
			}
			pattern := normalize("/" + prefix + "/" + e.Params["path"])
			segments := split(pattern)
			for i, s := range segments {
				if isCatchAll(s) && i != len(segments)-1 {
					return nil, fmt.Errorf("endpoint: %s of %s: %s must be the last segment", pattern, t.Spec.Name, s)
				}
			}
			key := method + " " + shape(pattern)
			if other, dup := shapes[key]; dup {
				return nil, Conflict{Method: method, Pattern: pattern, A: other, B: t.Spec.Name}
			}
			shapes[key] = t.Spec.Name
			routes = append(routes, Route{
				Method: method, Pattern: pattern, segments: segments, Target: t,
				Raw: e.Params[ParamRequest] == RequestRaw, mount: len(split(prefix)), Webhook: hook,
			})
		}
	}
	// The most specific route wins, stable otherwise.
	sort.SliceStable(routes, func(i, j int) bool { return moreSpecific(routes[i], routes[j]) })
	return &Table{functions: slices.Clone(targets), names: names, routes: routes}, nil
}

// Targets returns every function of the release, also those without a route.
func (t *Table) Targets() []Target { return slices.Clone(t.functions) }

// Target returns the function of a name, nil when the release has none.
func (t *Table) Target(name string) *Target {
	i, ok := t.names[name]
	if !ok {
		return nil
	}
	return &t.functions[i]
}

// Routes returns the compiled routes, most specific first.
func (t *Table) Routes() []Route { return append([]Route(nil), t.routes...) }

// MatchResult is the outcome of looking up a request.
type MatchResult struct {
	Route   *Route
	Params  map[string]string
	Path    string   // the request path below the function's route prefix
	Allowed []string // methods that would match the path, set when Route is nil
	Others  []Route  // the routes behind Allowed
}

// Match finds the route for method and path. When the path exists under other
// methods, Route is nil and Allowed lists them (a 405); otherwise it is a 404.
func (t *Table) Match(method, path string) MatchResult {
	segs := split(normalize(path))
	allowed := map[string]bool{}
	var others []Route
	for i := range t.routes {
		r := &t.routes[i]
		params, ok := matchSegments(r.segments, segs)
		if !ok {
			continue
		}
		if r.Method == MethodAny && method != MethodWebSocket || r.Method == strings.ToUpper(method) {
			rest := "/" + strings.Join(segs[min(r.mount, len(segs)):], "/")
			if rest != "/" && strings.HasSuffix(path, "/") {
				rest += "/"
			}
			return MatchResult{Route: r, Params: params, Path: rest}
		}
		allowed[r.Method] = true
		others = append(others, *r)
	}
	var m []string
	for k := range allowed {
		m = append(m, k)
	}
	sort.Strings(m)
	return MatchResult{Allowed: m, Others: others}
}

func matchSegments(pattern, path []string) (map[string]string, bool) {
	catchAll := len(pattern) > 0 && isCatchAll(pattern[len(pattern)-1])
	if catchAll {
		if len(path) < len(pattern)-1 {
			return nil, false
		}
	} else if len(pattern) != len(path) {
		return nil, false
	}
	var params map[string]string
	for i, p := range pattern {
		if isParam(p) {
			if params == nil {
				params = map[string]string{}
			}
			if isCatchAll(p) {
				params[strings.TrimSuffix(p[1:len(p)-1], "...")] = strings.Join(path[i:], "/")
				break
			}
			params[p[1:len(p)-1]] = path[i]
			continue
		}
		if p != path[i] {
			return nil, false
		}
	}
	return params, true
}

func isParam(s string) bool { return len(s) > 2 && s[0] == '{' && s[len(s)-1] == '}' }

func split(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// normalize collapses duplicate slashes and trailing slashes.
func normalize(p string) string {
	return "/" + strings.Join(split(p), "/")
}

// shape replaces parameter names so /a/{id} and /a/{name} count as the same.
func shape(pattern string) string {
	segs := split(pattern)
	for i, s := range segs {
		switch {
		case isCatchAll(s):
			segs[i] = "{...}"
		case isParam(s):
			segs[i] = "{}"
		}
	}
	return "/" + strings.Join(segs, "/")
}

func isCatchAll(s string) bool { return isParam(s) && strings.HasSuffix(s, "...}") }

// moreSpecific orders routes: segment by segment a literal beats a parameter,
// which beats a catch-all; then the longer route and the named method win.
func moreSpecific(a, b Route) bool {
	rank := func(s string) int {
		switch {
		case isCatchAll(s):
			return 0
		case isParam(s):
			return 1
		}
		return 2
	}
	for i := range min(len(a.segments), len(b.segments)) {
		if x, y := rank(a.segments[i]), rank(b.segments[i]); x != y {
			return x > y
		}
	}
	if len(a.segments) != len(b.segments) {
		return len(a.segments) > len(b.segments)
	}
	return a.Method != MethodAny && b.Method == MethodAny
}

// Function returns the route of a function called by its name: the first one it
// declares, or nil.
func (t *Table) Function(name string) *Route {
	for i := range t.routes {
		s := t.routes[i].Target.Spec
		if s.Name != name {
			continue
		}
		for _, e := range s.Entries {
			if e.Kind != EntryHTTP {
				continue
			}
			for j := range t.routes {
				r := &t.routes[j]
				if r.Target.Spec.Name == name && r.declaredBy(e.Params["method"], e.Params["path"]) {
					return r
				}
			}
		}
	}
	return nil
}

func (r *Route) declaredBy(method, path string) bool {
	if method == "" {
		method = "GET"
	}
	prefix := r.Target.Spec.Prefix
	if prefix == "" {
		prefix = r.Target.Spec.Name
	}
	return r.Method == strings.ToUpper(method) && r.Pattern == normalize("/"+prefix+"/"+path)
}

// Fill builds the request of a call by name, taking the path parameters from the
// input. It returns the name of a parameter that the input lacks.
func (r *Route) Fill(input json.RawMessage) (m MatchResult, missing string) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields) // an input that is no object has no parameters
	path := make([]string, len(r.segments))
	params := map[string]string{}
	for i, s := range r.segments {
		if !isParam(s) {
			path[i] = s
			continue
		}
		name := strings.TrimSuffix(s[1:len(s)-1], "...")
		raw, ok := fields[name]
		if !ok || string(raw) == "null" {
			return MatchResult{Route: r}, name
		}
		value := string(raw)
		var text string
		if json.Unmarshal(raw, &text) == nil {
			value = text
		}
		path[i], params[name] = value, value
	}
	return MatchResult{Route: r, Params: params, Path: "/" + strings.Join(path[min(r.mount, len(path)):], "/")}, ""
}
