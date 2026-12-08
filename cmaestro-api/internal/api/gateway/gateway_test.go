package gateway

import (
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type fakeInvoker struct {
	got  invoke.Request
	resp invoke.Response
	err  error
}

func (f *fakeInvoker) Invoke(_ context.Context, r invoke.Request) (invoke.Response, error) {
	f.got = r
	return f.resp, f.err
}

func serve(t *testing.T, inv *fakeInvoker, method, url, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	(&Handler{Invoker: inv, MaxBody: 64}).Register(r)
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
	inv := &fakeInvoker{}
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
	launch := DockerLauncher("docker")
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
