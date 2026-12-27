package repositories

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/deployments"
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/people"
	"cmaestro-api/internal/sources"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// StatusEmpty is the status of a project that has no code yet.
const StatusEmpty = "empty"

const maxProjectName = 100

// Projects serves the project lifecycle: create without code, rename, delete,
// and the listing of what a project currently serves.
type Projects struct {
	Repositories interface {
		Create(ctx context.Context, repository *models.Repository) error
		Get(ctx context.Context, id uuid.UUID) (*models.Repository, error)
	}
	Records coreRepositories.ProjectRepository
	Ingest  interface {
		Delete(ctx context.Context, repository *models.Repository) error
	}
	Catalog catalog.Store
	// Secrets, Archives and Instances are what a deletion cleans up besides the records.
	Secrets  envconn.Registry
	Archives interface {
		DeletePrefix(ctx context.Context, prefix string) (int, error)
	}
	Instances interface{ RetireProject(project crn.CRN) }
	People    people.People
	Settings  forgetter
	// History is what is kept about calls. Optional.
	History forgetter
	// Deployments are the records, and Switch changes what environments serve.
	Deployments deployments.Store
	Sources     sources.Store // files of earlier uploads
	Switch      switcher
	Runs        forgetter // the scheduler
	Addresses   *addresses.Service
}

type forgetter interface {
	Forget(ctx context.Context, project string) error
}

func newProjects(app *bootstrap.App) *Projects {
	p := &Projects{
		Repositories: app.Services.Repository,
		Records:      app.Repositories.Project,
		Runs:         app.Services.Runs.Scheduler,
		Ingest:       app.Services.Ingest,
		Catalog:      app.Services.Catalog.Store,
		Secrets:      app.Services.Secrets,
		Archives:     app.Connections.ArtifactStore,
		Instances:    app.Services.Invoker,
		People:       app.Services.People,
		Settings:     app.Services.Settings,
		Sources:      app.Services.Sources,
		Addresses:    app.Services.Addresses,
	}
	if app.Services.Ingestor != nil {
		p.Deployments, p.Switch = app.Services.Ingestor.Records, app.Services.Ingestor
	}
	if app.Services.History != nil {
		p.History = app.Services.History
	}
	return p
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	response.Fail(w, response.APIError{Status: status, Code: code, Message: msg})
}

func internal(w http.ResponseWriter, what string, err error) {
	log.Printf("projects: %s: %v", what, err)
	response.Fail(w, response.ErrInternalServer)
}

func caller(r *http.Request) string {
	if p := auth.From(r.Context()); p != nil {
		return p.Name
	}
	return "?"
}

// readName decodes {"name": "..."} and checks it is free for project except.
func (h *Projects) readName(w http.ResponseWriter, r *http.Request, except uuid.UUID) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "invalid_body", `Send {"name": "..."}`)
		return "", false
	}
	name := strings.TrimSpace(in.Name)
	// A name shaped like an id would be ambiguous wherever either is accepted.
	if _, err := uuid.Parse(name); err == nil || name == "" || len(name) > maxProjectName || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		fail(w, http.StatusBadRequest, "invalid_name", "Names are 1 to 100 printable characters and are not a UUID")
		return "", false
	}
	taken, err := h.Records.NameTaken(r.Context(), name, except)
	if err != nil {
		internal(w, "checking the name", err)
		return "", false
	}
	if taken {
		fail(w, http.StatusConflict, "name_taken", "Another project already has that name")
		return "", false
	}
	return name, true
}

// project loads the project named by the {id} path parameter.
func (h *Projects) project(w http.ResponseWriter, r *http.Request) (*models.Repository, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_repository_id", "Invalid repository ID")
		return nil, false
	}
	repository, err := h.Repositories.Get(r.Context(), id)
	if errors.Is(err, coreRepositories.ErrRepositoryNotFound) {
		fail(w, http.StatusNotFound, "repository_not_found", "Repository not found")
		return nil, false
	}
	if err != nil {
		internal(w, "lookup", err)
		return nil, false
	}
	return repository, true
}

// CreateEmpty handles POST / with {"name": "..."}: a project without code yet,
// so that it can be configured (secrets, git binding) before the first deploy.
func (h *Projects) CreateEmpty(w http.ResponseWriter, r *http.Request) {
	if d := auth.From(r.Context()).May(access.ProjectCreate, access.Resource{}); !d.Allowed {
		log.Printf("projects: refused to create a project: %s", d.Reason)
		fail(w, http.StatusForbidden, "forbidden", "This token cannot create projects")
		return
	}
	name, ok := h.readName(w, r, uuid.Nil)
	if !ok {
		return
	}
	now := time.Now()
	repository := &models.Repository{ID: uuid.New(), Name: name, Status: StatusEmpty, CreatedAt: now, UpdatedAt: now}
	if err := own(r.Context(), h.People, repository.ID); err != nil {
		internal(w, "making the creator an owner", err)
		return
	}
	if err := h.Repositories.Create(r.Context(), repository); err != nil {
		internal(w, "create", err)
		return
	}
	log.Printf("projects: %s created %s (%q)", caller(r), repository.ID, name)
	response.Created(w, map[string]any{"status": repository.Status, "repository": repository})
}

