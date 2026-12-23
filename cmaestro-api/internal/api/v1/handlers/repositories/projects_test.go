package repositories

import (
	"cmaestro-api/internal/auth"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// fake is every dependency of Projects, recording what a request did.
type fake struct {
	coreRepositories.ProjectRepository
	projects map[uuid.UUID]*models.Repository
	steps    []string
	archives error
}

func (f *fake) Create(_ context.Context, r *models.Repository) error {
	f.projects[r.ID] = r
	return nil
}
func (f *fake) Get(_ context.Context, id uuid.UUID) (*models.Repository, error) {
	if r, ok := f.projects[id]; ok {
		c := *r
		return &c, nil
	}
	return nil, coreRepositories.ErrRepositoryNotFound
}
func (f *fake) NameTaken(_ context.Context, name string, except uuid.UUID) (bool, error) {
	for id, r := range f.projects {
		if r.Name == name && id != except {
			return true, nil
		}
	}
	return false, nil
}
func (f *fake) Rename(_ context.Context, id uuid.UUID, name string) error {
	f.projects[id].Name = name
	return nil
}
func (f *fake) Delete(_ context.Context, id uuid.UUID) error {
	f.steps = append(f.steps, "records")
	delete(f.projects, id)
	return nil
}
func (f *fake) DeletePrefix(_ context.Context, prefix string) (int, error) {
	f.steps = append(f.steps, prefix)
	return 0, f.archives
}
func (f *fake) RetireProject(crn.CRN) { f.steps = append(f.steps, "instances") }

type forget struct{ f *fake }

func (i forget) Delete(context.Context, *models.Repository) error {
	i.f.steps = append(i.f.steps, "status")
	return nil
}

func setup() (*fake, *envconn.Memory, http.Handler) {
	f := &fake{projects: map[uuid.UUID]*models.Repository{}}
	secrets := &envconn.Memory{}
	h := &Projects{Repositories: f, Records: f, Ingest: forget{f}, Archives: f, Instances: f,
		Secrets: envconn.Registry{envconn.DefaultConnector: secrets}}
	r := chi.NewRouter()
	admin := auth.Guard{Disabled: true} // the handler checks the caller again
	r.With(admin.RequireScope(access.ProjectCreate)).Post("/", h.CreateEmpty)
	r.Patch("/{id}", h.Rename)
	r.Delete("/{id}", h.Delete)
	return f, secrets, r
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestCreateAndRenameValidateNames(t *testing.T) {
	f, _, h := setup()
	if w := do(h, "POST", "/", `{"name":" shop "}`); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var id uuid.UUID
	for k, r := range f.projects {
		id = k
		if r.Name != "shop" || r.Status != StatusEmpty {
			t.Fatalf("created %+v", r)
		}
	}
	for body, want := range map[string]int{
		`{"name":"shop"}`: http.StatusConflict, `{"name":""}`: http.StatusBadRequest,
		`{"name":"` + uuid.NewString() + `"}`: http.StatusBadRequest, `{"name":"a\nb"}`: http.StatusBadRequest, `nope`: http.StatusBadRequest,
	} {
		if w := do(h, "POST", "/", body); w.Code != want {
			t.Errorf("create %s: %d, want %d", body, w.Code, want)
		}
	}
	// renaming a project to its own name is not a conflict
	for _, name := range []string{"shop", "store"} {
		if w := do(h, "PATCH", "/"+id.String(), `{"name":"`+name+`"}`); w.Code != http.StatusOK {
			t.Fatalf("rename to %s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := do(h, "PATCH", "/"+uuid.NewString(), `{"name":"x"}`); w.Code != http.StatusNotFound {
		t.Fatalf("rename missing: %d", w.Code)
	}
}

func TestDeleteCleansEverythingAndKeepsRecordsOnFailure(t *testing.T) {
	f, secrets, h := setup()
	id := uuid.New()
	f.projects[id] = &models.Repository{ID: id, Name: "shop", Status: "ready"}
	secrets.Set(envconn.Ref{Path: id.String() + "/prod/KEY", Key: "value"}, "v")

	f.archives = errors.New("bucket down")
	if w := do(h, "DELETE", "/"+id.String(), ""); w.Code != http.StatusInternalServerError || f.projects[id] == nil {
		t.Fatalf("a failed cleanup must keep the project: %d", w.Code)
	}

	f.archives, f.steps = nil, nil
	if w := do(h, "DELETE", "/"+id.String(), ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	want := "uploads/repositories/" + id.String() + ",changes/" + crn.UUID{}.String() + "/" + id.String() + ",records,status,instances"
	if got := strings.Join(f.steps, ","); got != want {
		t.Fatalf("steps = %s\nwant    %s", got, want)
	}
	if names, _ := secrets.List(context.Background(), id.String()+"/prod"); len(names) != 0 {
		t.Fatalf("secrets left: %v", names)
	}
}

func TestDeleteDuringABuildNeedsForce(t *testing.T) {
	f, _, h := setup()
	id := uuid.New()
	f.projects[id] = &models.Repository{ID: id, Name: "shop", Status: "building"}
	if w := do(h, "DELETE", "/"+id.String(), ""); w.Code != http.StatusConflict {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := do(h, "DELETE", "/"+id.String()+"?force=true", ""); w.Code != http.StatusOK {
		t.Fatalf("forced delete: %d %s", w.Code, w.Body)
	}
}

func TestCreateIsRefusedWithoutACaller(t *testing.T) {
	f := &fake{projects: map[uuid.UUID]*models.Repository{}}
	w := do(http.HandlerFunc((&Projects{Repositories: f, Records: f}).CreateEmpty), "POST", "/", `{"name":"shop"}`)
	if w.Code != http.StatusForbidden || len(f.projects) != 0 {
		t.Fatalf("%d, projects: %d", w.Code, len(f.projects))
	}
}
