package invoke

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

// world is a catalog of aliases, each with the functions its release has.
type world struct {
	kinds map[string]catalog.AliasKind
	fns   map[string][]endpoint.Target
	ids   map[string]crn.CRN
	fail  map[string]error
}

func (w *world) release(alias string) crn.CRN {
	if _, ok := w.ids[alias]; !ok {
		w.ids[alias] = crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease)
	}
	return w.ids[alias]
}

func (w *world) Lookup(_ context.Context, _ crn.CRN, alias string) (catalog.Alias, catalog.Release, error) {
	if err := w.fail[alias]; err != nil {
		return catalog.Alias{}, catalog.Release{}, err
	}
	kind, ok := w.kinds[alias]
	if !ok {
		return catalog.Alias{}, catalog.Release{}, catalog.ErrNotFound
	}
	return catalog.Alias{Name: alias, Kind: kind}, catalog.Release{ID: w.release(alias)}, nil
}

func (w *world) Targets(_ context.Context, r catalog.Release) ([]endpoint.Target, error) {
	for alias, id := range w.ids {
		if id == r.ID {
			return w.fns[alias], nil
		}
	}
	return nil, errors.New("no such release")
}

func function(id crn.CRN, name, method, path string, visibility ...string) endpoint.Target {
	return endpoint.Target{
		Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion), Function: id,
		Spec: lookup.Spec{Name: name, Visibility: visibility, Entries: []lookup.Binding{{Kind: "http", Params: map[string]string{"method": method, "path": path}}}},
	}
}

var projectID = crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject)

func newWorld() (*Invoker, *world, *fakeRunner) {
	id := func() crn.CRN { return crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunction) }
	open, project, secret, closed, gone := id(), id(), id(), id(), id()
	prod := []endpoint.Target{
		function(open, "open", "GET", "/"), function(project, "near", "GET", "/", "project"),
		function(secret, "secret", "POST", "/{id}", "private"), function(closed, "renamed", "GET", "/", "private"),
		function(id(), "listed", "GET", "/", "other/prod/a"), function(id(), "broken", "GET", "/", "nonsense"),
	}
	scoped := function(id(), "worker", "GET", "/", "private")
	scoped.Spec.Scopes = []string{"cactus.v1.project.get", "cactus.v1.function.invoke@other/*"}
	w := &world{
		kinds: map[string]catalog.AliasKind{"prod": catalog.AliasEnv, "v1": catalog.AliasTag, "a/b/1": catalog.AliasPreview},
		fns: map[string][]endpoint.Target{
			"prod":  append(prod, scoped),
			"v1":    {function(open, "open", "GET", "/"), function(closed, "closed", "GET", "/"), function(gone, "gone", "GET", "/")},
			"a/b/1": {scoped},
		},
		ids: map[string]crn.CRN{}, fail: map[string]error{},
	}
	run := &fakeRunner{result: endpoint.Result{Status: 200}}
	return &Invoker{Aliases: w, Versions: w, Runner: run, Launch: func(t endpoint.Target, _ []string) (string, sandbox.LaunchSpec) {
		return t.Version.String(), sandbox.LaunchSpec{Name: t.Spec.Name}
	}}, w, run
}

func user(on access.Pattern, actions ...access.Action) Caller {
	return Caller{User: "token:1", Subject: access.Subject{Person: &access.Person{Name: "ada", Grants: []access.Grant{{Actions: access.NewActions(actions...), On: on}}}}}
}

func caller(project, env, name string, scopes ...access.Grant) Caller {
	return Caller{Subject: access.Subject{Function: &access.Function{
		ID: access.Resource{Project: project, Environment: env, Function: name}, Scopes: scopes, Limit: access.DefaultLimit(project),
	}}}
}

