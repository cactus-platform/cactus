package gateway

import (
	"bytes"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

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

type fakeInvoker struct {
	got  invoke.Request
	resp invoke.Response
	err  error
	set  settings.Set
}

func (f *fakeInvoker) SocketRoute(context.Context, invoke.Request) (invoke.SocketRoute, bool) {
	return invoke.SocketRoute{}, false
}

func (f *fakeInvoker) ReadSettings(context.Context, crn.CRN) func() (settings.Set, error) {
	return func() (settings.Set, error) { return f.set, nil }
}

func (f *fakeInvoker) Invoke(_ context.Context, r invoke.Request) (invoke.Response, error) {
	f.got = r
	return f.resp, f.err
}

func serve(t *testing.T, inv *fakeInvoker, method, url, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	(&Handler{Invoker: inv}).Register(r)
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

var project = uuid.New()

func base() string { return "/run/" + project.String() + "/prod" }

func TestRequestMapping(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{ID: "inv-1", Status: 201, Payload: json.RawMessage(`{"id":7}`)}}}
	w := serve(t, inv, "POST", base()+"/orders/42?x=1", `{"a":1}`, map[string]string{"X-Cactus-Debug": "1", "X-Thing": "v"})
	if w.Code != 201 || w.Body.String() != `{"id":7}` || w.Header().Get("X-Cactus-Invocation-Id") != "inv-1" {
		t.Fatalf("resp: %d %s %v", w.Code, w.Body, w.Header())
	}
	g := inv.got
	if g.Project != ingest.ProjectCRN(project) || g.Alias != "prod" || g.Method != "POST" || g.Path != "/orders/42" {
		t.Fatalf("request: %+v", g)
	}
	if string(g.Event.Payload) != `{"a":1}` || !g.Event.Debug || g.Event.Headers["x-thing"] != "v" {
		t.Fatalf("event: %+v", g.Event)
	}
}

func TestQueryBecomesPayloadAndRootPath(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200}}}
	w := serve(t, inv, "GET", base()+"?q=a&n=2", "", nil)
	if w.Code != 200 || w.Body.String() != "null" {
		t.Fatalf("empty payload must be null: %d %q", w.Code, w.Body)
	}
	var q map[string]string
	json.Unmarshal(inv.got.Event.Payload, &q)
	if q["q"] != "a" || q["n"] != "2" || inv.got.Path != "/" || inv.got.Event.Debug {
		t.Fatalf("got %+v path=%q", q, inv.got.Path)
	}
}

func TestRejections(t *testing.T) {
	inv := &fakeInvoker{set: settings.Set{}.With(settings.CallMaxBody, 64)}
	if w := serve(t, inv, "GET", "/run/not-a-uuid/prod/x", "", nil); w.Code != 404 {
		t.Fatalf("bad project: %d", w.Code)
	}
	if w := serve(t, inv, "POST", base()+"/x", `{"k":"`+strings.Repeat("a", 100)+`"}`, nil); w.Code != 413 {
		t.Fatalf("too large: %d", w.Code)
	}
	if inv.got.Alias != "" {
		t.Fatal("rejected requests must not reach the invoker")
	}
}

func TestErrorsAndAllowHeader(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{
		Result:  endpoint.Result{Status: 405, Error: &endpoint.Error{Code: "method_not_allowed", Message: "m"}},
		Allowed: []string{"GET", "POST"},
	}}
	w := serve(t, inv, "DELETE", base()+"/a", "", nil)
	if w.Code != 405 || w.Header().Get("Allow") != "GET, POST" || !strings.Contains(w.Body.String(), "method_not_allowed") {
		t.Fatalf("405: %d %v %s", w.Code, w.Header(), w.Body)
	}

	inv.resp = invoke.Response{Result: endpoint.Result{Status: 500, Error: &endpoint.Error{Code: "handler_error", Message: "boom", Stack: "trace"}}}
	w = serve(t, inv, "GET", base()+"/a", "", nil)
	var body errorBody
	json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 500 || body.Error.Stack != "trace" {
		t.Fatalf("handler error is passed through as given: %d %s", w.Code, w.Body)
	}

	inv.err = errors.New("db password leaked here")
	w = serve(t, inv, "GET", base()+"/a", "", nil)
	if w.Code != 500 || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("internal errors must be sanitized: %d %s", w.Code, w.Body)
	}
}

