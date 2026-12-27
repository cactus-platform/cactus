package repositories

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/bootstrap"
	"mime"
	"net/http"

	"github.com/cactus-platform/cactus/access"
	"github.com/go-chi/chi/v5"
)

func RegisterRoutes(r chi.Router, app *bootstrap.App, basePath string) {
	h := NewHandler(app)
	p := newProjects(app)
	g := app.Services.Guard

	docs.Register("GET", basePath, docs.RouteMeta{
		ID: "ListProjects", Summary: "List the projects that you may see",
		Responses: map[string]docs.Response{
			"200": {
				Description: "Projects",
				Content: map[string]docs.Content{
					"application/json": {Schema: docs.Schema{Type: "array", Items: &docs.Schema{Type: "object"}}},
				},
			},
		},
	})

	docs.Register("POST", basePath, docs.RouteMeta{
		ID: "CreateProject", Summary: "Create a project: upload code (multipart), or create it empty (JSON)",
		RequestBody: &docs.RequestBody{
			Required: true,
			Content: map[string]docs.Content{
				"application/json": {Schema: nameSchema},
				"multipart/form-data": {
					Schema: docs.Schema{
						AnyOf: []docs.Schema{
							{
								Type:     "object",
								Required: []string{"platform.cactus.repository.source", "platform.cactus.repository.name"},
								Properties: map[string]docs.Schema{
									"platform.cactus.repository.source": {Type: "string", Format: "binary"},
									"platform.cactus.repository.name":   {Type: "string"},
								},
							},
							{
								Type:     "object",
								Required: []string{"platform.cactus.repository.source", "platform.cactus.repository.id"},
								Properties: map[string]docs.Schema{
									"platform.cactus.repository.source":      {Type: "string", Format: "binary"},
									"platform.cactus.repository.id":          {Type: "string"},
									"platform.cactus.repository.manifest":    {Type: "string"},
									"platform.cactus.deployment.environment": {Type: "string"},
									"platform.cactus.deployment.commit":      {Type: "string"},
									"platform.cactus.deployment.ref":         {Type: "string"},
									"platform.cactus.deployment.dirty":       {Type: "string"},
									"platform.cactus.deployment.rebuild":     {Type: "string"},
								},
							},
						},
					},
				},
			},
		},
		Responses: map[string]docs.Response{
			"201": {Description: "Repository created"},
			"400": {Description: "Invalid request"},
		},
	})

	docs.Register("GET", basePath+"/{id}", docs.RouteMeta{
		ID: "GetProject", Summary: "Get a project and its build status",
		Responses: map[string]docs.Response{
			"200": {Description: "The project"},
			"400": {Description: "Invalid repository ID"},
			"404": {Description: "Repository not found"},
		},
	})

	docs.Register("PATCH", basePath+"/{id}", docs.RouteMeta{
		ID: "UpdateProject", Summary: "Rename a project",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: nameSchema}}},
		Responses: map[string]docs.Response{
			"200": {Description: "Project renamed"},
			"404": {Description: "Repository not found"},
			"409": {Description: "Name already taken"},
		},
	})

	docs.Register("DELETE", basePath+"/{id}", docs.RouteMeta{
		ID: "DeleteProject", Summary: "Delete a project and everything it owns",
		Query: []docs.Query{{Name: "force", Description: "true: also while a build is running"}},
		Responses: map[string]docs.Response{
			"200": {Description: "Project deleted"},
			"404": {Description: "Repository not found"},
			"409": {Description: "A build is running"},
		},
	})

	docs.Register("GET", basePath+"/{id}/environments", docs.RouteMeta{
		ID: "ListEnvironments", Summary: "List the environments of a project and their functions",
		Responses: map[string]docs.Response{
			"200": {Description: "Environments, tags and previews"},
			"404": {Description: "Repository not found"},
		},
	})

	docs.Register("GET", basePath+"/{id}/environments/{environment}", docs.RouteMeta{
		ID: "GetEnvironment", Summary: "Get one environment, tag or preview and its functions",
		Responses: map[string]docs.Response{"200": {Description: "The environment"}, "404": {Description: "No such environment"}},
	})

	registerDeploymentDocs(basePath)
	registerDomainDocs(basePath)
	docs.Register("POST", basePath+"/{id}/missing-files", docs.RouteMeta{
		ID: "FindMissingFiles", Summary: "Ask which files an upload has to contain, because the project never had them",
		RequestBody: &docs.RequestBody{Required: true, Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{
			Type: "object", Required: []string{"files"}, Properties: map[string]docs.Schema{"environment": {Type: "string"}, "files": {Type: "object"}}}}}},
		Responses: map[string]docs.Response{"200": {Description: "The paths of the missing files"}, "400": {Description: "Invalid manifest"}, "404": {Description: "Repository not found"}},
	})

	r.With(g.RequireScope(access.ProjectList)).Get("/", h.List)
	r.With(g.RequireProject(access.ProjectGet, idParam)).Get("/{id}", h.Get)
	r.With(g.RequireScope(access.ProjectDeploy, access.ProjectCreate)).Post("/", byContentType(p.CreateEmpty, h.Create)) // the handlers check the project
	r.With(g.RequireScope(access.ProjectDeploy)).Post("/{id}/missing-files", p.MissingFiles)                             // so does this one
	r.With(g.RequireProject(access.ProjectUpdate, idParam)).Patch("/{id}", p.Rename)
	r.With(g.RequireProject(access.ProjectDelete, idParam)).Delete("/{id}", p.Delete)
	p.environmentRoutes(r, g)
	p.domainRoutes(r, g)
}

var nameSchema = docs.Schema{Type: "object", Required: []string{"name"}, Properties: map[string]docs.Schema{"name": {Type: "string"}}}

// byContentType sends JSON bodies to onJSON and everything else (uploads) to other.
func byContentType(onJSON, other http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind == "application/json" {
			onJSON(w, r)
			return
		}
		other(w, r)
	}
}

func idParam(r *http.Request) string { return chi.URLParam(r, "id") }
