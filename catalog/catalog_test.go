package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

var ctx = context.Background()

func setup() (Catalog, crn.CRN, *time.Time) {
	now := time.Unix(1_750_000_000, 0)
	tenant := crn.NewUUID()
	return Catalog{Store: NewMemory(), Now: func() time.Time { return now }},
		crn.New(crn.ServiceProject, "", tenant, crn.TypeProject), &now
}

func build(name, hash string) Build {
	return Build{Spec: lookup.Spec{Name: name}, Image: "img/" + name, Digest: "sha256:" + hash, ContentHash: hash}
}

func newChange(p crn.CRN) crn.CRN { return crn.New(crn.ServiceChange, "", p.Tenant, crn.TypeChange) }

func TestPublishCreatesAndReusesVersions(t *testing.T) {
	c, p, _ := setup()
	r1, err := c.Publish(ctx, p, newChange(p), []Build{build("Orders.create", "a"), build("ping", "b")})
	if err != nil || len(r1.Versions) != 2 {
		t.Fatalf("r1: %+v %v", r1, err)
	}
	r2, err := c.Publish(ctx, p, newChange(p), []Build{build("Orders.create", "a"), build("ping", "c")})
	if err != nil {
		t.Fatal(err)
	}
	if r2.ID == r1.ID {
		t.Fatal("each publish is a new release")
	}
	if r2.Versions[0] != r1.Versions[0] {
		t.Fatal("same content hash must reuse the version")
	}
	if r2.Versions[1] == r1.Versions[1] {
		t.Fatal("changed content must create a new version")
	}
}

func TestFunctionIdentityAcrossRenames(t *testing.T) {
	c, p, _ := setup()
	if _, err := c.Publish(ctx, p, newChange(p), []Build{build("Orders.create", "a")}); err != nil {
		t.Fatal(err)
	}
	orig, _ := c.Store.FunctionByName(ctx, p, "Orders.create")

	renamed := build("Purchases.create", "a")
	renamed.Spec.RenamedFrom = "Orders.create"
	if _, err := c.Publish(ctx, p, newChange(p), []Build{renamed}); err != nil {
		t.Fatal(err)
	}
	got, err := c.Store.FunctionByName(ctx, p, "Purchases.create")
	if err != nil || got.ID != orig.ID {
		t.Fatalf("rename must keep the CRN: %+v %v", got, err)
	}
	if _, err := c.Store.FunctionByName(ctx, p, "Orders.create"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old name must be gone")
	}

	// Explicit id pins identity even without renamed_from.
	byID := build("Billing.charge", "z")
	byID.Spec.ID = orig.ID.ID.String()
	if _, err := c.Publish(ctx, p, newChange(p), []Build{byID}); err != nil {
		t.Fatal(err)
	}
	if f, _ := c.Store.FunctionByName(ctx, p, "Billing.charge"); f.ID != orig.ID {
		t.Fatalf("explicit id must win: %+v", f)
	}
	bad := build("x", "h")
	bad.Spec.ID = "nope"
	if _, err := c.Publish(ctx, p, newChange(p), []Build{bad}); err == nil {
		t.Fatal("invalid id must fail")
	}
}

func TestPublishRejectsTwoSpecsForOneFunction(t *testing.T) {
	c, p, _ := setup()
	first := build("A.x", "1")
	second := build("A.y", "2")
	second.Spec.RenamedFrom = "A.x" // would collapse onto the same function
	if _, err := c.Publish(ctx, p, newChange(p), []Build{first, second}); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("err = %v", err)
	}
}

