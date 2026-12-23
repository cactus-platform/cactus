package invoke

import (
	"context"
	"errors"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

// warmRunner records what is kept warm.
type warmRunner struct {
	fakeRunner
	kept    map[string]int
	specs   map[string]func() sandbox.LaunchSpec
	retired []string
}

func (r *warmRunner) KeepWarm(key string, newSpec func() sandbox.LaunchSpec, n int) {
	if n <= 0 {
		delete(r.kept, key)
		return
	}
	r.kept[key], r.specs[key] = n, newSpec
}

func (r *warmRunner) RetireMatching(match func(string) bool) {
	for k := range r.specs {
		if match(k) {
			r.retired = append(r.retired, k)
			delete(r.kept, k)
		}
	}
}

func warmTarget(name string, n int) endpoint.Target {
	t := target(name, "", "GET", "/", lookup.Resources{})
	t.Version = crn.New(crn.ServiceFunction, "", crn.NewUUID(), crn.TypeFunctionVersion)
	t.Spec.Warm = n
	return t
}

func warmFixture(targets ...endpoint.Target) (*fixture, *warmRunner) {
	f := newFixture(targets...)
	r := &warmRunner{kept: map[string]int{}, specs: map[string]func() sandbox.LaunchSpec{}}
	f.inv.Runner = r
	return f, r
}

func TestKeepWarmFollowsTheRelease(t *testing.T) {
	first, cold := warmTarget("a", 2), warmTarget("b", 0)
	f, r := warmFixture(first, cold)
	ctx := context.Background()
	if err := f.inv.KeepWarm(ctx, f.project, "prod"); err != nil {
		t.Fatal(err)
	}
	key := first.Version.String() + "@" + f.project.ID.String() + "/prod"
	if len(r.kept) != 1 || r.kept[key] != 2 {
		t.Fatalf("kept %v, want 2 of %s", r.kept, key)
	}
	// A call uses the same key, or it would never find the warm instances.
	f.do("GET", "/a", endpoint.Event{})
	if r.keys[0] != key {
		t.Fatalf("calls use %s, warm instances %s", r.keys[0], key)
	}

	// A new release replaces what the old one kept.
	next := warmTarget("a", 1)
	f.versions.targets = []endpoint.Target{next}
	f.inv.Aliases = fakeAliases{"prod": {ID: crn.New(crn.ServiceRelease, "", crn.NewUUID(), crn.TypeRelease), Project: f.project}}
	f.inv.maintainOnce(ctx)
	if len(r.kept) != 1 || r.kept[next.Version.String()+"@"+f.project.ID.String()+"/prod"] != 1 {
		t.Fatalf("after the release: %v", r.kept)
	}
	if len(r.retired) != 1 || r.retired[0] != key {
		t.Fatalf("retired %v", r.retired)
	}

	// The environment is removed.
	f.inv.Aliases = fakeAliases{}
	f.inv.maintainOnce(ctx)
	if len(r.kept) != 0 || len(f.inv.warm) != 0 {
		t.Fatalf("a removed environment keeps nothing: %v", r.kept)
	}
}

type brokenAliases struct{}

func (brokenAliases) Lookup(context.Context, crn.CRN, string) (catalog.Alias, catalog.Release, error) {
	return catalog.Alias{}, catalog.Release{}, errors.New("database down")
}

func TestKeepWarmSurvivesAnOutage(t *testing.T) {
	f, r := warmFixture(warmTarget("a", 2))
	_ = f.inv.KeepWarm(context.Background(), f.project, "prod")
	f.inv.Aliases = brokenAliases{}
	f.inv.maintainOnce(context.Background())
	if len(r.kept) != 1 || len(f.inv.warm) != 1 {
		t.Fatalf("an unreachable catalog must not stop warm instances: %v", r.kept)
	}
}
