package repositories

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	defaultDeployments = 20
	maxDeployments     = 200
)

// switcher is implemented by ingest.Runner.
type switcher interface {
	Rollback(ctx context.Context, project uuid.UUID, environment string, id uuid.UUID, by string) (*deployments.Deployment, error)
	Promote(ctx context.Context, project uuid.UUID, environment, from string, expected uuid.UUID, by string) (*deployments.Deployment, error)
}

type deploymentView struct {
	ID          uuid.UUID          `json:"id"`
	Number      int                `json:"number"`
	Environment string             `json:"environment"` // or tag, or preview; empty when it is not known
	Kind        string             `json:"kind"`
	Source      deployments.Source `json:"source"`
	Ref         string             `json:"ref,omitempty"`
	Commit      string             `json:"commit,omitempty"`
	Dirty       bool               `json:"dirty,omitempty"`
	From        *uuid.UUID         `json:"from,omitempty"`
	Status      deployments.Status `json:"status"`
	Reason      string             `json:"reason,omitempty"`
	Release     string             `json:"release,omitempty"`   // the same one is the same code
	Changed     []string           `json:"changed,omitempty"`   // functions that differ from what was served before
	Unchanged   []string           `json:"unchanged,omitempty"` // those that go on as they were
	By          string             `json:"by,omitempty"`
	StartedAt   time.Time          `json:"started_at"`
	FinishedAt  *time.Time         `json:"finished_at,omitempty"`
}

func viewDeployment(d *deployments.Deployment) deploymentView {
	v := deploymentView{
		ID: d.ID, Number: d.Number, Environment: d.Alias, Kind: d.Kind, Source: d.Source, Ref: d.Ref, Commit: d.Commit, Dirty: d.Dirty,
		From: d.From, Status: d.State(time.Now()), Reason: d.Reason, Release: d.Release, Changed: d.Changed, Unchanged: d.Unchanged, By: d.By, StartedAt: d.StartedAt, FinishedAt: d.FinishedAt,
	}
	if v.Status == deployments.Interrupted {
		v.Reason = "It never ended: the API may have restarted"
	}
	return v
}

func registerDeploymentDocs(base string) {
	docs.Register("GET", base+"/{id}/deployments", docs.RouteMeta{
		ID: "ListDeployments", Summary: "List the deployments of a project, newest first",
		Query: []docs.Query{
			{Name: "environment", Description: "only of this environment, tag or preview"},
			{Name: "limit", Description: "20 by default and 200 at most"},
			{Name: "before", Description: "only those with a lower number, for the next page"},
		},
		Responses: map[string]docs.Response{"200": {Description: "Deployments"}, "404": {Description: "Repository not found"}},
	})
	docs.Register("GET", base+"/{id}/deployments/{deployment}", docs.RouteMeta{
		ID: "GetDeployment", Summary: "Get a deployment, with its diagnostics and the end of the output of a failed build",
		Responses: map[string]docs.Response{"200": {Description: "The deployment. The output also needs cactus.v1.log.read"}, "404": {Description: "No such deployment"}},
	})
	answers := func(ok string) map[string]docs.Response {
		return map[string]docs.Response{"200": {Description: ok}, "403": {Description: "Not allowed"}, "404": {Description: "No such environment or deployment"}, "409": {Description: "Not possible now, or like this: the code and the message say why"}}
	}
	docs.Register("POST", base+"/{id}/environments/{environment}/rollback", docs.RouteMeta{
		ID: "RollBack", Summary: "Serve an earlier deployment of an environment again, without building",
		RequestBody: &docs.RequestBody{Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object", Properties: map[string]docs.Schema{"deployment": {Type: "string"}}}}}},
		Responses:   answers("The new deployment"),
	})
	docs.Register("POST", base+"/{id}/environments/{environment}/promote", docs.RouteMeta{
		ID: "Promote", Summary: "Serve in an environment what the stage before it serves, without building",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{
			Type: "object", Required: []string{"from", "deployment"}, Properties: map[string]docs.Schema{"from": {Type: "string"}, "deployment": {Type: "string"}}}}}},
		Responses: answers("The new deployment"),
	})
}

// environmentRoutes mounts what environments serve and served.
func (h *Projects) environmentRoutes(r chi.Router, g auth.Guard) {
	on := func(r *http.Request) access.Resource {
		id, err := uuid.Parse(idParam(r))
		if err != nil {
			return access.Resource{}
		}
		return access.Resource{Project: id.String(), Environment: environmentParam(r)}
	}
	r.With(g.RequireProject(access.EnvironmentList, idParam)).Get("/{id}/environments", h.Environments)
	r.With(g.RequireOn(access.EnvironmentGet, on)).Get("/{id}/environments/{environment}", h.Environment)
	r.With(g.RequireOn(access.ProjectDeploy, on)).Post("/{id}/environments/{environment}/rollback", h.Rollback)
	r.With(g.RequireOn(access.ProjectDeploy, on)).Post("/{id}/environments/{environment}/promote", h.Promote)
	r.With(g.RequireProject(access.EnvironmentList, idParam)).Get("/{id}/deployments", h.ListDeployments)
	r.With(g.RequireProject(access.EnvironmentList, idParam)).Get("/{id}/deployments/{deployment}", h.Deployment)
}

