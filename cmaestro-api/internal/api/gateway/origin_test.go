package gateway

import (
	"cmaestro-api/internal/addresses"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// named is Cactus with a project "shop", whose domain is shop.example.
func named(t *testing.T, inv Invoker, sockets *Sockets) http.Handler {
	t.Helper()
	places := &addresses.Service{
		Table: &addresses.Memory{}, Wildcard: addresses.Wildcard{Domain: "fn.example.com"}, Public: "https://cactus.example.com",
		Projects: func(context.Context) ([]addresses.Project, error) {
			return []addresses.Project{{ID: project, Name: "shop"}, {ID: uuid.New(), Name: "my shop"}}, nil
		},
	}
	if _, err := places.Add(context.Background(), project, "shop.example", "prod", "", true); err != nil {
		t.Fatal(err)
	}
	h := &Handler{Invoker: inv, Addresses: places, Sockets: sockets}
	r := chi.NewRouter()
	r.Use(h.Hosts)
	r.Get("/api/v1/tokens", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "the platform") })
	h.Register(r)
	return r
}

func TestAddresses(t *testing.T) {
	for url, want := range map[string]struct {
		alias, path string // empty when no function may be asked
		status      int
		body        string
	}{
		"https://cactus.example.com/a/shop/prod/orders/1":              {"prod", "/orders/1", 200, ""},
		"https://cactus.example.com/a/shop/prod":                       {"prod", "/", 200, ""},
		"https://cactus.example.com/a/my%20shop/prod/x":                {"prod", "/x", 200, ""},
		"https://cactus.example.com/a/" + project.String() + "/prod/x": {"prod", "/x", 200, ""},
		"https://cactus.example.com/a/shop/preview/o/shop/7/x":         {"o/shop/7", "/x", 200, ""},
		"https://cactus.example.com/a/shop/preview/o/shop/zero/x":      {"", "", 404, "route_not_found"},
		"https://cactus.example.com/a/gone/prod/x":                     {"", "", 404, "route_not_found"},
		"https://cactus.example.com/api/v1/tokens":                     {"", "", 200, "the platform"},
		"https://shop.example/orders/1":                                {"prod", "/orders/1", 200, ""},
		"https://shop.example/":                                        {"prod", "/", 200, ""},
		"https://shop.example/api/v1/tokens":                           {"prod", "/api/v1/tokens", 200, ""}, // a function, never the platform
		"https://shop.example/run/" + uuid.NewString() + "/prod/x":     {"prod", "/run/", 200, ""},
		"https://shop--staging.fn.example.com/a%2Fb":                   {"staging", "/a%2Fb", 200, ""},
		"https://gone--staging.fn.example.com/api/v1/tokens":           {"", "", 404, "route_not_found"},
		"https://fn.example.com/api/v1/tokens":                         {"", "", 404, "route_not_found"},
		"https://other.example/api/v1/tokens":                          {"", "", 200, "the platform"},
	} {
		inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200, Payload: json.RawMessage(`1`)}}}
		w := httptest.NewRecorder()
		named(t, inv, nil).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != want.status || !strings.Contains(w.Body.String(), want.body) || inv.got.Alias != want.alias || !strings.HasPrefix(inv.got.Path, want.path) || want.path == "" && inv.got.Path != "" {
			t.Errorf("%s: %d %s, asked %q %q", url, w.Code, w.Body, inv.got.Alias, inv.got.Path)
		}
	}
	// An environment that does not exist looks like a function that does not.
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 404, Error: &endpoint.Error{Code: "alias_not_found", Message: "no such environment"}}}}
	for _, url := range []string{"https://cactus.example.com/a/shop/dev/x", "https://shop--dev.fn.example.com/x"} {
		w := httptest.NewRecorder()
		named(t, inv, nil).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if !strings.Contains(w.Body.String(), "route_not_found") {
			t.Errorf("%s: %s", url, w.Body)
		}
	}
}

func TestOwnOrigin(t *testing.T) {
	inv := &fakeInvoker{resp: invoke.Response{Result: endpoint.Result{Status: 200, HTTP: &endpoint.HTTPResponse{Body: []byte("<html>"), Header: map[string][]string{
		"Content-Type": {"text/html"}, "set-cookie": {"a=domain=1; Domain=fn.example.com; Path=/; HttpOnly", "b=2;domain = .example.com"}, "Strict-Transport-Security": {"max-age=1"},
	}}}}}
	get := func(url string) http.Header {
		w := httptest.NewRecorder()
		named(t, inv, nil).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w.Header()
	}
	h := get("https://shop--prod.fn.example.com/page")
	if got := strings.Join(h.Values("Set-Cookie"), "|"); got != "a=domain=1; Path=/; HttpOnly|b=2" {
		t.Errorf("cookies are for one host: %q", got)
	}
	if h.Get("Content-Security-Policy") != "" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Strict-Transport-Security") != "" {
		t.Errorf("%v", h)
	}
	if h = get("https://cactus.example.com/a/shop/prod/page"); h.Get("Set-Cookie") != "" || !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("a path shares the origin of Cactus: %v", h)
	}
}

func TestForeign(t *testing.T) {
	for name, c := range map[string]struct {
		origin, cookie string
		want           bool
	}{
		"own page":            {"https://shop.example", "a=1", false},
		"other page":          {"https://evil.example", "a=1", true},
		"next to it":          {"https://x.shop.example", "a=1", true},
		"nothing to steal":    {"https://evil.example", "", false},
		"a program":           {"", "a=1", false},
		"a page without site": {"null", "a=1", true},
	} {
		r := httptest.NewRequest("GET", "https://shop.example/chat", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.cookie != "" {
			r.Header.Set("Cookie", c.cookie)
		}
		if got := foreign(r); got != c.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
