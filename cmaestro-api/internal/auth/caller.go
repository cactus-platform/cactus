package auth

import (
	"cmaestro-api/internal/api/transport/http/response"
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

// TokenHeader carries a token or a pass. Cactus removes it from every request
// before a function runs.
const TokenHeader = "X-Cactus-Token"

// How a pass refers to the person a call is made for.
const (
	adminRef    = "admin"
	tokenRef    = "token:"
	personalRef = "personal:" // the token, not the user: revoking it must stop its calls
)

// Functions tells what a function may do now (invoke.Invoker).
type Functions interface {
	Identity(ctx context.Context, id access.Resource) (*access.Function, error)
}

// byPass returns the function behind a pass and the person it acts for. Only who
// they are comes from the pass: what they may do is looked up.
func (a *Authenticator) byPass(ctx context.Context, secret string) (*Principal, error) {
	p, err := a.Passes.Verify(secret, a.now())
	if err != nil || a.Functions == nil {
		return nil, ErrUnauthenticated
	}
	id := access.Resource{Project: p.Project, Environment: p.Environment, Function: p.Function}
	fn, err := a.Functions.Identity(ctx, id)
	if errors.Is(err, invoke.ErrNoFunction) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	out := &Principal{Name: id.String(), Subject: access.Subject{Function: fn}, Pass: p}
	if p.User == "" {
		return out, nil
	}
	person, err := a.byRef(ctx, p.User)
	if err != nil {
		return nil, err
	}
	out.Name, out.User, out.UserID, out.Subject.Person = id.String()+" for "+person.Name, person.User, person.UserID, person.Subject.Person
	return out, nil
}

func (a *Authenticator) byRef(ctx context.Context, ref string) (*Principal, error) {
	if ref == adminRef {
		if a.Admin == "" {
			return nil, ErrUnauthenticated
		}
		return adminPrincipal, nil
	}
	if s, ok := strings.CutPrefix(ref, personalRef); ok {
		id, err := uuid.Parse(s)
		if err != nil || a.People.Store == nil {
			return nil, ErrUnauthenticated
		}
		return personal(a.People.ByTokenID(ctx, id))
	}
	s, ok := strings.CutPrefix(ref, tokenRef)
	id, err := uuid.Parse(s)
	if !ok || err != nil || a.TokenByID == nil {
		return nil, ErrUnauthenticated
	}
	t, err := a.TokenByID(ctx, id)
	if errors.Is(err, coreRepositories.ErrTokenNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	return a.holder(ctx, t)
}

// TokenByID is how a token is found again from the pass made for it.
type TokenByID func(ctx context.Context, id uuid.UUID) (*models.APIToken, error)

// ours reports whether secret was made by Cactus. Anything else in an
// Authorization header is for the function.
func (a *Authenticator) ours(secret string) bool {
	return strings.HasPrefix(secret, Prefix) || strings.HasPrefix(secret, pass.Prefix) ||
		a.Admin != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(a.Admin)) == 1
}

// Caller returns who calls a function, nil when the request does not say. It
// removes the token or pass from the request: functions must never see one.
func (g Guard) Caller(r *http.Request) (*Principal, error) {
	secret := r.Header.Get(TokenHeader)
	r.Header.Del(TokenHeader)
	if b := bearer(r); g.Auth != nil && b != "" && g.Auth.ours(b) {
		r.Header.Del("Authorization")
		if secret == "" {
			secret = b
		}
	}
	if g.Disabled {
		return adminPrincipal, nil
	}
	if secret == "" || g.Auth == nil {
		return nil, nil
	}
	return g.Auth.Authenticate(r.Context(), secret)
}

// CallFunctions identifies who calls a function for the handler, through From.
// A request without a token goes on: the function may be public.
func (g Guard) CallFunctions(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := g.Caller(r)
		switch {
		case err == ErrUnauthenticated:
			deny(w, http.StatusUnauthorized, "unauthorized", "This token is not valid, or no longer")
			return
		case err != nil:
			log.Printf("auth: %v", err)
			response.Fail(w, response.APIError{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "Access cannot be checked"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// Caller is p as the invoker needs it. Nil is nobody.
func (p *Principal) Caller() invoke.Caller {
	if p == nil {
		return invoke.Caller{}
	}
	return invoke.Caller{Subject: p.Subject, User: p.User, Invocation: p.Pass.Invocation, Trace: p.Pass.Trace, Debug: p.Pass.Debug, Chain: p.Pass.Chain}
}
