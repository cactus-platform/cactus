package ingest

import (
	"bytes"
	"cmaestro-api/internal/deployments"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

var shopID = uuid.MustParse("00000000-0000-4000-8000-000000000001")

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
	if len(m) != 2 || m["prod"].Project != "fallback" || len(m["prod"].Entries) != 2 {
		t.Fatalf("manifests: %+v", m)
	}
	raw, err := EncodeManifests(m)
	if err != nil || strings.Contains(string(raw), "sk_") {
		t.Fatalf("encode: %s %v", raw, err)
	}
	var back map[string]envconn.Manifest
	if err := json.Unmarshal(raw, &back); err != nil || back["prod"].Entries[1].Ref == nil || back["prod"].Entries[1].Ref.Path != "fallback/prod/STRIPE_KEY" {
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
	r.Start(&models.Repository{ID: uuid.New(), Name: "shop"}, zipBytes(t), Target{})
	r.Wait()
	if pub.alias != "" || log.s[len(log.s)-1] != StatusFailed {
		t.Fatalf("alias=%q status=%s", pub.alias, log.s[len(log.s)-1])
	}
	var manifests map[string]envconn.Manifest
	if err := json.Unmarshal(pub.release.Env, &manifests); err != nil || len(manifests["prod"].Entries) != 2 {
		t.Fatalf("the release still carries its manifest: %s %v", pub.release.Env, err)
	}

	mem := &envconn.Memory{}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: shopID.String() + "/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	pub2, log2 := &recPublisher{}, &statusLog{}
	r = &Runner{Processor: fakeProcessor{out: envOutcome(t)}, Status: log2, Catalog: pub2, Secrets: envconn.Registry{envconn.DefaultConnector: mem}}
	r.Start(&models.Repository{ID: shopID, Name: "shop"}, zipBytes(t), Target{})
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

func TestRunnerDeploysToTagAndPreviewTargetsWithTheBaseEnvironment(t *testing.T) {
	mem := &envconn.Memory{}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: shopID.String() + "/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	reg := envconn.Registry{envconn.DefaultConnector: mem}
	repo := &models.Repository{ID: shopID, Name: "shop"}

	for _, tc := range []struct {
		name   string
		target Target
		kind   catalog.AliasKind
		alias  string
	}{
		{"tag", Target{Source: deployments.Git, Alias: "v1.4.2", Kind: catalog.AliasTag, Env: "prod"}, catalog.AliasTag, "v1.4.2"},
		{"preview", Target{Source: deployments.Git, Alias: "acme/shop/142", Kind: catalog.AliasPreview, TTL: 48 * time.Hour, Env: "prod"}, catalog.AliasPreview, "acme/shop/142"},
		{"branch", Target{Source: deployments.Git, Env: "staging"}, catalog.AliasEnv, "staging"},
	} {
		pub, log := &recPublisher{}, &statusLog{}
		r := &Runner{Processor: fakeProcessor{out: envOutcome(t)}, Status: log, Catalog: pub, Secrets: reg}
		src, err := change.NewZipSource(bytes.NewReader(zipBytes(t)))
		r.StartSource(repo, src, err, tc.target)
		r.Wait()
		if pub.alias != tc.alias || pub.kind != tc.kind || pub.ttl != tc.target.TTL || log.s[len(log.s)-1] != StatusReady {
			t.Fatalf("%s: alias=%q kind=%q ttl=%v status=%s", tc.name, pub.alias, pub.kind, pub.ttl, log.s[len(log.s)-1])
		}
		var m map[string]envconn.Manifest
		json.Unmarshal(pub.release.Env, &m)
		if tc.name != "branch" && len(m[tc.alias].Entries) != 2 {
			t.Fatalf("%s: the alias must inherit the base environment's variables: %+v", tc.name, m[tc.alias])
		}
	}

	// A missing secret in the base environment blocks a preview too.
	pub, log := &recPublisher{}, &statusLog{}
	r := &Runner{Processor: fakeProcessor{out: envOutcome(t)}, Status: log, Catalog: pub, Secrets: envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}}}
	src, err := change.NewZipSource(bytes.NewReader(zipBytes(t)))
	r.StartSource(repo, src, err, Target{Source: deployments.Git, Alias: "acme/shop/9", Kind: catalog.AliasPreview, Env: "prod"})
	r.Wait()
	if pub.alias != "" || log.s[len(log.s)-1] != StatusFailed {
		t.Fatalf("alias=%q status=%s", pub.alias, log.s[len(log.s)-1])
	}
}

type notes struct {
	mu sync.Mutex
	l  []string
}

