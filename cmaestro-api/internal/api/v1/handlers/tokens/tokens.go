// Package tokens manages API tokens. Every route requires an unrestricted admin token.
package tokens

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"encoding/json"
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

// Handler serves /tokens.
type Handler struct {
	Repo coreRepositories.TokenRepository
	Now  func() time.Time
}

// RegisterRoutes mounts the routes below /tokens.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	text := docs.Schema{Type: "string"}
	docs.Register("GET", base, docs.RouteMeta{ID: "ListTokens", Summary: "List the API tokens, without their secrets",
		Responses: map[string]docs.Response{"200": {Description: "API tokens"}}})
	docs.Register("POST", base, docs.RouteMeta{ID: "CreateToken", Summary: "Create an API token for a program; its secret is shown once",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object",
			Required: []string{"name", "scopes"}, Properties: map[string]docs.Schema{"name": text, "scopes": {Type: "array", Items: &text}, "project": text, "expires_in": text}}}}},
		Responses: map[string]docs.Response{"201": {Description: "The token"}}})
	docs.Register("DELETE", base+"/{id}", docs.RouteMeta{ID: "RevokeToken", Summary: "Revoke an API token",
		Responses: map[string]docs.Response{"204": {Description: "Revoked"}}})
	h := &Handler{Repo: app.Repositories.Token}
	r.Use(app.Services.Guard.Require(access.PlatformAdmin))
	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Delete("/{id}", h.Revoke)
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

type createBody struct {
	Name      string   `json:"name"`
	Scopes    []string `json:"scopes"`
	Project   string   `json:"project"`    // optional: restrict the token to one project
	ExpiresIn string   `json:"expires_in"` // optional duration, e.g. "720h"
}

type view struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	Project    string     `json:"project,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Revoked    bool       `json:"revoked"`
	Token      string     `json:"token,omitempty"` // only in the answer to a creation
}

func toView(t models.APIToken) view {
	v := view{ID: t.ID, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt, Revoked: t.RevokedAt != nil}
	for _, s := range strings.Split(t.Scopes, ",") {
		if s != "" {
			v.Scopes = append(v.Scopes, s)
		}
	}
	if t.ProjectID != uuid.Nil {
		v.Project = t.ProjectID.String()
	}
	return v
}

func bad(w http.ResponseWriter, msg string) {
	response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_token_request", Message: msg})
}

// Create handles POST /tokens. The secret is in the answer once and never again.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in createBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		response.Fail(w, response.ErrBadRequest)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		bad(w, "name is required (at most 100 characters)")
		return
	}
	if len(in.Scopes) == 0 {
		bad(w, "at least one scope is required: admin, deploy, logs or invoke")
		return
	}
	seen := map[string]bool{}
	var scopes []string
	for _, s := range in.Scopes {
		if !auth.ValidScope(auth.Scope(s)) {
			bad(w, "unknown scope "+s)
			return
		}
		if !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	t := models.APIToken{ID: uuid.New(), Name: in.Name, Scopes: strings.Join(scopes, ","), CreatedAt: h.now()}
	if in.Project != "" {
		id, err := uuid.Parse(in.Project)
		if err != nil {
			bad(w, "project must be a project id")
			return
		}
		if seen[string(auth.ScopeAdmin)] {
			bad(w, "an admin token cannot be restricted to a project")
			return
		}
		t.ProjectID = id
	}
	if in.ExpiresIn != "" {
		d, err := time.ParseDuration(in.ExpiresIn)
		if err != nil || d <= 0 {
			bad(w, "expires_in must be a positive duration such as 720h")
			return
		}
		exp := t.CreatedAt.Add(d)
		t.ExpiresAt = &exp
	}
	secret, err := auth.NewToken()
	if err != nil {
		log.Printf("tokens: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	t.Hash, t.Prefix = auth.Hash(secret), secret[:len(auth.Prefix)+4]
	if err := h.Repo.CreateToken(r.Context(), &t); err != nil {
		log.Printf("tokens: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	v := toView(t)
	v.Token = secret
	response.Write(w, http.StatusCreated, response.Envelope{Data: v})
}

// List handles GET /tokens. Secrets are never listed.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	all, err := h.Repo.ListTokens(r.Context())
	if err != nil {
		log.Printf("tokens: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	out := make([]view, len(all))
	for i, t := range all {
		out[i] = toView(t)
	}
	response.OK(w, out)
}

// Revoke handles DELETE /tokens/{id}.
func (h *Handler) Revoke(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		bad(w, "invalid token id")
		return
	}
	if err := h.Repo.RevokeToken(r.Context(), id, h.now()); err != nil {
		log.Printf("tokens: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
