package people

import (
	"bytes"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/people"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const root = "bootstrap-secret-of-the-tests"

var shop, other = uuid.New(), uuid.New()

type projects struct{}

func (projects) List(context.Context) ([]*models.Repository, error) {
	return []*models.Repository{{ID: shop, Name: "shop"}, {ID: other, Name: "my other"}}, nil
}

type noTokens struct{}

func (noTokens) TokenByHash(context.Context, string) (*models.APIToken, error) {
	return nil, coreRepositories.ErrTokenNotFound
}
func (noTokens) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

// tool is the only function: shop/prod/tool, private, with every scope.
type tool struct{ people people.People }

func (f tool) Identity(ctx context.Context, id access.Resource) (*access.Function, error) {
	if id.Function != "tool" {
		return nil, invoke.ErrNoFunction
	}
	limit, err := f.people.Limits(ctx, id.Project)
	return &access.Function{ID: id, Limit: limit, Scopes: []access.Grant{{Actions: access.Everything(), On: access.Anywhere}}}, err
}

func (f tool) MayCall(_ context.Context, on access.Resource, s access.Subject) (access.Decision, error) {
	if on.Function != "tool" {
		return access.Decision{}, invoke.ErrNoFunction
	}
	return access.Invoke(s, on, access.Visibility{}), nil
}

type world struct {
	t     *testing.T
	h     http.Handler
	auth  *auth.Authenticator
	store *people.Memory
	now   time.Time
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, store: &people.Memory{}, now: time.Unix(1_800_000_000, 0)}
	clock := func() time.Time { return w.now }
	who := people.People{Store: w.store, Now: clock}
	w.auth = &auth.Authenticator{
		Tokens: noTokens{}, Admin: root, People: who, Functions: tool{who}, Now: clock,
		Passes: pass.Keys{Current: bytes.Repeat([]byte("k"), pass.MinKey)},
	}
	r := chi.NewRouter()
	(&Handler{People: who, Projects: projects{}, Functions: tool{who}, Now: clock}).routes(r, auth.Guard{Auth: w.auth})
	w.h = r
	return w
}

// do sends a request and returns the data of the answer.
func (w *world) do(token, method, path, body string, want int) string {
	w.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	if rec.Code != want {
		w.t.Fatalf("%s %s %s: %d, want %d: %s", method, path, body, rec.Code, want, rec.Body)
	}
	var out struct{ Data json.RawMessage }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return string(out.Data)
}

func field(s, name string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	v, _ := m[name].(string)
	return v
}

func (w *world) user(name string) (token string) {
	w.do(root, "POST", "/users", `{"name":"`+name+`"}`, 201)
	return field(w.do(root, "POST", "/users/"+name+"/tokens", `{"name":"laptop"}`, 201), "token")
}

func (w *world) may(token string, a access.Action, project uuid.UUID) bool {
	w.t.Helper()
	p, err := w.auth.Authenticate(context.Background(), token)
	return err == nil && p.May(a, auth.ProjectResource(project)).Allowed
}