func (n *notes) fn(state NotifyState, d string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.l = append(n.l, string(state)+": "+d)
}

func runWith(t *testing.T, proc Processor, pub Publisher, secrets envconn.Registry) []string {
	t.Helper()
	n := &notes{}
	r := &Runner{Processor: proc, Status: &statusLog{}, Catalog: pub, Secrets: secrets}
	src, err := change.NewZipSource(bytes.NewReader(zipBytes(t)))
	r.StartSource(&models.Repository{ID: shopID, Name: "shop"}, src, err, Target{Notify: n.fn})
	r.Wait()
	return n.l
}

func TestRunNotifiesProgress(t *testing.T) {
	mem := &envconn.Memory{}
	mem.Set(envconn.Ref{Connector: envconn.DefaultConnector, Path: shopID.String() + "/prod/STRIPE_KEY", Name: "STRIPE_KEY"}, "sk_live_123456")
	ok := runWith(t, fakeProcessor{out: envOutcome(t)}, &recPublisher{}, envconn.Registry{envconn.DefaultConnector: mem})
	if len(ok) != 2 || ok[0] != "pending: Building" || ok[1] != "success: Deployed 1 function(s)" {
		t.Fatalf("success: %v", ok)
	}

	invalid := runWith(t, fakeProcessor{err: pipeline.ErrInvalid, out: pipeline.Outcome{Diagnostics: []string{"app.py: warning [X1] meh", "app.py: error [CFG101] unknown key"}}}, &recPublisher{}, nil)
	if len(invalid) != 2 || invalid[1] != "failure: app.py: error [CFG101] unknown key" {
		t.Fatalf("invalid: %v", invalid)
	}

	broken := runWith(t, fakeProcessor{err: errors.New("docker exploded at /var/run/secret")}, &recPublisher{}, nil)
	if broken[1] != "failure: The build failed" {
		t.Fatalf("internal errors must not leak into statuses: %v", broken)
	}

	missing := runWith(t, fakeProcessor{out: envOutcome(t)}, &recPublisher{}, envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}})
	if len(missing) != 2 || !strings.Contains(missing[1], "STRIPE_KEY") || strings.Contains(missing[1], "sk_live") {
		t.Fatalf("missing secret: %v", missing)
	}

	pubFail := runWith(t, fakeProcessor{out: envOutcome(t)}, &recPublisher{err: errors.New("pq: password authentication failed")}, envconn.Registry{envconn.DefaultConnector: mem})
	if pubFail[1] != "failure: The deployment failed" {
		t.Fatalf("publish errors are generic: %v", pubFail)
	}
}

func TestDeclaredGitHubConnectorMapsToTheBuiltInOne(t *testing.T) {
	cfg := parse(t)
	cfg.Connectors = map[string]projectconfig.Connector{"gh": {Type: "github"}, "corp": {Type: "vault"}}
	cfg.Env = map[string]projectconfig.EnvVars{"prod": {
		"FEATURE_X": {From: "gh", Name: "FEATURE_X"},
		"DB_URL":    {From: "corp", Path: "shop/db", Key: "url", Secret: true},
	}}
	m := Manifests("p1", cfg)["prod"]
	got := map[string]string{}
	for _, e := range m.Entries {
		got[e.Name] = e.Ref.Connector + " " + e.Ref.Path
	}
	if got["FEATURE_X"] != "github p1/prod/FEATURE_X" || got["DB_URL"] != "corp shop/db" {
		t.Fatalf("%v", got)
	}
}

func TestRestrictedEnvironments(t *testing.T) {
	cfg := &projectconfig.Config{
		Environments: map[string]projectconfig.Environment{"prod": {}, "staging": {}, "live": {Restricted: true}},
		Env:          map[string]projectconfig.EnvVars{"staging": {}, "Production": {}},
	}
	manifests := Manifests("p", cfg)
	manifests["me/shop/1"], manifests["me/shop/2"] = manifests["live"], manifests["staging"] // as previews get theirs
	raw, err := EncodeManifests(manifests)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"prod": true, "PROD": true, "production": true, "Production": true, "live": true, "staging": false, "me/shop/1": true, "me/shop/2": false} {
		if got := RestrictedAlias(catalog.Alias{Name: name, Kind: catalog.AliasEnv}, catalog.Release{Env: raw}); got != want {
			t.Errorf("%s: %t", name, got)
		}
	}
	if !RestrictedAlias(catalog.Alias{Name: "v1", Kind: catalog.AliasTag}, catalog.Release{}) {
		t.Error("a tag is not restricted")
	}
}
