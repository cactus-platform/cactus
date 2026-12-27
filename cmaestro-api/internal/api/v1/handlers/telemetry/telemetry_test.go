package telemetry

import (
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/xray"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/settings"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const admin = "bootstrap-secret-of-the-tests"

var shop, bank = uuid.New(), uuid.New()

// tokens has tokens restricted to the project shop, named after their scope.
type tokens struct{}

func (tokens) TokenByHash(_ context.Context, hash string) (*models.APIToken, error) {
	for _, scope := range []string{"logs", "invoke"} {
		if hash == auth.Hash("cact_"+scope) {
			return &models.APIToken{ID: uuid.New(), Name: "ci", ProjectID: shop, Scopes: scope}, nil
		}
	}
	return nil, coreRepositories.ErrTokenNotFound
}
func (tokens) TouchToken(context.Context, uuid.UUID, time.Time) error { return nil }

type past struct{ asked history.Filter }

func (p *past) Calls(_ context.Context, f history.Filter) ([]telemetry.Call, error) {
	p.asked = f
	return []telemetry.Call{{Function: "hello"}}, nil
}
func (p *past) Spans(context.Context, string) ([]telemetry.Span, error) {
	return []telemetry.Span{{Project: shop.String(), Name: "mine"}, {Project: bank.String(), Name: "theirs"}}, nil
}
func (p *past) Stats(_ context.Context, f history.Filter, _ time.Duration) ([]history.Stat, error) {
	p.asked = f
	return []history.Stat{}, nil
}
func (p *past) Usage(context.Context, history.Filter) ([]history.UsageRow, error) { return nil, nil }

func (p *past) Links(_ context.Context, f history.Filter) ([]history.Link, error) {
	p.asked = f
	link := func(from, fromFn, to, toFn string) history.Link {
		return history.Link{FromProject: from, FromEnvironment: "prod", FromFunction: fromFn, Project: to, Environment: "prod", Function: toFn, Calls: 2, Errors: 1, P95: 10}
	}
	return []history.Link{
		link(shop.String(), "web", shop.String(), "orders"), link(shop.String(), "orders", shop.String(), "web"),
		link(shop.String(), "orders", bank.String(), "vault"), link(shop.String(), "orders", bank.String(), "ledger"), link(bank.String(), "vault", shop.String(), "web"),
	}, nil
}

func TestTelemetryAPI(t *testing.T) {
	reports := &xray.Memory{}
	old := crn.NewUUIDAt(time.Now().Add(-time.Hour)).String()
	theirs := crn.NewUUIDAt(time.Now().Add(-time.Hour)).String()
	for _, r := range []telemetry.Report{
		{Call: telemetry.Call{Invocation: old, Trace: "t", Project: shop.String(), Function: "root"}},
		{Call: telemetry.Call{Invocation: theirs, Parent: old, Trace: "t", Project: bank.String(), Function: "hidden"}},
	} {
		if err := reports.Save(context.Background(), &r, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	p := &past{}
	h := &Handler{History: p, Reports: reports, Settings: func(context.Context, string) (settings.Set, error) { return settings.Set{}, nil }}
	r := chi.NewRouter()
	h.routes(r, auth.Guard{Auth: &auth.Authenticator{Tokens: tokens{}, Admin: admin}})
	call := func(token, path string, status int, want string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want %d with %q", path, w.Code, w.Body, status, want)
		}
		return w.Body.String()
	}
	mine, other := "?project="+shop.String(), "?project="+bank.String()
	call("cact_logs", "/calls"+mine+"&since=2h&outcome=slow&limit=5000", 200, "hello")
	if p.asked.Limit != maxCalls || time.Since(p.asked.Since).Round(time.Minute) != 2*time.Hour || p.asked.Slow != time.Second {
		t.Errorf("%+v", p.asked)
	}
	call("cact_logs", "/calls"+other, 403, "")
	call("cact_invoke", "/calls"+mine, 403, "")
	call("cact_logs", "/calls"+mine+"&outcome=odd", 400, "outcome")
	call("cact_logs", "/calls"+mine+"&since=yesterday", 400, "since")
	call("cact_logs", "/stats"+mine+"&since=24h&step=5m", 200, "")
	call("cact_logs", "/stats"+mine+"&since=2400h&step=1m", 400, "too short")
	call("cact_logs", "/stats"+mine+"&step=90s", 400, "whole minutes")

	body := call("cact_logs", "/map"+mine+"&environment=prod", 200, `"from":{"project":"`+shop.String()+`","environment":"prod","function":"web"}`)
	if strings.Contains(body, "vault") || strings.Contains(body, bank.String()) || strings.Count(body, `"hidden":true`) != 2 || !strings.Contains(body, `"calls":4`) {
		t.Errorf("a map shows another project: %s", body)
	}
	if age := time.Since(p.asked.Since); age < 15*time.Minute || age > 16*time.Minute+time.Second { // it begins at a whole minute
		t.Errorf("%+v", p.asked)
	}
	call(admin, "/map"+mine, 200, "vault")
	call("cact_logs", "/map"+mine+"&since=25h", 400, "24h")
	call("cact_logs", "/map"+other, 403, "")
	call("cact_invoke", "/map"+mine, 403, "")

	trace := "/traces/" + strings.ReplaceAll(old, "-", "")
	if body := call("cact_logs", trace, 200, "mine"); strings.Contains(body, "theirs") {
		t.Errorf("a trace shows another project: %s", body)
	}
	call(admin, trace, 200, "theirs")

	if body := call("cact_logs", "/xray/"+old, 200, "root"); strings.Contains(body, "hidden") {
		t.Errorf("an X-ray shows another project: %s", body)
	}
	call(admin, "/xray/"+old, 200, "hidden")
	call("cact_logs", "/xray/"+theirs, 404, "No such X-ray")
	call("cact_logs", "/xray/"+crn.NewUUID().String(), 202, "not_yet")
	call("cact_invoke", "/xray/"+old, 403, "")

	h.History = nil
	call("cact_logs", "/calls"+mine, 503, "history_off")
	call("cact_logs", "/map"+mine, 503, "history_off")
}
