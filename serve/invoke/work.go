package invoke

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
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
	// Release is set for a step of a workflow: that of the Run it belongs to, whatever
	// the environment serves by now.
	Release crn.CRN
	// Steps are what became of those that a workflow asked for so far.
	Steps []endpoint.PastStep
}

// Start is a Run that a request asks for: of a workflow, or for a webhook.
type Start struct {
	Project     crn.CRN
	Environment string
	Function    string
	Input       json.RawMessage
	Caller      Caller
	Kind        string // EntryWebhook, or empty
	// Delivery names what was sent. The same one starts a single Run.
	Delivery string
}

// start begins a workflow. Its input is what a function would get: the fields of the
// body or of the query, and the parameters of the path, which win.
func (i *Invoker) start(ctx context.Context, req Request, f found) Response {
	switch {
	case i.Start == nil:
		return fail(503, "scheduler_unavailable", "this Cactus does not run workflows")
	case f.alias != catalog.AliasEnv:
		return fail(409, "not_an_environment", "only environments run workflows, not tags or previews")
	}
	input := req.Event.Payload
	if req.Payload != nil {
		var err error
		if input, err = req.Payload(); err != nil {
			return fail(503, "unavailable", "the input cannot be loaded")
		}
	}
	fields := map[string]json.RawMessage{}
	if len(input) > 0 && json.Unmarshal(input, &fields) != nil {
		return fail(400, "invalid_json", "the input of a workflow is a JSON object")
	}
	if fields == nil { // null
		fields = map[string]json.RawMessage{}
	}
	for name, value := range f.params {
		fields[name], _ = json.Marshal(value)
	}
	input, err := json.Marshal(fields)
	if err != nil {
		return fail(400, "invalid_json", "the input of a workflow is a JSON object")
	}
	return i.Start(ctx, Start{Project: req.Project, Environment: req.Alias, Function: f.target.Spec.Name, Input: input, Caller: req.Caller})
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
func (i *Invoker) findWork(ctx context.Context, alias catalog.Alias, release catalog.Release, table *endpoint.Table, req *Request, o *telemetry.Observation) (found, *Response) {
	no := func(code, msg string) (found, *Response) {
		r := fail(404, code, msg)
		return found{}, &r
	}
	w := req.Work
	if alias.Kind != catalog.AliasEnv {
		return no("not_an_environment", "only environments run queued work")
	}
	if w.Release != (crn.CRN{}) && w.Release != release.ID {
		var err error
		if release, table, err = i.pinned(ctx, req.Project, w.Release); err != nil {
			log.Printf("invoke: the release %s of a workflow: %v", w.Release, err)
			if errors.Is(err, catalog.ErrNotFound) {
				return no("function_gone", "the release that the workflow began with does not exist any more")
			}
			r := fail(502, "unavailable", "release cannot be served")
			return found{}, &r
		}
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
	if t.Spec.Workflow != nil {
		if w.Kind == endpoint.EntryStep {
			return no("workflow_as_step", "a workflow cannot be a step of another one")
		}
		req.Event.Workflow = &endpoint.Replay{Steps: append([]endpoint.PastStep{}, w.Steps...)}
	}
	run := w.Run
	req.Event.Run = &run
	return found{release: release.ID, target: *t, trigger: w.Kind, alias: alias.Kind}, nil
}

// pinned returns a release of a project by its id.
func (i *Invoker) pinned(ctx context.Context, project, id crn.CRN) (catalog.Release, *endpoint.Table, error) {
	if i.Releases == nil {
		return catalog.Release{}, nil, errors.New("there is nowhere to find it")
	}
	r, err := i.Releases.Release(ctx, id)
	if err != nil {
		return r, nil, err
	}
	if r.Project.ID != project.ID {
		return r, nil, catalog.ErrNotFound
	}
	table, err := i.table(ctx, r)
	return r, table, err
}
