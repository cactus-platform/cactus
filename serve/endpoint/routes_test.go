package endpoint

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

func target(name, prefix string, entries ...lookup.Binding) Target {
	return Target{
		Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion),
		Spec:    lookup.Spec{Name: name, Prefix: prefix, Entries: entries},
	}
}

func httpEntry(method, path string) lookup.Binding {
	return lookup.Binding{Kind: "http", Params: map[string]string{"method": method, "path": path}}
}

func table(t *testing.T, ts ...Target) *Table {
	t.Helper()
	tb, err := Compile(ts)
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

func TestMatchBasics(t *testing.T) {
	tb := table(t,
		target("Orders.create", "orders", httpEntry("POST", "/")),
		target("Orders.get", "orders", httpEntry("GET", "/{id}")),
		target("Orders.mine", "orders", httpEntry("GET", "/mine")),
		target("ping", "", httpEntry("GET", "/")),
		target("Jobs.run", "jobs", lookup.Binding{Kind: "kafka", Params: map[string]string{"topic": "x"}}),
	)
	if m := tb.Match("POST", "/orders"); m.Route == nil || m.Route.Target.Spec.Name != "Orders.create" {
		t.Fatalf("POST /orders: %+v", m)
	}
	if m := tb.Match("post", "/orders/"); m.Route == nil {
		t.Fatal("method case and trailing slash must not matter")
	}
	m := tb.Match("GET", "/orders/42")
	if m.Route == nil || m.Route.Target.Spec.Name != "Orders.get" || m.Params["id"] != "42" {
		t.Fatalf("GET /orders/42: %+v", m)
	}
	if m := tb.Match("GET", "/orders/mine"); m.Route.Target.Spec.Name != "Orders.mine" {
		t.Fatalf("literal must beat parameter: %+v", m.Route)
	}
	if m := tb.Match("GET", "/ping"); m.Route == nil || m.Route.Target.Spec.Name != "ping" {
		t.Fatalf("module-level function uses its name as prefix: %+v", m)
	}
	if m := tb.Match("GET", "/jobs"); m.Route != nil || len(m.Allowed) != 0 {
		t.Fatalf("non-http entries must not create routes: %+v", m)
	}
}

func TestMethodNotAllowedAndNotFound(t *testing.T) {
	tb := table(t,
		target("Orders.create", "orders", httpEntry("POST", "/")),
		target("Orders.list", "orders", httpEntry("GET", "/")),
	)
	m := tb.Match("DELETE", "/orders")
	if m.Route != nil || !reflect.DeepEqual(m.Allowed, []string{"GET", "POST"}) {
		t.Fatalf("405: %+v", m)
	}
	if m := tb.Match("GET", "/nope"); m.Route != nil || m.Allowed != nil {
		t.Fatalf("404: %+v", m)
	}
}

func TestDefaultMethodIsGet(t *testing.T) {
	tb := table(t, target("f", "f", lookup.Binding{Kind: "http", Params: map[string]string{"path": "/"}}))
	if m := tb.Match("GET", "/f"); m.Route == nil {
		t.Fatal("missing method must default to GET")
	}
}

func TestConflicts(t *testing.T) {
	_, err := Compile([]Target{
		target("A.get", "a", httpEntry("GET", "/{id}")),
		target("A.find", "a", httpEntry("GET", "/{name}")),
	})
	var c Conflict
	if !errors.As(err, &c) || c.Method != "GET" {
		t.Fatalf("err = %v", err)
	}
	// Same path, different method is fine.
	if _, err := Compile([]Target{
		target("A.get", "a", httpEntry("GET", "/x")),
		target("A.put", "a", httpEntry("PUT", "/x")),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEventAndResultJSON(t *testing.T) {
	ev := Event{ID: "1", Entry: EntryHTTP, Alias: "prod", Payload: json.RawMessage(`{"a":1}`), Params: map[string]string{"id": "42"}}
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var back Event
	if err := json.Unmarshal(b, &back); err != nil || string(back.Payload) != `{"a":1}` || back.Params["id"] != "42" {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	if !(Result{Status: 200}).OK() || (Result{Status: 500}).OK() || (Result{Status: 200, Error: &Error{}}).OK() {
		t.Fatal("Result.OK")
	}
}

// A function that no request reaches is still part of the release.
func TestFunctionsWithoutRoute(t *testing.T) {
	nightly := Target{Spec: lookup.Spec{Name: "nightly", Entries: []lookup.Binding{{Kind: EntryCron, Params: map[string]string{"schedule": "0 3 * * *"}}}}}
	table, err := Compile([]Target{anyTarget("item", "GET", "/"), nightly})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(table.Targets()); n != 2 {
		t.Errorf("%d functions, want 2", n)
	}
	if got := table.Target("nightly"); got == nil || got.Spec.Name != "nightly" {
		t.Errorf("got %+v", got)
	}
	if table.Target("gone") != nil || table.Function("nightly") != nil || table.Match("GET", "/nightly").Route != nil {
		t.Error("nothing else reaches it")
	}
}
