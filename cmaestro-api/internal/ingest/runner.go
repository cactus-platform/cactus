package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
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
	// Live, when set, is told that an environment serves a new release, so its
	// functions can be started ahead of the first call. Tags and previews are not
	// reported: they would hold memory for as long as they exist.
	Live func(ctx context.Context, project crn.CRN, alias string) error
	// Settings, when set, receives the settings of cactus.yaml when the project's
	// main environment serves a new release. They are those of the project, so a
	// preview or another environment must not change them.
	Settings func(ctx context.Context, project string, file map[string]string) error

	wg sync.WaitGroup
}

// Target says where a successful build is deployed. The zero value is the
// default of a ZIP upload: the project's main environment.
type Target struct {
	Alias string            // alias name; empty means the environment named by Env
	Kind  catalog.AliasKind // catalog.AliasEnv when empty
	TTL   time.Duration     // previews only
	Env   string            // environment whose variables apply; empty means TargetEnvironment
	// Notify, when set, receives the progress of the run (commit statuses). The
	// description is short and never contains secret values.
	Notify func(state NotifyState, description string)
}

// NotifyState is the progress of a run.
type NotifyState string

const (
	NotifyPending NotifyState = "pending"
	NotifySuccess NotifyState = "success"
	NotifyFailure NotifyState = "failure"
)

func (t Target) notify(state NotifyState, description string) {
	if t.Notify != nil {
		t.Notify(state, description)
	}
}

// Start processes archive for repository without blocking the caller. The
// request context is deliberately not used: the work outlives the HTTP request.
func (r *Runner) Start(repository *models.Repository, archive []byte) {
	src, err := change.NewZipSource(bytes.NewReader(archive))
	r.StartSource(repository, src, err, Target{})
}

// StartSource is Start for any source (a git commit) and an explicit target.
// srcErr lets callers pass a constructor error through, so the failure is
// recorded in the ingest status like every other.
func (r *Runner) StartSource(repository *models.Repository, src change.Source, srcErr error, target Target) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.run(repository, src, srcErr, target)
	}()
}

// Wait blocks until all started runs have finished (graceful shutdown, tests).
func (r *Runner) Wait() { r.wg.Wait() }

func (r *Runner) run(repository *models.Repository, src change.Source, srcErr error, target Target) {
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
	target.notify(NotifyPending, "Building")
	fail := func(description string) {
		set(StatusFailed)
		target.notify(NotifyFailure, description)
	}

	if srcErr != nil {
		log.Printf("ingest %s: %v", repository.ID, srcErr)
		fail("The source could not be read")
		return
	}
	out, err := r.Processor.Process(ctx, ProjectCRN(repository.ID), repository.Name, src)
	for _, d := range out.Diagnostics {
		log.Printf("ingest %s: %s", repository.ID, d)
	}
	if err != nil {
		if errors.Is(err, pipeline.ErrInvalid) {
			fail(firstError(out.Diagnostics))
			return
		}
		log.Printf("ingest %s: pipeline failed: %v", repository.ID, err)
		fail("The build failed")
		return
	}
	log.Printf("ingest %s: change %s built %d function(s)", repository.ID, out.Change.ID, len(out.Functions))

	if r.Catalog != nil {
		if err := r.publish(ctx, repository, out, target); err != nil {
			log.Printf("ingest %s: publishing: %v", repository.ID, err)
			if errors.Is(err, ErrEnvironment) {
				fail(err.Error()) // names only, never values
			} else {
				fail("The deployment failed")
			}
			return
		}
	}
	set(StatusReady)
	target.notify(NotifySuccess, fmt.Sprintf("Deployed %d function(s)", len(out.Functions)))
}

// firstError picks the diagnostic worth showing in a one-line status.
func firstError(diags []string) string {
	for _, d := range diags {
		if strings.Contains(d, ": error [") {
			return d
		}
	}
	return "The project is invalid"
}

func (r *Runner) publish(ctx context.Context, repository *models.Repository, out pipeline.Outcome, target Target) error {
	project := ProjectCRN(repository.ID)
	builds := make([]catalog.Build, len(out.Functions))
	for i, f := range out.Functions {
		builds[i] = catalog.Build{Spec: f.Spec, Image: f.Image, Digest: f.Digest, ContentHash: f.ContentHash}
	}

	env := target.Env
	if env == "" {
		env = TargetEnvironment(out.Config)
	}
	alias, kind := target.Alias, target.Kind
	if alias == "" {
		alias = env
	}
	if kind == "" {
		kind = catalog.AliasEnv
	}
	// Secrets live under the project id, which the API knows when it writes them (cactus env).
	manifests := Manifests(repository.ID.String(), out.Config)
	if m, ok := manifests[env]; ok && alias != env {
		manifests[alias] = m // tags and previews run with the variables of the environment they derive from
	}
	rawEnv, err := EncodeManifests(manifests)
	if err != nil {
		return err
	}
	rel, err := r.Catalog.Publish(ctx, project, out.Change.ID, builds, catalog.WithEnv(rawEnv))
	if err != nil {
		return err
	}
	// The release is immutable and harmless; the alias only moves when every
	// variable of its environment can actually be resolved.
	if err := CheckEnvironment(ctx, r.Secrets, manifests, alias); err != nil {
		return err
	}
	if _, err := r.Catalog.MoveAlias(ctx, project, alias, kind, rel.ID, target.TTL); err != nil {
		return err
	}
	log.Printf("ingest %s: release %s now served by %s %q", repository.ID, rel.ID, kind, alias)
	if r.Settings != nil && kind == catalog.AliasEnv && alias == TargetEnvironment(out.Config) {
		file := map[string]string{}
		if out.Config != nil {
			file = out.Config.SettingValues()
		}
		if err := r.Settings(ctx, repository.ID.String(), file); err != nil {
			return fmt.Errorf("settings of cactus.yaml: %w", err)
		}
	}
	if r.Live != nil && kind == catalog.AliasEnv {
		if err := r.Live(ctx, project, alias); err != nil { // the release serves anyway, only colder
			log.Printf("ingest %s: warming %q: %v", repository.ID, alias, err)
		}
	}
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
