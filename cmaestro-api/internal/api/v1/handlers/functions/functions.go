// Package functions lists what projects serve, for people and for programs that
// look for functions with some attribute.
package functions

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/trigger"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const defaultEnvironment = "prod"

// Handler serves /functions.
type Handler struct {
	Projects interface {
		List(ctx context.Context) ([]*models.Repository, error)
	}
	Functions interface {
		Functions(ctx context.Context, project, alias string, s access.Subject) ([]invoke.Served, error)
	}
}

// RegisterRoutes mounts the routes below /functions.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	h := &Handler{Projects: app.Services.Repository, Functions: app.Services.Invoker}
	docs.Register("GET", base, docs.RouteMeta{
		ID: "ListFunctions", Summary: "List the functions that you may see or call",
		Query: []docs.Query{
			{Name: "project", Description: "id of a project; every project by default"},
			{Name: "environment", Description: "environment, tag or preview; prod by default"},
			{Name: "details", Description: "true for the settings of the functions that you may get, as GetFunction returns them"},
			{Name: "attribute", Description: "only functions that have this attribute, such as example.v1.enabled, and not set to false"},
		},
		Responses: map[string]docs.Response{"200": {Description: "Functions"}},
	})
	docs.Register("GET", base+"/{project}/{environment}/{function}", docs.RouteMeta{
		ID: "GetFunction", Summary: "Get a function with its settings",
		Responses: map[string]docs.Response{"200": {Description: "The function"}, "404": {Description: "No such function"}},
	})
	h.routes(r, app.Services.Guard)
}

func (h *Handler) routes(r chi.Router, g auth.Guard) {
	r.With(g.RequireScope(access.FunctionList, access.FunctionInvoke)).Get("/", h.List)
	r.With(g.RequireOn(access.FunctionGet, resource)).Get("/{project}/{environment}/{function}", h.Get)
}

func resource(r *http.Request) access.Resource {
	id, err := uuid.Parse(chi.URLParam(r, "project"))
	if err != nil {
		return access.Resource{}
	}
	return access.Resource{Project: id.String(), Environment: param(r, "environment"), Function: param(r, "function")}
}

// param reads a name that can have slashes, sent as %2F.
func param(r *http.Request, name string) string {
	s := chi.URLParam(r, name)
	if out, err := url.PathUnescape(s); err == nil {
		return out
	}
	return s
}

