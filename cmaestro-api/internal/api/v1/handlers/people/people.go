// Package people serves users, groups, their roles, personal tokens and the
// limits of projects.
//
// Only administrators change rights. No function can, whomever it acts for:
// otherwise an assistant could widen its own access.
package people

import (
	"cmaestro-api/internal/api/gateway"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/people"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Handler serves the routes of this package.
type Handler struct {
	People   people.People
	Projects interface {
		List(ctx context.Context) ([]*models.Repository, error)
	}
	// Functions decides calls and tells what functions may do (invoke.Invoker).
	Functions interface {
		Identity(ctx context.Context, id access.Resource) (*access.Function, error)
		MayCall(ctx context.Context, target access.Resource, s access.Subject) (access.Decision, error)
	}
	Now func() time.Time
}

// RegisterRoutes mounts /users, /groups, /roles, /limits, /access and /me.
func RegisterRoutes(r chi.Router, app *bootstrap.App, basePath string) {
	h := &Handler{People: app.Services.People, Projects: app.Services.Repository, Functions: app.Services.Invoker}
	document(basePath)
	h.routes(r, app.Services.Guard)
}

func (h *Handler) routes(r chi.Router, g auth.Guard) {
	r.Group(func(r chi.Router) {
		r.Use(g.Require(access.PlatformAdmin))
		r.Get("/users", h.listUsers)
		r.Post("/users", h.createUser)
		r.Patch("/users/{user}", h.editUser)
		r.Get("/users/{user}/tokens", h.userTokens(h.listTokens))
		r.Post("/users/{user}/tokens", h.userTokens(h.createToken))
		r.Delete("/users/{user}/tokens/{token}", h.userTokens(h.revokeToken))
		r.Get("/groups", h.listGroups)
		r.Post("/groups", h.createGroup)
		r.Delete("/groups/{group}", h.deleteGroup)
		r.Put("/groups/{group}/members/{user}", h.member(true))
		r.Delete("/groups/{group}/members/{user}", h.member(false))
		r.Get("/roles", h.listRoles)
		r.Post("/roles", h.assignRole)
		r.Delete("/roles/{id}", h.removeRole)
		r.Get("/limits/{project}", h.getLimit)
		r.Put("/limits/{project}", h.setLimit)
		r.Delete("/limits/{project}", h.resetLimit)
		r.Get("/access", h.check)
	})
	r.With(g.Known).Get("/me", h.me)
	r.With(g.Themselves).Get("/me/tokens", h.ownTokens(h.listTokens))
	r.With(g.Themselves).Post("/me/tokens", h.ownTokens(h.createToken))
	r.With(g.Themselves).Delete("/me/tokens/{token}", h.ownTokens(h.revokeToken))
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	response.Fail(w, response.APIError{Status: status, Code: code, Message: msg})
}

// problem answers an error: what was asked for wrongly, what does not exist, or
// a failure of ours, whose details are only logged.
func problem(w http.ResponseWriter, err error) {
	var invalid *people.Invalid
	switch {
	case errors.As(err, &invalid):
		fail(w, http.StatusBadRequest, "invalid_request", invalid.Message)
	case errors.Is(err, gateway.ErrNoProject):
		fail(w, http.StatusBadRequest, "no_such_project", "No project has that name or id")
	case errors.Is(err, people.ErrNotFound):
		fail(w, http.StatusNotFound, "not_found", "There is nothing with that name or id")
	case errors.Is(err, errTaken):
		fail(w, http.StatusConflict, "name_taken", "That name is already used")
	default:
		log.Printf("people: %v", err)
		response.Fail(w, response.ErrInternalServer)
	}
}

var errTaken = errors.New("name taken")

func bad(msg string) error { return &people.Invalid{Message: msg} }

func read(w http.ResponseWriter, r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	d.DisallowUnknownFields() // a misspelled field must not silently give less, or more
	if err := d.Decode(into); err != nil {
		return bad("the body is not the JSON this expects")
	}
	return nil
}

// validName accepts names that fit in a pattern and never look like an id.
func validName(name string) error {
	if _, err := uuid.Parse(name); err == nil || name == "" || len(name) > 100 || strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '/' }) >= 0 {
		return bad("names have 1 to 100 printable characters, no /, and are not a UUID")
	}
	return nil
}

func note(r *http.Request, format string, args ...any) {
	log.Printf("people: %s "+format, append([]any{auth.From(r.Context()).Name}, args...)...)
}

