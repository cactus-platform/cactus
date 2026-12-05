package ingest

import (
	"bytes"
	"context"
	"errors"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
)

// Statuses reported while a repository revision is processed.
const (
	StatusBuilding models.IngestStatus = "building"
	StatusReady    models.IngestStatus = "ready"
	StatusFailed   models.IngestStatus = "failed"
)

// Processor is implemented by pipeline.Pipeline.
type Processor interface {
	Process(ctx context.Context, project crn.CRN, name string, src change.Source) (pipeline.Outcome, error)
}

// Publisher is implemented by catalog.Catalog.
type Publisher interface {
	Publish(ctx context.Context, project, change crn.CRN, builds []catalog.Build, opts ...catalog.PublishOption) (catalog.Release, error)
	MoveAlias(ctx context.Context, project crn.CRN, name string, kind catalog.AliasKind, release crn.CRN, ttl time.Duration) (catalog.Alias, error)
}

// StatusUpdater is implemented by the core IngestService.
type StatusUpdater interface {
	Update(ctx context.Context, repository *models.Repository, status models.IngestStatus) error
}

// Runner processes uploaded revisions in the background.
type Runner struct {
	Processor Processor
	Status    StatusUpdater
	Catalog   Publisher // optional: when set, successful builds are published
	// Secrets resolves env references for the dry-run check that gates an alias
	// move: a reference that cannot be resolved blocks the deploy.
	Secrets envconn.Registry
	Timeout time.Duration // per revision, 15 minutes by default

	wg sync.WaitGroup
}

// Start processes archive for repository without blocking the caller. The
// request context is deliberately not used: the work outlives the HTTP request.
func (r *Runner) Start(repository *models.Repository, archive []byte) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.run(repository, archive)
	}()
}

// Wait blocks until all started runs have finished (graceful shutdown, tests).
func (r *Runner) Wait() { r.wg.Wait() }

func (r *Runner) run(repository *models.Repository, archive []byte) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	set := func(s models.IngestStatus) {
		if err := r.Status.Update(ctx, repository, s); err != nil {
			log.Printf("ingest %s: updating status to %s: %v", repository.ID, s, err)
		}
	}
	set(StatusBuilding)

	src, err := change.NewZipSource(bytes.NewReader(archive))
	if err != nil {
		log.Printf("ingest %s: %v", repository.ID, err)
		set(StatusFailed)
		return
	}
	out, err := r.Processor.Process(ctx, ProjectCRN(repository.ID), repository.Name, src)
	for _, d := range out.Diagnostics {
		log.Printf("ingest %s: %s", repository.ID, d)
	}
	if err != nil {
		if !errors.Is(err, pipeline.ErrInvalid) {
			log.Printf("ingest %s: pipeline failed: %v", repository.ID, err)
		}
		set(StatusFailed)
		return
	}
	log.Printf("ingest %s: change %s built %d function(s)", repository.ID, out.Change.ID, len(out.Functions))

	if r.Catalog != nil {
		if err := r.publish(ctx, repository, out); err != nil {
			log.Printf("ingest %s: publishing: %v", repository.ID, err)
			set(StatusFailed)
			return
		}
	}
	set(StatusReady)
}

func (r *Runner) publish(ctx context.Context, repository *models.Repository, out pipeline.Outcome) error {
	project := ProjectCRN(repository.ID)
	builds := make([]catalog.Build, len(out.Functions))
	for i, f := range out.Functions {
		builds[i] = catalog.Build{Spec: f.Spec, Image: f.Image, Digest: f.Digest, ContentHash: f.ContentHash}
	}
	manifests := Manifests(repository.Name, out.Config)
	rawEnv, err := EncodeManifests(manifests)
	if err != nil {
		return err
	}
	rel, err := r.Catalog.Publish(ctx, project, out.Change.ID, builds, catalog.WithEnv(rawEnv))
	if err != nil {
		return err
	}
	env := TargetEnvironment(out.Config)
	// The release is immutable and harmless; the alias only moves when every
	// variable of its environment can actually be resolved.
	if err := CheckEnvironment(ctx, r.Secrets, manifests, env); err != nil {
		return err
	}
	if _, err := r.Catalog.MoveAlias(ctx, project, env, catalog.AliasEnv, rel.ID, 0); err != nil {
		return err
	}
	log.Printf("ingest %s: release %s now served by %q", repository.ID, rel.ID, env)
	return nil
}

// TargetEnvironment picks the environment a ZIP upload deploys to: "prod" when
// declared, otherwise the first declared environment by name, otherwise "prod".
// Uploads carry no branch, unlike git pushes which use Config.EnvironmentForBranch.
func TargetEnvironment(cfg *projectconfig.Config) string {
	if cfg == nil || len(cfg.Environments) == 0 {
		return "prod"
	}
	if _, ok := cfg.Environments["prod"]; ok {
		return "prod"
	}
	names := make([]string, 0, len(cfg.Environments))
	for n := range cfg.Environments {
		names = append(names, n)
	}
	sort.Strings(names)
	return names[0]
}
