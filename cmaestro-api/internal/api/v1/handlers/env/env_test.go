package env

import (
	"bytes"
	"context"
	"errors"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type known struct{ id uuid.UUID }

func (k known) Exists(_ context.Context, id uuid.UUID) (bool, error) { return id == k.id, nil }

type retirer struct {
	got []string
	err error
}

func (r *retirer) Retire(_ context.Context, p crn.CRN, name string, kind catalog.AliasKind) error {
	r.got = append(r.got, name+"/"+string(kind))
	return r.err
}

var ret = &retirer{}

func setup(secrets envconn.Registry) (http.Handler, uuid.UUID) {
	project := uuid.New()
	ret = &retirer{}
	h := &Handler{Secrets: secrets, Retirer: ret, Projects: known{project}}
	r := chi.NewRouter()
	r.Get("/{project}/{environment}", h.List)
	r.Delete("/{project}/{environment}", h.Retire)
	r.Put("/{project}/{environment}/{name}", h.Set)
	r.Delete("/{project}/{environment}/{name}", h.Unset)
	return r, project
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestSetListUnsetAndNeverEchoValues(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	mem := &envconn.Memory{}
	h, p := setup(envconn.Registry{envconn.DefaultConnector: mem})
	base := "/" + p.String() + "/prod"

	w := do(h, "PUT", base+"/DB_URL", `{"value":"postgres://u:hunter2@h/db"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"1"`) || strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	do(h, "PUT", base+"/API_KEY", `{"value":"sk_live_123456"}`)
	do(h, "PUT", "/"+p.String()+"/staging/OTHER", `{"value":"x1234567"}`)

	// the value is stored where the manifests look for it
	v, err := mem.Resolve(context.Background(), SecretRef(p, "prod", "DB_URL"))
	if err != nil || v.Data != "postgres://u:hunter2@h/db" {
		t.Fatalf("%v %v", v, err)
	}

	w = do(h, "GET", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"names":["API_KEY","DB_URL"]`) || strings.Contains(w.Body.String(), "hunter2") || strings.Contains(w.Body.String(), "sk_live") {
		t.Fatalf("listings show names only: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", base+"/DB_URL", `{"value":"rotated-value"}`); !strings.Contains(w.Body.String(), `"version":"2"`) {
		t.Fatalf("rotation bumps the version: %s", w.Body)
	}
	if w := do(h, "DELETE", base+"/DB_URL", ""); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	if w := do(h, "DELETE", base+"/DB_URL", ""); w.Code != 204 {
		t.Fatalf("idempotent: %d", w.Code)
	}
	if names := do(h, "GET", base, "").Body.String(); !strings.Contains(names, `"names":["API_KEY"]`) {
		t.Fatalf("%s", names)
	}
	if empty := do(h, "GET", "/"+p.String()+"/qa", "").Body.String(); !strings.Contains(empty, `"names":[]`) {
		t.Fatalf("an environment without secrets lists as empty: %s", empty)
	}
	for _, secret := range []string{"hunter2", "sk_live_123456", "rotated-value"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("a value reached the log: %s", logs.String())
		}
	}
	if !strings.Contains(logs.String(), "DB_URL") {
		t.Fatal("names are logged for auditing")
	}
}

func TestValidation(t *testing.T) {
	h, p := setup(envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}})
	base := "/" + p.String()
	cases := map[string]struct {
		method, path, body string
		want               int
	}{
		"bad project":        {"PUT", "/nope/prod/A", `{"value":"x"}`, 400},
		"unknown project":    {"PUT", "/" + uuid.NewString() + "/prod/A", `{"value":"x"}`, 404},
		"bad environment":    {"PUT", base + "/Prod/A", `{"value":"x"}`, 400},
		"reserved env":       {"PUT", base + "/preview/A", `{"value":"x"}`, 400},
		"bad name":           {"PUT", base + "/prod/1ABC", `{"value":"x"}`, 400},
		"dashed name":        {"PUT", base + "/prod/A-B", `{"value":"x"}`, 400},
		"reserved prefix":    {"PUT", base + "/prod/CACTUS_TARGET", `{"value":"x"}`, 400},
		"reserved lowercase": {"PUT", base + "/prod/cactus_x", `{"value":"x"}`, 400},
		"no value":           {"PUT", base + "/prod/A", `{}`, 400},
		"empty value":        {"PUT", base + "/prod/A", `{"value":""}`, 400},
		"not json":           {"PUT", base + "/prod/A", `nope`, 400},
		"too large":          {"PUT", base + "/prod/A", `{"value":"` + strings.Repeat("a", 70<<10) + `"}`, 400},
		"nul byte":           {"PUT", base + "/prod/A", `{"value":"a\u0000b"}`, 400},
		"list bad env":       {"GET", base + "/BAD", "", 400},
		"delete bad name":    {"DELETE", base + "/prod/1", "", 400},
	}
	for name, c := range cases {
		if w := do(h, c.method, c.path, c.body); w.Code != c.want {
			t.Errorf("%s: %d want %d (%s)", name, w.Code, c.want, w.Body)
		}
	}
}

type readOnly struct{ envconn.Memory }

func (r *readOnly) Write(context.Context, envconn.Ref, string) (string, error) { panic("unused") }

func TestStoreProblemsAreClearErrors(t *testing.T) {
	none, p := setup(envconn.Registry{})
	if w := do(none, "GET", "/"+p.String()+"/prod", ""); w.Code != 503 {
		t.Fatalf("no store: %d", w.Code)
	}
	ro, p := setup(envconn.Registry{envconn.DefaultConnector: readOnlyConnector{}})
	if w := do(ro, "PUT", "/"+p.String()+"/prod/A", `{"value":"x"}`); w.Code != 501 {
		t.Fatalf("read only store: %d", w.Code)
	}
}

type readOnlyConnector struct{}

func (readOnlyConnector) Kind() string { return "vault" }
func (readOnlyConnector) Resolve(context.Context, envconn.Ref) (envconn.Value, error) {
	return envconn.Value{}, envconn.ErrNotFound
}

func TestRetireKeepsSecretsUnlessAsked(t *testing.T) {
	mem := &envconn.Memory{}
	h, p := setup(envconn.Registry{envconn.DefaultConnector: mem})
	base := "/" + p.String() + "/prod"
	do(h, "PUT", base+"/A", `{"value":"v1234567"}`)
	do(h, "PUT", base+"/B", `{"value":"v7654321"}`)
	do(h, "PUT", "/"+p.String()+"/staging/C", `{"value":"v1111111"}`)

	w := do(h, "DELETE", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"secrets_removed":0`) || strings.Join(ret.got, ",") != "prod/env" {
		t.Fatalf("%d %s %v", w.Code, w.Body, ret.got)
	}
	if names := do(h, "GET", base, "").Body.String(); !strings.Contains(names, `"A","B"`) {
		t.Fatalf("secrets stay by default: %s", names)
	}
	w = do(h, "DELETE", base+"?secrets=true", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"secrets_removed":2`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.Contains(do(h, "GET", base, "").Body.String(), `"names":[]`) {
		t.Fatal("purged")
	}
	if !strings.Contains(do(h, "GET", "/"+p.String()+"/staging", "").Body.String(), `"C"`) {
		t.Fatal("other environments are untouched")
	}
}

func TestRetireErrors(t *testing.T) {
	h, p := setup(envconn.Registry{envconn.DefaultConnector: &envconn.Memory{}})
	ret.err = catalog.ErrTagImmutable
	if w := do(h, "DELETE", "/"+p.String()+"/v1", ""); w.Code != 409 {
		t.Fatalf("a tag is not an environment: %d", w.Code)
	}
	ret.err = errors.New("db down")
	if w := do(h, "DELETE", "/"+p.String()+"/prod", ""); w.Code != 500 || strings.Contains(w.Body.String(), "db down") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ret.err = nil
	if w := do(h, "DELETE", "/"+p.String()+"/preview", ""); w.Code != 400 {
		t.Fatalf("previews are retired by closing the pull request: %d", w.Code)
	}
	none, p2 := setup(envconn.Registry{})
	if w := do(none, "DELETE", "/"+p2.String()+"/prod?secrets=true", ""); w.Code != 503 || len(ret.got) != 0 {
		t.Fatalf("with no store, nothing is retired: %d %v", w.Code, ret.got)
	}
}

func TestGetTellsTheVersionButNeverTheValue(t *testing.T) {
	mem := &envconn.Memory{}
	s, p := setup(envconn.Registry{envconn.DefaultConnector: mem})
	r := chi.NewRouter()
	r.Get("/{project}/{environment}/{name}", (&Handler{Secrets: envconn.Registry{envconn.DefaultConnector: mem}, Projects: known{p}}).Get)
	path := "/" + p.String() + "/prod/KEY"
	if w := do(r, "GET", path, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	do(s, "PUT", path, `{"value":"hunter2"}`)
	if w := do(r, "GET", path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"1"`) || strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
