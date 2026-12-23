package invoke

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

// passGrace is how long a pass outlives the time limit of its call.
const passGrace = 5 * time.Second

// production is the environment whose rules also apply to tags.
const production = "prod"

// Caller is who makes a request. The zero value is nobody Cactus knows.
type Caller struct {
	Subject access.Subject
	// User refers to the person in the passes of the functions that are called.
	User string
}

// ErrNoFunction is returned by Identity when the function no longer exists.
var ErrNoFunction = errors.New("invoke: no such function")

func (i *Invoker) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

func notFound() Response { return fail(404, "route_not_found", "no such route") }

// wrongMethod answers a request without a route. It only mentions the methods of
// functions that the caller may call: a refusal must look like a missing route.
func (i *Invoker) wrongMethod(ctx context.Context, req Request, alias catalog.Alias, m endpoint.MatchResult) Response {
	allowed := map[string]bool{}
	for _, r := range m.Others {
		if d, err := i.decide(ctx, req, alias, r.Target); err == nil && d.Allowed {
			allowed[r.Method] = true
		}
	}
	if len(allowed) == 0 {
		return notFound()
	}
	r := fail(405, "method_not_allowed", "method not allowed")
	for _, method := range m.Allowed {
		if allowed[method] {
			r.Allowed = append(r.Allowed, method)
		}
	}
	return r
}

// decide tells whether the caller of req may call target.
func (i *Invoker) decide(ctx context.Context, req Request, alias catalog.Alias, target endpoint.Target) (access.Decision, error) {
	on := access.Resource{Project: req.Project.ID.String(), Environment: req.Alias, Function: target.Spec.Name}
	d, err := decision(req.Caller.Subject, on, target)
	if err != nil || !d.Allowed || alias.Kind != catalog.AliasTag {
		return d, err
	}
	// A tag never changes, so it would keep open what production has closed since.
	current, err := i.current(ctx, req.Project, target.Function)
	if err != nil || current == nil {
		return d, err
	}
	return decision(req.Caller.Subject, on, *current)
}

func decision(s access.Subject, on access.Resource, target endpoint.Target) (access.Decision, error) {
	v, err := access.ParseVisibility(target.Spec.Visibility)
	if err != nil {
		return access.Decision{}, fmt.Errorf("stored visibility: %w", err)
	}
	return access.Invoke(s, on, v), nil
}

// current is the version of a function that production serves, nil when it
// serves none.
func (i *Invoker) current(ctx context.Context, project, function crn.CRN) (*endpoint.Target, error) {
	_, release, err := i.Aliases.Lookup(ctx, project, production)
	if errors.Is(err, catalog.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	table, err := i.table(ctx, release)
	if err != nil {
		return nil, err
	}
	for _, t := range table.Targets() {
		if t.Function == function {
			return &t, nil
		}
	}
	return nil, nil
}

// Identity returns what a function may do now, from the release that its
// environment serves and the limit of its project.
func (i *Invoker) Identity(ctx context.Context, id access.Resource) (*access.Function, error) {
	uid, err := crn.ParseUUID(id.Project)
	if err != nil {
		return nil, ErrNoFunction
	}
	alias, release, err := i.Aliases.Lookup(ctx, crn.CRN{Service: crn.ServiceProject, Type: crn.TypeProject, ID: uid}, id.Environment)
	switch {
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, catalog.ErrAliasExpired):
		return nil, ErrNoFunction
	case err != nil:
		return nil, err
	}
	table, err := i.table(ctx, release)
	if err != nil {
		return nil, err
	}
	var spec *endpoint.Target
	for _, t := range table.Targets() {
		if t.Spec.Name == id.Function {
			spec = &t
			break
		}
	}
	if spec == nil {
		return nil, ErrNoFunction
	}
	f := &access.Function{ID: id, Unreviewed: alias.Kind != catalog.AliasEnv}
	own := access.InProject(id.Project)
	own.Environment = id.Environment
	for _, s := range spec.Spec.Scopes {
		g, err := access.ParseScope(s, own)
		if err != nil {
			return nil, fmt.Errorf("stored scope: %w", err)
		}
		f.Scopes = append(f.Scopes, g)
	}
	if i.Limit == nil {
		f.Limit = access.DefaultLimit(id.Project)
		return f, nil
	}
	f.Limit, err = i.Limit(ctx, id.Project)
	return f, err
}