func (w *world) passFor(token string) string {
	w.t.Helper()
	p, err := w.auth.Authenticate(context.Background(), token)
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := w.auth.Passes.Sign(pass.Pass{Project: shop.String(), Environment: "prod", Function: "tool", User: p.User, Expires: w.now.Unix() + 60})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func TestRightsComeFromTheUserAndTheirGroups(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	if w.may(ada, access.ProjectGet, shop) {
		t.Fatal("a new user has no rights")
	}
	w.do(root, "POST", "/roles", `{"user":"ada","role":"viewer","on":"shop"}`, 201)
	w.do(root, "POST", "/groups", `{"name":"backend"}`, 201)
	w.do(root, "PUT", "/groups/backend/members/ada", "", 204)
	role := field(w.do(root, "POST", "/roles", `{"group":"backend","role":"deployer","on":"my other/dev"}`, 201), "id")

	if !w.may(ada, access.ProjectGet, shop) || w.may(ada, access.ProjectDeploy, shop) || !w.may(ada, access.ProjectGet, other) {
		t.Fatal("ada views shop, and finds the project she works in")
	}
	p, _ := w.auth.Authenticate(context.Background(), ada)
	dev := access.Resource{Project: other.String(), Environment: "dev"}
	if !p.May(access.VariableSet, dev).Allowed || p.May(access.VariableSet, access.Resource{Project: other.String(), Environment: "prod"}).Allowed {
		t.Fatal("the role of the group is about dev only")
	}
	if me := w.do(ada, "GET", "/me", "", 200); !strings.Contains(me, "viewer on shop/*/*") || !strings.Contains(me, "deployer on my other/dev/*, group backend") {
		t.Fatal(me)
	}
	if list := w.do(root, "GET", "/roles", "", 200); !strings.Contains(list, `"group":"backend","role":"deployer","on":"my other/dev/*"`) {
		t.Fatal(list)
	}

	// what is taken back stops at once
	w.do(root, "DELETE", "/roles/"+role, "", 204)
	if w.may(ada, access.ProjectGet, other) {
		t.Fatal("the role was removed")
	}
	w.do(root, "POST", "/roles", `{"group":"backend","role":"viewer","on":"my other"}`, 201)
	w.do(root, "DELETE", "/groups/backend", "", 204)
	if w.may(ada, access.ProjectGet, other) {
		t.Fatal("the group is gone")
	}
	w.do(root, "PATCH", "/users/ada", `{"disabled":true}`, 200)
	w.do(ada, "GET", "/me", "", 401)
}

func TestAFunctionActsForAUser(t *testing.T) {
	w := newWorld(t)
	ada := w.user("ada")
	w.do(root, "POST", "/roles", `{"user":"ada","role":"owner","on":"shop"}`, 201)
	w.do(root, "POST", "/roles", `{"user":"ada","role":"viewer","on":"my other"}`, 201)
	held := w.passFor(ada)
	if !w.may(held, access.ProjectDelete, shop) || w.may(held, access.ProjectGet, other) {
		t.Fatal("by default a function stays in its project")
	}
	w.do(root, "PUT", "/limits/shop", `{"allow":["cactus.role.owner@*"]}`, 200)
	if !w.may(held, access.ProjectGet, other) || w.may(held, access.ProjectDelete, other) {
		t.Fatal("with a higher limit, the rights of the user remain")
	}
	w.do(root, "PUT", "/limits/shop", `{"allow":[]}`, 200)
	if w.may(held, access.ProjectGet, shop) {
		t.Fatal("an empty limit allows nothing")
	}
	w.do(root, "DELETE", "/limits/shop", "", 200)

	if me := w.do(held, "GET", "/me", "", 200); !strings.Contains(me, "cactus.v1.project.delete") || strings.Contains(me, "project.create") || !strings.Contains(me, `"user":"ada"`) {
		t.Fatal(me)
	}

	// a function can never touch rights, even for an administrator
	w.do(root, "POST", "/roles", `{"user":"ada","role":"admin"}`, 201)
	w.do(ada, "GET", "/users", "", 200)
	w.do(held, "GET", "/users", "", 403)
	w.do(held, "POST", "/roles", `{"user":"ada","role":"owner","on":"*"}`, 403)
	w.do(held, "POST", "/me/tokens", `{"name":"mine"}`, 403)
	w.do(w.passFor(root), "PUT", "/limits/shop", `{"allow":["cactus.role.owner@*"]}`, 403)

	id := field(strings.Trim(w.do(ada, "GET", "/me/tokens", "", 200), "[]"), "id")
	w.do(ada, "DELETE", "/me/tokens/"+id, "", 204)
	w.do(held, "GET", "/me", "", 401)
}

func TestPersonalTokens(t *testing.T) {
	w := newWorld(t)
	ada, bob := w.user("ada"), w.user("bob")
	short := field(w.do(ada, "POST", "/me/tokens", `{"name":"ci","expires_in":"1h"}`, 201), "token")
	long := w.do(short, "POST", "/me/tokens", `{"name":"longer","expires_in":"9000h"}`, 201)
	list := w.do(ada, "GET", "/me/tokens", "", 200)
	if strings.Contains(list, short) || strings.Contains(list, auth.Hash(short)) {
		t.Fatal("secrets are shown once")
	}
	w.do(bob, "DELETE", "/me/tokens/"+field(long, "id"), "", 404) // somebody else's
	w.do(bob, "GET", "/users/ada/tokens", "", 403)
	w.do(root, "GET", "/me/tokens", "", 403) // no user
	w.now = w.now.Add(time.Hour)
	w.do(short, "GET", "/me", "", 401)
	w.do(field(long, "token"), "GET", "/me", "", 401) // ends with the token that made it
	w.do(ada, "GET", "/me", "", 200)
}

func TestWrongRequests(t *testing.T) {
	w := newWorld(t)
	w.user("ada")
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/users", `{"name":"ada"}`, 409},
		{"POST", "/users", `{"name":"a/b"}`, 400},
		{"POST", "/users", `{"name":"x","admin":true}`, 400},
		{"PATCH", "/users/nobody", `{"disabled":true}`, 404},
		{"POST", "/roles", `{"role":"viewer","on":"shop"}`, 400},
		{"POST", "/roles", `{"user":"ada","role":"king","on":"shop"}`, 400},
		{"POST", "/roles", `{"user":"ada","role":"viewer"}`, 400},
		{"POST", "/roles", `{"user":"ada","role":"admin","on":"shop"}`, 400},
		{"POST", "/roles", `{"user":"ada","role":"viewer","on":"nowhere"}`, 400},
		{"PUT", "/limits/shop", `{}`, 400},
		{"PUT", "/limits/shop", `{"allow":["cactus.role.king@*"]}`, 400},
		{"PUT", "/limits/shop", `{"allow":["cactus.v1.platform.admin@*"]}`, 400},
		{"PUT", "/limits/nowhere", `{"allow":[]}`, 404},
		{"GET", "/access?action=project.explode&on=shop", "", 400},
		{"GET", "/access?action=project.get&on=nowhere", "", 400},
		{"GET", "/access?action=project.get&on=shop&user=nobody", "", 400},
	} {
		w.do(root, c.method, c.path, c.body, c.want)
	}
}

func TestCheckExplains(t *testing.T) {
	w := newWorld(t)
	w.user("ada")
	w.do(root, "POST", "/roles", `{"user":"ada","role":"viewer","on":"shop"}`, 201)
	for query, want := range map[string]string{
		"action=project.get&on=shop&user=ada":                            `"allowed":true,"reason":"ada has the right (viewer on shop/*/*)"`,
		"action=project.delete&on=shop&user=ada":                         `"allowed":false,"reason":"ada has no right to cactus.v1.project.delete on shop"`,
		"action=project.get&on=my+other&user=ada&as=shop/prod/tool":      `the limit of project shop excludes cactus.v1.project.get on my other`,
		"action=function.invoke&on=shop/prod/tool&user=ada":              `"allowed":false`,
		"action=function.invoke&on=shop/prod/tool&as=my+other/prod/tool": `the visibility of shop/prod/tool does not include my other/prod/tool`,
	} {
		if got := w.do(root, "GET", "/access?"+query, "", 200); !strings.Contains(got, want) {
			t.Errorf("%s: %s", query, got)
		}
	}
}
