package auth

import (
	"cmaestro-api/internal/api/transport/http/response"
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

type ctxKey struct{}

// From returns the caller of a request that passed through a Require middleware.
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// Guard builds the middleware of an API.
type Guard struct {
	Auth *Authenticator
	// Disabled lets every request through as an administrator. Local development only.
	Disabled bool
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func deny(w http.ResponseWriter, status int, code, msg string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="cactus"`)
	}
	response.Fail(w, response.APIError{Status: status, Code: code, Message: msg})
}

func (g Guard) check(next http.Handler, scope Scope, allow func(p *Principal, r *http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.Disabled {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, adminPrincipal)))
			return
		}
		p, err := g.Auth.Authenticate(r.Context(), bearer(r))
		switch {
		case err == ErrUnauthenticated:
			deny(w, http.StatusUnauthorized, "unauthorized", "A valid API token is required")
			return
		case err != nil:
			log.Printf("auth: %v", err)
			response.Fail(w, response.ErrInternalServer)
			return
		}
		if !p.Has(scope) || !allow(p, r) {
			deny(w, http.StatusForbidden, "forbidden", "This token cannot do that")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// Require lets through callers with scope that are not restricted to a project.
func (g Guard) Require(scope Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return g.check(next, scope, func(p *Principal, _ *http.Request) bool { return !p.Restricted() })
	}
}

// RequireProject lets through callers with scope that may act on the project
// named by project(r). A request that names no project is refused to
// project-restricted tokens.
func (g Guard) RequireProject(scope Scope, project func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return g.check(next, scope, func(p *Principal, r *http.Request) bool {
			if !p.Restricted() {
				return true
			}
			id, err := uuid.Parse(project(r))
			return err == nil && p.AllowsProject(id)
		})
	}
}

// RequireScope only checks scope. The handler MUST check From(ctx).AllowsProject
// once it knows which project the request is about.
func (g Guard) RequireScope(scope Scope) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return g.check(next, scope, func(*Principal, *http.Request) bool { return true })
	}
}
