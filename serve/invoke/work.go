package invoke

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/trigger"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

// Work is an attempt at a Run. Whoever created the Run was checked then, and what a
// project declares about its own functions needs no permission: so nobody is asked
// again here, but what the environment serves now decides whether there is work at all.
type Work struct {
	Run endpoint.Run
	// Kind is what started it: a cron trigger, a queue, or else its name.
	Kind     string
	Function string // unless it is a queue that says so
	Trigger  string // the id of the cron trigger
}

// Schedule is a cron trigger that an environment serves.
type Schedule struct {
	ID                 string
	Target             endpoint.Target
	Schedule, Timezone string
}

// scheduleID names a cron trigger. It is another one when its function, schedule or
// time zone changes, and the same after a deploy that changes something else.
func scheduleID(project crn.CRN, alias string, t endpoint.Target, b lookup.Binding) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{project.ID.String(), alias, t.Spec.Name, b.Params["schedule"], b.Params["timezone"]}, "\x00")))
	return hex.EncodeToString(sum[:16])
}

func schedules(project crn.CRN, alias string, t endpoint.Target) []Schedule {
	var out []Schedule
	for _, b := range t.Spec.Entries {
		if b.Kind == trigger.Cron {
			out = append(out, Schedule{ID: scheduleID(project, alias, t, b), Target: t, Schedule: b.Params["schedule"], Timezone: b.Params["timezone"]})
		}
	}
	return out
}

// Schedules returns the cron triggers of what an environment serves now.
func (i *Invoker) Schedules(ctx context.Context, project crn.CRN, environment string) ([]Schedule, error) {
	alias, table, err := i.serves(ctx, project.ID.String(), environment)
	if err != nil || alias.Kind != catalog.AliasEnv {
		return nil, err
	}
	var out []Schedule
	for _, t := range table.Targets() {
		out = append(out, schedules(project, environment, t)...)
	}
	return out, nil
}

// Worker finds the function that a queue or a name means in an environment now.
// ErrNoFunction says that there is none, or that it cannot work without a request.
func (i *Invoker) Worker(ctx context.Context, project, environment, queue, function string) (*endpoint.Target, error) {
	alias, table, err := i.serves(ctx, project, environment)
	if err != nil {
		return nil, err
	}
	t := worker(table, queue, function)
	if t == nil || alias.Kind != catalog.AliasEnv || trigger.NeedsRequest(t.Spec) {
		return nil, ErrNoFunction
	}
	return t, nil
}

func worker(table *endpoint.Table, queue, function string) *endpoint.Target {
	if queue == "" {
		return table.Target(function)
	}
	for _, t := range table.Targets() {
		for _, b := range t.Spec.Entries {
			if b.Kind == trigger.Queue && b.Params["name"] == queue {
				return &t
			}
		}
	}
	return nil
}

// findWork is find for a Run.
func (i *Invoker) findWork(alias catalog.Alias, release catalog.Release, table *endpoint.Table, req *Request, o *telemetry.Observation) (found, *Response) {
	no := func(code, msg string) (found, *Response) {
		r := fail(404, code, msg)
		return found{}, &r
	}
	w := req.Work
	if alias.Kind != catalog.AliasEnv {
		return no("not_an_environment", "only environments run queued work")
	}
	t := worker(table, w.Run.Queue, w.Function)
	if t == nil {
		return no("function_gone", "the environment does not serve this function any more")
	}
	if w.Kind == endpoint.EntryCron {
		still := false
		for _, s := range schedules(req.Project, req.Alias, *t) {
			still = still || s.ID == w.Trigger
		}
		if !still {
			return no("function_gone", "the function does not have this schedule any more")
		}
	}
	if trigger.NeedsRequest(t.Spec) {
		return no("needs_request", "the function does not work without a request any more")
	}
	if o != nil {
		o.Release, o.Function, o.Version = release.ID, t.Spec.Name, t.Version
	}
	if len(req.Event.Payload) == 0 {
		req.Event.Payload = json.RawMessage("{}")
	}
	run := w.Run
	req.Event.Run = &run
	return found{release: release.ID, target: *t, trigger: w.Kind}, nil
}
