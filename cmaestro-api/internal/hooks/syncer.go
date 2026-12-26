package hooks

import (
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cactus/source/projectsync"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/google/uuid"
)

// Fetcher downloads the archive of a commit.
type Fetcher interface {
	Fetch(ctx context.Context, repo projectsync.Repo, sha, token string) (io.ReadCloser, error)
}

// Starter runs builds (ingest.Runner).
type Starter interface {
	StartSource(repository *models.Repository, src change.Source, srcErr error, target ingest.Target) uuid.UUID
	// Reject records a deployment that cannot start.
	Reject(project uuid.UUID, target ingest.Target, reason string, diagnostics []string)
}

// Retirer removes aliases (catalog.Catalog).
type Retirer interface {
	Retire(ctx context.Context, project crn.CRN, name string, kind catalog.AliasKind) error
}

// Reporter posts commit statuses.
type Reporter interface {
	Report(ctx context.Context, repo projectsync.Repo, sha, token string, st projectsync.Status) error
}

// ProjectGetter loads a project.
type ProjectGetter interface {
	Get(ctx context.Context, id uuid.UUID) (*models.Repository, error)
}

// TokenPath is where a project's repository access token lives in the default
// connector. Public repositories need none.
func TokenPath(project uuid.UUID) envconn.Ref {
	return envconn.Ref{Connector: envconn.DefaultConnector, Path: project.String() + "/sync/token", Key: "value"}
}

// Syncer is the Sink that turns verified events into builds: it fetches the
// commit, reads cactus.yaml from it, lets the ref policy decide, and starts the
// build with the matching target.
type Syncer struct {
	Projects ProjectGetter
	Secrets  envconn.Registry
	Fetchers map[string]Fetcher // by provider
	Runner   Starter
	// Retirer tears previews down when their pull request closes.
	Retirer Retirer
	// Reporters post commit statuses, by provider. Optional.
	Reporters map[string]Reporter
	// PublicURL is the base URL of this API, linked from statuses. Optional.
	PublicURL string
}

// Handle implements Sink.
func (s *Syncer) Handle(ctx context.Context, b *models.ProjectBinding, ev projectsync.RefEvent) error {
	if ev.Action == projectsync.Deleted {
		return s.retire(ctx, b, ev)
	}
	fetcher, ok := s.Fetchers[ev.Repo.Provider]
	if !ok {
		return fmt.Errorf("no fetcher for provider %q", ev.Repo.Provider)
	}
	repository, err := s.Projects.Get(ctx, b.RepositoryID)
	if err != nil {
		return fmt.Errorf("loading project: %w", err)
	}
	token, err := s.token(ctx, b.RepositoryID)
	if err != nil {
		return err
	}
	rc, err := fetcher.Fetch(ctx, ev.Repo, ev.SHA, token)
	if err != nil {
		return err // transient or misconfigured access: let the provider retry
	}
	defer rc.Close()
	src, err := change.NewGitSource(rc, refName(ev), ev.SHA)
	if err != nil {
		log.Printf("projectsync: project %s: %v", b.RepositoryID, err)
		return nil // a bad archive will not improve by retrying
	}
	fsys, _, err := src.Snapshot(ctx)
	if err != nil {
		return err
	}
	// What the record of the deployment says, whatever becomes of it.
	from := ingest.Target{Source: deployments.Git, Ref: refName(ev), Commit: ev.SHA, By: "a push to " + ev.Repo.Provider}
	cfg, diags, err := projectconfig.Load(fsys, ".")
	if err != nil {
		s.Runner.Reject(b.RepositoryID, from, "cactus.yaml cannot be read: "+err.Error(), nil)
		log.Printf("projectsync: project %s: cactus.yaml at %s: %v", b.RepositoryID, short(ev.SHA), err)
		return nil
	}
	var problems []string
	for _, d := range diags {
		problems = append(problems, fmt.Sprintf("%s: %s [%s] %s", d.File, d.Severity, d.Code, d.Message))
	}
	for i, d := range diags {
		if d.Severity == "error" {
			s.Runner.Reject(b.RepositoryID, from, problems[i], problems)
			log.Printf("projectsync: project %s: %s: %s [%s] %s", b.RepositoryID, d.File, d.Severity, d.Code, d.Message)
			return nil // the pipeline would reject it; do not build
		}
	}

	d := projectsync.PolicyFrom(repository.Name, cfg).Decide(ev)
	var target ingest.Target
	switch d.Kind {
	case projectsync.Deploy:
		target = ingest.Target{Env: d.Environment}
	case projectsync.Release:
		target = ingest.Target{Alias: d.Version, Kind: catalog.AliasTag, Env: ingest.TargetEnvironment(cfg)}
	case projectsync.Preview:
		target = ingest.Target{Alias: d.Preview, Kind: catalog.AliasPreview, TTL: d.TTL, Env: d.Environment}
	default:
		log.Printf("projectsync: project %s: %s %q ignored: %s", b.RepositoryID, ev.Kind, ev.Name, d.Reason)
		return nil
	}
	target.Source, target.Ref, target.Commit, target.By = from.Source, from.Ref, from.Commit, from.By
	target.Notify = s.notifier(b.RepositoryID, ev, token, orDefault(target.Alias, target.Env))
	log.Printf("projectsync: project %s: %s %q at %s -> %s %q", b.RepositoryID, ev.Kind, ev.Name, short(ev.SHA), d.Kind, orDefault(target.Alias, target.Env))
	s.Runner.StartSource(repository, src, nil, target)
	return nil
}

