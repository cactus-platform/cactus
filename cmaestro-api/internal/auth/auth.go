// Package auth authenticates API callers with bearer tokens.
//
// A token is "cact_" followed by 32 random bytes. Only its SHA-256 is stored.
// A static admin token from the environment bootstraps the system and is the
// recovery path; every other token is created through the API.
package auth

import (
	"cmaestro-api/internal/people"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

// Scope is what an API token is created with: a coarse name for the actions below.
type Scope = access.Action

const (
	ScopeAdmin  Scope = "admin"  // everything, including managing tokens
	ScopeDeploy Scope = "deploy" // upload code, read build status, bind repositories
	ScopeLogs   Scope = "logs"   // read function logs
	ScopeInvoke Scope = "invoke" // call functions that are not public
)

// scopeActions are the actions each scope allows, besides itself.
var scopeActions = map[Scope]access.Actions{
	ScopeAdmin: with(access.Everything(), ScopeDeploy, ScopeLogs, ScopeInvoke),
	ScopeDeploy: access.NewActions(
		access.ProjectList, access.ProjectGet, access.ProjectCreate, access.ProjectUpdate, access.ProjectDeploy,
		access.BindingGet, access.BindingSet,
		access.EnvironmentList, access.EnvironmentGet, access.EnvironmentRetire,
		access.VariableList, access.VariableGet, access.VariableSet, access.VariableDelete,
		access.FunctionList, access.FunctionGet,
	),
	ScopeLogs:   access.NewActions(access.LogRead, access.TelemetryRead),
	ScopeInvoke: access.NewActions(access.FunctionInvoke),
}

func with(actions access.Actions, more ...access.Action) access.Actions {
	for _, a := range more {
		actions[a] = true
	}
	return actions
}

// grant is what scope allows on what on matches.
func grant(scope Scope, on access.Pattern) access.Grant {
	actions := access.NewActions(scope)
	for a := range scopeActions[scope] {
		actions[a] = true
	}
	return access.Grant{Actions: actions, On: on, From: "token scope " + string(scope)}
}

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
	Project uuid.UUID // zero: not restricted to one project
	Subject access.Subject
	User    string // how a pass refers to the person, empty without one
	// UserID is the user behind a personal token, also when a function acts for
	// them. Zero for API tokens.
	UserID    uuid.UUID
	ExpiresAt *time.Time // of the personal token
	// Pass is what a function showed. Zero for everyone else.
	Pass pass.Pass
}

func person(name string, grants ...access.Grant) access.Subject {
	return access.Subject{Person: &access.Person{Name: name, Grants: grants}}
}

// Has reports whether the caller may do a on some resource.
func (p *Principal) Has(a access.Action) bool { return p != nil && access.Holds(p.Subject, a) }

// May decides whether the caller may do a on a resource.
func (p *Principal) May(a access.Action, on access.Resource) access.Decision {
	if p == nil {
		return access.Allow(access.Subject{}, a, on)
	}
	return access.Allow(p.Subject, a, on)
}

// ProjectResource is the project id as a resource. The zero id is the platform.
func ProjectResource(id uuid.UUID) access.Resource {
	if id == uuid.Nil {
		return access.Resource{}
	}
	return access.Resource{Project: id.String()}
}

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
	// Passes, Functions and TokenByID let functions act with the pass of a call.
	Passes    pass.Keys
	Functions Functions
	TokenByID TokenByID
	// People are the users with personal tokens. Optional.
	People people.People
	Now    func() time.Time
}

func (a *Authenticator) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

const adminName = "bootstrap admin"

var adminPrincipal = &Principal{Name: adminName, User: adminRef, Subject: person(adminName, grant(ScopeAdmin, access.Anywhere))}

// Authenticate returns the caller behind a bearer secret.
func (a *Authenticator) Authenticate(ctx context.Context, secret string) (*Principal, error) {
	if secret == "" {
		return nil, ErrUnauthenticated
	}
	if a.Admin != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(a.Admin)) == 1 {
		return adminPrincipal, nil
	}
	if strings.HasPrefix(secret, pass.Prefix) {
		return a.byPass(ctx, secret)
	}
	if !strings.HasPrefix(secret, Prefix) {
		return nil, ErrUnauthenticated
	}
	t, err := a.Tokens.TokenByHash(ctx, Hash(secret))
	if errors.Is(err, coreRepositories.ErrTokenNotFound) {
		if a.People.Store == nil {
			return nil, ErrUnauthenticated
		}
		return personal(a.People.ByHash(ctx, Hash(secret)))
	}
	if err != nil {
		return nil, err
	}
	return a.holder(ctx, t)
}

// personal returns the user behind a personal token as a caller.
func personal(h *people.Holder, err error) (*Principal, error) {
	if errors.Is(err, people.ErrNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	return &Principal{
		TokenID: h.Token.ID, Name: h.User.Name, Subject: access.Subject{Person: h.Person},
		User: personalRef + h.Token.ID.String(), UserID: h.User.ID, ExpiresAt: h.Token.ExpiresAt,
	}, nil
}

// holder returns the caller that a token stands for, if it is still valid.
func (a *Authenticator) holder(ctx context.Context, t *models.APIToken) (*Principal, error) {
	now := a.now()
	if t.RevokedAt != nil || (t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)) {
		return nil, ErrUnauthenticated
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_ = a.Tokens.TouchToken(ctx, t.ID, now) // best effort, and at most once a minute per token
	}
	on := access.Anywhere
	if t.ProjectID != uuid.Nil {
		on = access.InProject(t.ProjectID.String())
	}
	var grants []access.Grant
	for _, s := range strings.Split(t.Scopes, ",") {
		if s = strings.TrimSpace(s); s != "" {
			grants = append(grants, grant(Scope(s), on))
		}
	}
	return &Principal{TokenID: t.ID, Name: t.Name, Project: t.ProjectID, Subject: person(t.Name, grants...), User: tokenRef + t.ID.String()}, nil
}
