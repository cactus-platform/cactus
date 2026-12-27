package v1

import (
	"cmaestro-api/internal/api/v1/handlers/env"
	"cmaestro-api/internal/api/v1/handlers/functions"
	"cmaestro-api/internal/api/v1/handlers/hooks"
	"cmaestro-api/internal/api/v1/handlers/logs"
	"cmaestro-api/internal/api/v1/handlers/people"
	"cmaestro-api/internal/api/v1/handlers/repositories"
	"cmaestro-api/internal/api/v1/handlers/runs"
	"cmaestro-api/internal/api/v1/handlers/settings"
	"cmaestro-api/internal/api/v1/handlers/stack"
	"cmaestro-api/internal/api/v1/handlers/telemetry"
	"cmaestro-api/internal/api/v1/handlers/tokens"
	"cmaestro-api/internal/bootstrap"

	"github.com/go-chi/chi/v5"
)

// RegisterRoutes registers v1 routes onto the provided router.
func RegisterRoutes(r chi.Router, app *bootstrap.App, basePath string) {
	people.RegisterRoutes(r, app, basePath)
	stack.RegisterRoutes(r, app, basePath)

	r.Route("/functions", func(r chi.Router) {
		functions.RegisterRoutes(r, app, basePath+"/functions")
	})

	r.Route("/logs", func(r chi.Router) {
		logs.RegisterRoutes(r, app, basePath+"/logs")
	})

	r.Route("/runs", func(r chi.Router) {
		runs.RegisterRoutes(r, app, basePath+"/runs")
	})

	r.Route("/hooks", func(r chi.Router) {
		hooks.RegisterRoutes(r, app, basePath+"/hooks")
	})

	r.Route("/bindings", func(r chi.Router) {
		hooks.RegisterBindingRoutes(r, app, basePath+"/bindings")
	})

	r.Route("/env", func(r chi.Router) {
		env.RegisterRoutes(r, app, basePath+"/env")
	})

	r.Route("/telemetry", func(r chi.Router) {
		telemetry.RegisterRoutes(r, app, basePath+"/telemetry")
	})

	r.Route("/settings", func(r chi.Router) {
		settings.RegisterRoutes(r, app, basePath+"/settings")
	})

	r.Route("/tokens", func(r chi.Router) {
		tokens.RegisterRoutes(r, app, basePath+"/tokens")
	})

	r.Route("/repositories", func(r chi.Router) {
		repositories.RegisterRoutes(r, app, basePath+"/repositories")
	})
}
