package endpoint

import (
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
)

func anyTarget(name, method, path string) Target {
	return Target{Spec: lookup.Spec{Name: name, Prefix: "app", Entries: []lookup.Binding{
		{Kind: EntryHTTP, Params: map[string]string{"method": method, "path": path}},
	}}}
}

func TestCatchAll(t *testing.T) {
	table, err := Compile([]Target{
		anyTarget("rest", MethodAny, "/{path...}"),
		anyTarget("health", "GET", "/health"),
		anyTarget("item", "GET", "/items/{id}"),
		anyTarget("files", "GET", "/files/{name...}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ method, path, want, rest, param, value string }{
		{"GET", "/app", "rest", "/", "path", ""},
		{"DELETE", "/app/a/b/c", "rest", "/a/b/c", "path", "a/b/c"},
		{"GET", "/app/docs/", "rest", "/docs/", "path", "docs"},
		{"GET", "/app/health", "health", "/health", "", ""},
		{"POST", "/app/health", "rest", "/health", "path", "health"},
		{"GET", "/app/items/7", "item", "/items/7", "id", "7"},
		{"GET", "/app/files/a/b", "files", "/files/a/b", "name", "a/b"},
	}
	for _, tc := range tests {
		m := table.Match(tc.method, tc.path)
		if m.Route == nil || m.Route.Target.Spec.Name != tc.want || m.Path != tc.rest || m.Params[tc.param] != tc.value {
			t.Errorf("%s %s: %+v", tc.method, tc.path, m)
		}
	}
	if m := table.Match("GET", "/other"); m.Route != nil {
		t.Errorf("matched outside the prefix: %+v", m)
	}
	if _, err := Compile([]Target{anyTarget("bad", "GET", "/{a...}/x")}); err == nil {
		t.Error("catch-all in the middle was accepted")
	}
	if _, err := Compile([]Target{anyTarget("a", "GET", "/{a...}"), anyTarget("b", "GET", "/{b...}")}); err == nil {
		t.Error("two catch-alls of the same shape were accepted")
	}
}
