package collection

import (
	"cmaestro-api/internal/api/gateway"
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
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/source/change"
	coreServices "github.com/cactus-platform/cmaestro-core/services"
)

const defaultRegistryEndpoint = "localhost:5001"

type Services struct {
	Repository coreServices.RepositoryService
	Ingest     coreServices.IngestService
	// Ingestor builds uploaded revisions in the background.
	Ingestor *ingest.Runner
	// Invoker serves function invocations through the gateway.
	Invoker *invoke.Invoker
	// Logs is the bus function output flows through, read by the live-tail endpoint.
	Logs telemetry.Bus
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

	store := ingest.CatalogStore{Repo: repos.Catalog}
	logs := &telemetry.Memory{}
	invoker := &invoke.Invoker{
		Aliases:  catalog.Catalog{Store: store},
		Versions: invoke.CatalogTargets{Store: store},
		Runner:   &sandbox.Pool{Provider: sandbox.ProcessProvider{}},
		Launch:   gateway.DockerLauncher(os.Getenv("CMAESTRO_DOCKER_BIN")),
		Logs:     logs,
		// Debug output is allowed everywhere except prod (prod needs an audited session).
		AllowDebug: func(alias string) bool { return alias != "prod" },
		Record: func(r invoke.Record) {
			log.Printf("invoke %s fn=%s alias=%s start=%s status=%d err=%q took=%s",
				r.InvocationID, r.Function, r.Alias, r.Start, r.Status, r.ErrorCode, r.Duration)
		},
	}

	return &Services{
		Repository: coreServices.NewRepositoryService(repos.Repository, ingestSvc),
		Ingest:     ingestSvc,
		Invoker:    invoker,
		Logs:       logs,
		Ingestor: &ingest.Runner{
			Processor: pipe,
			Status:    ingestSvc,
			Catalog:   catalog.Catalog{Store: ingest.CatalogStore{Repo: repos.Catalog}},
		},
	}, nil
}
