// Package runs shows queued work, and lets people start, cancel and restart it.
package runs

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/runs"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Handler serves /runs.
type Handler struct{ Runs *runs.Service }

// RegisterRoutes mounts the routes below /runs.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	gone := docs.Response{Description: "No such run"}
	docs.Register("GET", base+"/{project}", docs.RouteMeta{ID: "ListRuns", Summary: "List the runs of a project, the newest first, without their data",
		Query: []docs.Query{
			{Name: "environment", Description: "only of this environment"}, {Name: "function", Description: "only of this function"},
			{Name: "state", Description: "waiting, running, succeeded, failed or canceled"},
			{Name: "before", Description: "id of a run: only older ones"}, {Name: "limit", Description: "50 by default, 500 at most"},
		},
		Responses: map[string]docs.Response{"200": {Description: "Runs"}, "503": {Description: "No scheduler answers"}}})
	docs.Register("POST", base+"/{project}", docs.RouteMeta{ID: "StartRun", Summary: "Run a function now or later, without waiting for it",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{
			Type: "object", Required: []string{"environment", "function"},
			Properties: map[string]docs.Schema{"environment": {Type: "string"}, "function": {Type: "string"}, "input": {Type: "object"}, "delay": {Type: "string"}}}}}},
		Responses: map[string]docs.Response{"202": {Description: "The id of the run"}, "404": {Description: "No such function"}}})
	docs.Register("GET", base+"/{project}/{id}", docs.RouteMeta{ID: "GetRun", Summary: "Get a run with its input, result and attempts",
		Responses: map[string]docs.Response{"200": {Description: "The run"}, "404": gone}})
	docs.Register("POST", base+"/{project}/{id}/cancel", docs.RouteMeta{ID: "CancelRun", Summary: "Cancel a run; one that is running is stopped",
		Responses: map[string]docs.Response{"200": {Description: "Canceled, or about to be"}, "404": gone, "409": {Description: "It is over"}}})
	docs.Register("POST", base+"/{project}/{id}/restart", docs.RouteMeta{ID: "RestartRun", Summary: "Begin a run that is over again, with the same input",
		Responses: map[string]docs.Response{"202": {Description: "The id of the new run"}, "404": gone, "409": {Description: "It is not over"}}})
	docs.Register("POST", base+"/{project}/{id}/events/{event}", docs.RouteMeta{ID: "SendEvent", Summary: "Send an event to a workflow, which waits for it or will",
		RequestBody: &docs.RequestBody{Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{}}}},
		Responses:   map[string]docs.Response{"200": {Description: "Kept"}, "404": gone, "409": {Description: "It is over, or no workflow"}}})
	(&Handler{Runs: app.Services.Runs}).routes(r, app.Services.Guard)
}

func (h *Handler) routes(r chi.Router, g auth.Guard) {
	r.With(g.RequireScope(access.LogRead)).Get("/{project}", h.List)
	r.With(g.RequireScope(access.FunctionInvoke)).Post("/{project}", h.Start)
	r.With(g.RequireScope(access.LogRead)).Get("/{project}/{id}", h.Get)
	r.With(g.RequireScope(access.FunctionInvoke)).Post("/{project}/{id}/cancel", h.Cancel)
	r.With(g.RequireScope(access.FunctionInvoke)).Post("/{project}/{id}/restart", h.Restart)
	r.With(g.RequireScope(access.FunctionInvoke)).Post("/{project}/{id}/events/{event}", h.Send)
}

func fail(w http.ResponseWriter, err error) {
	var no *runs.Error
	if errors.As(err, &no) {
		response.Fail(w, response.APIError{Status: no.Status, Code: no.Code, Message: no.Message})
		return
	}
	if !errors.Is(err, runs.ErrUnavailable) {
		log.Printf("runs: %v", err)
	}
	response.Fail(w, response.APIError{Status: http.StatusServiceUnavailable, Code: "scheduler_unavailable", Message: "This Cactus has no scheduler, or it does not answer"})
}

var errNotFound = &runs.Error{Status: http.StatusNotFound, Code: "run_not_found", Message: "There is no such run"}

// List handles GET /runs/{project}. The data of a run can be as private as the logs
// of its function, so the same right shows both.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	project, err := uuid.Parse(chi.URLParam(r, "project"))
	if err != nil {
		fail(w, &runs.Error{Status: http.StatusNotFound, Code: "project_not_found", Message: "There is no such project"})
		return
	}
	v := r.URL.Query()
	q := runs.Query{Environment: v.Get("environment"), Function: v.Get("function"), State: v.Get("state"), Before: v.Get("before")}
	if s := v.Get("limit"); s != "" {
		if q.Limit, err = strconv.Atoi(s); err != nil || q.Limit < 1 {
			fail(w, &runs.Error{Status: http.StatusBadRequest, Code: "invalid_request", Message: "limit is a number"})
			return
		}
	}
	if q.State != "" && !slices.Contains([]string{"waiting", "running", "succeeded", "failed", "canceled"}, q.State) {
		fail(w, &runs.Error{Status: http.StatusBadRequest, Code: "invalid_request", Message: "state is waiting, running, succeeded, failed or canceled"})
		return
	}
	on := access.Resource{Project: project.String(), Environment: q.Environment, Function: q.Function}
	if d := auth.From(r.Context()).May(access.LogRead, on); !d.Allowed {
		auth.Refuse(w, r, d)
		return
	}
	list, err := h.Runs.Scheduler.List(r.Context(), project, q)
	if err != nil {
		fail(w, err)
		return
	}
	response.OK(w, append([]runs.Run{}, list...))
}

