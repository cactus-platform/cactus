package collection

import (
	"cmaestro-api/internal/config"
	"cmaestro-api/internal/ingest"
	"context"
	"log"
	"os"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	pyfactory "github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/source/change"
	coreServices "github.com/cactus-platform/cmaestro-core/services"
)

const defaultRegistryEndpoint = "localhost:5001"

type Services struct {
	Repository coreServices.RepositoryService
	Ingest     coreServices.IngestService
	// Ingestor builds uploaded revisions in the background.
	Ingestor *ingest.Runner
}

func NewServices(ctx context.Context, runtimeConfig *config.RuntimeConfig, conns *Connections, repos *Repositories) (*Services, error) {
	ingestSvc := coreServices.NewIngestService(conns.KeyVal)

	registry := os.Getenv("CMAESTRO_REGISTRY_ENDPOINT")
	if registry == "" {
		registry = defaultRegistryEndpoint
	}
	log.Printf("Image registry: %s", registry)

	pipe := pipeline.Pipeline{
		Recorder: change.Recorder{
			Blobs: ingest.Blobs{Store: conns.ArtifactStore},
			Index: ingest.Changes{Repo: repos.Change},
		},
		Discovery: discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}, discovery.Python{}}},
		Lookup:    lookup.New(pyanalyzer.Analyzer{}),
		Factory:   factory.New(pyfactory.Adapter{}),
		Builder:   imagebuild.Idempotent{Index: ingest.Builds{Repo: repos.FunctionBuild}, Next: imagebuild.Docker{}},
		Repository: func(project crn.CRN, _ string, function string) string {
			return ingest.ImageRepository(registry, project, function)
		},
		Logs: log.Writer(),
	}

	return &Services{
		Repository: coreServices.NewRepositoryService(repos.Repository, ingestSvc),
		Ingest:     ingestSvc,
		Ingestor: &ingest.Runner{
			Processor: pipe,
			Status:    ingestSvc,
			Catalog:   catalog.Catalog{Store: ingest.CatalogStore{Repo: repos.Catalog}},
		},
	}, nil
}
