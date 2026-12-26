package invoke

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/settings"
)

type fakeAliases map[string]catalog.Release

func (f fakeAliases) Lookup(_ context.Context, _ crn.CRN, alias string) (catalog.Alias, catalog.Release, error) {
	if r, ok := f[alias]; ok {
		return catalog.Alias{Name: alias, Kind: catalog.AliasEnv}, r, nil
	}
	return catalog.Alias{}, catalog.Release{}, catalog.ErrNotFound
}

type fakeVersions struct {
	targets []endpoint.Target
	calls   int
	err     error
}

func (f *fakeVersions) Targets(context.Context, catalog.Release) ([]endpoint.Target, error) {
	f.calls++
	return f.targets, f.err
}

type fakeRunner struct {
	mu     sync.Mutex
	events []endpoint.Event
	specs  []sandbox.LaunchSpec
	result endpoint.Result
	kind   sandbox.StartKind
	err    error
	block  chan struct{}
	ctxErr error
	// emit, when set, simulates the function writing log lines through the sink.
	emit []string
	// startEnv, when set, simulates a cold start: the spec's EnvFunc runs once.
	startEnv bool
	started  map[string]bool
	env      []string
	keys     []string
	failure  string // error message to put in the result
}

func (f *fakeRunner) Invoke(ctx context.Context, key string, s sandbox.LaunchSpec, ev endpoint.Event) (endpoint.Result, sandbox.StartKind, error) {
	f.mu.Lock()
	f.keys = append(f.keys, key)
	if f.startEnv && s.EnvFunc != nil && !f.started[key] {
		if f.started == nil {
			f.started = map[string]bool{}
		}
		f.started[key] = true
		env, err := s.EnvFunc(ctx)
		if err != nil {
			f.mu.Unlock()
			return endpoint.Result{}, "", err
		}
		f.env = env
	}
	f.events = append(f.events, ev)
	f.specs = append(f.specs, s)
	f.mu.Unlock()
	for _, line := range f.emit {
		if s.LogSink != nil {
			s.LogSink(ev.ID, line)
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			f.ctxErr = ctx.Err()
		}
	}
	return f.result, f.kind, f.err
}

func target(name, prefix, method, path string, res lookup.Resources) endpoint.Target {
	return endpoint.Target{
		Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion),
		Spec: lookup.Spec{Name: name, Prefix: prefix, Resources: res,
			Entries: []lookup.Binding{{Kind: "http", Params: map[string]string{"method": method, "path": path}}}},
	}
}

type fixture struct {
	inv      *Invoker
	runner   *fakeRunner
	versions *fakeVersions
	records  []Record
	project  crn.CRN
	caller   Caller
}

// allowDebug makes a debug call possible: the environment is not restricted, the
// setting is on, and the caller may read logs.
func allowDebug(f *fixture) {
	f.inv.Restricted = func(catalog.Alias, catalog.Release) bool { return false }
	f.inv.Settings = func(context.Context, string) (settings.Set, error) {
		return settings.Set{}.With(settings.TelemetryDebugKeep, int64(time.Minute)), nil
	}
	f.caller.Subject.Person = &access.Person{Name: "ada", Grants: []access.Grant{{Actions: access.NewActions(access.LogRead), On: access.Anywhere}}}
}

func newFixture(targets ...endpoint.Target) *fixture {
	f := &fixture{
		runner:   &fakeRunner{result: endpoint.Result{Status: 200, Payload: json.RawMessage(`{"ok":true}`)}, kind: sandbox.StartCold},
		versions: &fakeVersions{targets: targets},
		project:  crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject),
	}
	rel := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Project: f.project}
	f.inv = &Invoker{
		Aliases: fakeAliases{"prod": rel}, Versions: f.versions, Runner: f.runner,
		Launch: func(t endpoint.Target, _ []string) (string, sandbox.LaunchSpec) {
			return t.Version.String(), sandbox.LaunchSpec{Name: t.Spec.Name}
		},
		Record: func(r Record) { f.records = append(f.records, r) },
	}
	return f
}

func (f *fixture) do(method, path string, ev endpoint.Event) Response {
	r, err := f.inv.Invoke(context.Background(), Request{Project: f.project, Alias: "prod", Method: method, Path: path, Event: ev, Caller: f.caller})
	if err != nil {
		panic(err)
	}
	return r
}

