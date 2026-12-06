package ingest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

const envConfig = `
project: shop
environments: { prod: {}, staging: {} }
env:
  prod:
    LOG_LEVEL: info
    STRIPE_KEY: { secret: true }
  staging:
    LOG_LEVEL: debug
`

func parse(t *testing.T) *projectconfig.Config {
	t.Helper()
	c, err := projectconfig.Parse([]byte(envConfig))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestManifestsAndEncoding(t *testing.T) {
	m := Manifests("fallback", parse(t))
	if len(m) != 2 || m["prod"].Project != "shop" || len(m["prod"].Entries) != 2 {
		t.Fatalf("manifests: %+v", m)
	}
	raw, err := EncodeManifests(m)
	if err != nil || strings.Contains(string(raw), "sk_") {
		t.Fatalf("encode: %s %v", raw, err)
	}
	var back map[string]envconn.Manifest
	if err := json.Unmarshal(raw, &back); err != nil || back["prod"].Entries[1].Ref == nil || back["prod"].Entries[1].Ref.Path != "shop/prod/STRIPE_KEY" {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	if raw, _ := EncodeManifests(nil); raw != nil {
		t.Fatal("no manifests encode as nothing")
	}
	if got := Manifests("p", nil); len(got) != 0 {
		t.Fatal("nil config")
	}
}

func TestCheckEnvironment(t *testing.T) {
	mem := &envconn.Memory{}
	reg := envconn.Registry{envconn.DefaultConnector: mem}
	m := Manifests("shop", parse(t))

	err := CheckEnvironment(context.Background(), reg, m, "prod")
	if err == nil || !strings.Contains(err.Error(), "STRIPE_KEY") {
		t.Fatalf("missing secret must block: %v", err)
	}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: "shop/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	if err := CheckEnvironment(context.Background(), reg, m, "prod"); err != nil {
		t.Fatal(err)
	}
	if err := CheckEnvironment(context.Background(), reg, m, "staging"); err != nil {
		t.Fatalf("literals need no connector: %v", err)
	}
	if err := CheckEnvironment(context.Background(), reg, m, "unknown"); err != nil {
		t.Fatal("an environment without variables passes")
	}
}

type fixedResolver struct{ rel catalog.Release }

func (f fixedResolver) Resolve(context.Context, crn.CRN, string) (catalog.Release, error) {
	if f.rel.ID.IsZero() {
		return catalog.Release{}, catalog.ErrNotFound
	}
	return f.rel, nil
}

func TestEnvSource(t *testing.T) {
	mem := &envconn.Memory{}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: "shop/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	raw, _ := EncodeManifests(Manifests("shop", parse(t)))
	rel := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Env: raw}
	src := EnvSource{Catalog: fixedResolver{rel}, Registry: envconn.Registry{envconn.DefaultConnector: mem}}
	ctx := context.Background()
	project := ProjectCRN(uuid.New())

	names, err := src.Names(ctx, project, "prod")
	if err != nil || len(names) != 2 || names[0] != "LOG_LEVEL" {
		t.Fatalf("names: %v %v", names, err)
	}
	if mem.Reads() != 0 {
		t.Fatal("Names must not read secrets")
	}
	vars, err := src.Resolve(ctx, project, "prod")
	if err != nil || vars.Env["LOG_LEVEL"] != "info" || vars.Env["STRIPE_KEY"] != "sk_live_123456" || len(vars.Secrets) != 1 {
		t.Fatalf("vars: %+v %v", vars, err)
	}
	if n, _ := src.Names(ctx, project, "preview-1"); len(n) != 0 {
		t.Fatalf("an alias without a manifest has no variables: %v", n)
	}
	missing := EnvSource{Catalog: fixedResolver{}, Registry: envconn.Registry{}}
	if n, err := missing.Names(ctx, project, "ghost"); err != nil || n != nil {
		t.Fatalf("unknown alias is the invoker's 404, not an env error: %v %v", n, err)
	}
}

func envOutcome(t *testing.T) pipeline.Outcome {
	return pipeline.Outcome{Config: parse(t), Functions: []pipeline.Built{{ContentHash: "h"}}}
}

func TestRunnerBlocksAliasMoveWhenSecretsAreMissing(t *testing.T) {
	pub := &recPublisher{}
	log := &statusLog{}
	reg := envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}}
	r := &Runner{Processor: fakeProcessor{out: envOutcome(t)}, Status: log, Catalog: pub, Secrets: reg}
	r.Start(&models.Repository{ID: uuid.New(), Name: "shop"}, zipBytes(t))
	r.Wait()
	if pub.alias != "" || log.s[len(log.s)-1] != StatusFailed {
		t.Fatalf("alias=%q status=%s", pub.alias, log.s[len(log.s)-1])
	}
	var manifests map[string]envconn.Manifest
	if err := json.Unmarshal(pub.release.Env, &manifests); err != nil || len(manifests["prod"].Entries) != 2 {
		t.Fatalf("the release still carries its manifest: %s %v", pub.release.Env, err)
	}

	mem := &envconn.Memory{}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: "shop/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	pub2, log2 := &recPublisher{}, &statusLog{}
	r = &Runner{Processor: fakeProcessor{out: envOutcome(t)}, Status: log2, Catalog: pub2, Secrets: envconn.Registry{envconn.DefaultConnector: mem}}
	r.Start(&models.Repository{ID: uuid.New(), Name: "shop"}, zipBytes(t))
	r.Wait()
	if pub2.alias != "prod" || log2.s[len(log2.s)-1] != StatusReady {
		t.Fatalf("alias=%q status=%s", pub2.alias, log2.s[len(log2.s)-1])
	}
}

func TestFingerprintChangesOnRotation(t *testing.T) {
	mem := &envconn.Memory{}
	ref := envconn.Ref{Connector: envconn.DefaultConnector, Path: "shop/prod/STRIPE_KEY", Name: "STRIPE_KEY"}
	mem.Set(ref, "sk_live_123456")
	raw, _ := EncodeManifests(Manifests("shop", parse(t)))
	rel := catalog.Release{ID: crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease), Env: raw}
	src := EnvSource{Catalog: fixedResolver{rel}, Registry: envconn.Registry{envconn.DefaultConnector: mem}}
	ctx := context.Background()
	project := ProjectCRN(uuid.New())

	a, err := src.Fingerprint(ctx, project, "prod")
	b, _ := src.Fingerprint(ctx, project, "prod")
	if err != nil || a == "" || a != b {
		t.Fatalf("stable while nothing changes: %q %q %v", a, b, err)
	}
	mem.Set(ref, "sk_live_rotated")
	if c, _ := src.Fingerprint(ctx, project, "prod"); c == a {
		t.Fatal("rotation must change the fingerprint")
	}
	if strings.Contains(a, "sk_live") {
		t.Fatal("the fingerprint must not contain values")
	}
	if fp, err := src.Fingerprint(ctx, project, "staging"); err != nil || fp != "" {
		t.Fatalf("literal-only environment has no fingerprint: %q %v", fp, err)
	}
}
