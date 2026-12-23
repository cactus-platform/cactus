package settings

import (
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/settings"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const admin = "bootstrap-secret-of-the-tests"

var shop = uuid.New()

// tokens has one token, restricted to the project shop.
type tokens struct{}

func (tokens) TokenByHash(_ context.Context, hash string) (*models.APIToken, error) {
	if hash != auth.Hash("cact_shop") {
		return nil, coreRepositories.ErrTokenNotFound
	}
	return &models.APIToken{ID: uuid.New(), Name: "ci", ProjectID: shop, Scopes: "deploy"}, nil
}
func (tokens) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

func TestSettingsAPI(t *testing.T) {
	r := chi.NewRouter()
	h := &Handler{Settings: &settings.Settings{Table: &settings.Memory{}}, ProjectID: func(_ context.Context, name string) (string, error) {
		if name == "shop" {
			return shop.String(), nil
		}
		return "", gateway.ErrNoProject
	}}
	h.routes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: tokens{}, Admin: admin}})
	call := func(token, method, path, body string, status int, want string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s %s: %d %s, want %d with %q", method, path, w.Code, w.Body, status, want)
		}
	}
	call(admin, "GET", "/", "", 200, `"key":"env.refresh"`)
	call(admin, "PUT", "/stream.max_open", `{"value":"30"}`, 200, `"value":"30","from":"platform"`)
	call(admin, "PUT", "/stream.max_open?project=shop", `{"value":"50"}`, 200, `"value":"50","from":"project"`)
	call(admin, "PUT", "/stream.max_open?max=true", `{"value":"40"}`, 200, `"max":"40"`)
	call(admin, "DELETE", "/stream.max_open?project=shop", "", 200, `"value":"30","from":"platform"`)

	call(admin, "PUT", "/nope", `{"value":"30"}`, 400, "no setting nope")
	call(admin, "PUT", "/stream.max_open", `{"value":"x"}`, 400, "not a whole number")
	call(admin, "PUT", "/stream.max_open", `{"valeu":"3"}`, 400, "send")
	call(admin, "PUT", "/env.refresh?project=shop", `{"value":"1s"}`, 400, "whole platform")
	call(admin, "PUT", "/stream.max_open?project=nope", `{"value":"3"}`, 404, "No project")

	call("cact_shop", "GET", "/?project=shop", "", 200, "stream.max_open")
	call("cact_shop", "GET", "/?project=nope", "", 403, "")
	call("cact_shop", "GET", "/", "", 403, "")
	call("cact_shop", "PUT", "/stream.max_open?project=shop", `{"value":"500"}`, 403, "")
	call("nothing", "GET", "/", "", 401, "")
}
