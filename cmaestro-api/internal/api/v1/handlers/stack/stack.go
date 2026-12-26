// Package stack serves the state of the services that Cactus runs on.
package stack

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/stack"
	"net/http"

	"github.com/cactus-platform/cactus/access"
	"github.com/go-chi/chi/v5"
)

// RegisterRoutes mounts GET /stack.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	docs.Register("GET", base+"/stack", docs.RouteMeta{
		ID: "ReadStack", Summary: "Read the state of the services that Cactus runs on",
		Responses: map[string]docs.Response{"200": {Description: "The services, and what needs them. The state is ok, down or not_set_up"}, "403": {Description: "Only for administrators"}},
	})
	routes(r, app.Services.Guard, app.Services.Stack)
}

func routes(r chi.Router, g auth.Guard, s *stack.Stack) {
	r.With(g.Require(access.PlatformAdmin)).Get("/stack", func(w http.ResponseWriter, r *http.Request) {
		response.OK(w, s.Read(r.Context()))
	})
}