// notifier returns the function that posts the progress of one run as commit statuses.
func (s *Syncer) notifier(project uuid.UUID, ev projectsync.RefEvent, token, alias string) func(ingest.NotifyState, string) {
	rep, ok := s.Reporters[ev.Repo.Provider]
	if !ok || token == "" {
		return nil
	}
	link := ""
	if s.PublicURL != "" {
		link = fmt.Sprintf("%s/api/v1/repositories/%s", strings.TrimRight(s.PublicURL, "/"), project)
	}
	state := map[ingest.NotifyState]projectsync.State{
		ingest.NotifyPending: projectsync.StatePending,
		ingest.NotifySuccess: projectsync.StateSuccess,
		ingest.NotifyFailure: projectsync.StateFailure,
	}
	return func(st ingest.NotifyState, description string) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := rep.Report(ctx, ev.Repo, ev.SHA, token, projectsync.Status{
			State: state[st], Context: "cactus/" + alias, Description: description, TargetURL: link,
		})
		if err != nil { // a status is a courtesy: never fail the deployment because of it
			log.Printf("projectsync: project %s: %v", project, err)
		}
	}
}

// retire handles deletions. A closed or merged pull request tears its preview
// down. Deleted branches and tags change nothing on purpose: tags are immutable
// releases, and an environment must never go away because a branch did (the
// default branch of a production environment can be deleted by mistake);
// environments are retired by an explicit action.
func (s *Syncer) retire(ctx context.Context, b *models.ProjectBinding, ev projectsync.RefEvent) error {
	if ev.Kind != projectsync.PullRequest || ev.PR == nil || s.Retirer == nil {
		log.Printf("projectsync: project %s: %s %q deleted: nothing to retire automatically", b.RepositoryID, ev.Kind, ev.Name)
		return nil
	}
	repository, err := s.Projects.Get(ctx, b.RepositoryID)
	if err != nil {
		return fmt.Errorf("loading project: %w", err)
	}
	id := projectsync.PreviewID(ev.Repo.Owner, repository.Name, ev.PR.Number)
	if err := s.Retirer.Retire(ctx, ingest.ProjectCRN(b.RepositoryID), id, catalog.AliasPreview); err != nil {
		return fmt.Errorf("tearing down preview %s: %w", id, err)
	}
	log.Printf("projectsync: project %s: preview %q torn down", b.RepositoryID, id)
	return nil
}

func (s *Syncer) token(ctx context.Context, project uuid.UUID) (string, error) {
	conn, err := s.Secrets.Get(envconn.DefaultConnector)
	if err != nil {
		return "", nil // no secret store configured: public repositories only
	}
	v, err := conn.Resolve(ctx, TokenPath(project))
	switch {
	case errors.Is(err, envconn.ErrNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("reading the repository token: %w", err)
	}
	return v.Data, nil
}

func refName(ev projectsync.RefEvent) string {
	switch ev.Kind {
	case projectsync.Branch:
		return "refs/heads/" + ev.Name
	case projectsync.Tag:
		return "refs/tags/" + ev.Name
	case projectsync.PullRequest:
		if ev.PR != nil {
			return fmt.Sprintf("refs/pull/%d/head", ev.PR.Number)
		}
	}
	return ev.Name
}

func orDefault(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