// find returns the run of a request, if the caller may do a with its function.
// Without the right it looks like a missing one. An answer was sent on false.
func (h *Handler) find(w http.ResponseWriter, r *http.Request, a access.Action) (runs.Run, bool) {
	project, err := uuid.Parse(chi.URLParam(r, "project"))
	id, err2 := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || err2 != nil {
		fail(w, errNotFound)
		return runs.Run{}, false
	}
	run, err := h.Runs.Scheduler.Get(r.Context(), project, id)
	if err != nil {
		fail(w, err)
		return run, false
	}
	if on := (access.Resource{Project: project.String(), Environment: run.Environment, Function: run.Function}); !auth.From(r.Context()).May(a, on).Allowed {
		fail(w, errNotFound)
		return run, false
	}
	return run, true
}

// Get handles GET /runs/{project}/{id}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	if run, ok := h.find(w, r, access.LogRead); ok {
		response.OK(w, run)
	}
}

// Cancel handles POST /runs/{project}/{id}/cancel.
func (h *Handler) Cancel(w http.ResponseWriter, r *http.Request) {
	run, ok := h.find(w, r, access.FunctionInvoke)
	if !ok {
		return
	}
	if err := h.Runs.Scheduler.Cancel(r.Context(), run.Project, run.ID); err != nil {
		fail(w, err)
		return
	}
	log.Printf("runs: %s canceled %s of %s", auth.From(r.Context()).Name, run.ID, run.Project)
	response.OK(w, map[string]any{"id": run.ID})
}

// Send handles POST /runs/{project}/{id}/events/{event}. The body is the data.
func (h *Handler) Send(w http.ResponseWriter, r *http.Request) {
	run, ok := h.find(w, r, access.FunctionInvoke)
	if !ok {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, runs.MaxData+1))
	if err != nil {
		fail(w, &runs.Error{Status: http.StatusRequestEntityTooLarge, Code: "input_too_large", Message: "the data of an event is too large"})
		return
	}
	event := chi.URLParam(r, "event")
	if err := h.Runs.Send(r.Context(), run.Project, run.ID, event, data); err != nil {
		fail(w, err)
		return
	}
	log.Printf("runs: %s sent %s to %s of %s", auth.From(r.Context()).Name, event, run.ID, run.Project)
	response.OK(w, map[string]any{"id": run.ID})
}

func accepted(w http.ResponseWriter, id uuid.UUID) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(response.Envelope{Data: map[string]any{"id": id}})
}

// Restart handles POST /runs/{project}/{id}/restart.
func (h *Handler) Restart(w http.ResponseWriter, r *http.Request) {
	run, ok := h.find(w, r, access.FunctionInvoke)
	if !ok {
		return
	}
	id, err := h.Runs.Scheduler.Restart(r.Context(), run.Project, run.ID)
	if err != nil {
		fail(w, err)
		return
	}
	log.Printf("runs: %s restarted %s of %s", auth.From(r.Context()).Name, run.ID, run.Project)
	accepted(w, id)
}

// Start handles POST /runs/{project}. The function runs with its own rights, not with
// those of the person: they are only needed to start it.
func (h *Handler) Start(w http.ResponseWriter, r *http.Request) {
	project, err := uuid.Parse(chi.URLParam(r, "project"))
	if err != nil {
		fail(w, &runs.Error{Status: http.StatusNotFound, Code: "project_not_found", Message: "There is no such project"})
		return
	}
	var in struct {
		Environment, Function, Delay string
		Input                        json.RawMessage
	}
	err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*runs.MaxData)).Decode(&in)
	var delay time.Duration
	if err == nil && in.Delay != "" {
		delay, err = time.ParseDuration(in.Delay)
	}
	if err != nil || in.Environment == "" || in.Function == "" {
		fail(w, &runs.Error{Status: http.StatusBadRequest, Code: "invalid_body", Message: `a run is {"environment": "prod", "function": "clean", "input": {}, "delay": "10m"}`})
		return
	}
	p := auth.From(r.Context())
	if d := p.May(access.FunctionInvoke, access.Resource{Project: project.String(), Environment: in.Environment, Function: in.Function}); !d.Allowed {
		auth.Refuse(w, r, d)
		return
	}
	order := runs.Order{Environment: runs.Environment{Project: project, Name: in.Environment}, Function: in.Function, Input: in.Input, Delay: delay}
	order.Chain = p.Pass.Chain // a function that starts others here must not begin a new count
	id, err := h.Runs.Create(r.Context(), order)
	if err != nil {
		fail(w, err)
		return
	}
	log.Printf("runs: %s started %s of %s/%s as %s", p.Name, in.Function, project, in.Environment, id)
	accepted(w, id)
}
