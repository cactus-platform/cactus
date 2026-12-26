package ingest

import (
	"cmaestro-api/internal/deployments"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/google/uuid"
)

// Conflict is why an environment cannot be switched now or like this. Its text is
// safe to show.
type Conflict struct{ Code, Message string }

func (c *Conflict) Error() string { return c.Message }

func conflict(code, format string, args ...any) error {
	return &Conflict{code, fmt.Sprintf(format, args...)}
}

// ErrNothing means that the environment, or a deployment of it, does not exist.
var ErrNothing = errors.New("there is no such environment or deployment")

// Switches is implemented by catalog.Catalog. It finds what an alias serves.
type Switches interface {
	Publisher
	Lookup(ctx context.Context, project crn.CRN, name string) (catalog.Alias, catalog.Release, error)
	Release(ctx context.Context, id crn.CRN) (catalog.Release, error)
}

func (r *Runner) switches() (Switches, error) {
	c, ok := r.Catalog.(Switches)
	if !ok || r.Records == nil {
		return nil, errors.New("ingest: deployments are not recorded")
	}
	return c, nil
}

// Live returns the deployment that an environment serves. It is
// deployments.ErrNotFound for one from before deployments were recorded.
func Live(ctx context.Context, records deployments.Store, project uuid.UUID, alias string, release crn.CRN) (*deployments.Deployment, error) {
	return deployments.Last(ctx, records, deployments.Query{Project: project, Alias: alias, Release: release.String()})
}

