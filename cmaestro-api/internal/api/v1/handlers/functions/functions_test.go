package functions

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/people"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

var tools, hidden, broken = uuid.New(), uuid.New(), uuid.New()

type fake struct{}

func (fake) List(context.Context) ([]*models.Repository, error) {
	return []*models.Repository{{ID: broken, Name: "broken"}, {ID: tools, Name: "text-tools"}, {ID: hidden, Name: "hidden"}}, nil
}

func (fake) TokenByHash(context.Context, string) (*models.APIToken, error) {
	return nil, coreRepositories.ErrTokenNotFound
}
func (fake) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

func (fake) Functions(_ context.Context, project, alias string, s access.Subject) ([]invoke.Served, error) {
	if project == broken.String() {
		return nil, errors.New("cannot compile")
	}
	if alias != "prod" && alias != "me/tools/7" {
		return nil, invoke.ErrNoFunction
	}
	raw := []lookup.Binding{{Kind: "http", Params: map[string]string{endpoint.ParamRequest: endpoint.RequestRaw}}}
	return []invoke.Served{
		{Target: endpoint.Target{Spec: lookup.Spec{Name: "count", Description: "Count words.", Args: []lookup.Param{{Name: "text", Type: "string"}},
			Scopes: []string{"cactus.role.viewer"}, Auth: "check_token", Cache: "5m", Vary: []string{"Accept"}, Return: "number", Stateful: true,
			Middlewares: []string{"log", "user", "cart"}, MiddlewareGroups: [][]string{{"user", "cart"}}, Entries: []lookup.Binding{{Kind: "http", Params: map[string]string{"path": "/count"}}}, Attributes: map[string]any{"x": map[string]any{"v1": map[string]any{"on": true}}}}}, Callable: true},
		{Target: endpoint.Target{Spec: lookup.Spec{Name: "raw", Entries: raw, Attributes: map[string]any{"x": map[string]any{"v1": map[string]any{"on": false}}}}}},
	}, nil
}

func TestListsShowWhatTheCallerMaySee(t *testing.T) {
	store := &people.Memory{}
	who := people.People{Store: store}
	r := chi.NewRouter()
	(&Handler{Projects: fake{}, Functions: fake{}}).routes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: fake{}, People: who}})
	user := func(role, on string) string {
		u, secret := people.User{ID: uuid.New(), Name: role}, auth.Prefix+role
		_ = store.SaveUser(context.Background(), &u)
		_ = store.SaveToken(context.Background(), &people.Token{ID: uuid.New(), UserID: u.ID, Hash: auth.Hash(secret)})
		if _, err := who.Assign(context.Background(), u.ID, false, role, on, func(s string) (string, error) { return s, nil }); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	get := func(token, path string, want int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	names := func(token, path string) string {
		t.Helper()
		var out struct {
			Data []struct {
				Project struct{ Name string }
				Name    string
			}
		}
		_ = json.Unmarshal([]byte(get(token, path, 200)), &out)
		var all []string
		for _, f := range out.Data {
			all = append(all, f.Project.Name+"/"+f.Name)
		}
		return strings.Join(all, " ")
	}
	viewer, invoker, logs := user("viewer", tools.String()), user("invoker", tools.String()+"/prod/count"), user("logReader", "*")

	for path, want := range map[string]string{
		"/":                            "text-tools/count text-tools/raw",
		"/?attribute=x.v1.on":          "text-tools/count",
		"/?attribute=x.v1":             "text-tools/count text-tools/raw",
		"/?attribute=x.v1.on.deeper":   "",
		"/?environment=dev":            "",
		"/?environment=me/tools/7":     "text-tools/count text-tools/raw",
		"/?project=" + hidden.String(): "",
		"/?project=" + tools.String():  "text-tools/count text-tools/raw",
		"/?project=text-tools":         "",
	} {
		if got := names(viewer, path); got != want {
			t.Errorf("viewer %s: %q", path, got)
		}
	}
	if got := names(invoker, "/"); got != "text-tools/count" {
		t.Errorf("someone who may only call a function sees that one: %q", got)
	}
	get(logs, "/", 403)

	one := get(viewer, "/"+tools.String()+"/prod/count", 200)
	if !strings.Contains(one, `"visibility":["public"]`) || !strings.Contains(one, `"callable":true`) || !strings.Contains(one, "cactus.role.viewer") {
		t.Fatal(one)
	}
	for _, part := range []string{`"auth":"check_token"`, `"middlewares":["log","user","cart"]`, `"middleware_groups":[["user","cart"]]`, `"cache":"5m"`, `"vary":["Accept"]`,
		`"return":"number"`, `"stateful":true`, `"entries":[{"kind":"http","params":{"path":"/count"}}]`} {
		if !strings.Contains(one, part) {
			t.Errorf("no %s in %s", part, one)
		}
		if strings.Contains(get(invoker, "/", 200), part) {
			t.Errorf("someone who may only call a function sees %s", part)
		}
	}
	if list := get(viewer, "/", 200); strings.Contains(list, "scopes") || !strings.Contains(list, `"raw":true`) {
		t.Fatal(list)
	}
	if list := get(viewer, "/?details=true", 200); !strings.Contains(list, `"auth":"check_token"`) || !strings.Contains(list, `"version"`) {
		t.Fatal(list)
	}
	if list := get(invoker, "/?details=true", 200); strings.Contains(list, "check_token") {
		t.Fatalf("details are for those who may get the function: %s", list)
	}
	get(viewer, "/"+tools.String()+"/me%2Ftools%2F7/count", 200)
	get(viewer, "/"+tools.String()+"/prod/nothing", 404)
	get(viewer, "/"+hidden.String()+"/prod/count", 403)
	get(viewer, "/nonsense/prod/count", 403)
	get(invoker, "/"+tools.String()+"/prod/count", 403)
}