type project struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type view struct {
	Project     project        `json:"project"`
	Environment string         `json:"environment"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Args        []lookup.Param `json:"args"`
	// Raw functions read the HTTP request themselves: their args are not known.
	Raw        bool           `json:"raw,omitempty"`
	Routes     []string       `json:"routes"`
	Attributes map[string]any `json:"attributes,omitempty"`
	// Callable is whether the caller of this request may call the function.
	Callable bool `json:"callable"`
	*settings
}

// settings are only for those who may get the function, not for everyone who
// may call it.
type settings struct {
	Version    string           `json:"version"`
	Visibility []string         `json:"visibility"`
	Scopes     []string         `json:"scopes"`
	Network    string           `json:"network,omitempty"`
	Warm       int              `json:"warm,omitempty"`
	Resources  lookup.Resources `json:"resources"`
	File       string           `json:"file"`
	Line       int              `json:"line"`
	Isolation  string           `json:"isolation,omitempty"`
	Stateful   bool             `json:"stateful,omitempty"`
	Return     string           `json:"return,omitempty"`
	// Entries, Auth, Middlewares and MiddlewareGroups are what a call goes through.
	// Groups are the Middlewares that run at the same time.
	Entries          []lookup.Binding `json:"entries"`
	Auth             string           `json:"auth,omitempty"`
	Middlewares      []string         `json:"middlewares"`
	MiddlewareGroups [][]string       `json:"middleware_groups,omitempty"`
	Cache            string           `json:"cache,omitempty"`
	Vary             []string         `json:"vary,omitempty"`
	// Retries is there for a function that starts without a request.
	Retries   *int             `json:"retries,omitempty"`
	OnSuccess []lookup.Binding `json:"on_success,omitempty"`
	OnError   []lookup.Binding `json:"on_error,omitempty"`
	// Workflow is there for a workflow. One without code has steps.
	Workflow *lookup.Workflow `json:"workflow,omitempty"`
}

func toView(p *models.Repository, environment string, f invoke.Served) view {
	s := f.Target.Spec
	v := view{
		Project: project{p.ID, p.Name}, Environment: environment, Name: s.Name, Description: s.Description,
		Args: append([]lookup.Param{}, s.Args...), Routes: f.Routes, Attributes: s.Attributes, Callable: f.Callable,
	}
	for _, e := range s.Entries {
		v.Raw = v.Raw || e.Params[endpoint.ParamRequest] == endpoint.RequestRaw
	}
	return v
}

func settingsOf(f invoke.Served) *settings {
	s := f.Target.Spec
	out := &settings{
		Version: f.Target.Version.String(), Visibility: s.Visibility, Scopes: append([]string{}, s.Scopes...),
		Network: s.Network, Warm: s.Warm, Resources: s.Resources, File: s.File, Line: s.Line,
		Isolation: s.Isolation, Stateful: s.Stateful, Return: s.Return, Entries: append([]lookup.Binding{}, s.Entries...),
		Auth: s.Auth, Middlewares: append([]string{}, s.Middlewares...), MiddlewareGroups: s.MiddlewareGroups, Cache: s.Cache, Vary: s.Vary,
		OnSuccess: s.OnSuccess, OnError: s.OnError, Workflow: s.Workflow,
	}
	for _, e := range s.Entries {
		if !s.Graph() && (e.Kind == trigger.Cron || e.Kind == trigger.Queue || e.Kind == trigger.Webhook) {
			n := trigger.Retries(s, e.Kind)
			out.Retries = &n
		}
	}
	if s.Workflow != nil && s.Workflow.Code {
		n := trigger.Retries(s, "")
		out.Retries = &n
	}
	if len(out.Visibility) == 0 {
		out.Visibility = []string{"public"}
	}
	return out
}

// List handles GET /functions. It shows what the caller may list, and what they
// have the right to invoke.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	environment := q.Get("environment")
	if environment == "" {
		environment = defaultEnvironment
	}
	projects, ok := h.projects(w, r, q.Get("project"))
	if !ok {
		return
	}
	p := auth.From(r.Context())
	out := []view{}
	for _, project := range projects {
		served, err := h.Functions.Functions(r.Context(), project.ID.String(), environment, p.Subject)
		if errors.Is(err, invoke.ErrNoFunction) {
			continue
		}
		if err != nil { // one broken project must not hide the others
			log.Printf("functions: %s/%s: %v", project.ID, environment, err)
			continue
		}
		for _, f := range served {
			on := access.Resource{Project: project.ID.String(), Environment: environment, Function: f.Target.Spec.Name}
			if !p.May(access.FunctionList, on).Allowed && !p.May(access.FunctionInvoke, on).Allowed {
				continue
			}
			if a := q.Get("attribute"); a != "" && !has(f.Target.Spec.Attributes, a) {
				continue
			}
			v := toView(project, environment, f)
			if q.Get("details") == "true" && p.May(access.FunctionGet, on).Allowed {
				v.settings = settingsOf(f)
			}
			out = append(out, v)
		}
	}
	response.OK(w, out)
}

func (h *Handler) projects(w http.ResponseWriter, r *http.Request, id string) ([]*models.Repository, bool) {
	list, err := h.Projects.List(r.Context())
	if err != nil {
		log.Printf("functions: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return nil, false
	}
	if id != "" {
		list = slices.DeleteFunc(slices.Clone(list), func(p *models.Repository) bool { return p.ID.String() != strings.ToLower(id) })
	}
	return list, true
}

// has reports whether a dotted attribute is there and not false.
func has(attributes map[string]any, path string) bool {
	var at any = attributes
	for _, name := range strings.Split(path, ".") {
		group, ok := at.(map[string]any)
		if !ok {
			return false
		}
		if at, ok = group[name]; !ok {
			return false
		}
	}
	return at != nil && at != false
}

// Get handles GET /functions/{project}/{environment}/{function}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	on := resource(r)
	projects, ok := h.projects(w, r, on.Project)
	if !ok {
		return
	}
	for _, p := range projects {
		served, err := h.Functions.Functions(r.Context(), on.Project, on.Environment, auth.From(r.Context()).Subject)
		if err != nil && !errors.Is(err, invoke.ErrNoFunction) {
			log.Printf("functions: %s: %v", on, err)
			response.Fail(w, response.ErrInternalServer)
			return
		}
		for _, f := range served {
			if s := f.Target.Spec; s.Name == on.Function && on.Project != "" {
				v := toView(p, on.Environment, f)
				v.settings = settingsOf(f)
				response.OK(w, v)
				return
			}
		}
	}
	response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "function_not_found", Message: "Nothing serves a function of that name there"})
}
