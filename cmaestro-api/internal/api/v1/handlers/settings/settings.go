// Package settings serves the numbers that can change while Cactus runs. Only
// administrators change them; whoever may see a project may see its values.
package settings

import (
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/settings"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/cactus-platform/cactus/access"
	keys "github.com/cactus-platform/cactus/settings"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Handler serves the routes of this package.
type Handler struct {
	Settings *settings.Settings
	// ProjectID finds a project by its name or id.
	ProjectID func(ctx context.Context, name string) (string, error)
}

// RegisterRoutes mounts the routes.
func RegisterRoutes(r chi.Router, app *bootstrap.App, basePath string) {
	h := &Handler{Settings: app.Services.Settings, ProjectID: app.Services.ProjectID}
	project := docs.Query{Name: "project", Description: "name or id of a project; without it, the whole platform"}
	most := docs.Query{Name: "max", Description: "true for the most that projects may ask for in cactus.yaml"}
	answers := map[string]docs.Response{"200": {Description: "Every setting, its value and where that comes from"}, "400": {Description: "Invalid request"}, "403": {Description: "Not allowed"}}
	body := &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object", Required: []string{"value"}, Properties: map[string]docs.Schema{"value": {Type: "string"}}}}}}
	docs.Register("GET", basePath, docs.RouteMeta{ID: "ListSettings", Summary: "List the settings of the platform or of a project", Query: []docs.Query{project}, Responses: answers})
	docs.Register("PUT", basePath+"/{key}", docs.RouteMeta{ID: "SetSetting", Summary: "Change a setting; the next call has it", RequestBody: body, Query: []docs.Query{project, most}, Responses: answers})
	docs.Register("DELETE", basePath+"/{key}", docs.RouteMeta{ID: "ResetSetting", Summary: "Go back to the value a setting has without this one", Query: []docs.Query{project, most}, Responses: answers})
	h.routes(r, app.Services.Guard)
}

func (h *Handler) routes(r chi.Router, g auth.Guard) {
	r.With(g.RequireScope(access.ProjectGet, access.PlatformAdmin)).Get("/", h.list)
	r.With(g.Require(access.PlatformAdmin)).Put("/{key}", h.set)
	r.With(g.Require(access.PlatformAdmin)).Delete("/{key}", h.reset)
}

func fail(w http.ResponseWriter, err error) {
	var wrong *settings.ErrKey
	switch {
	case errors.As(err, &wrong):
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_setting", Message: wrong.Message})
	case errors.Is(err, gateway.ErrNoProject):
		response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "no_such_project", Message: "No project has that name or id"})
	default:
		log.Printf("settings: %v", err)
		response.Fail(w, response.ErrInternalServer)
	}
}

// project returns the id of the project a request is about, empty for the platform.
func (h *Handler) project(r *http.Request) (string, error) {
	name := r.URL.Query().Get("project")
	if name == "" {
		return "", nil
	}
	return h.ProjectID(r.Context(), name)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p := auth.From(r.Context())
	project, err := h.project(r)
	if err != nil && !errors.Is(err, gateway.ErrNoProject) {
		fail(w, err)
		return
	}
	d := p.May(access.PlatformAdmin, access.Resource{})
	if id, bad := uuid.Parse(project); err == nil && bad == nil && !d.Allowed {
		d = p.May(access.ProjectGet, auth.ProjectResource(id))
	}
	if !d.Allowed { // the same for a project that does not exist: names are not for everyone
		auth.Refuse(w, r, d)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	h.show(w, r, project)
}

func (h *Handler) show(w http.ResponseWriter, r *http.Request, project string) {
	platform, own, err := h.Settings.Rows(r.Context(), project)
	if err != nil {
		fail(w, err)
		return
	}
	if project == "" {
		own = nil
	} else if own == nil {
		own = keys.Rows{}
	}
	response.OK(w, keys.Explain(platform, own))
}

func layer(r *http.Request, project string) (keys.Layer, error) {
	most := r.URL.Query().Get("max") == "true"
	switch {
	case most && project != "":
		return "", &settings.ErrKey{Message: "a maximum is for every project: a value for one project may exceed it"}
	case most:
		return keys.Maximum, nil
	case project != "":
		return keys.Project, nil
	}
	return keys.Platform, nil
}

func (h *Handler) change(w http.ResponseWriter, r *http.Request, do func(project string, l keys.Layer, by string) error) {
	project, err := h.project(r)
	if err != nil {
		fail(w, err)
		return
	}
	l, err := layer(r, project)
	if err == nil {
		by := ""
		if p := auth.From(r.Context()); p != nil {
			by = p.Name
		}
		err = do(project, l, by)
	}
	if err != nil {
		fail(w, err)
		return
	}
	h.show(w, r, project)
}

func (h *Handler) set(w http.ResponseWriter, r *http.Request) {
	var in struct{ Value string }
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		fail(w, &settings.ErrKey{Message: `send {"value": "50"}`})
		return
	}
	key := chi.URLParam(r, "key")
	h.change(w, r, func(project string, l keys.Layer, by string) error {
		err := h.Settings.Set(r.Context(), project, l, key, in.Value, by)
		if err == nil {
			log.Printf("settings: %s set %s to %q (%s %s)", by, key, in.Value, l, project)
		}
		return err
	})
}

func (h *Handler) reset(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	h.change(w, r, func(project string, l keys.Layer, by string) error {
		err := h.Settings.Reset(r.Context(), project, l, key)
		if err == nil {
			log.Printf("settings: %s reset %s (%s %s)", by, key, l, project)
		}
		return err
	})
}
