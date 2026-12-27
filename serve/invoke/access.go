package invoke

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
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
	// Invocation, Trace and Debug are those of the pass of a calling function.
	Invocation, Trace string
	Debug             bool
	// Chain is that of the pass of a calling function, or of the Run.
	Chain pass.Chain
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
	if len(allowed) == 1 && allowed[endpoint.MethodWebSocket] {
		return fail(426, "upgrade_required", "this function takes WebSocket connections")
	}
	delete(allowed, endpoint.MethodWebSocket)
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

// serves returns what an environment, tag or preview serves now.
func (i *Invoker) serves(ctx context.Context, project, alias string) (catalog.Alias, *endpoint.Table, error) {
	uid, err := crn.ParseUUID(project)
	if err != nil {
		return catalog.Alias{}, nil, ErrNoFunction
	}
	a, release, err := i.Aliases.Lookup(ctx, projectCRN(uid), alias)
	switch {
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, catalog.ErrAliasExpired):
		return a, nil, ErrNoFunction
	case err != nil:
		return a, nil, err
	}
	table, err := i.table(ctx, release)
	return a, table, err
}

func projectCRN(id crn.UUID) crn.CRN {
	return crn.CRN{Service: crn.ServiceProject, Type: crn.TypeProject, ID: id}
}

// target returns the function that an identity names.
func (i *Invoker) target(ctx context.Context, id access.Resource) (catalog.Alias, *endpoint.Target, error) {
	alias, table, err := i.serves(ctx, id.Project, id.Environment)
	if err != nil {
		return alias, nil, err
	}
	if t := table.Target(id.Function); t != nil {
		return alias, t, nil
	}
	return alias, nil, ErrNoFunction
}

// Served is a function that an environment serves.
type Served struct {
	Target endpoint.Target
	Routes []string // "GET /orders/{id}", relative to the environment
	// Callable is whether the subject it was listed for may call it.
	Callable bool
}

// Functions lists what an environment serves. It does not hide anything: the
// caller of this method decides what s may see.
func (i *Invoker) Functions(ctx context.Context, project, alias string, s access.Subject) ([]Served, error) {
	a, table, err := i.serves(ctx, project, alias)
	if err != nil {
		return nil, err
	}
	routes := map[string][]string{}
	for _, r := range table.Routes() {
		routes[r.Target.Spec.Name] = append(routes[r.Target.Spec.Name], r.Method+" "+r.Pattern)
	}
	var out []Served
	for _, t := range table.Targets() {
		d, err := i.mayCall(ctx, a, t, access.Resource{Project: project, Environment: alias, Function: t.Spec.Name}, s)
		if err != nil {
			return nil, err
		}
		found := append([]string{}, routes[t.Spec.Name]...)
		slices.Sort(found)
		out = append(out, Served{Target: t, Routes: found, Callable: d.Allowed})
	}
	slices.SortFunc(out, func(a, b Served) int { return strings.Compare(a.Target.Spec.Name, b.Target.Spec.Name) })
	return out, nil
}

// MayCall tells whether s may call a function, without calling it.
func (i *Invoker) MayCall(ctx context.Context, target access.Resource, s access.Subject) (access.Decision, error) {
	alias, t, err := i.target(ctx, target)
	if err != nil {
		return access.Decision{}, err
	}
	return i.mayCall(ctx, alias, *t, target, s)
}

func (i *Invoker) mayCall(ctx context.Context, alias catalog.Alias, t endpoint.Target, on access.Resource, s access.Subject) (access.Decision, error) {
	uid, err := crn.ParseUUID(on.Project)
	if err != nil {
		return access.Decision{}, ErrNoFunction
	}
	return i.decide(ctx, Request{Project: projectCRN(uid), Alias: on.Environment, Caller: Caller{Subject: s}}, alias, t)
}

// Identity returns what a function may do now, from the release that its
// environment serves and the limit of its project.
func (i *Invoker) Identity(ctx context.Context, id access.Resource) (*access.Function, error) {
	alias, spec, err := i.target(ctx, id)
	if err != nil {
		return nil, err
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
