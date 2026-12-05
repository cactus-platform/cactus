package endpoint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

// Target is a function version that can serve routes.
type Target struct {
	Version crn.CRN
	Spec    lookup.Spec
	Image   string // image to run; empty for providers that do not use images
}

// Route is one compiled HTTP route.
type Route struct {
	Method   string
	Pattern  string // normalized, e.g. "/orders/{id}"
	segments []string
	Target   Target
}

// Table is an immutable route table for one release.
type Table struct {
	routes []Route
}

// Conflict is returned when two functions claim the same method and path shape.
type Conflict struct {
	Method, Pattern string
	A, B            string
}

func (c Conflict) Error() string {
	return fmt.Sprintf("endpoint: %s %s is declared by both %s and %s", c.Method, c.Pattern, c.A, c.B)
}

// Compile builds the HTTP route table of a release. Routes are
// /<controller prefix>/<entry path>; module-level functions use their name as
// prefix. Conflicting routes are an error so a bad release never goes live.
func Compile(targets []Target) (*Table, error) {
	var routes []Route
	shapes := map[string]string{}
	for _, t := range targets {
		for _, e := range t.Spec.Entries {
			if e.Kind != EntryHTTP {
				continue
			}
			method := strings.ToUpper(e.Params["method"])
			if method == "" {
				method = "GET"
			}
			prefix := t.Spec.Prefix
			if prefix == "" {
				prefix = t.Spec.Name
			}
			pattern := normalize("/" + prefix + "/" + e.Params["path"])
			key := method + " " + shape(pattern)
			if other, dup := shapes[key]; dup {
				return nil, Conflict{Method: method, Pattern: pattern, A: other, B: t.Spec.Name}
			}
			shapes[key] = t.Spec.Name
			routes = append(routes, Route{Method: method, Pattern: pattern, segments: split(pattern), Target: t})
		}
	}
	// Literal segments win over parameters: sort by specificity, stable otherwise.
	sort.SliceStable(routes, func(i, j int) bool { return specificity(routes[i]) > specificity(routes[j]) })
	return &Table{routes: routes}, nil
}

// Routes returns the compiled routes, most specific first.
func (t *Table) Routes() []Route { return append([]Route(nil), t.routes...) }

// MatchResult is the outcome of looking up a request.
type MatchResult struct {
	Route   *Route
	Params  map[string]string
	Allowed []string // methods that would match the path, set when Route is nil
}

// Match finds the route for method and path. When the path exists under other
// methods, Route is nil and Allowed lists them (a 405); otherwise it is a 404.
func (t *Table) Match(method, path string) MatchResult {
	segs := split(normalize(path))
	allowed := map[string]bool{}
	for i := range t.routes {
		r := &t.routes[i]
		params, ok := matchSegments(r.segments, segs)
		if !ok {
			continue
		}
		if r.Method == strings.ToUpper(method) {
			return MatchResult{Route: r, Params: params}
		}
		allowed[r.Method] = true
	}
	var m []string
	for k := range allowed {
		m = append(m, k)
	}
	sort.Strings(m)
	return MatchResult{Allowed: m}
}

func matchSegments(pattern, path []string) (map[string]string, bool) {
	if len(pattern) != len(path) {
		return nil, false
	}
	var params map[string]string
	for i, p := range pattern {
		if isParam(p) {
			if params == nil {
				params = map[string]string{}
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
		if isParam(s) {
			segs[i] = "{}"
		}
	}
	return "/" + strings.Join(segs, "/")
}

func specificity(r Route) int {
	n := 0
	for _, s := range r.segments {
		if !isParam(s) {
			n++
		}
	}
	return n
}
