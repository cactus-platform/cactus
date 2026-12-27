package ingest

import (
	"bytes"
	"cmaestro-api/internal/deployments"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

// Statuses reported while a repository revision is processed.
const (
	StatusBuilding models.IngestStatus = "building"
	StatusReady    models.IngestStatus = "ready"
	StatusFailed   models.IngestStatus = "failed"
)

// Processor is implemented by pipeline.Pipeline.
type Processor interface {
	Process(ctx context.Context, project crn.CRN, name string, src change.Source, opts ...pipeline.Option) (pipeline.Outcome, error)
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
	// Records keeps every attempt. Without it, there is no history and nothing to
	// roll back to.
	Records deployments.Store

	wg    sync.WaitGroup
	locks sync.Map // *sync.Mutex by project and alias, for moving the alias
}

// Target says where a successful build is deployed. The zero value is the
// default of a ZIP upload: the project's main environment.
type Target struct {
	Alias string            // alias name; empty means the environment named by Env
	Kind  catalog.AliasKind // catalog.AliasEnv when empty
	TTL   time.Duration     // previews only
	Env   string            // environment whose variables apply; empty means TargetEnvironment

	// Where it comes from, for the record of the deployment.
	Source deployments.Source // deployments.Upload when empty
	Ref    string
	Commit string
	Dirty  bool // the directory had changes that are not in Commit
	By     string
	// Rebuild builds every image again, also of functions that did not change.
	Rebuild bool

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
// It returns the id of the deployment, uuid.Nil when it could not be recorded.
func (r *Runner) Start(repository *models.Repository, archive []byte, target Target) uuid.UUID {
	src, err := change.NewZipSource(bytes.NewReader(archive))
	return r.StartSource(repository, src, err, target)
}

// StartSource is Start for any source (a git commit) and an explicit target.
// srcErr lets callers pass a constructor error through, so the failure is
// recorded in the ingest status like every other.
func (r *Runner) StartSource(repository *models.Repository, src change.Source, srcErr error, target Target) uuid.UUID {
	rec := r.record(repository.ID, target)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.run(repository, src, srcErr, target, rec)
	}()
	return rec.ID
}

// Reject records a deployment that cannot even start, such as a push whose
// cactus.yaml is invalid.
func (r *Runner) Reject(project uuid.UUID, target Target, reason string, diagnostics []string) {
	rec := r.record(project, target)
	rec.Diagnostics = diagnostics
	r.finish(rec, deployments.Failed, reason)
}

// Wait blocks until all started runs have finished (graceful shutdown, tests).
func (r *Runner) Wait() { r.wg.Wait() }

// record creates the record of a deployment. Without a store, or when it fails,
// the deployment goes on with a record that has no id and is not kept.
func (r *Runner) record(project uuid.UUID, target Target) *deployments.Deployment {
	rec := &deployments.Deployment{
		ProjectID: project, Source: target.Source, Ref: target.Ref, Commit: target.Commit, Dirty: target.Dirty, By: target.By,
		Alias: target.Alias, Kind: string(target.Kind), Status: deployments.Building, StartedAt: time.Now(),
	}
	if rec.Source == "" {
		rec.Source = deployments.Upload
	}
	if rec.Kind == "" {
		rec.Kind = string(catalog.AliasEnv)
	}
	if rec.Alias == "" {
		rec.Alias = target.Env // known now, unless cactus.yaml decides
	}
	if r.Records == nil {
		return rec
	}
	ctx, cancel := context.WithTimeout(context.Background(), noteTime)
	defer cancel()
	rec.ID = uuid.New()
	if err := r.Records.Create(ctx, rec); err != nil {
		log.Printf("ingest %s: recording the deployment: %v", project, err)
		rec.ID = uuid.Nil
	}
	return rec
}

// noteTime is for writing down how a run goes, which must work after the run
// itself ran out of time.
const noteTime = 10 * time.Second

func (r *Runner) keep(rec *deployments.Deployment) {
	if r.Records == nil || rec.ID == uuid.Nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), noteTime)
	defer cancel()
	if err := r.Records.Save(ctx, rec); err != nil {
		log.Printf("ingest %s: recording deployment %s: %v", rec.ProjectID, rec.ID, err)
	}
}