func (h *Handler) user(ctx context.Context, ref string) (people.User, error) {
	list, err := h.People.Store.Users(ctx)
	if err != nil {
		return people.User{}, err
	}
	i := slices.IndexFunc(list, func(u people.User) bool { return u.Name == ref || u.ID.String() == ref })
	if i < 0 {
		return people.User{}, people.ErrNotFound
	}
	return list[i], nil
}

func (h *Handler) group(ctx context.Context, ref string) (people.Group, error) {
	list, err := h.People.Store.Groups(ctx)
	if err != nil {
		return people.Group{}, err
	}
	i := slices.IndexFunc(list, func(g people.Group) bool { return g.Name == ref || g.ID.String() == ref })
	if i < 0 {
		return people.Group{}, people.ErrNotFound
	}
	return list[i], nil
}

// names translates between the names of projects and their ids.
type names struct{ byID map[string]string }

func (h *Handler) names(ctx context.Context) (names, error) {
	list, err := h.Projects.List(ctx)
	n := names{map[string]string{}}
	for _, p := range list {
		n.byID[p.ID.String()] = p.Name
	}
	return n, err
}

func (n names) id(ref string) (string, error) {
	for id, name := range n.byID {
		if ref == id || ref == name {
			return id, nil
		}
	}
	return "", gateway.ErrNoProject
}

// show replaces ids by names in a text for people.
func (n names) show(s string) string {
	for id, name := range n.byID {
		s = strings.ReplaceAll(s, id, name)
	}
	return s
}

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.People.Store.Users(r.Context())
	if err != nil {
		problem(w, err)
		return
	}
	response.OK(w, users)
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Email string }
	if err := errors.Join(read(w, r, &in), validName(in.Name)); err != nil {
		problem(w, err)
		return
	}
	if _, err := h.user(r.Context(), in.Name); !errors.Is(err, people.ErrNotFound) {
		problem(w, errors.Join(err, errTaken))
		return
	}
	u := people.User{ID: uuid.New(), Name: in.Name, Email: in.Email, CreatedAt: h.now()}
	if err := h.People.Store.SaveUser(r.Context(), &u); err != nil {
		problem(w, err)
		return
	}
	note(r, "created the user %s", u.Name)
	response.Created(w, u)
}

func (h *Handler) editUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    *string
		Disabled *bool
	}
	u, err := h.user(r.Context(), param(r, "user"))
	if err = errors.Join(read(w, r, &in), err); err != nil {
		problem(w, err)
		return
	}
	if in.Email != nil {
		u.Email = *in.Email
	}
	if in.Disabled != nil {
		u.DisabledAt = nil
		if *in.Disabled {
			now := h.now()
			u.DisabledAt = &now
		}
	}
	if err := h.People.Store.SaveUser(r.Context(), &u); err != nil {
		problem(w, err)
		return
	}
	note(r, "changed the user %s (disabled: %v)", u.Name, u.DisabledAt != nil)
	response.OK(w, u)
}

type groupView struct {
	people.Group
	Members []string `json:"members"`
}

func (h *Handler) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := h.People.Store.Groups(r.Context())
	members, err2 := h.People.Store.Memberships(r.Context())
	users, err3 := h.People.Store.Users(r.Context())
	if err := errors.Join(err, err2, err3); err != nil {
		problem(w, err)
		return
	}
	out := []groupView{}
	for _, g := range groups {
		v := groupView{Group: g, Members: []string{}}
		for _, u := range users {
			if slices.Contains(members, people.Membership{GroupID: g.ID, UserID: u.ID}) {
				v.Members = append(v.Members, u.Name)
			}
		}
		out = append(out, v)
	}
	response.OK(w, out)
}

func (h *Handler) createGroup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if err := errors.Join(read(w, r, &in), validName(in.Name)); err != nil {
		problem(w, err)
		return
	}
	if _, err := h.group(r.Context(), in.Name); !errors.Is(err, people.ErrNotFound) {
		problem(w, errors.Join(err, errTaken))
		return
	}
	g := people.Group{ID: uuid.New(), Name: in.Name, CreatedAt: h.now()}
	if err := h.People.Store.SaveGroup(r.Context(), &g); err != nil {
		problem(w, err)
		return
	}
	note(r, "created the group %s", g.Name)
	response.Created(w, groupView{Group: g, Members: []string{}})
}

