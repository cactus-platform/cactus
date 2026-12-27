package invoke

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

func queued(name string, entries ...lookup.Binding) endpoint.Target {
	return endpoint.Target{Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion), Spec: lookup.Spec{Name: name, Entries: entries, Visibility: []string{"private"}}}
}

func binding(kind string, params ...string) lookup.Binding {
	b := lookup.Binding{Kind: kind, Params: map[string]string{}}
	for i := 0; i < len(params); i += 2 {
		b.Params[params[i]] = params[i+1]
	}
	return b
}

func (f *fixture) work(alias string, w Work, input string) Response {
	r, err := f.inv.Invoke(context.Background(), Request{
		Project: f.project, Alias: alias, Work: &w, Event: endpoint.Event{Payload: json.RawMessage(input)}, Caller: Caller{Chain: pass.Chain{Root: "r1", Depth: 2, Since: 5}},
	})
	if err != nil {
		panic(err)
	}
	return r
}

func TestWork(t *testing.T) {
	f := newFixture(
		queued("clean", binding("cron", "schedule", "@daily")),
		queued("send", binding("http", "method", "POST", "path", "/"), binding("queue", "name", "mail")),
		target("page", "", "GET", "/", lookup.Resources{}),
		queued("chat", binding("websocket", "path", "/")),
	)
	f.inv.Passes = pass.Keys{Current: []byte("0123456789012345678901234567890123456789")}
	found, err := f.inv.Schedules(context.Background(), f.project, "prod")
	if err != nil || len(found) != 1 || found[0].Schedule != "@daily" || found[0].Target.Spec.Name != "clean" {
		t.Fatalf("%+v %v", found, err)
	}

	r := f.work("prod", Work{Kind: "cron", Function: "clean", Trigger: found[0].ID, Run: endpoint.Run{ID: "r1", Attempt: 1}}, "")
	ev := f.runner.events[0]
	if !r.Result.OK() || r.Target == nil || ev.Entry != "cron" || ev.HTTP != nil || string(ev.Payload) != "{}" || ev.Run == nil || ev.Run.ID != "r1" {
		t.Fatalf("%+v %+v", r, ev)
	}
	if p, err := f.inv.Passes.Verify(ev.Identity, time.Now()); err != nil || p.Function != "clean" || p.Chain != (pass.Chain{Root: "r1", Depth: 2, Since: 5}) || p.User != "" {
		t.Errorf("the pass carries what led to the run: %+v %v", p, err)
	}
	r = f.work("prod", Work{Kind: "queue", Run: endpoint.Run{ID: "r2", Queue: "mail"}}, `{"to":"ada"}`)
	if ev = f.runner.events[1]; !r.Result.OK() || r.Target.Spec.Name != "send" || string(ev.Payload) != `{"to":"ada"}` || ev.Entry != "queue" {
		t.Fatalf("%+v %+v", r, ev)
	}

	for name, c := range map[string]struct {
		alias string
		w     Work
		code  string
	}{
		"no function":      {"prod", Work{Kind: "function", Function: "gone"}, "function_gone"},
		"another schedule": {"prod", Work{Kind: "cron", Function: "clean", Trigger: "old"}, "function_gone"},
		"no queue":         {"prod", Work{Kind: "queue", Run: endpoint.Run{Queue: "gone"}}, "function_gone"},
		"a websocket":      {"prod", Work{Kind: "function", Function: "chat"}, "needs_request"},
		"no environment":   {"dev", Work{Kind: "function", Function: "clean"}, "alias_not_found"},
	} {
		if r := f.work(c.alias, c.w, ""); !r.Refused || r.Result.Error == nil || r.Result.Error.Code != c.code {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if len(f.runner.events) != 2 {
		t.Error("nothing of that may run")
	}

	for name, want := range map[string]error{"send": nil, "chat": ErrNoFunction, "gone": ErrNoFunction} {
		if _, err := f.inv.Worker(context.Background(), f.project.ID.String(), "prod", "", name); !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type preview struct{ fakeAliases }

func (p preview) Lookup(ctx context.Context, project crn.CRN, alias string) (catalog.Alias, catalog.Release, error) {
	a, r, err := p.fakeAliases.Lookup(ctx, project, alias)
	a.Kind = catalog.AliasTag
	return a, r, err
}

func TestOnlyEnvironmentsWork(t *testing.T) {
	f := newFixture(queued("clean", binding("cron", "schedule", "@daily"), binding("queue", "name", "mail")))
	f.inv.Aliases = preview{f.inv.Aliases.(fakeAliases)}
	if found, err := f.inv.Schedules(context.Background(), f.project, "prod"); err != nil || len(found) != 0 {
		t.Errorf("%v %v", found, err)
	}
	if _, err := f.inv.Worker(context.Background(), f.project.ID.String(), "prod", "mail", ""); !errors.Is(err, ErrNoFunction) {
		t.Error(err)
	}
	if r := f.work("prod", Work{Kind: "function", Function: "clean"}, ""); !r.Refused || r.Result.Error.Code != "not_an_environment" {
		t.Errorf("%+v", r)
	}
}

type releases map[crn.CRN]catalog.Release

func (r releases) Release(_ context.Context, id crn.CRN) (catalog.Release, error) {
	if x, ok := r[id]; ok {
		return x, nil
	}
	return catalog.Release{}, catalog.ErrNotFound
}

func TestWorkflows(t *testing.T) {
	graph := queued("order", binding("http", "method", "POST", "path", "/{id}"), binding("queue", "name", "orders"))
	graph.Spec.Workflow, graph.Spec.Visibility = &lookup.Workflow{Steps: []lookup.Step{{Name: "a", Call: "send"}}}, nil
	f := newFixture(graph)

	ask := Request{Project: f.project, Alias: "prod", Method: "POST", Path: "/order/7", Event: endpoint.Event{Payload: json.RawMessage(`{"id":1,"a":2}`)}}
	if r, _ := f.inv.Invoke(context.Background(), ask); r.Result.Status != 503 {
		t.Errorf("%+v", r)
	}
	var got Start
	f.inv.Start = func(_ context.Context, s Start) Response {
		got = s
		return Response{Result: endpoint.Result{Status: 202}}
	}
	if r, _ := f.inv.Invoke(context.Background(), ask); r.Result.Status != 202 || got.Function != "order" || got.Environment != "prod" || string(got.Input) != `{"a":2,"id":"7"}` {
		t.Errorf("%+v %+v", r, got)
	}
	ask.Event.Payload = json.RawMessage(`[1]`)
	if r, _ := f.inv.Invoke(context.Background(), ask); r.Result.Status != 400 {
		t.Errorf("%+v", r)
	}
	r := f.work("prod", Work{Kind: "queue", Run: endpoint.Run{ID: "r", Queue: "orders"}}, "{}")
	if r.Target == nil || r.Target.Spec.Workflow == nil || r.Release == (crn.CRN{}) || len(f.runner.events) != 0 {
		t.Errorf("nothing runs for a graph: %+v", r)
	}

	// A step runs in the release that its workflow began with.
	old := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Project: f.project}
	other := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Project: crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject)}
	f.inv.Releases = releases{old.ID: old, other.ID: other}
	f.inv.Versions = byRelease{old.ID: {queued("send")}}
	if r := f.work("prod", Work{Kind: "step", Function: "send", Release: old.ID}, "{}"); !r.Result.OK() || r.Release != old.ID || len(f.runner.events) != 1 {
		t.Errorf("%+v", r)
	}
	code := queued("code")
	code.Spec.Workflow = &lookup.Workflow{Code: true}
	next := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Project: f.project}
	f.inv.Releases, f.inv.Versions = releases{next.ID: next, other.ID: other}, byRelease{next.ID: {code}}
	r = f.work("prod", Work{Kind: "function", Function: "code", Release: next.ID, Steps: []endpoint.PastStep{{Name: "a"}}}, "{}")
	if ev := f.runner.events[len(f.runner.events)-1]; !r.Result.OK() || ev.Workflow == nil || ev.Workflow.Steps[0].Name != "a" {
		t.Errorf("%+v", ev)
	}
	if r := f.work("prod", Work{Kind: "step", Function: "code", Release: next.ID}, "{}"); !r.Refused || r.Result.Error.Code != "workflow_as_step" {
		t.Errorf("%+v", r)
	}
	for _, id := range []crn.CRN{other.ID, crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease)} {
		if r := f.work("prod", Work{Kind: "step", Function: "send", Release: id}, "{}"); !r.Refused || r.Result.Error.Code != "function_gone" {
			t.Errorf("neither one of another project nor one that is gone: %+v", r)
		}
	}
}

type byRelease map[crn.CRN][]endpoint.Target

func (b byRelease) Targets(_ context.Context, r catalog.Release) ([]endpoint.Target, error) {
	return b[r.ID], nil
}