func TestInvokeRoutesAndFillsEvent(t *testing.T) {
	f := newFixture(target("Orders.get", "orders", "GET", "/{id}", lookup.Resources{}))
	resp := f.do("GET", "/orders/42", endpoint.Event{Payload: json.RawMessage(`{"q":1}`)})
	if resp.Result.Status != 200 || string(resp.Result.Payload) != `{"ok":true}` {
		t.Fatalf("resp: %+v", resp)
	}
	ev := f.runner.events[0]
	if ev.Entry != "http" || ev.Alias != "prod" || ev.Params["id"] != "42" || ev.ID == "" {
		t.Fatalf("event: %+v", ev)
	}
	if len(f.records) != 1 || f.records[0].Function != "Orders.get" || f.records[0].Start != sandbox.StartCold || f.records[0].Status != 200 {
		t.Fatalf("record: %+v", f.records)
	}
}

func TestPlatformErrors(t *testing.T) {
	f := newFixture(target("A.x", "a", "POST", "/", lookup.Resources{}))
	if r := f.do("GET", "/nope", endpoint.Event{}); r.Result.Status != 404 || r.Result.Error.Code != "route_not_found" {
		t.Fatalf("404: %+v", r)
	}
	if r := f.do("GET", "/a", endpoint.Event{}); r.Result.Status != 405 || len(r.Allowed) != 1 || r.Allowed[0] != "POST" {
		t.Fatalf("405: %+v", r)
	}
	resp, _ := f.inv.Invoke(context.Background(), Request{Project: f.project, Alias: "ghost", Method: "GET", Path: "/a"})
	if resp.Result.Status != 404 || resp.Result.Error.Code != "alias_not_found" {
		t.Fatalf("alias: %+v", resp)
	}
	if len(f.runner.events) != 0 || len(f.records) != 0 {
		t.Fatal("platform errors must not reach a function or be recorded as invocations")
	}
}

func TestTableIsCachedPerRelease(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	f.do("GET", "/a", endpoint.Event{})
	f.do("GET", "/a", endpoint.Event{})
	if f.versions.calls != 1 {
		t.Fatalf("targets loaded %d times", f.versions.calls)
	}
	f.versions.err = errors.New("db down")
	f.inv.tables = nil
	if r := f.do("GET", "/a", endpoint.Event{}); r.Result.Status != 502 {
		t.Fatalf("load failure: %+v", r)
	}
}

func TestConflictingReleaseIsNotServed(t *testing.T) {
	f := newFixture(
		target("A.get", "a", "GET", "/{id}", lookup.Resources{}),
		target("A.find", "a", "GET", "/{name}", lookup.Resources{}),
	)
	if r := f.do("GET", "/a/1", endpoint.Event{}); r.Result.Status != 502 {
		t.Fatalf("conflict: %+v", r)
	}
}

func TestDebugOnlyWhenPolicyAllows(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	f.runner.result = endpoint.Result{Status: 500, Error: &endpoint.Error{Code: "handler_error", Message: "m", Stack: "trace"}}

	r := f.do("GET", "/a", endpoint.Event{Debug: true})
	if f.runner.events[0].Debug || r.Result.Error.Stack != "" {
		t.Fatalf("debug must be refused by default: %+v %+v", f.runner.events[0], r.Result.Error)
	}
	allowDebug(f)
	f.runner.result = endpoint.Result{Status: 500, Error: &endpoint.Error{Code: "handler_error", Message: "m", Stack: "trace"}}
	r = f.do("GET", "/a", endpoint.Event{Debug: true})
	if !f.runner.events[1].Debug || r.Result.Error.Stack != "trace" {
		t.Fatalf("debug must be honored when allowed: %+v", r.Result.Error)
	}
	r = f.do("GET", "/a", endpoint.Event{})
	if f.runner.events[2].Debug {
		t.Fatal("debug must not turn on by itself")
	}
}

func TestRunnerErrorIsSanitized(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	f.runner.err = errors.New("exec /secret/path: no such file")
	r := f.do("GET", "/a", endpoint.Event{})
	if r.Result.Status != 502 || r.Result.Error.Code != "unavailable" || r.Result.Error.Message == f.runner.err.Error() {
		t.Fatalf("resp: %+v", r)
	}
}

