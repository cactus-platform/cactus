package people

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Memory is a Store for tests.
type Memory struct {
	mu          sync.Mutex
	users       []User
	groups      []Group
	memberships []Membership
	assignments []Assignment
	tokens      []Token
	limits      []Limit
}

// put replaces the record that same matches, or adds one.
func put[T any](m *Memory, list *[]T, v T, same func(T) bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(*list, same); i >= 0 {
		(*list)[i] = v
	} else {
		*list = append(*list, v)
	}
	return nil
}

func get[T any](m *Memory, list *[]T, match func(T) bool) []T {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []T{}
	for _, v := range *list {
		if match(v) {
			out = append(out, v)
		}
	}
	return out
}

func first[T any](m *Memory, list *[]T, match func(T) bool) (*T, error) {
	if found := get(m, list, match); len(found) > 0 {
		return &found[0], nil
	}
	return nil, ErrNotFound
}

func drop[T any](m *Memory, list *[]T, match func(T) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	*list = slices.DeleteFunc(*list, match)
}

func every[T any](T) bool { return true }

func (m *Memory) Users(context.Context) ([]User, error) {
	out := get(m, &m.users, every)
	slices.SortFunc(out, func(a, b User) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (m *Memory) User(_ context.Context, id uuid.UUID) (*User, error) {
	return first(m, &m.users, func(u User) bool { return u.ID == id })
}

func (m *Memory) SaveUser(_ context.Context, u *User) error {
	return put(m, &m.users, *u, func(o User) bool { return o.ID == u.ID })
}

func (m *Memory) Groups(context.Context) ([]Group, error) { return get(m, &m.groups, every), nil }

func (m *Memory) SaveGroup(_ context.Context, g *Group) error {
	return put(m, &m.groups, *g, func(o Group) bool { return o.ID == g.ID })
}

func (m *Memory) DeleteGroup(_ context.Context, id uuid.UUID) error {
	drop(m, &m.memberships, func(o Membership) bool { return o.GroupID == id })
	drop(m, &m.assignments, func(o Assignment) bool { return o.Holder == id })
	drop(m, &m.groups, func(o Group) bool { return o.ID == id })
	return nil
}

func (m *Memory) Memberships(context.Context) ([]Membership, error) {
	return get(m, &m.memberships, every), nil
}

func (m *Memory) GroupsOf(_ context.Context, user uuid.UUID) ([]Group, error) {
	of := get(m, &m.memberships, func(o Membership) bool { return o.UserID == user })
	return get(m, &m.groups, func(g Group) bool {
		return slices.ContainsFunc(of, func(o Membership) bool { return o.GroupID == g.ID })
	}), nil
}

func (m *Memory) AddMember(_ context.Context, v Membership) error {
	return put(m, &m.memberships, v, func(o Membership) bool { return o == v })
}

func (m *Memory) RemoveMember(_ context.Context, v Membership) error {
	drop(m, &m.memberships, func(o Membership) bool { return o == v })
	return nil
}

func (m *Memory) Assignments(context.Context) ([]Assignment, error) {
	return get(m, &m.assignments, every), nil
}

func (m *Memory) AssignmentsOf(_ context.Context, holders []uuid.UUID) ([]Assignment, error) {
	return get(m, &m.assignments, func(o Assignment) bool { return slices.Contains(holders, o.Holder) }), nil
}

func (m *Memory) SaveAssignment(_ context.Context, a *Assignment) error {
	return put(m, &m.assignments, *a, func(o Assignment) bool { return o.ID == a.ID })
}

func (m *Memory) DeleteAssignment(_ context.Context, id uuid.UUID) error {
	drop(m, &m.assignments, func(o Assignment) bool { return o.ID == id })
	return nil
}

func (m *Memory) TokenByHash(_ context.Context, hash string) (*Token, error) {
	return first(m, &m.tokens, func(o Token) bool { return o.Hash == hash })
}

func (m *Memory) Token(_ context.Context, id uuid.UUID) (*Token, error) {
	return first(m, &m.tokens, func(o Token) bool { return o.ID == id })
}

func (m *Memory) TokensOf(_ context.Context, user uuid.UUID) ([]Token, error) {
	return get(m, &m.tokens, func(o Token) bool { return o.UserID == user }), nil
}

func (m *Memory) SaveToken(_ context.Context, t *Token) error {
	return put(m, &m.tokens, *t, func(o Token) bool { return o.ID == t.ID })
}

func (m *Memory) TouchToken(ctx context.Context, id uuid.UUID, at time.Time) error {
	t, err := m.Token(ctx, id)
	if err != nil {
		return err
	}
	t.LastUsedAt = &at
	return m.SaveToken(ctx, t)
}

func (m *Memory) Limit(_ context.Context, project uuid.UUID) (*Limit, error) {
	return first(m, &m.limits, func(o Limit) bool { return o.ProjectID == project })
}

func (m *Memory) SaveLimit(_ context.Context, l *Limit) error {
	return put(m, &m.limits, *l, func(o Limit) bool { return o.ProjectID == l.ProjectID })
}

func (m *Memory) DeleteLimit(_ context.Context, project uuid.UUID) error {
	drop(m, &m.limits, func(o Limit) bool { return o.ProjectID == project })
	return nil
}

func (m *Memory) ForgetProject(ctx context.Context, project uuid.UUID) error {
	drop(m, &m.assignments, func(o Assignment) bool { return o.Project == project.String() })
	return m.DeleteLimit(ctx, project)
}
