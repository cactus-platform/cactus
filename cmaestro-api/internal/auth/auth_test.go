package auth

import (
	"cmaestro-api/internal/api/transport/http/response"
	"context"
	"errors"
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

type store struct {
	by      map[string]*models.APIToken
	touched int
}

func (s *store) TokenByHash(_ context.Context, h string) (*models.APIToken, error) {
	if t, ok := s.by[h]; ok {
		return t, nil
	}
	return nil, coreRepositories.ErrTokenNotFound
}
func (s *store) TouchToken(context.Context, uuid.UUID, time.Time) error { s.touched++; return nil }

func (s *store) add(t models.APIToken) string {
	secret, _ := NewToken()
	t.ID, t.Hash = uuid.New(), Hash(secret)
	s.by[t.Hash] = &t
	return secret
}

func TestTokensAreRandomPrefixedAndHashedWithoutLeaking(t *testing.T) {
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b || !strings.HasPrefix(a, Prefix) || len(a) < 40 {
		t.Fatalf("%q %q", a, b)
	}
	if h := Hash(a); h == a || strings.Contains(h, a) || len(h) != 64 {
		t.Fatalf("hash: %q", h)
	}
}

func TestAuthenticate(t *testing.T) {
	s := &store{by: map[string]*models.APIToken{}}
	now := time.Unix(1_800_000_000, 0)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	project := uuid.New()
	good := s.add(models.APIToken{Name: "ci", Scopes: "deploy, logs", ProjectID: project})
	expired := s.add(models.APIToken{Scopes: "deploy", ExpiresAt: &past})
	valid := s.add(models.APIToken{Scopes: "logs", ExpiresAt: &future})
	revoked := s.add(models.APIToken{Scopes: "admin", RevokedAt: &past})
	a := &Authenticator{Tokens: s, Admin: "bootstrap-secret", Now: func() time.Time { return now }}
	ctx := context.Background()

	p, err := a.Authenticate(ctx, good)
	if err != nil || !p.Has(ScopeDeploy) || !p.Has(ScopeLogs) || p.Has(ScopeAdmin) || !p.Restricted() || !p.AllowsProject(project) || p.AllowsProject(uuid.New()) || p.AllowsProject(uuid.Nil) {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err := a.Authenticate(ctx, valid); err != nil || p.Restricted() || !p.AllowsProject(uuid.Nil) {
		t.Fatalf("an unrestricted token may create projects: %v", err)
	}
	for name, secret := range map[string]string{"empty": "", "unknown": Prefix + "nope", "no prefix": "whatever", "expired": expired, "revoked": revoked} {
		if _, err := a.Authenticate(ctx, secret); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if p, err := a.Authenticate(ctx, "bootstrap-secret"); err != nil || !p.Has(ScopeInvoke) || p.Restricted() {
		t.Fatalf("admin implies every scope: %v", err)
	}
	if _, err := (&Authenticator{Tokens: s}).Authenticate(ctx, "bootstrap-secret"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("without a configured admin token the bootstrap secret means nothing")
	}
}

func TestLastUseIsRecordedAtMostOncePerMinute(t *testing.T) {
	s := &store{by: map[string]*models.APIToken{}}
	secret := s.add(models.APIToken{Scopes: "logs"})
	now := time.Unix(1_800_000_000, 0)
	a := &Authenticator{Tokens: s, Now: func() time.Time { return now }}
	a.Authenticate(context.Background(), secret)
	for _, t := range s.by {
		last := now
		t.LastUsedAt = &last
	}
	a.Authenticate(context.Background(), secret)
	now = now.Add(2 * time.Minute)
	a.Authenticate(context.Background(), secret)
	if s.touched != 2 {
		t.Fatalf("touched = %d", s.touched)
	}
}

func router(g Guard, project uuid.UUID) http.Handler {
	r := chi.NewRouter()
	ok := func(w http.ResponseWriter, r *http.Request) { response.OK(w, map[string]bool{"ok": true}) }
	r.With(g.Require(ScopeDeploy)).Get("/list", ok)
	r.With(g.RequireProject(ScopeDeploy, func(r *http.Request) string { return chi.URLParam(r, "id") })).Get("/projects/{id}", ok)
	r.With(g.RequireScope(ScopeDeploy)).Post("/upload", func(w http.ResponseWriter, r *http.Request) {
		if !From(r.Context()).AllowsProject(project) {
			deny(w, 403, "forbidden", "nope")
			return
		}
		ok(w, r)
	})
	r.With(g.Require(ScopeAdmin)).Get("/admin", ok)
	return r
}

func call(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestMiddleware(t *testing.T) {
	s := &store{by: map[string]*models.APIToken{}}
	project := uuid.New()
	deploy := s.add(models.APIToken{Scopes: "deploy"})
	scoped := s.add(models.APIToken{Scopes: "deploy", ProjectID: project})
	logsOnly := s.add(models.APIToken{Scopes: "logs"})
	g := Guard{Auth: &Authenticator{Tokens: s, Admin: "root"}}
	h := router(g, project)

	cases := []struct {
		name, method, path, token string
		want                      int
	}{
		{"no token", "GET", "/list", "", 401},
		{"bad token", "GET", "/list", "cact_bad", 401},
		{"deploy lists", "GET", "/list", deploy, 200},
		{"restricted cannot list everything", "GET", "/list", scoped, 403},
		{"restricted reads its project", "GET", "/projects/" + project.String(), scoped, 200},
		{"restricted refused elsewhere", "GET", "/projects/" + uuid.NewString(), scoped, 403},
		{"restricted refused garbage ids", "GET", "/projects/not-a-uuid", scoped, 403},
		{"unrestricted reads any project", "GET", "/projects/" + uuid.NewString(), deploy, 200},
		{"scope missing", "GET", "/projects/" + project.String(), logsOnly, 403},
		{"handler checks the project", "POST", "/upload", scoped, 200},
		{"admin only", "GET", "/admin", deploy, 403},
		{"static admin", "GET", "/admin", "root", 200},
	}
	for _, c := range cases {
		if w := call(h, c.method, c.path, c.token); w.Code != c.want {
			t.Errorf("%s: %d want %d (%s)", c.name, w.Code, c.want, w.Body)
		}
	}
	if w := call(h, "GET", "/list", ""); w.Header().Get("WWW-Authenticate") == "" {
		t.Error("401 must say how to authenticate")
	}
	other := router(g, uuid.New())
	if w := call(other, "POST", "/upload", scoped); w.Code != 403 {
		t.Errorf("a restricted token must not upload to another project: %d", w.Code)
	}
}

func TestDisabledGuardLetsEverythingThrough(t *testing.T) {
	h := router(Guard{Disabled: true}, uuid.New())
	if w := call(h, "GET", "/admin", ""); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
}
