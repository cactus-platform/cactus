package invoke

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/settings"
)

func TestSettingsOfACall(t *testing.T) {
	f := newFixture(target("f", "", "GET", "/", lookup.Resources{}))
	set := settings.Set{}
	var asked string
	f.inv.Settings = func(_ context.Context, project string) (settings.Set, error) {
		asked = project
		return set, nil
	}
	call := func() Response {
		t.Helper()
		r, err := f.inv.Invoke(context.Background(), Request{Project: f.project, Alias: "prod", Method: "GET", Path: "/f"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := call(); r.Result.Status != 200 || asked != f.project.ID.String() || f.runner.events[0].MaxResponse != 0 {
		t.Fatalf("%+v, asked for %q", r, asked)
	}
	set = set.With(settings.PoolMaxIdle, 9).With(settings.PoolIdleTTL, int64(time.Minute)).With(settings.CallMaxResponse, 5)
	f.runner.result = endpoint.Result{Status: 200, Payload: json.RawMessage(`"123456"`)}
	if r := call(); r.Result.Status != 502 || r.Result.Error.Code != "response_too_large" {
		t.Errorf("a response above the limit: %+v", r.Result)
	}
	if k := f.runner.specs[1].Keep; k == nil || k.MaxIdle != 9 || k.IdleTTL != time.Minute || f.runner.events[1].MaxResponse != 5 {
		t.Errorf("the next call must have the new values: %+v", k)
	}
	set = set.With(settings.CallTimeout, int64(10*time.Millisecond))
	f.runner.block = make(chan struct{})
	call()
	if !errors.Is(f.runner.ctxErr, context.DeadlineExceeded) {
		t.Error("call.timeout applies to a function that declares none")
	}
	f.inv.Settings = func(context.Context, string) (settings.Set, error) { return settings.Set{}, errors.New("db down") }
	if r := call(); r.Result.Status != 503 {
		t.Errorf("without its limits a call must not run: %+v", r.Result)
	}
}

func TestWarmIsBounded(t *testing.T) {
	f, runner := warmFixture(warmTarget("f", 1000))
	if err := f.inv.KeepWarm(context.Background(), f.project, "prod"); err != nil {
		t.Fatal(err)
	}
	for _, n := range runner.kept {
		if n != 16 {
			t.Errorf("keeps %d, want 16", n)
		}
	}
	if len(runner.kept) != 1 {
		t.Errorf("%v", runner.kept)
	}
}