func TestAliasMoves(t *testing.T) {
	c, p, now := setup()
	r1, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")})
	r2, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "2")})

	if _, err := c.MoveAlias(ctx, p, "prod", AliasEnv, r1.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MoveAlias(ctx, p, "prod", AliasEnv, r2.ID, 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Resolve(ctx, p, "prod"); got.ID != r2.ID {
		t.Fatal("env alias must move")
	}
	// Rollback is just another move.
	c.MoveAlias(ctx, p, "prod", AliasEnv, r1.ID, 0)
	if got, _ := c.Resolve(ctx, p, "prod"); got.ID != r1.ID {
		t.Fatal("rollback failed")
	}

	if _, err := c.MoveAlias(ctx, p, "v1.0.0", AliasTag, r1.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MoveAlias(ctx, p, "v1.0.0", AliasTag, r1.ID, 0); err != nil {
		t.Fatalf("same target must be idempotent: %v", err)
	}
	if _, err := c.MoveAlias(ctx, p, "v1.0.0", AliasTag, r2.ID, 0); !errors.Is(err, ErrTagImmutable) {
		t.Fatalf("tag move: %v", err)
	}
	if _, err := c.MoveAlias(ctx, p, "prod", AliasTag, r1.ID, 0); !errors.Is(err, ErrInvalidAlias) {
		t.Fatalf("kind change: %v", err)
	}

	other := crn.New(crn.ServiceProject, "", p.Tenant, crn.TypeProject)
	if _, err := c.MoveAlias(ctx, other, "prod", AliasEnv, r1.ID, 0); !errors.Is(err, ErrWrongProject) {
		t.Fatalf("cross project: %v", err)
	}
	if _, err := c.MoveAlias(ctx, p, "", AliasEnv, r1.ID, 0); !errors.Is(err, ErrInvalidAlias) {
		t.Fatal("empty name")
	}
	if _, err := c.MoveAlias(ctx, p, "x", AliasEnv, crn.New(crn.ServiceRelease, "", p.Tenant, crn.TypeRelease), 0); !errors.Is(err, ErrNotFound) {
		t.Fatal("unknown release")
	}
	_ = now
}

func TestPreviewExpiryExtendsOnMove(t *testing.T) {
	c, p, now := setup()
	r, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")})
	name := "acme/shop/142"
	c.MoveAlias(ctx, p, name, AliasPreview, r.ID, time.Hour)

	*now = now.Add(50 * time.Minute)
	if _, err := c.Resolve(ctx, p, name); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	c.MoveAlias(ctx, p, name, AliasPreview, r.ID, time.Hour) // new push extends
	*now = now.Add(50 * time.Minute)
	if _, err := c.Resolve(ctx, p, name); err != nil {
		t.Fatalf("extended: %v", err)
	}
	*now = now.Add(time.Hour)
	if _, err := c.Resolve(ctx, p, name); !errors.Is(err, ErrAliasExpired) {
		t.Fatalf("after expiry: %v", err)
	}
}

func TestVersionByID(t *testing.T) {
	c, p, _ := setup()
	r, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")})
	v, err := c.Store.Version(ctx, r.Versions[0])
	if err != nil || v.ContentHash != "1" || v.Spec.Name != "f" {
		t.Fatalf("got %+v, %v", v, err)
	}
	if _, err := c.Store.Version(ctx, crn.New(crn.ServiceFunction, "", p.Tenant, crn.TypeFunctionVersion)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPublishKeepsEnvManifest(t *testing.T) {
	c, p, _ := setup()
	raw := json.RawMessage(`{"prod":{"Entries":[]}}`)
	r, err := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")}, WithEnv(raw))
	if err != nil || string(r.Env) != string(raw) {
		t.Fatalf("publish: %+v %v", r, err)
	}
	got, _ := c.Store.Release(ctx, r.ID)
	if string(got.Env) != string(raw) {
		t.Fatalf("stored env: %s", got.Env)
	}
	plain, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")})
	if len(plain.Env) != 0 {
		t.Fatal("env is optional")
	}
}

func TestRetire(t *testing.T) {
	c, p, _ := setup()
	r, _ := c.Publish(ctx, p, newChange(p), []Build{build("f", "1")})
	c.MoveAlias(ctx, p, "acme/shop/1", AliasPreview, r.ID, time.Hour)
	c.MoveAlias(ctx, p, "staging", AliasEnv, r.ID, 0)
	c.MoveAlias(ctx, p, "v1", AliasTag, r.ID, 0)

	if err := c.Retire(ctx, p, "acme/shop/1", AliasPreview); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(ctx, p, "acme/shop/1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retired alias must be gone: %v", err)
	}
	if err := c.Retire(ctx, p, "acme/shop/1", AliasPreview); err != nil {
		t.Fatalf("retiring twice is fine: %v", err)
	}
	if err := c.Retire(ctx, p, "staging", AliasPreview); !errors.Is(err, ErrInvalidAlias) {
		t.Fatalf("a preview teardown must never delete an environment: %v", err)
	}
	if err := c.Retire(ctx, p, "v1", AliasTag); !errors.Is(err, ErrTagImmutable) {
		t.Fatalf("tags are immutable: %v", err)
	}
	if _, err := c.Resolve(ctx, p, "staging"); err != nil {
		t.Fatal("untouched aliases keep working")
	}
}
