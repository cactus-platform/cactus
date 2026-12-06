// Package auth authenticates API callers with bearer tokens.
//
// A token is "cact_" followed by 32 random bytes. Only its SHA-256 is stored.
// A static admin token from the environment bootstraps the system and is the
// recovery path; every other token is created through the API.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

// Scope is a permission.
type Scope string

const (
	ScopeAdmin  Scope = "admin"  // everything, including managing tokens
	ScopeDeploy Scope = "deploy" // upload code, read build status, bind repositories
	ScopeLogs   Scope = "logs"   // read function logs
	ScopeInvoke Scope = "invoke" // reserved for authenticated function calls
)

// ValidScope reports whether s is a known scope.
func ValidScope(s Scope) bool {
	switch s {
	case ScopeAdmin, ScopeDeploy, ScopeLogs, ScopeInvoke:
		return true
	}
	return false
}

// Prefix starts every token.
const Prefix = "cact_"

// Errors.
var (
	ErrUnauthenticated = errors.New("auth: missing or invalid token")
	ErrForbidden       = errors.New("auth: not allowed")
)

// NewToken returns a fresh token secret.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// Hash is what is stored for a token secret.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Principal is an authenticated caller.
type Principal struct {
	TokenID uuid.UUID
	Name    string
	scopes  map[Scope]bool
	Project uuid.UUID // zero: not restricted to one project
}

// Has reports whether the caller may use scope.
func (p *Principal) Has(s Scope) bool { return p != nil && (p.scopes[ScopeAdmin] || p.scopes[s]) }

// Restricted reports whether the caller is limited to one project.
func (p *Principal) Restricted() bool { return p.Project != uuid.Nil }

// AllowsProject reports whether the caller may act on project id. A new project
// (the zero id) can only be created by unrestricted callers.
func (p *Principal) AllowsProject(id uuid.UUID) bool {
	if p == nil {
		return false
	}
	return !p.Restricted() || (id != uuid.Nil && id == p.Project)
}

// Tokens is the token store.
type Tokens interface {
	TokenByHash(ctx context.Context, hash string) (*models.APIToken, error)
	TouchToken(ctx context.Context, id uuid.UUID, at time.Time) error
}

// Authenticator validates bearer tokens.
type Authenticator struct {
	Tokens Tokens
	// Admin is the static bootstrap token. Empty disables it.
	Admin string
	Now   func() time.Time
}

func (a *Authenticator) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

var adminPrincipal = &Principal{Name: "bootstrap admin", scopes: map[Scope]bool{ScopeAdmin: true}}

// Authenticate returns the caller behind a bearer secret.
func (a *Authenticator) Authenticate(ctx context.Context, secret string) (*Principal, error) {
	if secret == "" {
		return nil, ErrUnauthenticated
	}
	if a.Admin != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(a.Admin)) == 1 {
		return adminPrincipal, nil
	}
	if !strings.HasPrefix(secret, Prefix) {
		return nil, ErrUnauthenticated
	}
	t, err := a.Tokens.TokenByHash(ctx, Hash(secret))
	if errors.Is(err, coreRepositories.ErrTokenNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	now := a.now()
	if t.RevokedAt != nil || (t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)) {
		return nil, ErrUnauthenticated
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_ = a.Tokens.TouchToken(ctx, t.ID, now) // best effort, and at most once a minute per token
	}
	p := &Principal{TokenID: t.ID, Name: t.Name, Project: t.ProjectID, scopes: map[Scope]bool{}}
	for _, s := range strings.Split(t.Scopes, ",") {
		if s = strings.TrimSpace(s); s != "" {
			p.scopes[Scope(s)] = true
		}
	}
	return p, nil
}
