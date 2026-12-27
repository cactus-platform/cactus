package projectconfig

import (
	"strings"
	"testing"
	"testing/fstest"
)

const full = `
version: 1
project: shop
routing: { mode: both, base_domain: cactus.dev }
environments:
  prod:    { branch: main, domain: api.example.com, optimize: suggest }
  staging: { branch: develop, debug: true, optimize: auto }
previews: { enabled: true, ttl: 48h, env_from: staging }
defaults:
  isolation: microvm
  resources: { cpu: 250m, memory: 256Mi, timeout: 30s }
  middlewares: [Auth.verify]
env_connectors:
  corp-vault: { type: vault, address: "https://vault.example", auth: kubernetes }
env:
  prod:
    LOG_LEVEL: info
    DB_URL: { from: corp-vault, path: shop/prod/db, key: url, secret: true }
    STRIPE_KEY: { secret: true }
functions:
  Orders.create: { warm: 2, resources: { memory: 512Mi }, middlewares: [Audit.log] }
`

func TestParseAndValidate(t *testing.T) {
	c, err := Parse([]byte(full))
	if err != nil {
		t.Fatal(err)
	}
	ds := c.Validate("cactus.yaml")
	if len(ds) != 2 || ds[0].Code != "CFG114" || ds[0].Severity != "warning" || ds[1].Code != "CFG114" {
		t.Fatalf("only routing and domain have no effect: %+v", ds)
	}
	if c.Env["prod"]["LOG_LEVEL"].Literal != "info" || c.Env["prod"]["LOG_LEVEL"].IsRef() {
		t.Fatal("literal env not parsed")
	}
	db := c.Env["prod"]["DB_URL"]
	if !db.IsRef() || db.From != "corp-vault" || !db.Secret || db.Key != "url" {
		t.Fatalf("ref env: %+v", db)
	}
	if name, ok := c.EnvironmentForBranch("develop"); !ok || name != "staging" {
		t.Fatalf("branch mapping: %q %v", name, ok)
	}
}

func TestDefaults(t *testing.T) {
	c, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Routing.Mode != "path" || c.Defaults.Network != "isolated" || c.Defaults.Optimize != "suggest" || c.Previews.TTL != "72h" {
		t.Fatalf("defaults: %+v", c)
	}
	if ds := c.Validate("x"); len(ds) != 0 {
		t.Fatalf("default config must be valid: %+v", ds)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	if _, err := Parse([]byte("projct: x\n")); err == nil {
		t.Fatal("typo in key must fail")
	}
}

func TestValidationErrors(t *testing.T) {
	doc := `
routing: { mode: subdomain }
environments:
  prod: { branch: main }
  live: { branch: main, optimize: yolo }
previews: { ttl: soon, env_from: nope }
defaults: { isolation: vm, network: open, warm: -1 }
env_connectors: { x: { type: ftp } }
env: { prod: { A: { from: missing } } }
functions: { f: { resources: { timeout: 0s } } }
`
	c, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range c.Validate("cactus.yaml") {
		got[d.Code] = true
	}
	for _, code := range []string{"CFG103", "CFG104", "CFG105", "CFG106", "CFG107", "CFG109", "CFG110", "CFG120", "CFG121", "CFG123", "CFG124"} {
		if !got[code] {
			t.Errorf("missing diagnostic %s (got %v)", code, got)
		}
	}
}

func TestMergePrecedence(t *testing.T) {
	c, _ := Parse([]byte(full))
	f := c.ForFunction("Orders.create")
	if f.Isolation != "microvm" || f.Resources.CPU != "250m" || f.Resources.Memory != "512Mi" || f.Resources.Timeout != "30s" {
		t.Fatalf("merged: %+v", f)
	}
	if f.Warm == nil || *f.Warm != 2 {
		t.Fatalf("warm: %v", f.Warm)
	}
	if strings.Join(f.Middlewares, ",") != "Auth.verify,Audit.log" {
		t.Fatalf("middlewares: %v", f.Middlewares)
	}
	if other := c.ForFunction("Other.fn"); other.Warm != nil || other.Resources.Memory != "256Mi" {
		t.Fatalf("unrelated function must only get defaults: %+v", other)
	}
	// Merge must not alias the base.
	base := FunctionConfig{Middlewares: []string{"a"}}
	_ = Merge(base, FunctionConfig{Middlewares: []string{"b"}})
	if len(base.Middlewares) != 1 {
		t.Fatal("Merge mutated base")
	}
}

func TestLoad(t *testing.T) {
	fsys := fstest.MapFS{"proj/cactus.yml": {Data: []byte("project: shop\n")}}
	c, ds, err := Load(fsys, "proj")
	if err != nil || len(ds) != 0 || c.Project != "shop" {
		t.Fatalf("load: %+v %v %v", c, ds, err)
	}
	c, ds, err = Load(fstest.MapFS{}, ".")
	if err != nil || len(ds) != 0 || c.Version != 1 {
		t.Fatalf("missing file must yield defaults: %+v %v %v", c, ds, err)
	}
	_, ds, err = Load(fstest.MapFS{"cactus.yaml": {Data: []byte("project: [\n")}}, ".")
	if err != nil || len(ds) != 1 || ds[0].Code != "CFG100" {
		t.Fatalf("syntax error must become CFG100: %+v %v", ds, err)
	}
}
