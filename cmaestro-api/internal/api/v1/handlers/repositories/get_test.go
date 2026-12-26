package repositories

import (
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/bootstrap/collection"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreServices "github.com/cactus-platform/cmaestro-core/services"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// onlyGet is a RepositoryService of which a handler may only use Get.
type onlyGet struct {
	coreServices.RepositoryService
	fake *fake
}

func (o onlyGet) Get(ctx context.Context, id uuid.UUID) (*models.Repository, error) {
	return o.fake.Get(ctx, id)
}

func TestAProjectTellsItsStages(t *testing.T) {
	f, _, _ := setup()
	id := uuid.New()
	f.projects[id] = &models.Repository{ID: id, Name: "shop", Status: "ready"}
	records := &deployments.Memory{}
	h := &Handler{App: &bootstrap.App{Services: &collection.Services{Repository: onlyGet{fake: f}, Ingestor: &ingest.Runner{Records: records}}}}
	r := chi.NewRouter()
	r.Get("/{id}", h.Get)
	if w := do(r, "GET", "/"+id.String(), ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"shop"`) || strings.Contains(w.Body.String(), "stages") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	_ = records.Create(context.Background(), &deployments.Deployment{ID: uuid.New(), ProjectID: id, Alias: "dev", Kind: "env", Main: "prod", Status: deployments.Ready, Stages: []string{"dev", "prod"}, StartedAt: time.Now()})
	if w := do(r, "GET", "/"+id.String(), ""); !strings.Contains(w.Body.String(), `"stages":["dev","prod"]`) || !strings.Contains(w.Body.String(), `"status":"ready"`) {
		t.Fatal(w.Body)
	}
}
