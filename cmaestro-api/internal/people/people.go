package people

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/google/uuid"
)

// Roles for the whole platform. No function can use them, whomever it acts for,
// except to create projects.
const (
	RoleAdmin   = "admin"   // everything
	RoleCreator = "creator" // create projects, and own the ones created
	RoleOwner   = "owner"
)

// PlatformRole reports whether a role is about the platform, not about projects.
func PlatformRole(role string) bool { return role == RoleAdmin || role == RoleCreator }

// RoleNames are the roles that can be given.
func RoleNames() []string { return append(access.RoleNames(), RoleAdmin, RoleCreator) }

func roleActions(role string) (access.Actions, bool) {
	switch role {
	case RoleAdmin:
		return access.Everything(), true
	case RoleCreator:
		return access.NewActions(access.ProjectCreate), true
	}
	return access.Role(role)
}

// People answers what users may do.
type People struct {
	Store Store
	Now   func() time.Time
}

func (p People) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Holder is a user calling with a personal token.
type Holder struct {
	Token  Token
	User   User
	Person *access.Person
}

// ByHash returns the user with a token, from the hash of its secret. A token that
// is revoked or expired, or whose user is disabled, is ErrNotFound.
func (p People) ByHash(ctx context.Context, hash string) (*Holder, error) {
	t, err := p.Store.TokenByHash(ctx, hash)
	return p.holder(ctx, t, err)
}

// ByTokenID does the same from the id of a token.
func (p People) ByTokenID(ctx context.Context, id uuid.UUID) (*Holder, error) {
	t, err := p.Store.Token(ctx, id)
	return p.holder(ctx, t, err)
}

func (p People) holder(ctx context.Context, t *Token, err error) (*Holder, error) {
	if err != nil {
		return nil, err
	}
	now := p.now()
	if t.RevokedAt != nil || t.ExpiresAt != nil && !now.Before(*t.ExpiresAt) {
		return nil, ErrNotFound
	}
	u, err := p.Store.User(ctx, t.UserID)
	if err != nil {
		return nil, err
	}
	person, err := p.Person(ctx, *u)
	if err != nil {
		return nil, err
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_ = p.Store.TouchToken(ctx, t.ID, now) // best effort
	}
	return &Holder{Token: *t, User: *u, Person: person}, nil
}

// Person returns a user with their own rights and those of their groups.
func (p People) Person(ctx context.Context, u User) (*access.Person, error) {
	if u.DisabledAt != nil {
		return nil, ErrNotFound
	}
	groups, err := p.Store.GroupsOf(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	holders, names := []uuid.UUID{u.ID}, map[uuid.UUID]string{}
	for _, g := range groups {
		holders, names[g.ID] = append(holders, g.ID), g.Name
	}
	given, err := p.Store.AssignmentsOf(ctx, holders)
	if err != nil {
		return nil, err
	}
	out := &access.Person{Name: u.Name}
	for _, a := range given {
		g, err := a.grant()
		if err != nil {
			return nil, err
		}
		if a.Group {
			g.From += ", group " + names[a.Holder]
		}
		out.Grants = append(out.Grants, g)
	}
	return out, nil
}

func (a Assignment) grant() (access.Grant, error) {
	actions, ok := roleActions(a.Role)
	if !ok {
		return access.Grant{}, fmt.Errorf("people: assignment %s has the unknown role %q", a.ID, a.Role)
	}
	if PlatformRole(a.Role) {
		return access.Grant{Actions: actions, On: access.Anywhere, From: a.Role}, nil
	}
	on, err := access.ParsePattern(a.On)
	if err != nil {
		return access.Grant{}, fmt.Errorf("people: assignment %s: %w", a.ID, err)
	}
	return access.Grant{Actions: actions, On: on, From: a.Role + " on " + a.On}, nil
}

// Assign gives a role on what a pattern matches. projectID resolves the name of
// its project.
func (p People) Assign(ctx context.Context, holder uuid.UUID, group bool, role, on string, projectID func(string) (string, error)) (*Assignment, error) {
	if _, ok := roleActions(role); !ok {
		return nil, invalid("unknown role %q: use one of %s", role, strings.Join(RoleNames(), ", "))
	}
	a := &Assignment{ID: uuid.New(), Holder: holder, Group: group, Role: role, CreatedAt: p.now()}
	if PlatformRole(role) {
		if on != "" {
			return nil, invalid("%s is about the whole platform, not about %q", role, on)
		}
	} else {
		if on == "" {
			return nil, invalid("say what %s is about: a project, or a pattern such as shop/prod", role)
		}
		pattern, err := access.ParsePattern(on)
		if err != nil {
			return nil, invalid("%v", err)
		}
		if pattern, err = pattern.Resolve(projectID); err != nil {
			return nil, err
		}
		a.On = pattern.String()
		if pattern.Project != access.Anywhere.Project {
			a.Project = pattern.Project
		}
	}
	same, err := p.Store.AssignmentsOf(ctx, []uuid.UUID{holder})
	if err != nil {
		return nil, err
	}
	for _, other := range same {
		if other.Role == a.Role && other.On == a.On {
			return &other, nil
		}
	}
	return a, p.Store.SaveAssignment(ctx, a)
}

// Limits returns what the functions of a project may do at most.
func (p People) Limits(ctx context.Context, project string) ([]access.Grant, error) {
	id, err := uuid.Parse(project)
	if err != nil {
		return nil, err
	}
	l, err := p.Store.Limit(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return access.DefaultLimit(project), nil
	}
	if err != nil {
		return nil, err
	}
	out := []access.Grant{}
	for _, s := range strings.Fields(l.Allow) {
		g, err := access.ParseScope(s, access.InProject(project))
		if err != nil {
			return nil, fmt.Errorf("people: limit of %s: %w", project, err)
		}
		g.From = "limit"
		out = append(out, g)
	}
	return out, nil
}

// SetLimit replaces the limit of a project. An empty list allows nothing.
func (p People) SetLimit(ctx context.Context, project uuid.UUID, allow []string, projectID func(string) (string, error)) (*Limit, error) {
	resolved := []string{}
	for _, s := range allow {
		s, err := access.ResolveScope(s, projectID)
		if err != nil {
			return nil, invalid("%v", err)
		}
		if !slices.Contains(resolved, s) {
			resolved = append(resolved, s)
		}
	}
	l := &Limit{ProjectID: project, Allow: strings.Join(resolved, " "), UpdatedAt: p.now()}
	return l, p.Store.SaveLimit(ctx, l)
}

// Invalid is an error about what someone asked for, safe to show them.
type Invalid struct{ Message string }

func (e *Invalid) Error() string { return e.Message }

func invalid(format string, args ...any) error { return &Invalid{fmt.Sprintf(format, args...)} }
