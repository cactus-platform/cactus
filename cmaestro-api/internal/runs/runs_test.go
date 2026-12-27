package runs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/access/pass"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type fake struct {
	target *endpoint.Target
	resp   invoke.Response
	req    invoke.Request
	bad    uuid.UUID // a project whose schedules cannot be read
}

func (f *fake) Invoke(_ context.Context, req invoke.Request) (invoke.Response, error) {
	f.req = req
	return f.resp, nil
}
func (f *fake) ReadSettings(context.Context, crn.CRN) func() (settings.Set, error) {
	return func() (settings.Set, error) { return settings.Set{}, nil }
}
func (f *fake) Schedules(_ context.Context, p crn.CRN, _ string) ([]invoke.Schedule, error) {
	if uuid.UUID(p.ID) == f.bad {
		return nil, errors.New("broken")
	}
	return []invoke.Schedule{{ID: "t1", Target: *f.target, Schedule: "@daily"}}, nil
}
func (f *fake) Worker(_ context.Context, _, _, queue, function string) (*endpoint.Target, error) {
	if queue == "mail" || function == "send" {
		return f.target, nil
	}
	return nil, invoke.ErrNoFunction
}

func fixture(t *testing.T, answer http.HandlerFunc) (*Service, *fake) {
	srv := httptest.NewServer(answer)
	t.Cleanup(srv.Close)
	two := 2
	f := &fake{target: &endpoint.Target{Spec: lookup.Spec{Name: "send", Retries: &two, OnError: []lookup.Binding{{Kind: "queue", Params: map[string]string{"name": "alerts"}}}}}}
	return &Service{Scheduler: Scheduler{URL: srv.URL, Token: "secret"}, Invoker: f}, f
}

