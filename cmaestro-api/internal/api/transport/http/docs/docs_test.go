package docs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestDocumentDeclaresTheAPIToken(t *testing.T) {
	r := chi.NewRouter()
	w := httptest.NewRecorder()
	JSON(r)(w, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	var doc struct {
		Components struct {
			SecuritySchemes map[string]struct{ Type, Scheme string } `json:"securitySchemes"`
		} `json:"components"`
		Security []map[string][]string `json:"security"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.Components.SecuritySchemes[tokenScheme]
	if s.Type != "http" || s.Scheme != "bearer" || len(doc.Security) != 1 {
		t.Fatalf("document = %s", w.Body)
	}
	if _, ok := doc.Security[0][tokenScheme]; !ok {
		t.Fatalf("operations must use the token: %v", doc.Security)
	}
}

func TestUIDoesNotKeepTheTokenAndPinsItsScripts(t *testing.T) {
	w := httptest.NewRecorder()
	UI(w, httptest.NewRequest(http.MethodGet, "/docs", nil))
	page := w.Body.String()
	if strings.Contains(page, "persistAuthorization") {
		t.Fatal("the token must not be stored in the browser")
	}
	if strings.Count(page, "integrity=") != 2 || strings.Contains(page, "swagger-ui-dist@5/") {
		t.Fatal("third-party assets must be pinned with integrity hashes")
	}
}
