// Package env manages the secrets of a project's environments. Values go in; they
// never come out through the API: listings show names only.
package env

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"errors"
	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/cactus-platform/cactus/secrets/envconn"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const maxValue = 64 << 10

var (
	envName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// Handler serves /env.
type Handler struct {
	Secrets envconn.Registry
	Retirer interface {
		Retire(ctx context.Context, project crn.CRN, name string, kind catalog.AliasKind) error
	}
	Projects interface {
		Exists(ctx context.Context, id uuid.UUID) (bool, error)
	}
}

type projects struct{ app *bootstrap.App }

func (p projects) Exists(ctx context.Context, id uuid.UUID) (bool, error) {
	_, err := p.app.Services.Repository.Get(ctx, id)
	if errors.Is(err, coreRepositories.ErrRepositoryNotFound) {
		return false, nil
	}
	return err == nil, err
}

// RegisterRoutes mounts the routes below /env.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	document(base)
	h := &Handler{Secrets: app.Services.Secrets, Retirer: app.Services.Catalog, Projects: projects{app}}
	allow := func(a access.Action) func(http.Handler) http.Handler {
		return app.Services.Guard.RequireOn(a, func(r *http.Request) access.Resource {
			project, err := uuid.Parse(chi.URLParam(r, "project"))
			if err != nil {
				return access.Resource{}
			}
			return access.Resource{Project: project.String(), Environment: chi.URLParam(r, "environment")}
		})
	}
	r.With(allow(access.VariableList)).Get("/{project}/{environment}", h.List)
	r.With(allow(access.EnvironmentRetire)).Delete("/{project}/{environment}", h.Retire)
	r.With(allow(access.VariableGet)).Get("/{project}/{environment}/{name}", h.Get)
	r.With(allow(access.VariableSet)).Put("/{project}/{environment}/{name}", h.Set)
	r.With(allow(access.VariableDelete)).Delete("/{project}/{environment}/{name}", h.Unset)
}

func document(base string) {
	add := func(method, path, id, summary string, body *docs.RequestBody, query ...docs.Query) {
		docs.Register(method, base+path, docs.RouteMeta{ID: id, Summary: summary, RequestBody: body, Query: query,
			Responses: map[string]docs.Response{"200": {Description: "Done"}, "403": {Description: "Not allowed"}, "404": {Description: "Nothing of that name"}}})
	}
	value := &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{
		Type: "object", Required: []string{"value"}, Properties: map[string]docs.Schema{"value": {Type: "string"}}}}}}
	add("GET", "/{project}/{environment}", "ListVariables", "List the names of the variables of an environment", nil)
	add("DELETE", "/{project}/{environment}", "RetireEnvironment", "Stop serving an environment", nil, docs.Query{Name: "secrets", Description: "true: also delete its variables"})
	add("GET", "/{project}/{environment}/{name}", "GetVariable", "Get the version of a variable, never its value", nil)
	add("PUT", "/{project}/{environment}/{name}", "SetVariable", "Set a variable", value)
	add("DELETE", "/{project}/{environment}/{name}", "DeleteVariable", "Delete a variable", nil)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	response.Fail(w, response.APIError{Status: status, Code: code, Message: msg})
}

// manager resolves the default connector and checks that the platform may write to it.
func (h *Handler) manager(w http.ResponseWriter) (envconn.Manager, bool) {
	c, err := h.Secrets.Get(envconn.DefaultConnector)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "secrets_unavailable", "No secret store is configured")
		return nil, false
	}
	m, ok := c.(envconn.Manager)
	if !ok {
		fail(w, http.StatusNotImplemented, "secrets_read_only", "The default secret store is read only")
		return nil, false
	}
	return m, true
}

// target validates the path parameters and that the project exists.
func (h *Handler) target(w http.ResponseWriter, r *http.Request, needName bool) (project uuid.UUID, environment, name string, ok bool) {
	project, err := uuid.Parse(chi.URLParam(r, "project"))
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_project_id", "Invalid project ID")
		return
	}
	environment = chi.URLParam(r, "environment")
	if !envName.MatchString(environment) || environment == "preview" {
		fail(w, http.StatusBadRequest, "invalid_environment", "Environment names are lowercase letters, digits and dashes")
		return
	}
	if needName {
		name = chi.URLParam(r, "name")
		if !varName.MatchString(name) {
			fail(w, http.StatusBadRequest, "invalid_name", "Variable names are letters, digits and underscores, and do not start with a digit")
			return
		}
		if strings.HasPrefix(strings.ToUpper(name), "CACTUS_") {
			fail(w, http.StatusBadRequest, "reserved_name", "Names starting with CACTUS_ are reserved for the platform")
			return
		}
	}
	exists, err := h.Projects.Exists(r.Context(), project)
	if err != nil {
		log.Printf("env: project lookup: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	if !exists {
		fail(w, http.StatusNotFound, "repository_not_found", "Repository not found")
		return
	}
	return project, environment, name, true
}

// SecretRef is where a variable lives: the default connector at <project>/<environment>/<NAME>.
func SecretRef(project uuid.UUID, environment, name string) envconn.Ref {
	return envconn.Ref{Connector: envconn.DefaultConnector, Path: project.String() + "/" + environment + "/" + name, Key: "value", Name: name}
}