const maxReason = 1000

func (r *Runner) finish(rec *deployments.Deployment, status deployments.Status, reason string) {
	now := time.Now()
	if len(reason) > maxReason {
		reason = strings.ToValidUTF8(reason[:maxReason], "") + "..."
	}
	rec.Status, rec.Reason, rec.FinishedAt = status, reason, &now
	r.keep(rec)
}

// lock keeps others from moving an alias, until the returned function is called.
func (r *Runner) lock(project uuid.UUID, alias string) (unlock func()) {
	m, _ := r.locks.LoadOrStore(project.String()+"/"+alias, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}

func (r *Runner) run(repository *models.Repository, src change.Source, srcErr error, target Target, rec *deployments.Deployment) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	set := func(s models.IngestStatus) {
		note, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTime)
		defer cancel()
		if err := r.Status.Update(note, repository, s); err != nil {
			log.Printf("ingest %s: updating status to %s: %v", repository.ID, s, err)
		}
	}
	set(StatusBuilding)
	target.notify(NotifyPending, "Building")
	// fail ends the run. The description goes to the Git provider, and the reason
	// to those who may see the deployment.
	fail := func(description, reason string) {
		if ctx.Err() != nil {
			reason = fmt.Sprintf("It took more than %s", timeout)
		}
		r.finish(rec, deployments.Failed, reason)
		set(StatusFailed)
		target.notify(NotifyFailure, description)
	}

	if srcErr != nil {
		log.Printf("ingest %s: %v", repository.ID, srcErr)
		fail("The source could not be read", "The source could not be read: "+srcErr.Error())
		return
	}
	if problem := r.aim(ctx, src, target, rec); problem != "" {
		fail(problem, problem)
		return
	}
	var opts []pipeline.Option
	if target.Rebuild {
		opts = append(opts, pipeline.Rebuild())
	}
	out, err := r.Processor.Process(ctx, ProjectCRN(repository.ID), repository.Name, src, opts...)
	rec.Diagnostics = out.Diagnostics
	for _, d := range out.Diagnostics {
		log.Printf("ingest %s: %s", repository.ID, d)
	}
	if err != nil {
		if errors.Is(err, pipeline.ErrInvalid) {
			fail(firstError(out.Diagnostics), firstError(out.Diagnostics))
			return
		}
		log.Printf("ingest %s: pipeline failed: %v", repository.ID, err)
		var build *imagebuild.Error
		if errors.As(err, &build) {
			rec.Output = build.Output
		}
		reason := err.Error()
		if errors.Is(err, pipeline.ErrPlatform) {
			reason = platformReason
		}
		fail("The build failed", reason)
		return
	}
	log.Printf("ingest %s: change %s built %d function(s)", repository.ID, out.Change.ID, len(out.Functions))

	if r.Catalog != nil {
		if err := r.publish(ctx, repository, out, target, rec); err != nil {
			log.Printf("ingest %s: publishing: %v", repository.ID, err)
			switch {
			case errors.Is(err, ErrEnvironment):
				fail(err.Error(), err.Error()) // names only, never values
			case errors.Is(err, catalog.ErrTagImmutable), errors.Is(err, catalog.ErrInvalidAlias):
				fail("The deployment failed", err.Error())
			default:
				fail("The deployment failed", platformReason)
			}
			return
		}
	}
	r.finish(rec, deployments.Ready, "")
	set(StatusReady)
	target.notify(NotifySuccess, fmt.Sprintf("Deployed %d function(s)", len(out.Functions)))
}

// platformReason stands for errors that can hold addresses of the platform.
const platformReason = "The platform could not finish it: an administrator finds the cause in the log of the API"

