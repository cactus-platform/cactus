package envconn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/source/projectconfig"
)

var ctx = context.Background()

func vars(t *testing.T, doc string) projectconfig.EnvVars {
	t.Helper()
	c, err := projectconfig.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return c.Env["prod"]
}

const cfg = `
env_connectors: { corp-vault: { type: vault, address: "https://v" } }
env:
  prod:
    LOG_LEVEL: info
    DB_URL: { from: corp-vault, path: shop/prod/db, key: url, secret: true }
    STRIPE_KEY: { secret: true }
    FEATURE_X: { from: gh, name: FEATURE_X }
`

func TestFromConfig(t *testing.T) {
	m := FromConfig("shop", "prod", vars(t, cfg))
	by := map[string]Entry{}
	for _, e := range m.Entries {
		by[e.Name] = e
	}
	if e := by["LOG_LEVEL"]; e.Ref != nil || e.Literal != "info" || e.Secret {
		t.Fatalf("literal: %+v", e)
	}
	if e := by["DB_URL"]; e.Ref.Connector != "corp-vault" || e.Ref.Path != "shop/prod/db" || e.Ref.Key != "url" || !e.Secret {
		t.Fatalf("vault ref: %+v %+v", e, e.Ref)
	}
	if e := by["STRIPE_KEY"]; e.Ref.Connector != DefaultConnector || e.Ref.Path != "shop/prod/STRIPE_KEY" || !e.Secret {
		t.Fatalf("default connector convention: %+v", e.Ref)
	}
	if e := by["FEATURE_X"]; e.Ref.Connector != "gh" || e.Ref.Name != "FEATURE_X" || e.Ref.Path != "" {
		t.Fatalf("name ref: %+v", e.Ref)
	}
	if m.Entries[0].Name != "DB_URL" {
		t.Fatalf("entries must be sorted: %v", m.Entries[0].Name)
	}
}

func registry() (Registry, *Memory, *Memory) {
	def, vault := &Memory{}, &Memory{}
	def.Set(Ref{Connector: DefaultConnector, Path: "shop/prod/STRIPE_KEY", Key: "", Name: "STRIPE_KEY"}, "sk_live_123456")
	vault.Set(Ref{Connector: "corp-vault", Path: "shop/prod/db", Key: "url", Name: "DB_URL"}, "postgres://u:p@h/db")
	return Registry{DefaultConnector: def, "corp-vault": vault}, def, vault
}

func TestResolve(t *testing.T) {
	reg, _, _ := registry()
	delete(reg, "gh") // not registered
	m := FromConfig("shop", "prod", vars(t, cfg))
	m.Entries = withoutName(m.Entries, "FEATURE_X")

	r, err := Resolve(ctx, reg, m)
	if err != nil {
		t.Fatal(err)
	}
	if r.Env["LOG_LEVEL"] != "info" || r.Env["DB_URL"] != "postgres://u:p@h/db" || r.Env["STRIPE_KEY"] != "sk_live_123456" {
		t.Fatalf("env: %v", r.Env)
	}
	if len(r.Secrets) != 2 || r.Versions["DB_URL"] != "1" {
		t.Fatalf("secrets=%d versions=%v", len(r.Secrets), r.Versions)
	}
}

func withoutName(es []Entry, name string) []Entry {
	var out []Entry
	for _, e := range es {
		if e.Name != name {
			out = append(out, e)
		}
	}
	return out
}

func TestCheckReportsProblemsWithoutValues(t *testing.T) {
	reg, def, _ := registry()
	m := FromConfig("shop", "prod", vars(t, cfg))
	probs := Check(ctx, reg, m)
	if len(probs) != 1 || probs[0].Name != "FEATURE_X" || !errors.Is(probs[0].Err, ErrUnknown) {
		t.Fatalf("problems: %v", probs)
	}

	def.values = nil // the secret disappears from the default connector
	probs = Check(ctx, reg, m)
	names := map[string]bool{}
	for _, p := range probs {
		names[p.Name] = true
		if strings.Contains(p.Error(), "sk_live") || strings.Contains(p.Error(), "postgres://") {
			t.Fatalf("problem leaks a value: %v", p)
		}
	}
	if !names["STRIPE_KEY"] || !names["FEATURE_X"] || names["DB_URL"] {
		t.Fatalf("problems: %v", probs)
	}
}

