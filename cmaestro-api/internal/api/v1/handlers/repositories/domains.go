package repositories

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/go-chi/chi/v5"
)

type domainView struct {
	Host        string     `json:"host"`
	Environment string     `json:"environment"`
	VerifiedAt  *time.Time `json:"verified_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	// Record is what the DNS has to say before the domain leads here.
	Record *recordView `json:"record,omitempty"`
}

type recordView struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

func viewDomain(d addresses.Domain) domainView {
	v := domainView{Host: d.Host, Environment: d.Environment, VerifiedAt: d.VerifiedAt, CreatedAt: d.CreatedAt}
	if d.VerifiedAt == nil {
		name, value := d.Record()
		v.Record = &recordView{"TXT", name, value}
	}
	return v
}

func registerDomainDocs(base string) {
	text := docs.Schema{Type: "string"}
	answers := func(ok string) map[string]docs.Response {
		return map[string]docs.Response{"200": {Description: ok}, "400": {Description: "Not a domain"}, "404": {Description: "No such project or domain"}, "409": {Description: "Another project has the domain, or the DNS record is not there yet"}}
	}
	docs.Register("GET", base+"/{id}/domains", docs.RouteMeta{ID: "ListDomains", Summary: "List the domains of a project", Responses: answers("Domains")})
	docs.Register("POST", base+"/{id}/domains", docs.RouteMeta{ID: "AddDomain", Summary: "Let a domain lead to an environment, once its DNS shows whose it is; only an administrator may trust it without",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{
			Type: "object", Required: []string{"host", "environment"}, Properties: map[string]docs.Schema{"host": text, "environment": text, "trust": {Type: "boolean"}}}}}},
		Responses: answers("The domain, and the DNS record it needs")})
	docs.Register("POST", base+"/{id}/domains/{host}/verify", docs.RouteMeta{ID: "VerifyDomain", Summary: "Read the DNS record of a domain, and open the domain", Responses: answers("The domain")})
	docs.Register("DELETE", base+"/{id}/domains/{host}", docs.RouteMeta{ID: "RemoveDomain", Summary: "Take a domain from a project", Responses: answers("Removed")})
}

func (h *Projects) domainRoutes(r chi.Router, g auth.Guard) {
	change := g.RequireProject(access.ProjectUpdate, idParam)
	r.With(g.RequireProject(access.ProjectGet, idParam)).Get("/{id}/domains", h.ListDomains)
	r.With(change).Post("/{id}/domains", h.AddDomain)
	r.With(change).Post("/{id}/domains/{host}/verify", h.VerifyDomain)
	r.With(change).Delete("/{id}/domains/{host}", h.RemoveDomain)
}

func failDomain(w http.ResponseWriter, err error) {
	var wrong *addresses.ErrHost
	switch {
	case errors.As(err, &wrong):
		fail(w, http.StatusBadRequest, "invalid_domain", wrong.Message)
	case errors.Is(err, addresses.ErrNotFound):
		fail(w, http.StatusNotFound, "domain_not_found", "The project does not have that domain")
	case errors.Is(err, addresses.ErrTaken):
		fail(w, http.StatusConflict, "domain_taken", "Another project has that domain")
	default:
		internal(w, "domains", err)
	}
}

// ListDomains handles GET /{id}/domains.
func (h *Projects) ListDomains(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	list, err := h.Addresses.Domains(r.Context(), repository.ID)
	if err != nil {
		failDomain(w, err)
		return
	}
	out := make([]domainView, len(list))
	for i, d := range list {
		out[i] = viewDomain(d)
	}
	response.OK(w, out)
}

// AddDomain handles POST /{id}/domains.
func (h *Projects) AddDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Host, Environment string
		Trust             bool
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "invalid_body", `Send {"host": "api.example.com", "environment": "prod"}`)
		return
	}
	if in.Trust {
		if d := auth.From(r.Context()).May(access.PlatformAdmin, access.Resource{}); !d.Allowed {
			auth.Refuse(w, r, d)
			return
		}
	}
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	added, err := h.Addresses.Add(r.Context(), repository.ID, in.Host, in.Environment, caller(r), in.Trust)
	if err != nil {
		failDomain(w, err)
		return
	}
	log.Printf("projects: %s added the domain %s to %s/%s (trusted: %t)", caller(r), added.Host, repository.ID, added.Environment, in.Trust)
	response.OK(w, viewDomain(added))
}

// VerifyDomain handles POST /{id}/domains/{host}/verify.
func (h *Projects) VerifyDomain(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	d, err := h.Addresses.Verify(r.Context(), repository.ID, chi.URLParam(r, "host"))
	if errors.Is(err, addresses.ErrUnverified) {
		name, value := d.Record()
		fail(w, http.StatusConflict, "domain_not_verified", "The DNS has no TXT record "+name+" with "+value+" yet. A new record can take a while to show")
		return
	}
	if err != nil {
		failDomain(w, err)
		return
	}
	log.Printf("projects: %s verified the domain %s of %s/%s", caller(r), d.Host, repository.ID, d.Environment)
	response.OK(w, viewDomain(d))
}

// RemoveDomain handles DELETE /{id}/domains/{host}.
func (h *Projects) RemoveDomain(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	host := chi.URLParam(r, "host")
	if err := h.Addresses.Remove(r.Context(), repository.ID, host); err != nil {
		failDomain(w, err)
		return
	}
	log.Printf("projects: %s removed the domain %s of %s", caller(r), host, repository.ID)
	response.OK(w, map[string]string{"host": host})
}
