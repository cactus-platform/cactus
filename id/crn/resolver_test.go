package crn

import (
	"context"
	"errors"
	"testing"
)

type fakeIndex map[string]CRN

func (f fakeIndex) Lookup(_ context.Context, _ UUID, project, typ, name string) (CRN, error) {
	if c, ok := f[project+"|"+typ+"|"+name]; ok {
		return c, nil
	}
	return CRN{}, ErrNotFound
}

func TestResolve(t *testing.T) {
	tenant := NewUUID()
	create := New(ServiceFunction, "", tenant, TypeFunction)
	charge := New(ServiceFunction, "", tenant, TypeFunction)
	r := Resolver{Index: fakeIndex{
		"shop|function|Orders.create":     create,
		"billing|function|Billing.charge": charge,
	}}
	scope := Scope{Tenant: tenant, Project: "shop"}
	ctx := context.Background()

	got, err := r.Resolve(ctx, scope, TypeFunction, "Orders.create")
	if err != nil || got != create {
		t.Fatalf("relative: %v %v", got, err)
	}
	got, err = r.Resolve(ctx, scope, TypeFunction, "billing/Billing.charge")
	if err != nil || got != charge {
		t.Fatalf("cross-project: %v %v", got, err)
	}
	got, err = r.Resolve(ctx, scope, TypeFunction, create.String())
	if err != nil || got != create {
		t.Fatalf("full crn: %v %v", got, err)
	}
	if _, err = r.Resolve(ctx, scope, TypeFunction, "Nope.nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: err = %v", err)
	}
	if _, err = r.Resolve(ctx, scope, TypeFunction, "shop/"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty name: err = %v", err)
	}
}

func TestMatchName(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"Orders.*", "Orders.create", true},
		{"Orders.*", "Billing.charge", false},
		{"*", "Orders", true},
		{"shop/Orders.*", "shop/Orders.create", true},
		{"Orders.*", "shop/Orders.create", false},
		{"[", "x", false},
	}
	for _, c := range cases {
		if got := MatchName(c.pattern, c.name); got != c.want {
			t.Errorf("MatchName(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}
