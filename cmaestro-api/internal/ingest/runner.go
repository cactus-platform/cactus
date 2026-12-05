package ingest

import (
	"bytes"
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/source/change"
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

// StatusUpdater is implemented by the core IngestService.
type StatusUpdater interface {
	Update(ctx context.Context, repository *models.Repository, status models.IngestStatus) error
}

// Runner processes uploaded revisions in the background.
type Runner struct {
	Processor Processor
	Status    StatusUpdater
	Timeout   time.Duration // per revision, 15 minutes by default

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
	set(StatusReady)
}