func TestDockerLauncher(t *testing.T) {
	launch := DockerLauncher("docker", API{})
	target := func(network string) endpoint.Target {
		return endpoint.Target{
			Version: crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion),
			Image:   "reg/f:h-1",
			Spec:    lookup.Spec{Name: "f", Network: network, Resources: lookup.Resources{Memory: "256Mi", CPU: "250m"}},
		}
	}
	key, spec := launch(target(""), nil)
	cmd := strings.Join(spec.Cmd, " ")
	if key == "" || !strings.Contains(cmd, "--network none") || !strings.Contains(cmd, "--memory 256m") || !strings.Contains(cmd, "--cpus 0.25") || spec.Name != "f" {
		t.Fatalf("default: %s %+v", cmd, spec)
	}
	if _, s := launch(target("scoped"), nil); !strings.Contains(strings.Join(s.Cmd, " "), "--network none") {
		t.Fatal("scoped stays isolated for now")
	}
	if _, s := launch(target("full"), nil); !strings.Contains(strings.Join(s.Cmd, " "), "--network bridge") {
		t.Fatal("full opens a network")
	}
}

func TestPreviewRoutes(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{ID: "i", Status: 200, Payload: json.RawMessage(`{}`)}}}
	p := "/run/" + project.String() + "/preview/acme/shop/142"

	if w := serve(t, inv, "GET", p+"/orders/42?x=1", "", nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if inv.got.Alias != "acme/shop/142" || inv.got.Path != "/orders/42" {
		t.Fatalf("a preview is addressed by <owner>/<project>/<pr>: %+v", inv.got)
	}
	if w := serve(t, inv, "GET", p, "", nil); w.Code != 200 || inv.got.Path != "/" {
		t.Fatalf("the preview root: %d %+v", w.Code, inv.got)
	}
	for _, bad := range []string{"/preview/acme/shop/abc", "/preview/acme/shop/0", "/preview/acme/shop/-3"} {
		if w := serve(t, inv, "GET", "/run/"+project.String()+bad, "", nil); w.Code != 404 {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if w := serve(t, inv, "GET", base()+"/x", "", nil); w.Code != 200 || inv.got.Alias != "prod" {
		t.Fatalf("plain aliases still work: %d %+v", w.Code, inv.got)
	}
}

func TestRawRequestAndResponse(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 202, HTTP: &endpoint.HTTPResponse{
		Header: map[string][]string{
			"content-type": {"text/html"}, "Set-Cookie": {"a=b"}, "X-Cactus-Invocation-Id": {"forged"},
			"X-Thing": {"1", "2"}, "Content-Security-Policy": {"default-src 'self'"},
		},
		Body: []byte("<p>hi</p>"),
	}}}}
	w := serve(t, inv, "PUT", base()+"/web/a?x=1&x=2", "not json", map[string]string{"Content-Type": "text/plain"})
	h := w.Header()
	if w.Code != 202 || w.Body.String() != "<p>hi</p>" || h.Get("Content-Type") != "text/html" || len(h.Values("X-Thing")) != 2 {
		t.Fatalf("response: %d %q %v", w.Code, w.Body, h)
	}
	if h.Get("Set-Cookie") != "" || h.Get("X-Cactus-Invocation-Id") != "" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe headers: %v", h)
	}
	if csp := h.Values("Content-Security-Policy"); len(csp) != 2 || !strings.HasPrefix(csp[1], "sandbox") {
		t.Fatalf("not sandboxed: %v", csp)
	}
	req := inv.got.Event.HTTP
	if req == nil || req.Query != "x=1&x=2" || string(req.Body) != "not json" || req.Header["Content-Type"][0] != "text/plain" {
		t.Fatalf("request: %+v", req)
	}
}

const admin = "bootstrap-admin-token"