// own makes the user who creates a project its owner. API tokens have the rights
// they were made with. It runs first: a role on a project that is then not
// created gives nothing, but a project without an owner would be out of reach.
func own(ctx context.Context, p people.People, project uuid.UUID) error {
	user := auth.From(ctx).UserID
	if user == uuid.Nil {
		return nil
	}
	_, err := p.Assign(ctx, user, false, people.RoleOwner, project.String(), func(id string) (string, error) { return id, nil })
	return err
}

// Rename handles PATCH /{id} with {"name": "..."}.
func (h *Projects) Rename(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	name, ok := h.readName(w, r, repository.ID)
	if !ok {
		return
	}
	err := h.Records.Rename(r.Context(), repository.ID, name)
	if errors.Is(err, coreRepositories.ErrRepositoryNameTaken) {
		fail(w, http.StatusConflict, "name_taken", "Another project already has that name")
		return
	}
	if err != nil {
		internal(w, "rename", err)
		return
	}
	log.Printf("projects: %s renamed %s from %q to %q", caller(r), repository.ID, repository.Name, name)
	repository.Name = name
	response.OK(w, repository)
}

// Delete handles DELETE /{id}. Secrets and archives go first and the records
// last, so a deletion that fails half way can simply be run again. A project
// being built is refused unless ?force=true (a build that died with the API
// would otherwise block deletion forever).
func (h *Projects) Delete(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	building := repository.Status == string(models.IngestStatusPending) || repository.Status == string(ingest.StatusBuilding)
	if building && r.URL.Query().Get("force") != "true" {
		fail(w, http.StatusConflict, "build_in_progress", "A build is running: wait for it to finish, or force the deletion")
		return
	}
	id := repository.ID
	project := ingest.ProjectCRN(id)

	secrets := 0
	if c, err := h.Secrets.Get(envconn.DefaultConnector); err == nil {
		if purger, ok := c.(envconn.Purger); ok {
			if secrets, err = purger.Purge(r.Context(), id.String()); err != nil {
				internal(w, "deleting secrets", err)
				return
			}
		}
	}
	for _, prefix := range []string{
		"uploads/repositories/" + id.String(),
		"changes/" + project.Tenant.String() + "/" + id.String(),
	} {
		if _, err := h.Archives.DeletePrefix(r.Context(), prefix); err != nil {
			internal(w, "deleting archives", err)
			return
		}
	}
	if err := h.Records.Delete(r.Context(), id); err != nil {
		internal(w, "deleting records", err)
		return
	}
	// The project is gone from here on: what is left cannot fail the request.
	if err := h.Ingest.Delete(r.Context(), repository); err != nil {
		log.Printf("projects: %s: forgetting the build status: %v", id, err)
	}
	h.Instances.RetireProject(project)
	if h.Settings != nil {
		if err := h.Settings.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its settings: %v", id, err)
		}
	}
	if h.History != nil {
		if err := h.History.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its calls and logs, which expire by themselves: %v", id, err)
		}
	}
	if h.Deployments != nil {
		if err := h.Deployments.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its deployments: %v", id, err)
		}
	}
	if h.Sources != nil {
		if err := h.Sources.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its files: %v", id, err)
		}
	}
	if h.Addresses != nil {
		if err := h.Addresses.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its domains: %v", id, err)
		}
	}
	if h.Runs != nil {
		if err := h.Runs.Forget(r.Context(), id.String()); err != nil {
			log.Printf("projects: %s: forgetting its runs, which expire by themselves: %v", id, err)
		}
	}
	if h.People.Store != nil {
		if err := h.People.Store.ForgetProject(r.Context(), id); err != nil {
			log.Printf("projects: %s: forgetting its roles and limit: %v", id, err)
		}
	}
	log.Printf("projects: %s deleted %s (%q, secrets removed: %d)", caller(r), id, repository.Name, secrets)
	response.OK(w, map[string]any{"id": id, "name": repository.Name, "secrets_removed": secrets})
}

