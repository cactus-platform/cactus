package hooks

import (
	"cmaestro-api/internal/hooks"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type memBindings struct {
	by map[uuid.UUID]*models.ProjectBinding
}

func (m *memBindings) BindingByRemote(_ context.Context, p, o, n string) (*models.ProjectBinding, error) {
	for _, b := range m.by {
		if b.Provider == p && b.Owner == o && b.Name == n {
			return b, nil
		}
	}
	return nil, coreRepositories.ErrBindingNotFound
}
func (m *memBindings) BindingByProject(_ context.Context, id uuid.UUID) (*models.ProjectBinding, error) {
	if b, ok := m.by[id]; ok {
		return b, nil
	}
	return nil, coreRepositories.ErrBindingNotFound
}
func (m *memBindings) SaveBinding(_ context.Context, b *models.ProjectBinding) error {
	m.by[b.RepositoryID] = b
	return nil
}
func (m *memBindings) DeleteBinding(_ context.Context, id uuid.UUID) error {
	if m.by[id] == nil {
		return coreRepositories.ErrBindingNotFound
	}
	delete(m.by, id)
	return nil
}

type fakeProjects struct{ known uuid.UUID }

func (f fakeProjects) Exists(_ *http.Request, id uuid.UUID) (bool, error) { return id == f.known, nil }

func setup() (*chi.Mux, *memBindings, uuid.UUID, *envconn.Memory) {
	project := uuid.New()
	b := &memBindings{by: map[uuid.UUID]*models.ProjectBinding{}}
	secrets := &envconn.Memory{}
	h := &Handler{
		Hooks: &hooks.Service{
			Controllers: projectsync.Registry{"github": projectsync.GitHub{}},
			Bindings:    b,
			Secrets:     envconn.Registry{envconn.DefaultConnector: secrets},
			Dedup:       alwaysFirst{},
			Sink:        hooks.SinkFunc(func(context.Context, *models.ProjectBinding, projectsync.RefEvent) error { return nil }),
		},
		Bindings: b, Projects: fakeProjects{project},
	}
	r := chi.NewRouter()
	r.Post("/hooks/{provider}", h.Receive)
	r.Get("/bindings/{id}", h.GetBinding)
	r.Put("/bindings/{id}", h.PutBinding)
	r.Delete("/bindings/{id}", h.DeleteBinding)
	return r, b, project, secrets
}

type alwaysFirst struct{}

func (alwaysFirst) First(string, time.Duration) (bool, error) { return true, nil }
func (alwaysFirst) Forget(string)                             {}

func do(r http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBindingLifecycleAndWebhook(t *testing.T) {
	r, _, project, secrets := setup()
	path := "/bindings/" + project.String()

	if w := do(r, "GET", path, "", nil); w.Code != 404 {
		t.Fatalf("unbound: %d", w.Code)
	}
	for _, bad := range []string{`{"provider":"gitea","owner":"a","name":"b"}`, `{"provider":"github","owner":"","name":"b"}`, `{"provider":"github","owner":"a/b","name":"c"}`, `nope`} {
		if w := do(r, "PUT", path, bad, nil); w.Code != 400 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if w := do(r, "PUT", "/bindings/"+uuid.NewString(), `{"provider":"github","owner":"acme","name":"shop"}`, nil); w.Code != 404 {
		t.Fatalf("unknown project: %d", w.Code)
	}
	if w := do(r, "PUT", path, `{"provider":"GitHub","owner":"acme","name":"shop"}`, nil); w.Code != 200 {
		t.Fatalf("bind: %d %s", w.Code, w.Body)
	}
	if w := do(r, "GET", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"owner":"acme"`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}

	// The same remote cannot be stolen by another project.
	other := uuid.New()
	r2, b2, project2, _ := setup()
	b2.by[other] = &models.ProjectBinding{RepositoryID: other, Provider: "github", Owner: "acme", Name: "shop"}
	if w := do(r2, "PUT", "/bindings/"+project2.String(), `{"provider":"github","owner":"acme","name":"shop"}`, nil); w.Code != 409 {
		t.Fatalf("steal: %d", w.Code)
	}

	// Webhook: signed with the secret stored for the project.
	body := `{"ref":"refs/heads/main","after":"abc","repository":{"full_name":"acme/shop"}}`
	secrets.Set(hooks.SecretPath(project), "whsec")
	hdr := map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": "d1", "X-Hub-Signature-256": projectsync.Sign([]byte("whsec"), []byte(body))}
	if w := do(r, "POST", "/hooks/github", body, hdr); w.Code != 202 {
		t.Fatalf("accepted: %d %s", w.Code, w.Body)
	}
	hdr["X-Hub-Signature-256"] = "sha256=00"
	if w := do(r, "POST", "/hooks/github", body, hdr); w.Code != 401 {
		t.Fatalf("forged: %d", w.Code)
	}
	if w := do(r, "POST", "/hooks/gitea", body, hdr); w.Code != 404 {
		t.Fatalf("provider: %d", w.Code)
	}
	if w := do(r, "POST", "/hooks/github", `nope`, hdr); w.Code != 400 {
		t.Fatalf("garbage: %d", w.Code)
	}
}

func TestUnbind(t *testing.T) {
	r, b, project, secrets := setup()
	path := "/bindings/" + project.String()
	if w := do(r, "DELETE", path, "", nil); w.Code != 404 {
		t.Fatalf("not bound: %d", w.Code)
	}
	b.by[project] = &models.ProjectBinding{RepositoryID: project, Provider: "github", Owner: "acme", Name: "shop"}
	secrets.Set(hooks.SecretPath(project), "whsec")
	if w := do(r, "DELETE", path, "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"owner":"acme"`) || len(b.by) != 0 {
		t.Fatalf("unbind: %d %s", w.Code, w.Body)
	}
	body := `{"ref":"refs/heads/main","after":"abc","repository":{"full_name":"acme/shop"}}`
	hdr := map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": "d1", "X-Hub-Signature-256": projectsync.Sign([]byte("whsec"), []byte(body))}
	if w := do(r, "POST", "/hooks/github", body, hdr); w.Code == 202 {
		t.Fatal("a push still deploys")
	}
}
