package people

import (
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/people"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/google/uuid"
)

func unescape(s string) string {
	if out, err := url.PathUnescape(s); err == nil {
		return out
	}
	return s
}

type tokenHandler func(w http.ResponseWriter, r *http.Request, u people.User)

// userTokens is for an administrator, about another user.
func (h *Handler) userTokens(next tokenHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := h.user(r.Context(), param(r, "user"))
		if err != nil {
			problem(w, err)
			return
		}
		next(w, r, u)
	}
}

// ownTokens is for a user, about themselves.
func (h *Handler) ownTokens(next tokenHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := h.People.Store.User(r.Context(), auth.From(r.Context()).UserID)
		if err != nil {
			problem(w, err)
			return
		}
		next(w, r, *u)
	}
}

type tokenView struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Revoked    bool       `json:"revoked"`
	Token      string     `json:"token,omitempty"` // only in the answer to a creation
}

func toView(t people.Token) tokenView {
	return tokenView{t.ID, t.Name, t.Prefix, t.CreatedAt, t.ExpiresAt, t.LastUsedAt, t.RevokedAt != nil, ""}
}

func (h *Handler) listTokens(w http.ResponseWriter, r *http.Request, u people.User) {
	list, err := h.People.Store.TokensOf(r.Context(), u.ID)
	if err != nil {
		problem(w, err)
		return
	}
	out := []tokenView{}
	for _, t := range list {
		out = append(out, toView(t))
	}
	response.OK(w, out)
}

// createToken answers with the secret, once and never again.
func (h *Handler) createToken(w http.ResponseWriter, r *http.Request, u people.User) {
	var in struct {
		Name      string `json:"name"`
		ExpiresIn string `json:"expires_in"`
	}
	if err := read(w, r, &in); err != nil {
		problem(w, err)
		return
	}
	if err := validName(in.Name); err != nil {
		problem(w, err)
		return
	}
	if u.DisabledAt != nil {
		problem(w, bad(u.Name+" is disabled"))
		return
	}
	t := people.Token{ID: uuid.New(), UserID: u.ID, Name: in.Name, CreatedAt: h.now()}
	if in.ExpiresIn != "" {
		d, err := time.ParseDuration(in.ExpiresIn)
		if err != nil || d <= 0 {
			problem(w, bad("expires_in must be a positive duration such as 720h"))
			return
		}
		at := t.CreatedAt.Add(d)
		t.ExpiresAt = &at
	}
	// A stolen token that ends soon must not make one that lasts.
	if end := auth.From(r.Context()).ExpiresAt; end != nil && (t.ExpiresAt == nil || t.ExpiresAt.After(*end)) {
		t.ExpiresAt = end
	}
	secret, err := auth.NewToken()
	if err != nil {
		problem(w, err)
		return
	}
	t.Hash, t.Prefix = auth.Hash(secret), secret[:len(auth.Prefix)+4]
	if err := h.People.Store.SaveToken(r.Context(), &t); err != nil {
		problem(w, err)
		return
	}
	note(r, "created the token %s for %s", t.ID, u.Name)
	v := toView(t)
	v.Token = secret
	response.Created(w, v)
}

func (h *Handler) revokeToken(w http.ResponseWriter, r *http.Request, u people.User) {
	id, err := uuid.Parse(param(r, "token"))
	if err != nil {
		problem(w, people.ErrNotFound)
		return
	}
	t, err := h.People.Store.Token(r.Context(), id)
	if err == nil && t.UserID != u.ID {
		err = people.ErrNotFound
	}
	if err != nil {
		problem(w, err)
		return
	}
	if t.RevokedAt == nil {
		now := h.now()
		t.RevokedAt = &now
		if err := h.People.Store.SaveToken(r.Context(), t); err != nil {
			problem(w, err)
			return
		}
		note(r, "revoked the token %s of %s", t.ID, u.Name)
	}
	response.NoContent(w)
}

// me tells callers who they are for Cactus, and where their rights come from.
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	p := auth.From(r.Context())
	n, err := h.names(r.Context())
	if err != nil {
		problem(w, err)
		return
	}
	out := struct {
		User     string   `json:"user,omitempty"`
		Function string   `json:"function,omitempty"`
		Rights   []string `json:"rights"`
		// Actions are those the caller may do on something at least, so that a
		// program can leave out what would always be refused.
		Actions []string `json:"actions"`
	}{Rights: []string{}, Actions: []string{}}
	for a := range access.Everything() {
		if p.Has(a) {
			out.Actions = append(out.Actions, string(a))
		}
	}
	slices.Sort(out.Actions)
	if f := p.Subject.Function; f != nil {
		out.Function = n.show(f.ID.String())
	}
	if person := p.Subject.Person; person != nil {
		out.User = person.Name
		for _, g := range person.Grants {
			out.Rights = append(out.Rights, n.show(g.From))
		}
	}
	response.OK(w, out)
}
