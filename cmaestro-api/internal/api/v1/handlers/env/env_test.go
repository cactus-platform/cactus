package env

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type known struct{ id uuid.UUID }

func (k known) Exists(_ context.Context, id uuid.UUID) (bool, error) { return id == k.id, nil }

func setup(secrets envconn.Registry) (http.Handler, uuid.UUID) {
	project := uuid.New()
	h := &Handler{Secrets: secrets, Projects: known{project}}
	r := chi.NewRouter()
	r.Get("/{project}/{environment}", h.List)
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
	defer log.SetOutput(nil)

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