func TestCreate(t *testing.T) {
	var got New
	s, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" || r.URL.Path != "/v1/runs" {
			t.Errorf("%s %s", r.URL, r.Header)
		}
		got = New{}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{}`))
	})
	now := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return now }
	env := Environment{Project: uuid.New(), Name: "prod"}
	by := access.Resource{Project: env.Project.String(), Environment: "prod", Function: "order"}

	id, err := s.Create(context.Background(), Order{Environment: env, Queue: "mail", Delay: time.Minute, By: by})
	if err != nil || got.ID != id || got.Root != id || got.Depth != 0 || got.Queue != "mail" || got.Function != "" || string(got.Input) != "{}" ||
		!got.DueAt.Equal(now.Add(time.Minute)) || got.Policy.Retries != 2 || got.Policy.OnError[0].Queue != "alerts" || got.MaxTotal != 1000 || got.Creator != by.String() {
		t.Fatalf("%+v %v", got, err)
	}
	root := uuid.New()
	chain := pass.Chain{Root: root.String(), Depth: 3, Since: now.Add(-time.Minute).Unix()}
	if _, err := s.Create(context.Background(), Order{Environment: env, Function: "send", Delay: time.Hour, By: by, Chain: chain}); err != nil || got.Root != root || got.Depth != 4 ||
		!got.Since.Equal(now.Add(59*time.Minute)) {
		t.Fatalf("a delay does not count for the time limit: %+v %v", got, err)
	}

	got = New{}
	for code, o := range map[string]Order{
		"queue_not_found":    {Queue: "other"},
		"function_not_found": {Function: "other"},
		"invalid_input":      {Queue: "mail", Input: json.RawMessage(`[1]`)},
		"input_too_large":    {Queue: "mail", Input: json.RawMessage(`{"a":"` + strings.Repeat("x", MaxData) + `"}`)},
		"invalid_delay":      {Queue: "mail", Delay: -1},
		"runs_max_depth":     {Queue: "mail", Chain: pass.Chain{Root: root.String(), Depth: 10, Since: now.Unix()}},
		"runs_timeout":       {Queue: "mail", Chain: pass.Chain{Root: root.String(), Since: now.Add(-2 * time.Hour).Unix()}},
	} {
		o.Environment = env
		var no *Error
		if _, err := s.Create(context.Background(), o); !errors.As(err, &no) || no.Code != code {
			t.Errorf("%s: %v", code, err)
		}
	}
	if got.ID != uuid.Nil {
		t.Error("nothing of that may reach the scheduler")
	}
	if _, err := (&Service{}).Create(context.Background(), Order{Queue: "mail"}); !errors.Is(err, ErrUnavailable) {
		t.Error(err)
	}
}

func TestExecute(t *testing.T) {
	s, f := fixture(t, nil)
	at, root := time.Date(2026, 6, 1, 3, 0, 0, 0, time.UTC), uuid.New()
	call := Call{Run: uuid.New(), Project: uuid.New(), Environment: "prod", Kind: "cron", Function: "send", Trigger: "t1", Attempt: 2, ScheduledAt: &at, Root: root, Depth: 1, Creator: "p/prod/Shop.order"}
	bad := &endpoint.Error{Code: "handler_error", Message: "no"}
	for name, c := range map[string]struct {
		resp invoke.Response
		want string
		code string
	}{
		"fine":                {invoke.Response{Result: endpoint.Result{Payload: json.RawMessage(`{"a":1}`)}}, Done, ""},
		"it raised":           {invoke.Response{Result: endpoint.Result{Status: 500, Error: bad}}, Failed, "handler_error"},
		"it answered 400":     {invoke.Response{Result: endpoint.Result{Status: 400}}, Failed, "function_status"},
		"too slow":            {invoke.Response{Result: endpoint.Result{Status: 504, Error: bad}}, Failed, "handler_error"},
		"busy":                {invoke.Response{Result: endpoint.Result{Status: 429, Error: bad}}, Busy, "handler_error"},
		"its own 503":         {invoke.Response{Result: endpoint.Result{Status: 503}}, Busy, "function_status"},
		"platform trouble":    {invoke.Response{Refused: true, Result: endpoint.Result{Status: 502, Error: bad}}, Busy, "handler_error"},
		"gone":                {invoke.Response{Refused: true, Result: endpoint.Result{Status: 404, Error: bad}}, Never, "handler_error"},
		"a result too large":  {invoke.Response{Result: endpoint.Result{Payload: json.RawMessage(`"` + strings.Repeat("x", MaxData) + `"`)}}, Never, "result_too_large"},
		"a response of bytes": {invoke.Response{Result: endpoint.Result{HTTP: &endpoint.HTTPResponse{Body: []byte("<html>")}}}, Done, ""},
	} {
		c.resp.Target = f.target
		f.resp = c.resp
		out := s.Execute(context.Background(), call)
		code := ""
		if out.Error != nil {
			code = out.Error.Code
		}
		if out.Outcome != c.want || code != c.code || out.Policy == nil || out.Limits.Depth != 10 || (out.Invocation == "") != c.resp.Refused {
			t.Errorf("%s: %+v", name, out)
		}
	}
	w := f.req.Work
	if w.Run.ScheduledAt != "2026-06-01T03:00:00Z" || w.Run.Attempt != 2 || f.req.Caller.Chain.Root != root.String() || f.req.Caller.Subject.Function.ID.Function != "Shop.order" || f.req.Caller.User != "" {
		t.Errorf("%+v %+v", w, f.req.Caller)
	}
}

func TestInternalRoutes(t *testing.T) {
	s, f := fixture(t, nil)
	good, broken := uuid.New(), uuid.New()
	f.bad = broken
	s.Environments = func(context.Context) ([]Environment, error) {
		return []Environment{{good, "prod"}, {broken, "prod"}}, nil
	}
	ask := func(s *Service, token string) (int, string) {
		r := chi.NewRouter()
		s.Register(r)
		req := httptest.NewRequest("GET", "/internal/v1/triggers", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	code, body := ask(s, "secret")
	if code != 200 || !strings.Contains(body, `"skipped":["`+broken.String()+`"]`) || strings.Count(body, `"id":"t1"`) != 1 {
		t.Errorf("%d %s", code, body)
	}
	for _, token := range []string{"", "wrong"} {
		if code, _ := ask(s, token); code != 401 {
			t.Errorf("%q: %d", token, code)
		}
	}
	if code, _ := ask(&Service{}, ""); code != 404 {
		t.Errorf("without a scheduler there is nothing to ask: %d", code)
	}
	if code, _ := ask(&Service{Scheduler: Scheduler{URL: "http://x"}}, ""); code != 401 {
		t.Errorf("a missing token lets nobody in: %d", code)
	}
}

func TestSchedulerErrors(t *testing.T) {
	status, body := 409, `{"error":{"code":"run_finished","message":"over"}}`
	s, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); w.Write([]byte(body)) })
	var no *Error
	if err := s.Scheduler.Cancel(context.Background(), uuid.New(), uuid.New()); !errors.As(err, &no) || no.Code != "run_finished" || no.Status != 409 {
		t.Error(err)
	}
	for _, c := range []struct {
		status int
		body   string
	}{{401, body}, {500, body}, {502, "<html>"}, {200, "<html>"}} {
		status, body = c.status, c.body
		if err := s.Scheduler.Ping(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%d: %v", status, err)
		}
	}
}

func TestWorkflow(t *testing.T) {
	var path string
	var body map[string]any
	s, f := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		path, body = r.URL.Path, nil
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{}`))
	})
	release := crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease)
	f.target.Spec.Workflow = &lookup.Workflow{Steps: []lookup.Step{{Name: "ok", WaitFor: &lookup.WaitFor{Event: "approval", Timeout: "3d"}}}}
	f.resp = invoke.Response{Target: f.target, Release: release}
	project := uuid.New()

	out := s.Execute(context.Background(), Call{Project: project, Environment: "prod", Kind: "queue", Queue: "mail"})
	if out.Outcome != Workflow || out.Release != release.String() || out.Workflow.Steps[0].WaitFor.Timeout != "72h0m0s" || out.Policy.Retries != 0 ||
		out.Limits.Steps != 1000 || out.Limits.WorkflowTimeout != 30*24*time.Hour {
		t.Errorf("%+v", out)
	}
	if f.target.Spec.Workflow.Steps[0].WaitFor.Timeout != "3d" {
		t.Error("the deployed one is shared, and must not change")
	}
	s.Execute(context.Background(), Call{Project: project, Environment: "prod", Kind: "step", Function: "send", Release: release.String()})
	if f.req.Work.Release != release {
		t.Errorf("%+v", f.req.Work)
	}
	if out := s.Execute(context.Background(), Call{Project: project, Environment: "prod", Kind: "step", Function: "send", Release: "?"}); out.Outcome != Never {
		t.Errorf("%+v", out)
	}

	r := s.Start(context.Background(), invoke.Start{Project: crn.CRN{ID: crn.UUID(project)}, Environment: "prod", Function: "send", Input: json.RawMessage(`{"a":1}`)})
	var started struct{ Run string }
	if json.Unmarshal(r.Result.Payload, &started); r.Result.Status != 202 || started.Run != body["id"] || body["function"] != "send" || path != "/v1/runs" {
		t.Errorf("%+v %v", r, body)
	}
	if r := s.Start(context.Background(), invoke.Start{Project: crn.CRN{ID: crn.UUID(project)}, Function: "gone"}); r.Result.OK() || r.Result.Error == nil {
		t.Errorf("%+v", r)
	}

	hook := invoke.Start{Project: crn.CRN{ID: crn.UUID(project)}, Environment: "prod", Function: "send", Input: json.RawMessage(`{}`), Kind: "webhook", Delivery: "github / d1"}
	var ids []any
	for _, delivery := range []string{"github / d1", "github / d1", "github / d2"} {
		hook.Delivery = delivery
		if r := s.Start(context.Background(), hook); r.Result.Status != 202 || body["kind"] != "webhook" || body["root"] != body["id"] {
			t.Errorf("%+v %v", r, body)
		}
		ids = append(ids, body["id"])
	}
	if ids[0] != ids[1] || ids[1] == ids[2] {
		t.Errorf("a delivery is one run: %v", ids)
	}

	id := uuid.New()
	if err := s.Send(context.Background(), project, id, "approval", nil); err != nil || path != "/v1/projects/"+project.String()+"/runs/"+id.String()+"/events" || body["name"] != "approval" {
		t.Error(err, path, body)
	}
	for event, data := range map[string]string{"a b": "1", "ok": "{"} {
		var no *Error
		if err := s.Send(context.Background(), project, id, event, json.RawMessage(data)); !errors.As(err, &no) || no.Status != 400 {
			t.Errorf("%s: %v", event, err)
		}
	}
}

func TestWorkflowInCode(t *testing.T) {
	s, f := fixture(t, nil)
	f.target.Spec.Workflow = &lookup.Workflow{Code: true}
	release := crn.New(crn.ServiceRelease, "", crn.Nil, crn.TypeRelease)
	for want, res := range map[string]endpoint.Result{
		Suspended: {Status: 200, Suspended: true, Steps: []endpoint.NewStep{{Name: "a", Kind: "call", Target: "send"}}},
		Never:     {Status: 500, Final: true, Error: &endpoint.Error{Code: "replay_mismatch"}},
		Failed:    {Status: 500, Error: &endpoint.Error{Code: "handler_error"}},
		Done:      {Status: 200},
	} {
		f.resp = invoke.Response{Target: f.target, Release: release, Result: res}
		out := s.Execute(context.Background(), Call{Kind: "function", Function: "send", Steps: []endpoint.PastStep{{Name: "b"}}})
		if out.Outcome != want || !out.Workflow.Code || out.Release != release.String() || len(out.Steps) != len(res.Steps) || f.req.Work.Steps[0].Name != "b" {
			t.Errorf("%s: %+v", want, out)
		}
	}
}