type environmentView struct {
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	UpdatedAt time.Time      `json:"updated_at"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
	Functions []functionView `json:"functions"`
	// Deployment is what it serves, unless that is from before they were recorded.
	Deployment *deploymentView `json:"deployment,omitempty"`
	// Stage is its position among the stages of the project, from 1.
	Stage int `json:"stage,omitempty"`
	// Restricted environments serve real users.
	Restricted bool `json:"restricted"`
	// Addresses are where its functions answer, the nicest first.
	Addresses []string `json:"addresses,omitempty"`
}

type functionView struct {
	Name   string   `json:"name"`
	Routes []string `json:"routes"` // "GET /orders/{id}", relative to the environment
}

// Environments handles GET /{id}/environments: the environments, tags and
// previews of a project and the functions each one serves.
func (h *Projects) Environments(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	aliases, err := h.Records.ListAliases(r.Context(), repository.ID)
	if err != nil {
		internal(w, "listing environments", err)
		return
	}
	stages, err := h.stages(r.Context(), repository.ID)
	if err != nil {
		internal(w, "reading the stages", err)
		return
	}
	project := ingest.ProjectCRN(repository.ID)
	out := make([]environmentView, 0, len(aliases))
	for _, a := range aliases {
		if !sees(r, access.Resource{Project: repository.ID.String(), Environment: a.Name}) {
			continue
		}
		alias, err := h.Catalog.Alias(r.Context(), project, a.Name)
		if errors.Is(err, catalog.ErrNotFound) { // retired in the meantime
			continue
		}
		var view environmentView
		if err == nil {
			view, err = h.describe(r, repository, alias, stages)
		}
		if err != nil {
			internal(w, "reading environment "+a.Name, err)
			return
		}
		view.Functions = slices.DeleteFunc(view.Functions, func(f functionView) bool {
			return !sees(r, access.Resource{Project: repository.ID.String(), Environment: a.Name, Function: f.Name})
		})
		out = append(out, view)
	}
	response.OK(w, out)
}

func (h *Projects) stages(ctx context.Context, project uuid.UUID) ([]string, error) {
	if h.Deployments == nil {
		return nil, nil
	}
	return ingest.Stages(ctx, h.Deployments, project)
}

// describe returns everything about what an alias serves.
func (h *Projects) describe(r *http.Request, repository *models.Repository, alias catalog.Alias, stages []string) (environmentView, error) {
	ctx, project := r.Context(), repository.ID
	view := environmentView{
		Name: alias.Name, Kind: string(alias.Kind), UpdatedAt: alias.UpdatedAt,
		Addresses: h.Addresses.Of(ctx, addresses.Project{ID: project, Name: repository.Name}, alias.Name),
	}
	if !alias.ExpiresAt.IsZero() {
		view.ExpiresAt = &alias.ExpiresAt
	}
	release, err := h.Catalog.Release(ctx, alias.Release)
	if err != nil {
		return view, err
	}
	view.Restricted = ingest.RestrictedAlias(alias, release)
	if view.Functions, err = h.functions(ctx, release); err != nil {
		return view, err
	}
	if alias.Kind == catalog.AliasEnv {
		view.Stage = slices.Index(stages, alias.Name) + 1
	}
	if h.Deployments != nil {
		live, err := ingest.Live(ctx, h.Deployments, project, alias.Name, alias.Release)
		if err != nil && !errors.Is(err, deployments.ErrNotFound) {
			return view, err
		}
		if err == nil {
			d := viewDeployment(live)
			view.Deployment = &d
		}
	}
	return view, nil
}

// sees reports whether the caller may see something in a list. Someone with
// rights on one environment sees that one.
func sees(r *http.Request, on access.Resource) bool {
	return auth.From(r.Context()).May(access.EnvironmentList, on).Allowed
}

// Environment handles GET /{id}/environments/{environment}.
func (h *Projects) Environment(w http.ResponseWriter, r *http.Request) {
	repository, ok := h.project(w, r)
	if !ok {
		return
	}
	project := ingest.ProjectCRN(repository.ID)
	alias, err := h.Catalog.Alias(r.Context(), project, environmentParam(r))
	if errors.Is(err, catalog.ErrNotFound) {
		fail(w, http.StatusNotFound, "environment_not_found", "The project has no environment, tag or preview of that name")
		return
	}
	if err != nil {
		internal(w, "reading an environment", err)
		return
	}
	stages, err := h.stages(r.Context(), repository.ID)
	if err != nil {
		internal(w, "reading the stages", err)
		return
	}
	view, err := h.describe(r, repository, alias, stages)
	if err != nil {
		internal(w, "reading environment "+alias.Name, err)
		return
	}
	response.OK(w, view)
}

// environmentParam reads a name that can have slashes, sent as %2F: the names of
// previews do.
func environmentParam(r *http.Request) string {
	s := chi.URLParam(r, "environment")
	if name, err := url.PathUnescape(s); err == nil {
		return name
	}
	return s
}

func (h *Projects) functions(ctx context.Context, release catalog.Release) ([]functionView, error) {
	targets, err := invoke.CatalogTargets{Store: h.Catalog}.Targets(ctx, release)
	if err != nil {
		return nil, err
	}
	table, err := endpoint.Compile(targets)
	if err != nil {
		return nil, err
	}
	routes := map[string][]string{}
	for _, route := range table.Routes() {
		fn := route.Target.Spec.Name
		routes[fn] = append(routes[fn], route.Method+" "+route.Pattern)
	}
	out := make([]functionView, 0, len(targets))
	for _, t := range targets {
		found := routes[t.Spec.Name]
		sort.Strings(found)
		if found == nil {
			found = []string{}
		}
		out = append(out, functionView{Name: t.Spec.Name, Routes: found})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
