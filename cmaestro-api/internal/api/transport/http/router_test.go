package httptransport

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/bootstrap/collection"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Programs such as MCPizer rely on /openapi.json: no route may be missing.
func TestEveryRouteIsDocumented(t *testing.T) {
	app := &bootstrap.App{
		Connections: &collection.Connections{}, Repositories: &collection.Repositories{},
		Services: &collection.Services{Guard: auth.Guard{Disabled: true}},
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
