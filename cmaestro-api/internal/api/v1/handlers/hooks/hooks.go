// Package hooks exposes git provider webhooks and project bindings.
package hooks

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/hooks"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Handler serves /hooks and /bindings.
type Handler struct {
	Hooks    *hooks.Service
	Bindings coreRepositories.BindingRepository
	Projects interface {
		Exists(r *http.Request, id uuid.UUID) (bool, error)
	}
}

// RegisterRoutes mounts the routes below /hooks.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	docs.Register("POST", base+"/{provider}", docs.RouteMeta{ID: "ReceiveWebhook", Summary: "Receive a signed webhook of a git provider",
		Responses: map[string]docs.Response{"202": {Description: "Accepted"}, "401": {Description: "The signature is wrong"}}})
	h := &Handler{Hooks: app.Services.Hooks, Bindings: app.Repositories.Binding, Projects: projects{app}}
	r.Post("/{provider}", h.Receive)
}

// RegisterBindingRoutes mounts the routes below /bindings.
func RegisterBindingRoutes(r chi.Router, app *bootstrap.App, base string) {
	text := docs.Schema{Type: "string"}
	docs.Register("GET", base+"/{id}", docs.RouteMeta{ID: "GetBinding", Summary: "Get the git repository that deploys a project",
		Responses: map[string]docs.Response{"200": {Description: "The repository"}, "404": {Description: "Not bound"}}})
	docs.Register("PUT", base+"/{id}", docs.RouteMeta{ID: "SetBinding", Summary: "Bind a project to a git repository, so that pushes deploy it",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object",
			Required: []string{"provider", "owner", "name"}, Properties: map[string]docs.Schema{"provider": text, "owner": text, "name": text}}}}},
		Responses: map[string]docs.Response{"200": {Description: "Bound"}}})
	docs.Register("DELETE", base+"/{id}", docs.RouteMeta{ID: "DeleteBinding", Summary: "Unbind a project, so that pushes no longer deploy it",
		Responses: map[string]docs.Response{"200": {Description: "The repository it was bound to"}, "404": {Description: "Not bound"}}})
	h := &Handler{Hooks: app.Services.Hooks, Bindings: app.Repositories.Binding, Projects: projects{app}}
	g := app.Services.Guard
	byID := func(r *http.Request) string { return chi.URLParam(r, "id") }
	r.With(g.RequireProject(access.BindingGet, byID)).Get("/{id}", h.GetBinding)
	r.With(g.RequireProject(access.BindingSet, byID)).Put("/{id}", h.PutBinding)
	r.With(g.RequireProject(access.BindingSet, byID)).Delete("/{id}", h.DeleteBinding)
}

type projects struct{ app *bootstrap.App }

func (p projects) Exists(r *http.Request, id uuid.UUID) (bool, error) {
	_, err := p.app.Services.Repository.Get(r.Context(), id)
	if errors.Is(err, coreRepositories.ErrRepositoryNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Receive handles POST /hooks/{provider}.
func (h *Handler) Receive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	out, err := h.Hooks.Receive(r.Context(), chi.URLParam(r, "provider"), r)
	switch {
	case err == nil:
		status := http.StatusAccepted
		if out != hooks.Accepted {
			status = http.StatusOK
		}
		response.Write(w, status, response.Envelope{Data: map[string]string{"status": string(out)}})
	case errors.Is(err, hooks.ErrUnknownProvider):
		response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "unknown_provider", Message: "Unknown provider"})
	case errors.Is(err, hooks.ErrUnauthorized):
		response.Fail(w, response.APIError{Status: http.StatusUnauthorized, Code: "unauthorized", Message: "Delivery rejected"})
	case errors.Is(err, hooks.ErrBadRequest):
		response.Fail(w, response.ErrBadRequest)
	case errors.Is(err, hooks.ErrUnavailable):
		log.Printf("hooks: %v", err)
		response.Fail(w, response.APIError{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "Try again later"})
	default:
		log.Printf("hooks: %v", err)
		response.Fail(w, response.ErrInternalServer) // the provider retries
	}
}

type bindingBody struct {
	Provider string `json:"provider"`
	Owner    string `json:"owner"`
	Name     string `json:"name"`
}

func projectID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_repository_id", Message: "Invalid repository ID"})
		return uuid.Nil, false
	}
	return id, true
}

// GetBinding handles GET /bindings/{id}.
func (h *Handler) GetBinding(w http.ResponseWriter, r *http.Request) {
	id, ok := projectID(w, r)
	if !ok {
		return
	}
	if b, ok := h.binding(w, r, id); ok {
		response.OK(w, bindingBody{Provider: b.Provider, Owner: b.Owner, Name: b.Name})
	}
}

func (h *Handler) binding(w http.ResponseWriter, r *http.Request, id uuid.UUID) (*models.ProjectBinding, bool) {
	b, err := h.Bindings.BindingByProject(r.Context(), id)
	if err != nil {
		failBinding(w, "lookup", err)
	}
	return b, err == nil
}

func failBinding(w http.ResponseWriter, doing string, err error) {
	if errors.Is(err, coreRepositories.ErrBindingNotFound) {
		response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "binding_not_found", Message: "Binding not found"})
		return
	}
	log.Printf("binding %s: %v", doing, err)
	response.Fail(w, response.ErrInternalServer)
}

// DeleteBinding handles DELETE /bindings/{id}. What was deployed stays, and so
// does the webhook secret, for when the project is bound again.
func (h *Handler) DeleteBinding(w http.ResponseWriter, r *http.Request) {
	id, ok := projectID(w, r)
	if !ok {
		return
	}
	b, ok := h.binding(w, r, id)
	if !ok {
		return
	}
	if err := h.Bindings.DeleteBinding(r.Context(), id); err != nil {
		failBinding(w, "delete", err)
		return
	}
	response.OK(w, bindingBody{Provider: b.Provider, Owner: b.Owner, Name: b.Name})
}

// PutBinding handles PUT /bindings/{id}: bind a project to a provider repository.
func (h *Handler) PutBinding(w http.ResponseWriter, r *http.Request) {
	id, ok := projectID(w, r)
	if !ok {
		return
	}
	var in bindingBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		response.Fail(w, response.ErrBadRequest)
		return
	}
	in.Provider, in.Owner, in.Name = strings.ToLower(strings.TrimSpace(in.Provider)), strings.TrimSpace(in.Owner), strings.TrimSpace(in.Name)
	if _, known := h.Hooks.Controllers[in.Provider]; !known || in.Owner == "" || in.Name == "" || strings.ContainsAny(in.Owner+in.Name, " /") {
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_binding", Message: "provider, owner and name are required"})
		return
	}
	exists, err := h.Projects.Exists(r, id)
	if err != nil {
		log.Printf("repository lookup: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	if !exists {
		response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "repository_not_found", Message: "Repository not found"})
		return
	}
	// A remote can be bound to one project only: refuse to steal a binding.
	if other, err := h.Bindings.BindingByRemote(r.Context(), in.Provider, in.Owner, in.Name); err == nil && other.RepositoryID != id {
		response.Fail(w, response.APIError{Status: http.StatusConflict, Code: "remote_taken", Message: "That repository is bound to another project"})
		return
	}
	now := time.Now()
	if err := h.Bindings.SaveBinding(r.Context(), &models.ProjectBinding{ID: uuid.New(), RepositoryID: id, Provider: in.Provider, Owner: in.Owner, Name: in.Name, CreatedAt: now, UpdatedAt: now}); err != nil {
		log.Printf("binding save: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	response.OK(w, in)
}
