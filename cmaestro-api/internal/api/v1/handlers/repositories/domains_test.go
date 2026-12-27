package repositories

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/auth"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func TestDomainRoutes(t *testing.T) {
	f, _, _ := setup()
	shop, other := uuid.New(), uuid.New()
	f.projects[shop] = &models.Repository{ID: shop, Name: "shop"}
	f.projects[other] = &models.Repository{ID: other, Name: "other"}
	said := ""
	h := &Projects{Repositories: f, Records: f, Addresses: &addresses.Service{
		Table: &addresses.Memory{}, Public: "https://cactus.example.com",
		Projects: func(context.Context) ([]addresses.Project, error) { return nil, nil },
		TXT:      func(context.Context, string) ([]string, error) { return []string{said}, nil },
	}}
	r := chi.NewRouter()
	h.domainRoutes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: oneToken{shop}, Admin: "the-admin"}})
	call := func(token, method string, project uuid.UUID, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/"+project.String()+"/domains"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s %s %s: %d %s, want %d", method, path, body, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	const api = `{"host":"api.example","environment":"prod"}`
	call("cact_deploy", "POST", other, "", api, 403)
	call("cact_deploy", "POST", shop, "", `{"host":"api.example","environment":"prod","trust":true}`, 403)
	call("cact_deploy", "POST", shop, "", `{"host":"cactus.example.com","environment":"prod"}`, 400)
	call("cact_deploy", "POST", shop, "", `{"domain":"api.example"}`, 400)

	var added struct{ Data domainView }
	if err := json.Unmarshal([]byte(call("cact_deploy", "POST", shop, "", api, 200)), &added); err != nil || added.Data.Record == nil || added.Data.Record.Name != "_cactus.api.example" {
		t.Fatalf("%+v %v", added, err)
	}
	if got := call("cact_deploy", "POST", shop, "/api.example/verify", "", 409); !strings.Contains(got, added.Data.Record.Value) {
		t.Errorf("it must say what is missing: %s", got)
	}
	said = added.Data.Record.Value
	if got := call("cact_deploy", "POST", shop, "/api.example/verify", "", 200); !strings.Contains(got, "verified_at") || strings.Contains(got, "record") {
		t.Error(got)
	}
	call("the-admin", "POST", other, "", `{"host":"api.example","environment":"prod","trust":true}`, 409)
	call("the-admin", "POST", other, "", `{"host":"in.house.example","environment":"prod","trust":true}`, 200)
	if got := call("cact_deploy", "GET", shop, "", "", 200); !strings.Contains(got, "api.example") || strings.Contains(got, "in.house") {
		t.Error(got)
	}
	call("cact_deploy", "DELETE", shop, "/in.house.example", "", 404)
	call("cact_deploy", "DELETE", shop, "/api.example", "", 200)
}