func TestTimeoutFromSpec(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{Timeout: "50ms"}))
	f.runner.block = make(chan struct{})
	start := time.Now()
	f.do("GET", "/a", endpoint.Event{})
	if time.Since(start) > 2*time.Second || f.runner.ctxErr == nil {
		t.Fatalf("timeout not applied: %v %v", time.Since(start), f.runner.ctxErr)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{MaxConcurrency: 1}))
	f.runner.block = make(chan struct{})
	done := make(chan Response)
	go func() { done <- f.do("GET", "/a", endpoint.Event{}) }()
	for i := 0; i < 100; i++ { // wait until the first call holds the slot
		f.runner.mu.Lock()
		n := len(f.runner.events)
		f.runner.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r := f.do("GET", "/a", endpoint.Event{}); r.Result.Status != 429 {
		t.Fatalf("second call: %+v", r)
	}
	close(f.runner.block)
	if r := <-done; r.Result.Status != 200 {
		t.Fatalf("first call: %+v", r)
	}
	if r := f.do("GET", "/a", endpoint.Event{}); r.Result.Status != 200 {
		t.Fatalf("slot must be free again: %+v", r)
	}
}

func TestCatalogTargets(t *testing.T) {
	ctx := context.Background()
	store := catalog.NewMemory()
	cat := catalog.Catalog{Store: store}
	project := crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject)
	rel, err := cat.Publish(ctx, project, crn.New(crn.ServiceChange, "", crn.Nil, crn.TypeChange), []catalog.Build{
		{Spec: lookup.Spec{Name: "ping"}, Image: "reg/ping:h-1", Digest: "sha256:1", ContentHash: "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := CatalogTargets{Store: store}.Targets(ctx, rel)
	if err != nil || len(ts) != 1 || ts[0].Spec.Name != "ping" || ts[0].Image != "reg/ping:h-1" || ts[0].Version != rel.Versions[0] {
		t.Fatalf("targets: %+v %v", ts, err)
	}
	rel.Versions = append(rel.Versions, crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion))
	if _, err := (CatalogTargets{Store: store}).Targets(ctx, rel); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("missing version must fail: %v", err)
	}
}

func TestFunctionLogsReachTheBus(t *testing.T) {
	f := newFixture(target("Orders.create", "orders", "POST", "/", lookup.Resources{}))
	bus := &telemetry.Memory{}
	f.inv.Logs = bus
	f.runner.emit = []string{"creating order", "done"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := bus.Subscribe(ctx, telemetry.Subscription{Filter: telemetry.Filter{Project: f.project}})

	resp := f.do("POST", "/orders", endpoint.Event{ID: "inv-9"})
	if resp.Result.Status != 200 {
		t.Fatalf("resp: %+v", resp)
	}
	for _, want := range []string{"creating order", "done"} {
		select {
		case l := <-ch:
			if l.Message != want || l.Function != "Orders.create" || l.Invocation != "inv-9" || l.Project != f.project || l.Version.IsZero() {
				t.Fatalf("line: %+v", l)
			}
		case <-time.After(time.Second):
			t.Fatalf("no log line %q", want)
		}
	}
}

type fakeEnv struct {
	names   []string
	vars    Vars
	err     error
	resolve int
	fp      string
	fpErr   error
	checks  int
}

func (f *fakeEnv) Names(context.Context, crn.CRN, string) ([]string, error) { return f.names, nil }
func (f *fakeEnv) Fingerprint(context.Context, crn.CRN, string) (string, error) {
	f.checks++
	return f.fp, f.fpErr
}
func (f *fakeEnv) Resolve(context.Context, crn.CRN, string) (Vars, error) {
	f.resolve++
	return f.vars, f.err
}

func TestEnvIsResolvedOncePerInstanceAndSecretsAreRedacted(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	env := &fakeEnv{names: []string{"DB_URL"}, vars: Vars{Env: map[string]string{"DB_URL": "postgres://u:hunter2@h"}, Secrets: []string{"postgres://u:hunter2@h"}}}
	f.inv.Env = env
	allowDebug(f)
	bus := &telemetry.Memory{}
	f.inv.Logs = bus
	f.runner.startEnv = true
	f.runner.emit = []string{"connecting to postgres://u:hunter2@h now"}
	f.runner.result = endpoint.Result{Status: 500, Error: &endpoint.Error{Code: "handler_error", Message: "cannot reach postgres://u:hunter2@h", Stack: "trace postgres://u:hunter2@h"}}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := bus.Subscribe(ctx, telemetry.Subscription{})

	r := f.do("GET", "/a", endpoint.Event{Debug: true})
	f.do("GET", "/a", endpoint.Event{})
	if env.resolve != 1 {
		t.Fatalf("values must be fetched once per instance start, got %d", env.resolve)
	}
	if len(f.runner.env) != 1 || f.runner.env[0] != "DB_URL=postgres://u:hunter2@h" {
		t.Fatalf("injected env: %v", f.runner.env)
	}
	if strings.Contains(r.Result.Error.Message, "hunter2") || strings.Contains(r.Result.Error.Stack, "hunter2") || !strings.Contains(r.Result.Error.Stack, "***") {
		t.Fatalf("errors must be redacted even in debug: %+v", r.Result.Error)
	}
	l := <-ch
	if strings.Contains(l.Message, "hunter2") || l.Message != "connecting to *** now" {
		t.Fatalf("log line must be redacted: %q", l.Message)
	}
}

func TestInstancesAreNotSharedAcrossAliases(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	rel := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Project: f.project}
	f.inv.Aliases = fakeAliases{"prod": rel, "staging": rel}
	f.do("GET", "/a", endpoint.Event{})
	f.inv.Invoke(context.Background(), Request{Project: f.project, Alias: "staging", Method: "GET", Path: "/a"})
	if len(f.runner.keys) != 2 || f.runner.keys[0] == f.runner.keys[1] || !strings.HasSuffix(f.runner.keys[0], "/prod") || !strings.HasSuffix(f.runner.keys[1], "/staging") {
		t.Fatalf("pool keys: %v", f.runner.keys)
	}
}

