package runs

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/runs"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type tokens map[string]*models.APIToken

func (l tokens) TokenByHash(_ context.Context, hash string) (*models.APIToken, error) {
	if t := l[hash]; t != nil {
		return t, nil
	}
	return nil, coreRepositories.ErrTokenNotFound
}
func (tokens) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

type invoker struct{ runs.Invoker }

func (invoker) ReadSettings(context.Context, crn.CRN) func() (settings.Set, error) {
	return func() (settings.Set, error) { return settings.Set{}, nil }
}
func (invoker) Worker(_ context.Context, _, _, _, function string) (*endpoint.Target, error) {
	if function != "clean" {
		return nil, invoke.ErrNoFunction
	}
	return &endpoint.Target{Spec: lookup.Spec{Name: "clean"}}, nil
}

func TestRuns(t *testing.T) {
	project, id := uuid.New(), uuid.New()
	var asked []string
	scheduler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path := strings.TrimPrefix(r.URL.String(), "/v1/projects/"+project.String())
		asked = append(asked, r.Method+" "+path)
		run := `{"id":"` + id.String() + `","project":"` + project.String() + `","environment":"prod","function":"clean","input":{"secret":1}}`
		switch {
		case path == "/v1/runs":
			var n runs.New
			_ = json.Unmarshal(b, &n)
			if n.Function != "clean" || !strings.HasSuffix(n.Creator, "/prod/clean") {
				t.Errorf("a run that a person starts acts as its function: %s", b)
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(path, "/restart"):
			_, _ = w.Write([]byte(`{"id":"` + uuid.New().String() + `"}`))
		case strings.HasSuffix(path, "/cancel"):
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":{"code":"run_over","message":"it is over"}}`))
		case strings.HasPrefix(path, "/runs?"):
			_, _ = w.Write([]byte(`{"runs":[` + run + `]}`))
		default:
			_, _ = w.Write([]byte(run))
		}
	}))
	defer scheduler.Close()

	known := tokens{}
	mount := func(s runs.Scheduler) http.Handler {
		r := chi.NewRouter()
		(&Handler{Runs: &runs.Service{Scheduler: s, Invoker: invoker{}}}).routes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: known}})
		return r
	}
	h := mount(runs.Scheduler{URL: scheduler.URL, Token: "x"})
	token := func(scope auth.Scope, on uuid.UUID) string {
		secret := auth.Prefix + string(scope) + on.String()
		known[auth.Hash(secret)] = &models.APIToken{ID: uuid.New(), Name: "test", Scopes: string(scope), ProjectID: on}
		return secret
	}
	call := func(h http.Handler, token, method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	base := "/" + project.String()
	one := base + "/" + id.String()
	start := `{"environment":"prod","function":"clean","delay":"10m"}`
	reads, starts, other := token(auth.ScopeLogs, project), token(auth.ScopeInvoke, project), token(auth.ScopeLogs, uuid.New())

	for _, c := range []struct {
		name, token, method, path, body string
		status                          int
		has                             string
	}{
		{"a list", reads, "GET", base + "?environment=prod&state=failed&limit=5", "", 200, `"function":"clean"`},
		{"an unknown state", reads, "GET", base + "?state=odd", "", 400, "invalid_request"},
		{"a bad limit", reads, "GET", base + "?limit=x", "", 400, "invalid_request"},
		{"a list of another project", other, "GET", base, "", 403, ""},
		{"a list without the right to read logs", starts, "GET", base, "", 403, ""},
		{"no token", "", "GET", base, "", 401, ""},
		{"one", reads, "GET", one, "", 200, `"secret":1`},
		{"one of another project looks like none", other, "GET", one, "", 404, "run_not_found"},
		{"an id that is none", reads, "GET", base + "/x", "", 404, "run_not_found"},
		{"reading does not allow a restart", reads, "POST", one + "/restart", "", 403, ""},
		{"a restart", starts, "POST", one + "/restart", "", 202, `"id"`},
		{"cancel, too late", starts, "POST", one + "/cancel", "", 409, "run_over"},
		{"start", starts, "POST", base, start, 202, `"id"`},
		{"start without the right", reads, "POST", base, start, 403, ""},
		{"start what is not there", starts, "POST", base, `{"environment":"prod","function":"x"}`, 404, "function_not_found"},
		{"start nothing", starts, "POST", base, `{}`, 400, "invalid_body"},
		{"a bad delay", starts, "POST", base, `{"environment":"prod","function":"clean","delay":"soon"}`, 400, "invalid_body"},
	} {
		status, body := call(h, c.token, c.method, c.path, c.body)
		if status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s", c.name, status, body)
		}
		if status >= 400 && strings.Contains(body, "secret") {
			t.Errorf("%s: shows the input: %s", c.name, body)
		}
	}
	if !strings.Contains(asked[0], "environment=prod") || !strings.Contains(asked[0], "state=failed") {
		t.Errorf("the filters must reach the scheduler: %v", asked)
	}
	if status, body := call(mount(runs.Scheduler{}), reads, "GET", base, ""); status != 503 || !strings.Contains(body, "scheduler_unavailable") {
		t.Errorf("without a scheduler: %d %s", status, body)
	}
}