func (h *Handler) denied(w http.ResponseWriter, err error) {
	if errors.Is(err, envconn.ErrDenied) {
		fail(w, http.StatusBadGateway, "secrets_denied", "The secret store refused the request")
		return
	}
	log.Printf("env: %v", err) // the error never contains a value
	response.Fail(w, response.ErrInternalServer)
}

// List handles GET /env/{project}/{environment}: names only.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	m, ok := h.manager(w)
	if !ok {
		return
	}
	project, environment, _, ok := h.target(w, r, false)
	if !ok {
		return
	}
	names, err := m.List(r.Context(), project.String()+"/"+environment)
	if err != nil {
		h.denied(w, err)
		return
	}
	if names == nil {
		names = []string{}
	}
	response.OK(w, map[string]any{"environment": environment, "names": names})
}

// Get handles GET /env/{project}/{environment}/{name}: whether a variable is set
// and its version. Never its value.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	c, err := h.Secrets.Get(envconn.DefaultConnector)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "secrets_unavailable", "No secret store is configured")
		return
	}
	project, environment, name, ok := h.target(w, r, true)
	if !ok {
		return
	}
	v, err := c.Resolve(r.Context(), SecretRef(project, environment, name))
	if errors.Is(err, envconn.ErrNotFound) {
		fail(w, http.StatusNotFound, "variable_not_found", "That variable is not set")
		return
	}
	if err != nil {
		h.denied(w, err)
		return
	}
	response.OK(w, map[string]string{"name": name, "environment": environment, "version": v.Version})
}

// Set handles PUT /env/{project}/{environment}/{name} with {"value": "..."}.
func (h *Handler) Set(w http.ResponseWriter, r *http.Request) {
	m, ok := h.manager(w)
	if !ok {
		return
	}
	project, environment, name, ok := h.target(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Value *string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxValue+1024)).Decode(&in); err != nil || in.Value == nil {
		fail(w, http.StatusBadRequest, "invalid_value", `Send {"value": "..."} (at most 64 KiB)`)
		return
	}
	if *in.Value == "" || len(*in.Value) > maxValue || strings.ContainsRune(*in.Value, 0) {
		fail(w, http.StatusBadRequest, "invalid_value", "The value must be 1 byte to 64 KiB and contain no NUL")
		return
	}
	version, err := m.Write(r.Context(), SecretRef(project, environment, name), *in.Value)
	if err != nil {
		h.denied(w, err)
		return
	}
	who := "?"
	if p := auth.From(r.Context()); p != nil {
		who = p.Name
	}
	log.Printf("env: %s set %s/%s/%s (version %s)", who, project, environment, name, version) // names only
	response.OK(w, map[string]string{"name": name, "version": version})
}

// Unset handles DELETE /env/{project}/{environment}/{name}.
func (h *Handler) Unset(w http.ResponseWriter, r *http.Request) {
	m, ok := h.manager(w)
	if !ok {
		return
	}
	project, environment, name, ok := h.target(w, r, true)
	if !ok {
		return
	}
	if err := m.Delete(r.Context(), SecretRef(project, environment, name)); err != nil {
		h.denied(w, err)
		return
	}
	who := "?"
	if p := auth.From(r.Context()); p != nil {
		who = p.Name
	}
	log.Printf("env: %s removed %s/%s/%s", who, project, environment, name)
	w.WriteHeader(http.StatusNoContent)
}

// Retire handles DELETE /env/{project}/{environment}: the environment stops
// answering (its alias is removed; releases and history stay). Its secrets are
// kept, so deploying the branch again brings it back, unless ?secrets=true asks
// to delete them as well. Retiring an environment that does not exist succeeds.
func (h *Handler) Retire(w http.ResponseWriter, r *http.Request) {
	project, environment, _, ok := h.target(w, r, false)
	if !ok {
		return
	}
	purge := r.URL.Query().Get("secrets") == "true"
	var m envconn.Manager
	if purge {
		if m, ok = h.manager(w); !ok {
			return
		}
	}
	err := h.Retirer.Retire(r.Context(), ingest.ProjectCRN(project), environment, catalog.AliasEnv)
	switch {
	case errors.Is(err, catalog.ErrTagImmutable), errors.Is(err, catalog.ErrInvalidAlias):
		fail(w, http.StatusConflict, "not_an_environment", "That name is not an environment")
		return
	case err != nil:
		log.Printf("env: retire: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	removed := 0
	if purge {
		names, err := m.List(r.Context(), project.String()+"/"+environment)
		if err != nil {
			h.denied(w, err)
			return
		}
		for _, n := range names {
			if err := m.Delete(r.Context(), SecretRef(project, environment, n)); err != nil {
				h.denied(w, err)
				return
			}
			removed++
		}
	}
	who := "?"
	if p := auth.From(r.Context()); p != nil {
		who = p.Name
	}
	log.Printf("env: %s retired %s/%s (secrets removed: %d)", who, project, environment, removed)
	response.OK(w, map[string]any{"environment": environment, "secrets_removed": removed})
}
