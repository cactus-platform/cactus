package httptransport

import (
	"bytes"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/bootstrap/collection"
	"cmaestro-api/internal/runs"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Programs such as MCPizer rely on /openapi.json: no route may be missing.
func TestEveryRouteIsDocumented(t *testing.T) {
	app := &bootstrap.App{
		Connections: &collection.Connections{}, Repositories: &collection.Repositories{},
		Services: &collection.Services{Guard: auth.Guard{Disabled: true}, Runs: &runs.Service{}},
	}
	r := NewRouter(app)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/openapi.json", nil))
	var doc struct {
		Paths map[string]map[string]struct{ OperationID, Summary string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/") && !strings.HasPrefix(route, "/call/") {
			return nil
		}
		route = strings.TrimSuffix(route, "/")
		op := doc.Paths[route][strings.ToLower(method)]
		if op.OperationID == "" || op.Summary == "" {
			t.Errorf("%s %s is not documented", method, route)
		} else if other, dup := ids[op.OperationID]; dup {
			t.Errorf("%s names %s and %s %s", op.OperationID, other, method, route)
		}
		ids[op.OperationID] = method + " " + route
		return nil
	})
	if err != nil || len(ids) < 30 {
		t.Fatal(err, len(ids))
	}
}

// The documentation site reads the OpenAPI document from a file. To write it again:
//
//	UPDATE_OPENAPI=1 go test ./internal/api/transport/http -run OpenAPIFile
func TestOpenAPIFileIsCurrent(t *testing.T) {
	const file = "../../../../../docs/reference/openapi.json"
	app := &bootstrap.App{
		Connections: &collection.Connections{}, Repositories: &collection.Repositories{},
		Services: &collection.Services{Guard: auth.Guard{Disabled: true}, Runs: &runs.Service{}},
	}
	w := httptest.NewRecorder()
	NewRouter(app).ServeHTTP(w, httptest.NewRequest("GET", "/openapi.json", nil))
	var want bytes.Buffer
	if err := json.Indent(&want, w.Body.Bytes(), "", "  "); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UPDATE_OPENAPI") != "" {
		if err := os.WriteFile(file, want.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// An editor may change how the file is laid out, and that does not matter.
	var a, b bytes.Buffer
	if err := json.Compact(&a, got); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&b, want.Bytes()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("docs/reference/openapi.json is out of date: run this test with UPDATE_OPENAPI=1, and check docs/reference/http-api.md")
	}
}
