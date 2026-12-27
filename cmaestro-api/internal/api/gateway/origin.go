package gateway

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/ingest"
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/go-chi/chi/v5"
)

// origin is about the address that a request came to.
type origin struct {
	// own says that the host is only for functions of one environment. Browsers then
	// keep them apart from Cactus and from other projects.
	own bool
	// named says that the address has names in it, which nobody is told about.
	named bool
}

type originKey struct{}

func originOf(r *http.Request) origin {
	o, _ := r.Context().Value(originKey{}).(origin)
	return o
}

func (o origin) on(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), originKey{}, o))
}

func noRoute(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "route_not_found", "no such route")
}

// ServeNamed handles /a/{project}/{alias}/..., an address that people can read. Whatever
// is missing, the answer is the same.
func (h *Handler) ServeNamed(w http.ResponseWriter, r *http.Request) {
	name, err := url.PathUnescape(chi.URLParam(r, "project"))
	alias, ok := aliasOf(r)
	if err != nil || !ok {
		noRoute(w)
		return
	}
	project, ok := h.Addresses.Project(r.Context(), name)
	if !ok {
		noRoute(w)
		return
	}
	h.route(w, origin{named: true}.on(r), invoke.Request{Project: ingest.ProjectCRN(project), Alias: alias, Method: r.Method, Path: "/" + chi.URLParam(r, "*")})
}

// Hosts answers requests to the hosts of functions, and leaves the others to next. It
// comes before every route: on such a host /api is a function like any other.
func (h *Handler) Hosts(next http.Handler) http.Handler {
	functions := h.Guard.CallFunctions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.Context().Value(placeKey{}).(addresses.Place)
		path := r.URL.RawPath // as the router reads it
		if path == "" {
			path = r.URL.Path
		}
		h.route(w, r, invoke.Request{Project: ingest.ProjectCRN(p.Project), Alias: p.Environment, Method: r.Method, Path: "/" + strings.TrimPrefix(path, "/")})
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, found, ours := h.Addresses.Host(r.Context(), r.Host)
		switch {
		case !ours:
			next.ServeHTTP(w, r)
		case !found:
			noRoute(w)
		default:
			r = origin{own: true, named: true}.on(r)
			functions.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), placeKey{}, p)))
		}
	})
}

type placeKey struct{}

// route serves a request that has a path, or a client that wants a WebSocket there.
func (h *Handler) route(w http.ResponseWriter, r *http.Request, req invoke.Request) {
	if h.Sockets != nil && wantsSocket(r) {
		req.Caller = auth.From(r.Context()).Caller()
		if route, ok := h.Invoker.SocketRoute(r.Context(), req); ok {
			if originOf(r).own && foreign(r) {
				writeError(w, http.StatusForbidden, "foreign_origin", "a page of another site cannot connect with the cookies of this one")
				return
			}
			h.connect(w, r, req, route)
			return
		}
	}
	h.invoke(w, r, req)
}

// foreign reports whether a page of another site made the browser connect, with cookies.
// Browsers do not stop that for WebSockets.
func foreign(r *http.Request) bool {
	from := r.Header.Get("Origin")
	if from == "" || r.Header.Get("Cookie") == "" {
		return false
	}
	u, err := url.Parse(from)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

// ownCookies are the cookies a function may set on a host of its own: for that host, and
// not for those next to it, which can be other projects.
func ownCookies(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		var kept []string
		for i, part := range strings.Split(v, ";") {
			name, _, _ := strings.Cut(part, "=")
			if i > 0 && strings.EqualFold(strings.TrimSpace(name), "domain") {
				continue
			}
			kept = append(kept, part)
		}
		out = append(out, strings.Join(kept, ";"))
	}
	return out
}