func (h *Handler) deleteGroup(w http.ResponseWriter, r *http.Request) {
	g, err := h.group(r.Context(), param(r, "group"))
	if err == nil {
		err = h.People.Store.DeleteGroup(r.Context(), g.ID)
	}
	if err != nil {
		problem(w, err)
		return
	}
	note(r, "deleted the group %s", g.Name)
	response.NoContent(w)
}

func (h *Handler) member(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g, err := h.group(r.Context(), param(r, "group"))
		u, err2 := h.user(r.Context(), param(r, "user"))
		if err = errors.Join(err, err2); err == nil {
			m := people.Membership{GroupID: g.ID, UserID: u.ID}
			if add {
				err = h.People.Store.AddMember(r.Context(), m)
			} else {
				err = h.People.Store.RemoveMember(r.Context(), m)
			}
		}
		if err != nil {
			problem(w, err)
			return
		}
		note(r, "changed the group %s: %s is a member: %v", g.Name, u.Name, add)
		response.NoContent(w)
	}
}

type roleView struct {
	ID    uuid.UUID `json:"id"`
	User  string    `json:"user,omitempty"`
	Group string    `json:"group,omitempty"`
	Role  string    `json:"role"`
	On    string    `json:"on,omitempty"`
}

func (h *Handler) listRoles(w http.ResponseWriter, r *http.Request) {
	given, err := h.People.Store.Assignments(r.Context())
	users, err2 := h.People.Store.Users(r.Context())
	groups, err3 := h.People.Store.Groups(r.Context())
	n, err4 := h.names(r.Context())
	if err := errors.Join(err, err2, err3, err4); err != nil {
		problem(w, err)
		return
	}
	who := map[uuid.UUID]string{}
	for _, u := range users {
		who[u.ID] = u.Name
	}
	for _, g := range groups {
		who[g.ID] = g.Name
	}
	out := []roleView{}
	for _, a := range given {
		v := roleView{ID: a.ID, Role: a.Role, On: n.show(a.On)}
		if a.Group {
			v.Group = who[a.Holder]
		} else {
			v.User = who[a.Holder]
		}
		out = append(out, v)
	}
	response.OK(w, out)
}

func (h *Handler) assignRole(w http.ResponseWriter, r *http.Request) {
	var in struct{ User, Group, Role, On string }
	if err := read(w, r, &in); err != nil {
		problem(w, err)
		return
	}
	if (in.User == "") == (in.Group == "") {
		problem(w, bad("name either a user or a group"))
		return
	}
	var holder uuid.UUID
	var err error
	if in.User != "" {
		var u people.User
		u, err = h.user(r.Context(), in.User)
		holder = u.ID
	} else {
		var g people.Group
		g, err = h.group(r.Context(), in.Group)
		holder = g.ID
	}
	n, err2 := h.names(r.Context())
	if err = errors.Join(err, err2); err != nil {
		problem(w, err)
		return
	}
	a, err := h.People.Assign(r.Context(), holder, in.Group != "", in.Role, in.On, n.id)
	if err != nil {
		problem(w, err)
		return
	}
	note(r, "gave %s on %q to %s%s", a.Role, a.On, in.User, in.Group)
	response.Created(w, roleView{ID: a.ID, User: in.User, Group: in.Group, Role: a.Role, On: n.show(a.On)})
}

func (h *Handler) removeRole(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(param(r, "id"))
	if err != nil {
		problem(w, people.ErrNotFound)
		return
	}
	if err := h.People.Store.DeleteAssignment(r.Context(), id); err != nil {
		problem(w, err)
		return
	}
	note(r, "removed the role assignment %s", id)
	response.NoContent(w)
}

type limitView struct {
	Project string   `json:"project"`
	Allow   []string `json:"allow"`
	Default bool     `json:"default"` // no limit was set
}

func (h *Handler) limited(w http.ResponseWriter, r *http.Request) (uuid.UUID, names, bool) {
	n, err := h.names(r.Context())
	if err != nil {
		problem(w, err)
		return uuid.Nil, n, false
	}
	id, err := n.id(param(r, "project"))
	if err != nil {
		problem(w, people.ErrNotFound)
		return uuid.Nil, n, false
	}
	return uuid.MustParse(id), n, true
}