func TestWhoMayCall(t *testing.T) {
	inv, _, run := newWorld()
	home := projectID.ID.String()
	invoker := user(access.Anywhere, access.FunctionInvoke)
	reach := access.Grant{Actions: access.NewActions(access.FunctionInvoke), On: access.Anywhere}
	forAda := caller(home, "prod", "open")
	forAda.User, forAda.Subject.Person = "token:2", user(access.Anywhere, access.ProjectGet).Subject.Person

	for _, c := range []struct {
		who                 string
		caller              Caller
		alias, method, path string
		want                int
	}{
		{"nobody", Caller{}, "prod", "GET", "/open", 200},
		{"nobody", Caller{}, "prod", "GET", "/near", 404},
		{"nobody", Caller{}, "prod", "POST", "/secret/1", 404},
		{"a user", invoker, "prod", "POST", "/secret/1", 200},
		{"a user", invoker, "prod", "GET", "/near", 200},
		{"a user without the right", user(access.Anywhere, access.ProjectGet), "prod", "POST", "/secret/1", 404},
		{"a user of another project", user(access.InProject("x"), access.FunctionInvoke), "prod", "POST", "/secret/1", 404},
		{"a neighbour", caller(home, "prod", "open"), "prod", "GET", "/near", 200},
		{"a neighbour", caller(home, "prod", "open"), "prod", "POST", "/secret/1", 404},
		{"a neighbour in another environment", caller(home, "dev", "open"), "prod", "GET", "/near", 404},
		{"a neighbour for a user without the right", forAda, "prod", "GET", "/near", 404},
		{"a listed function without scope", caller("other", "prod", "a"), "prod", "GET", "/listed", 404},
		{"a listed function", caller("other", "prod", "a", reach), "prod", "GET", "/listed", 200},
		{"a function that is not listed", caller("other", "prod", "b", reach), "prod", "GET", "/listed", 404},

		// Methods are only mentioned to those who may call the function.
		{"nobody", Caller{}, "prod", "POST", "/open", 405},
		{"nobody", Caller{}, "prod", "GET", "/secret/1", 404},
		{"a user", invoker, "prod", "GET", "/secret/1", 405},

		{"nobody, a tag of an open function", Caller{}, "v1", "GET", "/open", 200},
		{"nobody, a tag of a function closed and renamed since", Caller{}, "v1", "GET", "/closed", 404},
		{"a user, the same tag", invoker, "v1", "GET", "/closed", 200},
		{"nobody, a tag of a function removed since", Caller{}, "v1", "GET", "/gone", 200},

		{"a user, settings that cannot be read", invoker, "prod", "GET", "/broken", 503},
	} {
		run.events = nil
		got, err := inv.Invoke(context.Background(), Request{Project: projectID, Alias: c.alias, Method: c.method, Path: c.path, Caller: c.caller})
		if err != nil || got.Result.Status != c.want {
			t.Errorf("%s: %s %s%s: %d %v, want %d", c.who, c.method, c.alias, c.path, got.Result.Status, err, c.want)
		}
		if (len(run.events) == 1) != (c.want == 200) {
			t.Errorf("%s: %s: %d instances were asked", c.who, c.path, len(run.events))
		}
	}
}

func TestARefusalLooksLikeAMissingRoute(t *testing.T) {
	inv, _, _ := newWorld()
	ask := func(method, path string) string {
		r, _ := inv.Invoke(context.Background(), Request{Project: projectID, Alias: "prod", Method: method, Path: path})
		b, _ := json.Marshal(r)
		return string(b)
	}
	missing := ask("GET", "/nothing")
	for _, got := range []string{ask("POST", "/secret/1"), ask("GET", "/secret/1"), ask("GET", "/near")} {
		if got != missing {
			t.Errorf("%s\ndiffers from %s", got, missing)
		}
	}
}

func TestATagIsRefusedWhenProductionCannotBeRead(t *testing.T) {
	inv, w, run := newWorld()
	w.fail["prod"] = errors.New("database is down")
	got, _ := inv.Invoke(context.Background(), Request{Project: projectID, Alias: "v1", Method: "GET", Path: "/open"})
	if got.Result.Status != 503 || len(run.events) != 0 {
		t.Errorf("%+v, %d calls", got, len(run.events))
	}
}