func TestResolveFailsWithAllNamesButNoValues(t *testing.T) {
	reg, _, _ := registry()
	_, err := Resolve(ctx, reg, FromConfig("shop", "prod", vars(t, cfg)))
	if err == nil || !strings.Contains(err.Error(), "FEATURE_X") || strings.Contains(err.Error(), "sk_live") {
		t.Fatalf("err = %v", err)
	}
}

func TestRedactor(t *testing.T) {
	red := Redactor([]string{"sk_live_123456", "sk_live_123456_extra", "ab", ""})
	got := red("key=sk_live_123456_extra other=sk_live_123456 ab")
	if got != "key=*** other=*** ab" {
		t.Fatalf("got %q", got)
	}
	if Redactor(nil)("untouched") != "untouched" || Redactor([]string{"1"})("a1b") != "a1b" {
		t.Fatal("short or absent secrets must not change text")
	}
}

func TestMemoryVersionsBumpOnRotation(t *testing.T) {
	m := &Memory{}
	ref := Ref{Path: "p", Key: "k"}
	m.Set(ref, "one")
	m.Set(ref, "two")
	v, err := m.Resolve(ctx, Ref{Path: "p", Key: "k", Version: "1"})
	if err != nil || v.Data != "two" || v.Version != "2" {
		t.Fatalf("got %+v %v", v, err)
	}
}

func TestKV2(t *testing.T) {
	var gotPath, gotToken, gotNS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotToken, gotNS = r.URL.RequestURI(), r.Header.Get("X-Vault-Token"), r.Header.Get("X-Vault-Namespace")
		switch {
		case strings.Contains(r.URL.Path, "/missing"):
			http.NotFound(w, r)
		case strings.Contains(r.URL.Path, "/denied"):
			http.Error(w, "no", http.StatusForbidden)
		case strings.Contains(r.URL.Path, "/gone"):
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": nil, "metadata": map[string]any{"deletion_time": "2026-01-01T00:00:00Z", "version": 3}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"data":     map[string]any{"url": "postgres://x", "port": 5432, "value": "plain"},
				"metadata": map[string]any{"version": 7},
			}})
		}
	}))
	defer srv.Close()

	k := &KV2{Address: srv.URL + "/", Mount: "kv", Namespace: "tenant-1", Token: func(context.Context) (string, error) { return "s.token", nil }}
	if k.Kind() != "openbao" || (&KV2{Type: "vault"}).Kind() != "vault" {
		t.Fatal("kind")
	}
	v, err := k.Resolve(ctx, Ref{Path: "shop/prod/db", Key: "url"})
	if err != nil || v.Data != "postgres://x" || v.Version != "7" {
		t.Fatalf("got %+v %v", v, err)
	}
	if gotPath != "/v1/kv/data/shop/prod/db" || gotToken != "s.token" || gotNS != "tenant-1" {
		t.Fatalf("request: %s %s %s", gotPath, gotToken, gotNS)
	}
	if v, _ := k.Resolve(ctx, Ref{Path: "p"}); v.Data != "plain" {
		t.Fatalf("default key is value: %+v", v)
	}
	if v, _ := k.Resolve(ctx, Ref{Path: "p", Key: "port"}); v.Data != "5432" {
		t.Fatalf("non-string values are JSON encoded: %+v", v)
	}
	k.Resolve(ctx, Ref{Path: "p", Version: "3"})
	if gotPath != "/v1/kv/data/p?version=3" {
		t.Fatalf("version pin: %s", gotPath)
	}
	if _, err := k.Resolve(ctx, Ref{Path: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
	if _, err := k.Resolve(ctx, Ref{Path: "denied"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("403: %v", err)
	}
	if _, err := k.Resolve(ctx, Ref{Path: "gone"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted version: %v", err)
	}
	if _, err := k.Resolve(ctx, Ref{Path: "p", Key: "absent"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
	k.Token = func(context.Context) (string, error) { return "", errors.New("auth down") }
	if _, err := k.Resolve(ctx, Ref{Path: "p"}); err == nil {
		t.Fatal("token failure must surface")
	}
}
