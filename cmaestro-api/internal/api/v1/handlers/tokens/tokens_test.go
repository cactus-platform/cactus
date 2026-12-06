package tokens

import (
	"cmaestro-api/internal/auth"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type mem struct {
	by map[uuid.UUID]*models.APIToken
}

func (m *mem) CreateToken(_ context.Context, t *models.APIToken) error { m.by[t.ID] = t; return nil }
func (m *mem) TokenByHash(_ context.Context, h string) (*models.APIToken, error) {
	for _, t := range m.by {
		if t.Hash == h {
			return t, nil
		}
	}
	return nil, coreRepositories.ErrTokenNotFound
}
func (m *mem) ListTokens(context.Context) ([]models.APIToken, error) {
	var out []models.APIToken
	for _, t := range m.by {
		out = append(out, *t)
	}
	return out, nil
}
func (m *mem) RevokeToken(_ context.Context, id uuid.UUID, at time.Time) error {
	if t, ok := m.by[id]; ok && t.RevokedAt == nil {
		t.RevokedAt = &at
	}
	return nil
}
func (m *mem) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

func setup() (http.Handler, *mem) {
	repo := &mem{by: map[uuid.UUID]*models.APIToken{}}
	h := &Handler{Repo: repo, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	r := chi.NewRouter()
	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Delete("/{id}", h.Revoke)
	return r, repo
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

type created struct {
	Data struct {
		ID     string   `json:"id"`
		Token  string   `json:"token"`
		Prefix string   `json:"prefix"`
		Scopes []string `json:"scopes"`
	} `json:"data"`
}

func TestCreateShowsTheSecretOnceAndStoresOnlyItsHash(t *testing.T) {
	h, repo := setup()
	project := uuid.New()
	w := do(h, "POST", "/", `{"name":"ci","scopes":["deploy","logs","deploy"],"project":"`+project.String()+`","expires_in":"720h"}`)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var c created
	json.Unmarshal(w.Body.Bytes(), &c)
	if !strings.HasPrefix(c.Data.Token, auth.Prefix) || len(c.Data.Scopes) != 2 {
		t.Fatalf("%+v", c)
	}
	stored := repo.by[uuid.MustParse(c.Data.ID)]
	if stored.Hash != auth.Hash(c.Data.Token) || strings.Contains(stored.Hash, c.Data.Token) || stored.ProjectID != project || stored.ExpiresAt == nil || !strings.HasPrefix(c.Data.Token, stored.Prefix) {
		t.Fatalf("stored: %+v", stored)
	}
	if got, err := repo.TokenByHash(context.Background(), auth.Hash(c.Data.Token)); err != nil || got.ID != stored.ID {
		t.Fatal("the issued secret must authenticate")
	}

	list := do(h, "GET", "/", "")
	if list.Code != 200 || strings.Contains(list.Body.String(), c.Data.Token) || strings.Contains(list.Body.String(), stored.Hash) {
		t.Fatalf("a listing must never contain secrets or hashes: %s", list.Body)
	}
}

func TestCreateRejectsBadRequests(t *testing.T) {
	h, repo := setup()
	for name, body := range map[string]string{
		"no name":          `{"scopes":["logs"]}`,
		"no scope":         `{"name":"x"}`,
		"unknown scope":    `{"name":"x","scopes":["root"]}`,
		"bad project":      `{"name":"x","scopes":["logs"],"project":"nope"}`,
		"restricted admin": `{"name":"x","scopes":["admin"],"project":"` + uuid.NewString() + `"}`,
		"bad expiry":       `{"name":"x","scopes":["logs"],"expires_in":"soon"}`,
		"negative expiry":  `{"name":"x","scopes":["logs"],"expires_in":"-1h"}`,
		"not json":         `nope`,
		"name too long":    `{"name":"` + strings.Repeat("a", 101) + `","scopes":["logs"]}`,
	} {
		if w := do(h, "POST", "/", body); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if len(repo.by) != 0 {
		t.Fatal("nothing may be stored for rejected requests")
	}
}

func TestRevoke(t *testing.T) {
	h, repo := setup()
	var c created
	json.Unmarshal(do(h, "POST", "/", `{"name":"x","scopes":["logs"]}`).Body.Bytes(), &c)
	if w := do(h, "DELETE", "/"+c.Data.ID, ""); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	if repo.by[uuid.MustParse(c.Data.ID)].RevokedAt == nil {
		t.Fatal("must be revoked")
	}
	if w := do(h, "DELETE", "/"+c.Data.ID, ""); w.Code != 204 {
		t.Fatalf("revoking twice is fine: %d", w.Code)
	}
	if w := do(h, "DELETE", "/nope", ""); w.Code != 400 {
		t.Fatalf("%d", w.Code)
	}
	if !strings.Contains(do(h, "GET", "/", "").Body.String(), `"revoked":true`) {
		t.Fatal("the listing shows revocation")
	}
}
