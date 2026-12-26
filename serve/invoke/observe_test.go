package invoke

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

func watch(f *fixture) *[]telemetry.Observation {
	var seen []telemetry.Observation
	f.inv.Observe = func(o *telemetry.Observation) { seen = append(seen, *o) }
	return &seen
}

func TestObservesEveryOutcome(t *testing.T) {
	f := newFixture(target("Orders.get", "orders", "GET", "/{id}", lookup.Resources{}))
	seen := watch(f)
	f.do("GET", "/orders/42", endpoint.Event{Payload: json.RawMessage(`{"q":1}`)})
	f.do("GET", "/nothing", endpoint.Event{})
	f.do("GET", "/orders/42", endpoint.Event{Payload: json.RawMessage(`{`)})
	if len(*seen) != 3 {
		t.Fatalf("%d observations", len(*seen))
	}
	ok, missing, bad := (*seen)[0], (*seen)[1], (*seen)[2]
	if ok.Function != "Orders.get" || ok.Route != "/orders/{id}" || !ok.Reached || ok.Start != "cold" || ok.Status != 200 || ok.Total <= 0 || ok.BytesIn != 7 {
		t.Errorf("%+v", ok)
	}
	if missing.Reached || missing.Failed != telemetry.StageResolve || missing.Status != 404 || missing.ErrorCode != "route_not_found" {
		t.Errorf("%+v", missing)
	}
	if bad.Reached || bad.Failed != telemetry.StageAccess || bad.ErrorCode != "invalid_json" {
		t.Errorf("%+v", bad)
	}
}

func TestUnknownEnvironmentsAreNotObserved(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	seen := watch(f)
	_, _ = f.inv.Invoke(context.Background(), Request{Project: f.project, Alias: "nope", Method: "GET", Path: "/a"})
	if len(*seen) != 0 {
		t.Fatal("anyone could fill the history")
	}
}

func TestNestedCallsShareATrace(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	f.inv.Passes = pass.Keys{Current: []byte("0123456789012345678901234567890123456789")}
	seen := watch(f)
	next := func() {
		p, err := f.inv.Passes.Verify(f.runner.events[len(f.runner.events)-1].Identity, f.inv.now())
		if err != nil {
			t.Fatal(err)
		}
		f.caller.Invocation, f.caller.Trace, f.caller.Debug = p.Invocation, p.Trace, p.Debug
	}
	f.do("GET", "/a", endpoint.Event{})
	next()
	f.do("GET", "/a", endpoint.Event{})
	next()
	f.do("GET", "/a", endpoint.Event{})
	a, b, c := (*seen)[0], (*seen)[1], (*seen)[2]
	if a.Trace != "" || a.Parent != "" {
		t.Errorf("the first call has a parent: %+v", a)
	}
	if want := telemetry.TraceOf(a.Invocation); b.Trace != want || c.Trace != want || b.Parent != a.Invocation || c.Parent != b.Invocation {
		t.Errorf("%s: %s<-%s, %s<-%s", a.Invocation, b.Trace, b.Parent, c.Trace, c.Parent)
	}
}

func TestDebugNeedsAllOfIt(t *testing.T) {
	for name, take := range map[string]func(*fixture){
		"nothing missing": func(*fixture) {},
		"restricted":      func(f *fixture) { f.inv.Restricted = func(catalog.Alias, catalog.Release) bool { return true } },
		"setting off":     func(f *fixture) { f.inv.Settings = nil },
		"no log.read":     func(f *fixture) { f.caller = Caller{} },
	} {
		f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
		allowDebug(f)
		take(f)
		r := f.do("GET", "/a", endpoint.Event{Debug: true})
		if want := name == "nothing missing"; (r.Seen != nil) != want || f.runner.events[0].Debug != want {
			t.Errorf("%s: seen %v, debug %v", name, r.Seen, f.runner.events[0].Debug)
		}
	}
}
