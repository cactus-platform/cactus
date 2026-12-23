package auth

import (
	"cmaestro-api/internal/api/transport/http/response"
	"context"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/cactus-platform/cactus/access"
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

func (g Guard) check(next http.Handler, decide func(p *Principal, r *http.Request) access.Decision) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.Disabled {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, adminPrincipal)))
			return
		}
		secret := r.Header.Get(TokenHeader)
		if secret == "" {
			secret = bearer(r)
		}
		p, err := g.Auth.Authenticate(r.Context(), secret)
		switch {
		case err == ErrUnauthenticated:
			deny(w, http.StatusUnauthorized, "unauthorized", "A valid API token is required")
			return
		case err != nil:
			log.Printf("auth: %v", err)
			response.Fail(w, response.ErrInternalServer)
			return
		}
		if d := decide(p, r); !d.Allowed {
			Refuse(w, r, d)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// Refuse answers 403 and logs why. The caller is not told the reason: it can
// name things they may not know about.
func Refuse(w http.ResponseWriter, r *http.Request, d access.Decision) {
	log.Printf("auth: refused %s %s: %s", r.Method, r.URL.Path, d.Reason)
	deny(w, http.StatusForbidden, "forbidden", "This token cannot do that")
}

// RequireOn lets through callers that may do a on the resource of the request.
func (g Guard) RequireOn(a access.Action, resource func(*http.Request) access.Resource) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return g.check(next, func(p *Principal, r *http.Request) access.Decision { return p.May(a, resource(r)) })
	}
}

// Require lets through callers that may do a on the whole platform.
func (g Guard) Require(a access.Action) func(http.Handler) http.Handler {
	return g.RequireOn(a, func(*http.Request) access.Resource { return access.Resource{} })
}

// RequireProject lets through callers that may do a on the project named by
// project(r). A request that names no project is about the whole platform.
func (g Guard) RequireProject(a access.Action, project func(*http.Request) string) func(http.Handler) http.Handler {
	return g.RequireOn(a, func(r *http.Request) access.Resource {
		id, err := uuid.Parse(project(r))
		if err != nil {
			return access.Resource{}
		}
		return ProjectResource(id)
	})
}

// RequireScope lets through callers that may do one of the actions somewhere.
// The handler MUST call From(ctx).May once it knows what the request is about.
func (g Guard) RequireScope(actions ...access.Action) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return g.check(next, func(p *Principal, _ *http.Request) access.Decision {
			return access.Decision{Allowed: slices.ContainsFunc(actions, p.Has), Reason: p.Name + " may do none of the actions this needs"}
		})
	}
}

// Known lets through everyone Cactus knows.
func (g Guard) Known(next http.Handler) http.Handler {
	return g.check(next, func(p *Principal, _ *http.Request) access.Decision { return access.Decision{Allowed: true} })
}

// Themselves lets through users with a personal token of their own, and no
// function that acts for them.
func (g Guard) Themselves(next http.Handler) http.Handler {
	return g.check(next, func(p *Principal, _ *http.Request) access.Decision {
		return access.Decision{Allowed: p.UserID != uuid.Nil && p.Subject.Function == nil, Reason: p.Name + " is not a user"}
	})
}
