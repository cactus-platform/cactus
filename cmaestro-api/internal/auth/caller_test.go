package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

type functions map[string]*access.Function

func (f functions) Identity(_ context.Context, id access.Resource) (*access.Function, error) {
	if id.Project == "down" {
		return nil, errors.New("database is down")
	}
	if fn, ok := f[id.String()]; ok {
		return fn, nil
	}
	return nil, invoke.ErrNoFunction
}

func TestAFunctionActsWithItsPass(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	project := uuid.New()
	id := access.Resource{Project: project.String(), Environment: "prod", Function: "mcp"}
	everything := access.Grant{Actions: access.Everything(), On: access.Anywhere}
	fn := &access.Function{ID: id, Scopes: []access.Grant{everything}, Limit: []access.Grant{everything}}

	s := &store{by: map[string]*models.APIToken{}}
	secret := s.add(models.APIToken{Name: "ci", Scopes: "deploy", ProjectID: project})
	token := s.by[Hash(secret)]
	a := &Authenticator{
		Tokens: s, Admin: "bootstrap-secret", Now: func() time.Time { return now },
		Passes: pass.Keys{Current: bytes.Repeat([]byte("k"), pass.MinKey)}, Functions: functions{id.String(): fn},
		TokenByID: func(_ context.Context, id uuid.UUID) (*models.APIToken, error) {
			if id == token.ID {
				return token, nil
			}
			return nil, coreRepositories.ErrTokenNotFound
		},
	}
	sign := func(change func(*pass.Pass)) string {
		p := pass.Pass{Project: id.Project, Environment: id.Environment, Function: id.Function, Expires: now.Unix() + 30}
		change(&p)
		out, err := a.Passes.Sign(p)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	as := func(user string) string { return sign(func(p *pass.Pass) { p.User = user }) }
	may := func(secret string, action access.Action, on uuid.UUID) bool {
		t.Helper()
		p, err := a.Authenticate(context.Background(), secret)
		if err != nil {
			t.Fatal(err)
		}
		return p.May(action, ProjectResource(on)).Allowed
	}

	holder, _ := a.Authenticate(context.Background(), secret)
	if holder.User != "token:"+token.ID.String() {
		t.Fatal(holder.User)
	}
	alone, forToken, forAdmin := as(""), as(holder.User), as("admin")
	other := uuid.New()
	for _, c := range []struct {
		who, secret string
		action      access.Action
		on          uuid.UUID
		want        bool
	}{
		{"alone, reading", alone, access.ProjectGet, other, true},
		{"alone, changing", alone, access.ProjectUpdate, project, false},
		{"for a token, within its rights", forToken, access.ProjectUpdate, project, true},
		{"for a token, in another project", forToken, access.ProjectUpdate, other, false},
		{"for a token, reading another project", forToken, access.ProjectGet, other, false},
		{"for a token that may not delete", forToken, access.ProjectDelete, project, false},
		{"for an admin", forAdmin, access.ProjectDelete, other, true},
		{"for an admin, administration", forAdmin, access.PlatformAdmin, uuid.Nil, false},
	} {
		if got := may(c.secret, c.action, c.on); got != c.want {
			t.Errorf("%s: %v", c.who, got)
		}
	}

	fn.Limit = []access.Grant{{Actions: access.NewActions(access.ProjectGet), On: access.Anywhere}}
	if may(forAdmin, access.ProjectDelete, project) {
		t.Error("the limit applies even for an admin")
	}

	refused := map[string]string{
		"expired":            sign(func(p *pass.Pass) { p.Expires = now.Unix() }),
		"function is gone":   sign(func(p *pass.Pass) { p.Function = "x" }),
		"unknown token":      as("token:" + uuid.NewString()),
		"unknown reference":  as("somebody"),
		"changed on the way": as("admin") + "x",
	}
	revoked := now.Add(-time.Second)
	token.RevokedAt = &revoked
	refused["token revoked during the call"] = forToken
	for name, secret := range refused {
		if _, err := a.Authenticate(context.Background(), secret); err != ErrUnauthenticated {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := a.Authenticate(context.Background(), sign(func(p *pass.Pass) { p.Project = "down" })); err == nil || err == ErrUnauthenticated {
		t.Errorf("a failed lookup is not a wrong pass, and lets nobody in: %v", err)
	}
}

func TestTheAPIAcceptsTheHeaderOfFunctions(t *testing.T) {
	g := Guard{Auth: &Authenticator{Admin: "bootstrap-secret"}}
	r := router(g, uuid.New())
	req := httptest.NewRequest("GET", "/list", nil)
	req.Header.Set(TokenHeader, "bootstrap-secret")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Errorf("%d", w.Code)
	}
}