func (h *Handler) getLimit(w http.ResponseWriter, r *http.Request) {
	id, n, ok := h.limited(w, r)
	if !ok {
		return
	}
	v := limitView{Project: n.show(id.String()), Allow: []string{}}
	l, err := h.People.Store.Limit(r.Context(), id)
	switch {
	case errors.Is(err, people.ErrNotFound):
		v.Default = true
		v.Allow = []string{"cactus.role.owner@" + v.Project, string(access.FunctionInvoke) + "@*"}
	case err != nil:
		problem(w, err)
		return
	default:
		v.Allow = strings.Fields(l.Allow) // ids first: a name may contain spaces
		for i := range v.Allow {
			v.Allow[i] = n.show(v.Allow[i])
		}
	}
	response.OK(w, v)
}

func (h *Handler) setLimit(w http.ResponseWriter, r *http.Request) {
	id, n, ok := h.limited(w, r)
	if !ok {
		return
	}
	var in struct{ Allow *[]string }
	if err := read(w, r, &in); err != nil {
		problem(w, err)
		return
	}
	if in.Allow == nil {
		problem(w, bad(`send {"allow": ["cactus.role.viewer@*"]}; an empty list allows nothing`))
		return
	}
	l, err := h.People.SetLimit(r.Context(), id, *in.Allow, n.id)
	if err != nil {
		problem(w, err)
		return
	}
	note(r, "limited the project %s to %q", id, l.Allow)
	h.getLimit(w, r)
}

func (h *Handler) resetLimit(w http.ResponseWriter, r *http.Request) {
	id, _, ok := h.limited(w, r)
	if !ok {
		return
	}
	if err := h.People.Store.DeleteLimit(r.Context(), id); err != nil {
		problem(w, err)
		return
	}
	note(r, "gave the project %s the default limit", id)
	h.getLimit(w, r)
}

// check answers whether someone could do something, without doing it.
func (h *Handler) check(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, err := h.names(r.Context())
	if err != nil {
		problem(w, err)
		return
	}
	action := q.Get("action")
	if !strings.HasPrefix(action, "cactus.") {
		action = "cactus.v1." + action
	}
	if _, err := access.ParseScope(action, access.Anywhere); err != nil || strings.HasPrefix(action, "cactus.role.") {
		problem(w, bad("unknown action "+q.Get("action")))
		return
	}
	on, err := resource(q.Get("on"), n)
	if err != nil {
		problem(w, err)
		return
	}
	var s access.Subject
	if name := q.Get("user"); name != "" {
		u, err := h.user(r.Context(), name)
		if err == nil {
			s.Person, err = h.People.Person(r.Context(), u)
		}
		if errors.Is(err, people.ErrNotFound) {
			err = bad("there is no active user " + name)
		}
		if err != nil {
			problem(w, err)
			return
		}
	}
	if as := q.Get("as"); as != "" {
		id, err := resource(as, n)
		if err == nil {
			s.Function, err = h.Functions.Identity(r.Context(), id)
		}
		if errors.Is(err, invoke.ErrNoFunction) {
			err = bad("there is no function " + as)
		}
		if err != nil {
			problem(w, err)
			return
		}
	}
	var d access.Decision
	if access.Action(action) == access.FunctionInvoke && on.Function != "" {
		d, err = h.Functions.MayCall(r.Context(), on, s)
		if errors.Is(err, invoke.ErrNoFunction) {
			err = bad("there is no function " + q.Get("on"))
		}
		if err != nil {
			problem(w, err)
			return
		}
	} else {
		d = access.Allow(s, access.Action(action), on)
	}
	response.OK(w, map[string]any{"allowed": d.Allowed, "reason": n.show(d.Reason)})
}

// resource reads project/environment/function, of which the last parts may be
// missing. Nothing is the whole platform.
func resource(s string, n names) (access.Resource, error) {
	if s == "" {
		return access.Resource{}, nil
	}
	p, err := access.ParsePattern(s)
	if err != nil || p.Project == access.Anywhere.Project {
		return access.Resource{}, bad(s + " does not name one thing")
	}
	if p, err = p.Resolve(n.id); err != nil {
		return access.Resource{}, err
	}
	one := func(part string) string {
		if part == access.Anywhere.Project {
			return ""
		}
		return part
	}
	return access.Resource{Project: p.Project, Environment: one(p.Environment), Function: one(p.Function)}, nil
}

func param(r *http.Request, name string) string {
	return unescape(chi.URLParam(r, name))
}
