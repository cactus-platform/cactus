package runs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/trigger"
	"github.com/cactus-platform/cactus/build/workflow"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/google/uuid"
)

// Environment is a place that serves functions, named by its project and its name.
type Environment struct {
	Project uuid.UUID
	Name    string
}

// Invoker is implemented by *invoke.Invoker.
type Invoker interface {
	Invoke(ctx context.Context, req invoke.Request) (invoke.Response, error)
	ReadSettings(ctx context.Context, project crn.CRN) func() (settings.Set, error)
	Schedules(ctx context.Context, project crn.CRN, environment string) ([]invoke.Schedule, error)
	Worker(ctx context.Context, project, environment, queue, function string) (*endpoint.Target, error)
}

// Service creates and executes Runs.
type Service struct {
	Scheduler Scheduler
	Invoker   Invoker
	// Environments lists every environment of the platform.
	Environments func(ctx context.Context) ([]Environment, error)
	Now          func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func projectCRN(id uuid.UUID) crn.CRN {
	return crn.CRN{Service: crn.ServiceProject, Type: crn.TypeProject, ID: crn.UUID(id)}
}

func destinations(list []lookup.Binding) []Destination {
	var out []Destination
	for _, d := range list {
		if d.Kind == trigger.Queue {
			out = append(out, Destination{Queue: d.Params["name"]})
		} else {
			out = append(out, Destination{Function: d.Params["name"]})
		}
	}
	return out
}

func policyOf(s lookup.Spec, kind string) Policy {
	return Policy{Retries: trigger.Retries(s, kind), OnSuccess: destinations(s.OnSuccess), OnError: destinations(s.OnError)}
}

// Order is a Run that someone asks for: of a queue, or of a function.
type Order struct {
	Environment Environment
	Queue       string
	Function    string
	Input       json.RawMessage
	Delay       time.Duration
	// By is the function that asks, zero for a person. Chain comes from its pass.
	By    access.Resource
	Chain pass.Chain
	// Kind is what asks, when the queue or the function does not say it.
	Kind string
	// Once, when set, names the order: another one of the same name changes nothing.
	Once string
}

// MaxDelay is how long a Run may wait before it begins.
const MaxDelay = 365 * 24 * time.Hour

func refuse(status int, code, format string, args ...any) error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// Create asks the scheduler for a Run, after checking that something can work on it.
// The caller has checked who asks.
func (s *Service) Create(ctx context.Context, o Order) (uuid.UUID, error) {
	var fields map[string]json.RawMessage
	switch {
	case !s.Scheduler.Installed():
		return uuid.Nil, ErrUnavailable
	case len(o.Input) > MaxData:
		return uuid.Nil, refuse(http.StatusRequestEntityTooLarge, "input_too_large", "the input of a run has at most %d bytes", MaxData)
	case len(o.Input) > 0 && json.Unmarshal(o.Input, &fields) != nil:
		return uuid.Nil, refuse(http.StatusBadRequest, "invalid_input", "the input of a run is a JSON object")
	case o.Delay < 0 || o.Delay > MaxDelay:
		return uuid.Nil, refuse(http.StatusBadRequest, "invalid_delay", "a delay is between 0 and %s", MaxDelay)
	}
	if fields == nil {
		o.Input = json.RawMessage("{}")
	}
	project := o.Environment.Project
	t, err := s.Invoker.Worker(ctx, project.String(), o.Environment.Name, o.Queue, o.Function)
	if errors.Is(err, invoke.ErrNoFunction) {
		if o.Queue != "" {
			return uuid.Nil, refuse(http.StatusNotFound, "queue_not_found", "no function of the environment %s takes the queue %q", o.Environment.Name, o.Queue)
		}
		return uuid.Nil, refuse(http.StatusNotFound, "function_not_found", "the environment %s has no function %q that works without a request", o.Environment.Name, o.Function)
	}
	if err != nil {
		return uuid.Nil, err
	}
	set, err := s.Invoker.ReadSettings(ctx, projectCRN(project))()
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	if o.Once != "" { // the scheduler keeps the first Run of an id
		id = uuid.NewSHA1(project, []byte(strings.Join([]string{o.Environment.Name, t.Spec.Name, o.Once}, "\x00")))
	}
	now := s.now()
	kind := cmp.Or(o.Kind, endpoint.EntryFunction)
	if o.Queue != "" {
		kind = endpoint.EntryQueue
	}
	r := New{
		ID: id, Project: project, Environment: o.Environment.Name, Queue: o.Queue, Input: o.Input, Policy: policyOf(t.Spec, kind),
		Creator: o.By.String(), Root: id, Kind: o.Kind, Since: now.Add(o.Delay), DueAt: now.Add(o.Delay), MaxTotal: set.Int(settings.RunsMaxTotal),
	}
	if o.Queue == "" {
		r.Function = t.Spec.Name
	}
	if o.By == (access.Resource{}) { // nobody's rights but its own
		r.Creator = access.Resource{Project: project.String(), Environment: o.Environment.Name, Function: t.Spec.Name}.String()
	}
	if root, err := uuid.Parse(o.Chain.Root); err == nil {
		since := time.Unix(o.Chain.Since, 0)
		r.Root, r.Depth, r.Since = root, o.Chain.Depth+1, since.Add(o.Delay)
		if most := set.Int(settings.RunsMaxDepth); r.Depth > most {
			return uuid.Nil, refuse(http.StatusConflict, "runs_max_depth", "more than %d runs led to one another (%s)", most, settings.RunsMaxDepth.Name)
		}
		if most := set.Duration(settings.RunsTimeout); now.Sub(since) > most {
			return uuid.Nil, refuse(http.StatusConflict, "runs_timeout", "the runs that led to this one took more than %s (%s)", most, settings.RunsTimeout.Name)
		}
	}
	return id, s.Scheduler.Create(ctx, r)
}

// Trigger is a cron trigger, as the scheduler reads it.
type Trigger struct {
	ID          string    `json:"id"`
	Project     uuid.UUID `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Schedule    string    `json:"schedule"`
	Timezone    string    `json:"timezone,omitempty"`
	Policy      Policy    `json:"policy"`
}

// Triggers lists every cron trigger that has to fire. Skipped are the projects that
// could not be read: their schedules must stay as they are.
func (s *Service) Triggers(ctx context.Context) (list []Trigger, skipped []uuid.UUID, err error) {
	envs, err := s.Environments(ctx)
	if err != nil {
		return nil, nil, err
	}
	list, skipped = []Trigger{}, []uuid.UUID{}
	for _, e := range envs {
		found, err := s.Invoker.Schedules(ctx, projectCRN(e.Project), e.Name)
		if errors.Is(err, invoke.ErrNoFunction) { // removed just now
			continue
		}
		if err != nil {
			log.Printf("runs: reading the triggers of %s/%s: %v", e.Project, e.Name, err)
			skipped = append(skipped, e.Project)
			continue
		}
		for _, c := range found {
			list = append(list, Trigger{
				ID: c.ID, Project: e.Project, Environment: e.Name, Function: c.Target.Spec.Name, Schedule: c.Schedule, Timezone: c.Timezone,
				Policy: policyOf(c.Target.Spec, trigger.Cron),
			})
		}
	}
	return list, skipped, nil
}

// Call is a Run that the scheduler wants executed.
type Call struct {
	Run         uuid.UUID       `json:"run"`
	Project     uuid.UUID       `json:"project"`
	Environment string          `json:"environment"`
	Kind        string          `json:"kind"`
	Function    string          `json:"function"`
	Queue       string          `json:"queue"`
	Trigger     string          `json:"trigger"`
	Creator     string          `json:"creator"`
	Input       json.RawMessage `json:"input"`
	Attempt     int             `json:"attempt"`
	ScheduledAt *time.Time      `json:"scheduled_at"`
	Root        uuid.UUID       `json:"root"`
	Depth       int             `json:"depth"`
	Since       time.Time       `json:"since"`
	// Release is set for a step: the one that its workflow began with.
	Release string `json:"release"`
	// Steps are what became of those that a workflow asked for so far.
	Steps []endpoint.PastStep `json:"steps"`
}

// How a call went, for the scheduler.
const (
	Done   = "done"
	Failed = "failed" // the function failed; it can be tried again
	Busy   = "busy"   // nothing ran: it is not an attempt
	Never  = "never"  // it cannot work, whatever the number of attempts
	// Workflow means that nothing ran: the scheduler goes through the steps itself.
	Workflow = "workflow"
	// Suspended means that a workflow stopped until one of its steps is done.
	Suspended = "suspended"
)

// Limits hold for Runs that lead to one another.
type Limits struct {
	Depth   int           `json:"depth"`
	Total   int           `json:"total"`
	Timeout time.Duration `json:"timeout"`
	// These are of one workflow.
	WorkflowTimeout time.Duration `json:"workflow_timeout"`
	Steps           int           `json:"steps"`
}

// Outcome is the answer to a Call.
type Outcome struct {
	Outcome    string          `json:"outcome"`
	Function   string          `json:"function,omitempty"`
	Status     int             `json:"status,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *endpoint.Error `json:"error,omitempty"`
	Invocation string          `json:"invocation,omitempty"`
	Policy     *Policy         `json:"policy,omitempty"`
	Limits     *Limits         `json:"limits,omitempty"`
	// Workflow and Release are those of a workflow that begins.
	Workflow *lookup.Workflow `json:"workflow,omitempty"`
	Release  string           `json:"release,omitempty"`
	// Steps are those that a workflow asks for now.
	Steps []endpoint.NewStep `json:"steps,omitempty"`
}

// Execute runs the function of a Run, if the environment still serves it.
func (s *Service) Execute(ctx context.Context, c Call) Outcome {
	project := projectCRN(c.Project)
	req := invoke.Request{
		Project: project, Alias: c.Environment, Settings: s.Invoker.ReadSettings(ctx, project),
		Work:  &invoke.Work{Kind: c.Kind, Function: c.Function, Trigger: c.Trigger, Run: endpoint.Run{ID: c.Run.String(), Attempt: c.Attempt, Queue: c.Queue}, Steps: c.Steps},
		Event: endpoint.Event{ID: crn.NewUUID().String(), Payload: c.Input},
		Caller: invoke.Caller{
			Subject: access.Subject{Function: &access.Function{ID: creator(c.Creator)}},
			Chain:   pass.Chain{Root: c.Root.String(), Depth: c.Depth, Since: c.Since.Unix()},
		},
	}
	if c.Release != "" {
		id, err := crn.Parse(c.Release)
		if err != nil {
			return Outcome{Outcome: Never, Status: http.StatusNotFound, Error: &endpoint.Error{Code: "function_gone", Message: "the release of the workflow cannot be read"}}
		}
		req.Work.Release = id
	}
	if c.ScheduledAt != nil {
		req.Work.Run.ScheduledAt = c.ScheduledAt.UTC().Format(time.RFC3339)
	}
	resp, err := s.Invoker.Invoke(ctx, req)
	out := outcome(resp, err)
	out.Invocation = req.Event.ID
	if resp.Refused {
		out.Invocation = "" // there is nothing to find under it
	}
	if t := resp.Target; t != nil {
		p := policyOf(t.Spec, c.Kind)
		out.Function, out.Policy = t.Spec.Name, &p
		if t.Spec.Workflow != nil {
			out.Workflow, out.Release = plan(*t.Spec.Workflow), resp.Release.String()
		}
		if t.Spec.Graph() {
			out.Outcome, out.Invocation = Workflow, ""
		}
	}
	if set, err := req.Settings(); err == nil {
		out.Limits = &Limits{Depth: set.Int(settings.RunsMaxDepth), Total: set.Int(settings.RunsMaxTotal), Timeout: set.Duration(settings.RunsTimeout),
			WorkflowTimeout: set.Duration(settings.WorkflowTimeout), Steps: set.Int(settings.WorkflowMaxSteps)}
	}
	return out
}

// plan is a workflow as the scheduler reads it: it knows no days.
func plan(w lookup.Workflow) *lookup.Workflow {
	w.Steps = slices.Clone(w.Steps)
	for i, s := range w.Steps {
		if s.WaitFor == nil || s.WaitFor.Timeout == "" {
			continue
		}
		if d, err := workflow.Duration(s.WaitFor.Timeout); err == nil { // checked when it was deployed
			w.Steps[i].WaitFor = &lookup.WaitFor{Event: s.WaitFor.Event, Timeout: d.String()}
		}
	}
	return &w
}

// Start begins the Run that a request asked for, and answers with the id of its Run.
func (s *Service) Start(ctx context.Context, w invoke.Start) invoke.Response {
	no := func(status int, code, message string) invoke.Response {
		return invoke.Response{Result: endpoint.Result{Status: status, Error: &endpoint.Error{Code: code, Message: message}}}
	}
	o := Order{Environment: Environment{Project: uuid.UUID(w.Project.ID), Name: w.Environment}, Function: w.Function, Input: w.Input, Chain: w.Caller.Chain, Kind: w.Kind, Once: w.Delivery}
	if f := w.Caller.Subject.Function; f != nil {
		o.By = f.ID
	}
	id, err := s.Create(ctx, o)
	var refused *Error
	switch {
	case errors.As(err, &refused):
		return no(refused.Status, refused.Code, refused.Message)
	case err != nil:
		if !errors.Is(err, ErrUnavailable) || s.Scheduler.Installed() {
			log.Printf("runs: starting %s of %s/%s: %v", w.Function, o.Environment.Project, w.Environment, err)
		}
		return no(http.StatusServiceUnavailable, "scheduler_unavailable", "no scheduler answers, so nothing started")
	}
	body, err := json.Marshal(map[string]any{"run": id})
	if err != nil {
		return no(http.StatusInternalServerError, "internal_error", "internal error")
	}
	return invoke.Response{Result: endpoint.Result{Status: http.StatusAccepted, Payload: body}}
}

// Send gives an event to the Run of a workflow, which may wait for it now or later.
func (s *Service) Send(ctx context.Context, project, run uuid.UUID, event string, data json.RawMessage) error {
	switch {
	case !eventName.MatchString(event):
		return refuse(http.StatusBadRequest, "invalid_event", "the name of an event has letters, digits, _, - and ., 64 at most")
	case len(data) > MaxData:
		return refuse(http.StatusRequestEntityTooLarge, "input_too_large", "the data of an event has at most %d bytes", MaxData)
	case len(data) == 0:
		data = json.RawMessage("null")
	case !json.Valid(data):
		return refuse(http.StatusBadRequest, "invalid_input", "the data of an event is JSON")
	}
	return s.Scheduler.Send(ctx, project, run, event, data)
}

var eventName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func creator(s string) access.Resource {
	parts := strings.SplitN(s, "/", 3)
	if len(parts) != 3 {
		return access.Resource{}
	}
	return access.Resource{Project: parts[0], Environment: parts[1], Function: parts[2]}
}

func outcome(resp invoke.Response, err error) Outcome {
	res := resp.Result
	out := Outcome{Outcome: Done, Status: res.Status, Error: res.Error}
	if err != nil {
		log.Printf("runs: %v", err)
		return Outcome{Outcome: Failed, Status: 500, Error: &endpoint.Error{Code: "internal_error", Message: "internal error"}}
	}
	if out.Status == 0 {
		out.Status = http.StatusOK
	}
	switch {
	case out.Status == http.StatusTooManyRequests, out.Status == http.StatusServiceUnavailable, resp.Refused && out.Status >= 500:
		out.Outcome = Busy
	case resp.Refused:
		out.Outcome = Never
	case res.Error != nil || out.Status >= 400:
		out.Outcome = Failed
	}
	switch {
	case out.Outcome == Done && res.Suspended:
		out.Outcome, out.Steps = Suspended, res.Steps
		return out
	case out.Outcome == Failed && res.Final:
		out.Outcome = Never
	}
	if out.Outcome != Done {
		if out.Error == nil {
			out.Error = &endpoint.Error{Code: "function_status", Message: fmt.Sprintf("the function answered %d", out.Status)}
		}
		return out
	}
	out.Result = res.Payload
	if res.HTTP != nil && json.Valid(res.HTTP.Body) {
		out.Result = res.HTTP.Body
	}
	if len(out.Result) > MaxData {
		return Outcome{Outcome: Never, Status: out.Status, Error: &endpoint.Error{Code: "result_too_large", Message: fmt.Sprintf("the function worked, but the result of a run has at most %d bytes", MaxData)}}
	}
	return out
}