// ListDeployments handles GET /{id}/deployments. Like the list of environments, it
// leaves out what the caller may not see.
func (h *Projects) ListDeployments(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	number := func(name string, fallback int) (int, bool) {
		s := q.Get(name)
		if s == "" {
			return fallback, true
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n > 0
	}
	limit, ok1 := number("limit", defaultDeployments)
	before, ok2 := number("before", 0)
	if !ok1 || !ok2 {
		fail(w, http.StatusBadRequest, "invalid_request", "limit and before must be positive numbers")
		return
	}
	limit = min(limit, maxDeployments)
	out := []deploymentView{}
	for len(out) < limit {
		page, err := h.Deployments.Find(r.Context(), deployments.Query{Project: repository.ID, Alias: q.Get("environment"), Limit: maxDeployments, Before: before})
		if err != nil {
			internal(w, "listing deployments", err)
			return
		}
		for i := range page {
			before = page[i].Number
			if len(out) < limit && sees(r, access.Resource{Project: repository.ID.String(), Environment: page[i].Alias}) {
				out = append(out, viewDeployment(&page[i]))
			}
		}
		if len(page) < maxDeployments {
			break
		}
	}
	response.OK(w, out)
}

// Deployment handles GET /{id}/deployments/{deployment}.
func (h *Projects) Deployment(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "deployment"))
	var d *deployments.Deployment
	if err == nil {
		d, err = h.Deployments.Get(r.Context(), repository.ID, id)
		if err != nil && !errors.Is(err, deployments.ErrNotFound) {
			internal(w, "reading a deployment", err)
			return
		}
	}
	on := access.Resource{Project: repository.ID.String()}
	if err == nil {
		on.Environment = d.Alias
	}
	if err != nil || !sees(r, on) {
		fail(w, http.StatusNotFound, "deployment_not_found", "The project has no such deployment")
		return
	}
	view := struct {
		deploymentView
		Diagnostics []string `json:"diagnostics"`
		Output      string   `json:"output,omitempty"`
		// OutputHidden is set when there is output that the caller may not read.
		OutputHidden bool `json:"output_hidden,omitempty"`
	}{deploymentView: viewDeployment(d), Diagnostics: append([]string{}, d.Diagnostics...)}
	if auth.From(r.Context()).May(access.LogRead, on).Allowed {
		view.Output = d.Output
	} else {
		view.OutputHidden = d.Output != ""
	}
	response.OK(w, view)
}

// Rollback handles POST /{id}/environments/{environment}/rollback, with an
// optional {"deployment": "..."}.
func (h *Projects) Rollback(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Deployment uuid.UUID `json:"deployment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil && err != io.EOF {
		fail(w, http.StatusBadRequest, "invalid_body", `Send {"deployment": "<id>"}, or nothing for the previous one`)
		return
	}
	name := environmentParam(r)
	d, err := h.Switch.Rollback(r.Context(), repository.ID, name, in.Deployment, caller(r))
	h.switched(w, r, "rolled back", repository.ID, name, d, err)
}

// Promote handles POST /{id}/environments/{environment}/promote with
// {"from": "...", "deployment": "..."}: the environment is the target.
func (h *Projects) Promote(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	var in struct {
		From       string    `json:"from"`
		Deployment uuid.UUID `json:"deployment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || in.From == "" || in.Deployment == uuid.Nil {
		fail(w, http.StatusBadRequest, "invalid_body", `Send {"from": "<environment>", "deployment": "<id of what it serves>"}`)
		return
	}
	if d := auth.From(r.Context()).May(access.EnvironmentGet, access.Resource{Project: repository.ID.String(), Environment: in.From}); !d.Allowed {
		auth.Refuse(w, r, d)
		return
	}
	name := environmentParam(r)
	d, err := h.Switch.Promote(r.Context(), repository.ID, name, in.From, in.Deployment, caller(r))
	h.switched(w, r, "promoted "+in.From+" to", repository.ID, name, d, err)
}

func (h *Projects) switched(w http.ResponseWriter, r *http.Request, what string, project uuid.UUID, name string, d *deployments.Deployment, err error) {
	var c *ingest.Conflict
	switch {
	case errors.As(err, &c):
		fail(w, http.StatusConflict, c.Code, c.Message)
	case errors.Is(err, ingest.ErrNothing):
		fail(w, http.StatusNotFound, "deployment_not_found", "There is no such environment or deployment")
	case err != nil:
		internal(w, "switching "+name, err)
	default:
		log.Printf("projects: %s %s %s/%s (deployment %d)", caller(r), what, project, name, d.Number)
		response.OK(w, viewDeployment(d))
	}
}