func TestEnvFailuresAreSanitized(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	f.inv.Env = &fakeEnv{err: errors.New("vault at https://internal:8200 refused")}
	f.runner.startEnv = true
	f.runner.err = nil
	r := f.do("GET", "/a", endpoint.Event{})
	if r.Result.Status != 502 || strings.Contains(r.Result.Error.Message, "internal") {
		t.Fatalf("resp: %+v", r)
	}
}

func TestRotationStartsNewInstancesAndRetiresOldOnes(t *testing.T) {
	f := newFixture(target("A.x", "a", "GET", "/", lookup.Resources{}))
	env := &fakeEnv{names: []string{"K"}, fp: "v1", vars: Vars{Env: map[string]string{"K": "one"}}}
	clock := time.Unix(0, 0)
	f.inv.Env, f.inv.EnvRefresh, f.inv.Now = env, time.Minute, func() time.Time { return clock }
	rr := &retireRecorder{fakeRunner: f.runner}
	f.inv.Runner = rr

	f.do("GET", "/a", endpoint.Event{})
	f.do("GET", "/a", endpoint.Event{})
	if env.checks != 1 {
		t.Fatalf("the fingerprint is cached between checks: %d", env.checks)
	}

	env.fp = "v2" // rotated, but not noticed before the refresh interval
	f.do("GET", "/a", endpoint.Event{})
	if len(rr.retired) != 0 || env.checks != 1 {
		t.Fatal("no recheck before the interval")
	}

	clock = clock.Add(2 * time.Minute)
	f.do("GET", "/a", endpoint.Event{})
	keys := f.runner.keys
	if len(rr.retired) != 1 || !strings.HasSuffix(rr.retired[0], "#v1") {
		t.Fatalf("old keys must be retired: %v", rr.retired)
	}
	if first, last := keys[0], keys[len(keys)-1]; first == last || !strings.HasSuffix(first, "#v1") || !strings.HasSuffix(last, "#v2") {
		t.Fatalf("a rotated secret must change the pool key: %q -> %q", first, last)
	}

	env.fpErr = errors.New("vault down")
	clock = clock.Add(2 * time.Minute)
	f.do("GET", "/a", endpoint.Event{})
	if last := f.runner.keys[len(f.runner.keys)-1]; !strings.HasSuffix(last, "#v2") {
		t.Fatalf("a failing check must keep the last known version: %q", last)
	}
}

type retireRecorder struct {
	*fakeRunner
	retired []string
}

func (r *retireRecorder) RetireMatching(match func(string) bool) {
	for _, k := range r.keys {
		if match(k) {
			r.retired = append(r.retired, k)
			return
		}
	}
}