func TestFunctionsNeverSeeTheTokenOfTheCaller(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200}}}
	h := &Handler{Invoker: inv, Guard: auth.Guard{Auth: &auth.Authenticator{Admin: admin}}}
	r := chi.NewRouter()
	h.Register(r)
	ask := func(hdr map[string]string) int {
		inv.got = invoke.Request{}
		req := httptest.NewRequest("GET", base()+"/x", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	seen := func() string {
		b, _ := json.Marshal(inv.got.Event)
		return string(b)
	}

	for _, hdr := range []map[string]string{
		{"X-Cactus-Token": admin},
		{"Authorization": "Bearer " + admin},
		{"X-Cactus-Token": admin, "Authorization": "Bearer " + admin},
	} {
		if code := ask(hdr); code != 200 || inv.got.Caller.User != "admin" || inv.got.Caller.Subject.Person == nil {
			t.Errorf("%v: %d %+v", hdr, code, inv.got.Caller)
		}
		if strings.Contains(seen(), admin) {
			t.Errorf("%v: the function sees the token: %s", hdr, seen())
		}
	}

	// A header that is not about Cactus belongs to the function.
	if code := ask(map[string]string{"Authorization": "Bearer other"}); code != 200 || inv.got.Caller.Subject.Person != nil || !strings.Contains(seen(), "Bearer other") {
		t.Errorf("%d %s", code, seen())
	}
	if code := ask(nil); code != 200 || inv.got.Caller != (invoke.Caller{}) {
		t.Errorf("without a token: %d %+v", code, inv.got.Caller)
	}
	for _, hdr := range []map[string]string{{"X-Cactus-Token": "wrong"}, {"Authorization": "Bearer " + pass.Prefix + "x.y"}} {
		if code := ask(hdr); code != 401 || inv.got.Alias != "" {
			t.Errorf("%v: %d, the function was asked: %v", hdr, code, inv.got.Alias != "")
		}
	}

	r = chi.NewRouter() // not configured: nobody is known, and nothing leaks
	(&Handler{Invoker: inv}).Register(r)
	if ask(map[string]string{"X-Cactus-Token": admin}); strings.Contains(seen(), admin) || inv.got.Caller.Subject.Person != nil {
		t.Errorf("%+v", inv.got)
	}
}

func TestCallByName(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200, Payload: json.RawMessage("1")}}}
	fail := error(nil)
	h := &Handler{Invoker: inv, ProjectID: func(_ context.Context, name string) (string, error) {
		if name == "text tools" {
			return project.String(), nil
		}
		if fail != nil {
			return "", fail
		}
		return "", ErrNoProject
	}}
	r := chi.NewRouter()
	h.Register(r)
	call := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(`{"a":1}`)))
		return w
	}
	if w := call("POST", "/call/text%20tools/prod/Orders.create"); w.Code != 200 || inv.got.Function != "Orders.create" || inv.got.Alias != "prod" || inv.got.Project != ingest.ProjectCRN(project) || string(inv.got.Event.Payload) != `{"a":1}` {
		t.Errorf("%d %+v", w.Code, inv.got)
	}
	if w := call("POST", "/call/text%20tools/preview/acme/shop/12/count"); w.Code != 200 || inv.got.Alias != "acme/shop/12" || inv.got.Function != "count" {
		t.Errorf("%d %+v", w.Code, inv.got)
	}
	unknown := call("POST", "/call/nothing/prod/count").Body.String()
	for _, code := range []string{"alias_not_found", "route_not_found"} {
		inv.resp = invoke.Response{Result: endpoint.Result{Status: 404, Error: &endpoint.Error{Code: code, Message: "no such route"}}}
		if w := call("POST", "/call/text%20tools/prod/count"); w.Code != 404 || w.Body.String() != unknown {
			t.Errorf("%s: %d %s, an unknown project gives %s", code, w.Code, w.Body, unknown)
		}
	}
	fail = errors.New("down")
	if w := call("POST", "/call/nothing/prod/count"); w.Code != 503 {
		t.Errorf("a failed lookup is not a missing project: %d", w.Code)
	}
	if w := call("GET", "/call/text%20tools/prod/count"); w.Code != 405 {
		t.Errorf("%d", w.Code)
	}
}

type identities struct{}

func (identities) Identity(_ context.Context, id access.Resource) (*access.Function, error) {
	return &access.Function{ID: id}, nil
}

func TestAFunctionCallsItsNeighbour(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200}}}
	keys := pass.Keys{Current: bytes.Repeat([]byte("k"), pass.MinKey)}
	r := chi.NewRouter()
	(&Handler{Invoker: inv, Guard: auth.Guard{Auth: &auth.Authenticator{Admin: admin, Passes: keys, Functions: identities{}}}}).Register(r)
	call := func(token string) int {
		req := httptest.NewRequest("POST", "/call/-/-/count", nil)
		req.Header.Set("X-Cactus-Token", token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	token, _ := keys.Sign(pass.Pass{Project: project.String(), Environment: "acme/shop/12", Function: "report", Expires: 1 << 40})
	if code := call(token); code != 200 || inv.got.Alias != "acme/shop/12" || inv.got.Project != ingest.ProjectCRN(project) || inv.got.Function != "count" {
		t.Errorf("%d %+v", code, inv.got)
	}
	if code := call(admin); code != 404 {
		t.Errorf("a person has no neighbours: %d", code)
	}
}