// Stages returns the order of the environments of a project. It comes from the
// last deployment of its main environment, like its settings. Until there is one,
// it comes from the last deployment of any environment, so that the first release
// can take the stages too. Tags and previews never count.
func Stages(ctx context.Context, records deployments.Store, project uuid.UUID) ([]string, error) {
	all := deployments.Query{Project: project, Kind: string(catalog.AliasEnv), Status: deployments.Ready}
	last, err := deployments.Last(ctx, records, all)
	if errors.Is(err, deployments.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	all.Alias = last.Main
	main, err := deployments.Last(ctx, records, all)
	if errors.Is(err, deployments.ErrNotFound) {
		return last.Stages, nil
	}
	if err != nil {
		return nil, err
	}
	return main.Stages, nil
}

// environment returns what an environment serves. Tags never change, and previews
// follow their pull request, so neither can be switched.
func environment(ctx context.Context, c Switches, project uuid.UUID, name string) (catalog.Alias, error) {
	alias, _, err := c.Lookup(ctx, ProjectCRN(project), name)
	if errors.Is(err, catalog.ErrNotFound) || errors.Is(err, catalog.ErrAliasExpired) {
		return alias, ErrNothing
	}
	if err == nil && alias.Kind != catalog.AliasEnv {
		return alias, conflict("not_an_environment", "%s is a %s, not an environment", name, alias.Kind)
	}
	return alias, err
}

// idle makes sure that no deployment is about to change alias, since it would undo
// what comes now. One whose target is not known yet counts too.
func (r *Runner) idle(ctx context.Context, project uuid.UUID, alias string) error {
	running, err := r.Records.Find(ctx, deployments.Query{Project: project, Status: deployments.Building})
	if err != nil {
		return err
	}
	for _, d := range running {
		if (d.Alias == alias || d.Alias == "") && d.State(time.Now()) == deployments.Building {
			return conflict("deployment_in_progress", "Deployment %d is still going to %s: wait for it", d.Number, alias)
		}
	}
	return nil
}

// Rollback makes an environment serve the release of an earlier deployment of it:
// the one with this id, or the last one with another release when id is uuid.Nil.
// It restores the code, the settings and the names of the variables, not the values
// of secrets.
func (r *Runner) Rollback(ctx context.Context, project uuid.UUID, name string, id uuid.UUID, by string) (*deployments.Deployment, error) {
	c, err := r.switches()
	if err != nil {
		return nil, err
	}
	defer r.lock(project, name)()
	now, err := environment(ctx, c, project, name)
	if err != nil {
		return nil, err
	}
	if err := r.idle(ctx, project, name); err != nil {
		return nil, err
	}
	var to *deployments.Deployment
	if id == uuid.Nil {
		to, err = deployments.Last(ctx, r.Records, deployments.Query{
			Project: project, Alias: name, Kind: string(catalog.AliasEnv), Status: deployments.Ready, NotRelease: now.Release.String(),
		})
		if errors.Is(err, deployments.ErrNotFound) {
			return nil, conflict("nothing_to_roll_back_to", "%s has no earlier deployment", name)
		}
	} else {
		to, err = r.Records.Get(ctx, project, id)
		if err == nil && (to.Alias != name || to.Kind != string(catalog.AliasEnv)) {
			return nil, conflict("other_environment", "Deployment %d was not to %s", to.Number, name)
		}
		if err == nil && to.Status != deployments.Ready {
			return nil, conflict("not_deployed", "Deployment %d did not succeed", to.Number)
		}
		if errors.Is(err, deployments.ErrNotFound) {
			return nil, ErrNothing
		}
	}
	if err != nil {
		return nil, err
	}
	if to.Release == now.Release.String() {
		return nil, conflict("already_live", "%s serves deployment %d already", name, to.Number)
	}
	return r.switchTo(ctx, c, to, name, deployments.Rollback, by)
}

// Promote makes the environment name serve what the stage before it, from, serves.
// expected is the deployment that the caller looked at.
func (r *Runner) Promote(ctx context.Context, project uuid.UUID, name, from string, expected uuid.UUID, by string) (*deployments.Deployment, error) {
	c, err := r.switches()
	if err != nil {
		return nil, err
	}
	stages, err := Stages(ctx, r.Records, project)
	if err != nil {
		return nil, err
	}
	if len(stages) == 0 {
		return nil, conflict("no_stages", "The project has no stages: declare them in cactus.yaml and deploy")
	}
	next := ""
	for i, s := range stages[:len(stages)-1] {
		if s == from {
			next = stages[i+1]
		}
	}
	if next == "" || next != name {
		return nil, conflict("not_the_next_stage", "%s is not the stage after %s", name, from)
	}

	defer r.lock(project, name)()
	source, err := environment(ctx, c, project, from)
	if err != nil {
		return nil, err
	}
	live, err := Live(ctx, r.Records, project, from, source.Release)
	if errors.Is(err, deployments.ErrNotFound) {
		return nil, conflict("not_recorded", "%s was deployed before Cactus recorded deployments: deploy it again first", from)
	}
	if err != nil {
		return nil, err
	}
	if live.ID != expected {
		return nil, conflict("source_changed", "%s serves deployment %d now: look at it first", from, live.Number)
	}
	if err := r.idle(ctx, project, name); err != nil {
		return nil, err
	}
	target, err := environment(ctx, c, project, name)
	if err != nil && !errors.Is(err, ErrNothing) { // the first promotion creates it
		return nil, err
	}
	if err == nil && target.Release == source.Release {
		return nil, conflict("already_live", "%s serves the same release as %s already", name, from)
	}
	return r.switchTo(ctx, c, live, name, deployments.Promotion, by)
}

// switchTo makes the environment name serve the release of from, as a deployment
// of its own. The caller holds the lock.
func (r *Runner) switchTo(ctx context.Context, c Switches, from *deployments.Deployment, name string, source deployments.Source, by string) (*deployments.Deployment, error) {
	id, err := crn.Parse(from.Release)
	if err != nil {
		return nil, err
	}
	// It must end as it began, even if the caller goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	rec := r.record(from.ProjectID, Target{Alias: name, Kind: catalog.AliasEnv, Source: source, Ref: from.Ref, Commit: from.Commit, Dirty: from.Dirty, By: by})
	if rec.ID == uuid.Nil {
		return nil, errors.New("ingest: the deployment cannot be recorded")
	}
	rec.From, rec.Release, rec.Settings, rec.Stages, rec.Main = &from.ID, from.Release, from.Settings, from.Stages, from.Main
	err = func() error {
		rel, err := c.Release(ctx, id)
		if err != nil {
			return err
		}
		return r.serve(ctx, rec, rel, 0)
	}()
	switch {
	case errors.Is(err, ErrEnvironment):
		r.finish(rec, deployments.Failed, err.Error())
		return rec, conflict("variables_missing", "%s", err.Error())
	case err != nil:
		r.finish(rec, deployments.Failed, platformReason)
		return rec, err
	}
	r.finish(rec, deployments.Ready, "")
	return rec, nil
}