func TestTheFunctionGetsAPass(t *testing.T) {
	inv, _, run := newWorld()
	now := time.Unix(1_800_000_000, 0)
	inv.Now = func() time.Time { return now }
	req := Request{Project: projectID, Alias: "prod", Method: "POST", Path: "/secret/1", Caller: user(access.Anywhere, access.FunctionInvoke), Event: endpoint.Event{Identity: "forged"}}

	_, _ = inv.Invoke(context.Background(), req)
	if got := run.events[0].Identity; got != "" {
		t.Errorf("without a key there is no pass: %q", got)
	}
	inv.Passes.Current = bytes.Repeat([]byte("k"), pass.MinKey)
	_, _ = inv.Invoke(context.Background(), req)
	ev := run.events[1]
	got, err := inv.Passes.Verify(ev.Identity, now)
	want := pass.Pass{Project: projectID.ID.String(), Environment: "prod", Function: "secret", User: "token:1", Invocation: ev.ID, Expires: now.Add(35 * time.Second).Unix()}
	if err != nil || got != want {
		t.Errorf("%+v %v", got, err)
	}
}

func TestCallsByName(t *testing.T) {
	inv, _, run := newWorld()
	invoker := user(access.Anywhere, access.FunctionInvoke)
	call := func(c Caller, name, input string) Response {
		r, err := inv.Invoke(context.Background(), Request{Project: projectID, Alias: "prod", Function: name, Caller: c, Event: endpoint.Event{Payload: json.RawMessage(input)}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := call(invoker, "secret", `{"id": 7, "x": [1]}`); r.Result.Status != 200 {
		t.Fatalf("%+v", r)
	}
	ev := run.events[0]
	if ev.Params["id"] != "7" || ev.HTTP.Method != "POST" || ev.HTTP.Path != "/7" || string(ev.Payload) != `{"id": 7, "x": [1]}` {
		t.Errorf("%+v %+v", ev, ev.HTTP)
	}
	if r := call(invoker, "secret", `{}`); r.Result.Status != 400 || !strings.Contains(r.Result.Error.Message, "id") {
		t.Errorf("%+v", r.Result)
	}
	// Someone who may not call it must not learn its parameters.
	for _, name := range []string{"secret", "nothing"} {
		if r := call(Caller{}, name, `{}`); r.Result.Status != 404 || r.Result.Error.Code != "route_not_found" {
			t.Errorf("%s: %+v", name, r.Result)
		}
	}
}

func TestIdentity(t *testing.T) {
	inv, _, _ := newWorld()
	id := access.Resource{Project: projectID.ID.String(), Environment: "prod", Function: "worker"}
	f, err := inv.Identity(context.Background(), id)
	if err != nil || f.Unreviewed || len(f.Scopes) != 2 {
		t.Fatalf("%+v %v", f, err)
	}
	s := access.Subject{Function: f}
	if d := access.Allow(s, access.ProjectGet, access.Resource{Project: id.Project}); !d.Allowed {
		t.Error("its own project:", d.Reason)
	}
	if d := access.Allow(s, access.ProjectGet, access.Resource{Project: "other"}); d.Allowed {
		t.Error("a scope without a pattern is about its own project")
	}

	inv.Limit = func(context.Context, string) ([]access.Grant, error) { return nil, nil }
	f, _ = inv.Identity(context.Background(), id)
	if d := access.Allow(access.Subject{Function: f}, access.ProjectGet, access.Resource{Project: id.Project}); d.Allowed {
		t.Error("an empty limit allows nothing")
	}
	inv.Limit = func(context.Context, string) ([]access.Grant, error) { return nil, errors.New("down") }
	if _, err := inv.Identity(context.Background(), id); err == nil {
		t.Error("an unknown limit is not the default one")
	}
	inv.Limit = nil

	id.Environment = "a/b/1"
	if f, err := inv.Identity(context.Background(), id); err != nil || !f.Unreviewed {
		t.Errorf("a preview is unreviewed: %+v %v", f, err)
	}
	for _, gone := range []access.Resource{{Project: id.Project, Environment: "prod", Function: "x"}, {Project: id.Project, Environment: "x", Function: "worker"}, {Project: "x"}} {
		if _, err := inv.Identity(context.Background(), gone); !errors.Is(err, ErrNoFunction) {
			t.Error(fmt.Sprint(gone), err)
		}
	}
}
