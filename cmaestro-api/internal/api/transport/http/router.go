package httptransport

import (
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/bootstrap"
	"net/http"

	"cmaestro-api/internal/api/transport/http/docs"
	v1 "cmaestro-api/internal/api/v1"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// NewRouter creates a chi router, applies common middleware and registers API routes.
func NewRouter(app *bootstrap.App) *chi.Mux {
	r := chi.NewRouter()

	// common middleware
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	functions := &gateway.Handler{Invoker: app.Services.Invoker, Guard: app.Services.Guard, ProjectID: app.Services.ProjectID, Sockets: app.Services.Sockets,
		Runs: app.Services.Runs, Addresses: app.Services.Addresses}
	r.Use(functions.Hosts) // hosts that are only for functions, before any route of Cactus

	// API docs
	r.Get("/openapi.json", docs.JSON(r))
	r.Get("/docs", docs.UI)

	// versioned API registration
	r.Route("/api", func(sr chi.Router) {
		sr.Route("/v1", func(rchi chi.Router) {
			v1.RegisterRoutes(rchi, app, "/api/v1")
		})
	})

	// function invocations: /run/{project}/{alias}/... and /a/{project}/{alias}/..., and by name at /call
	functions.Register(r)

	// what the scheduler asks
	app.Services.Runs.Register(r)

	// healthcheck
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		resp := map[string]any{
			"status": "ok",
			"core": map[string]any{
				"registry": "ok",
			},
			"time": 6,
		}

		response.OK(w, resp)
	})

	return r
}