// aim finds out what the run deploys to before it builds, so that the record says
// it. It returns what is wrong with the target, if anything. Problems of
// cactus.yaml itself are left to the pipeline, which reports them all.
func (r *Runner) aim(ctx context.Context, src change.Source, target Target, rec *deployments.Deployment) string {
	fsys, _, err := src.Snapshot(ctx)
	if err != nil {
		return ""
	}
	cfg, _, err := projectconfig.Load(fsys, ".")
	if err != nil {
		return ""
	}
	if _, declared := cfg.Environments[target.Env]; rec.Source == deployments.Upload && target.Env != "" && !declared {
		return fmt.Sprintf("cactus.yaml declares no environment %q", target.Env)
	}
	if rec.Alias == "" {
		rec.Alias = TargetEnvironment(cfg)
		r.keep(rec)
	}
	return ""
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

func (r *Runner) publish(ctx context.Context, repository *models.Repository, out pipeline.Outcome, target Target, rec *deployments.Deployment) error {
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
	rec.Alias, rec.Kind, rec.Release = alias, string(kind), rel.ID.String()
	rec.Main, rec.Settings = TargetEnvironment(out.Config), map[string]string{}
	if out.Config != nil {
		rec.Settings, rec.Stages = out.Config.SettingValues(), out.Config.Stages
	}
	defer r.lock(repository.ID, alias)()
	r.compare(ctx, project, out, rel, rec)
	return r.serve(ctx, rec, rel, target.TTL)
}

// compare notes which functions differ from what the alias serves until now. The
// others keep their version, and with it their warm instances.
func (r *Runner) compare(ctx context.Context, project crn.CRN, out pipeline.Outcome, rel catalog.Release, rec *deployments.Deployment) {
	before := map[crn.CRN]bool{}
	if c, ok := r.Catalog.(interface {
		Resolve(ctx context.Context, project crn.CRN, name string) (catalog.Release, error)
	}); ok {
		if old, err := c.Resolve(ctx, project, rec.Alias); err == nil { // else this is the first one
			for _, v := range old.Versions {
				before[v] = true
			}
		}
	}
	rec.Changed, rec.Unchanged = nil, nil
	for i, v := range rel.Versions { // in the order of the builds
		if name := out.Functions[i].Spec.Name; before[v] {
			rec.Unchanged = append(rec.Unchanged, name)
		} else {
			rec.Changed = append(rec.Changed, name)
		}
	}
}

// serve makes the alias of a deployment serve its release, with everything that
// depends on it. The caller holds the lock of the alias.
func (r *Runner) serve(ctx context.Context, rec *deployments.Deployment, rel catalog.Release, ttl time.Duration) error {
	project, kind := ProjectCRN(rec.ProjectID), catalog.AliasKind(rec.Kind)
	var manifests map[string]envconn.Manifest
	if len(rel.Env) > 0 {
		if err := json.Unmarshal(rel.Env, &manifests); err != nil {
			return fmt.Errorf("release %s: bad env manifest: %w", rel.ID, err)
		}
	}
	// The release is immutable and harmless; the alias only moves when every
	// variable of its environment can actually be resolved.
	if err := CheckEnvironment(ctx, r.Secrets, manifests, rec.Alias); err != nil {
		return err
	}
	if _, err := r.Catalog.MoveAlias(ctx, project, rec.Alias, kind, rel.ID, ttl); err != nil {
		return err
	}
	log.Printf("ingest %s: release %s now served by %s %q", rec.ProjectID, rel.ID, kind, rec.Alias)
	if r.Settings != nil && kind == catalog.AliasEnv && rec.Alias == rec.Main {
		if err := r.Settings(ctx, rec.ProjectID.String(), rec.Settings); err != nil {
			return fmt.Errorf("settings of cactus.yaml: %w", err)
		}
	}
	if r.Live != nil && kind == catalog.AliasEnv {
		if err := r.Live(ctx, project, rec.Alias); err != nil { // the release serves anyway, only colder
			log.Printf("ingest %s: warming %q: %v", rec.ProjectID, rec.Alias, err)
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
