// Package gateway serves function invocations over HTTP at
// /run/{project}/{alias}/{route...}.
package gateway

import (
	"cmaestro-api/internal/addresses"
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/runs"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Invoker is implemented by *invoke.Invoker.
type Invoker interface {
	Invoke(ctx context.Context, req invoke.Request) (invoke.Response, error)
	// ReadSettings starts reading the settings of a project.
	ReadSettings(ctx context.Context, project crn.CRN) func() (settings.Set, error)
	// SocketRoute finds the WebSocket function a caller may connect to.
	SocketRoute(ctx context.Context, req invoke.Request) (invoke.SocketRoute, bool)
}

// Handler turns HTTP requests into Events and Results back into responses.
type Handler struct {
	Invoker Invoker
	// Guard says who is calling.
	Guard auth.Guard
	// ProjectID finds a project by its name. It returns ErrNoProject for an
	// unknown one. Needed for calls by name.
	ProjectID func(ctx context.Context, name string) (string, error)
	// Sockets are the open WebSockets. Without them no function can have one.
	Sockets *Sockets
	// Runs creates queued work.
	Runs *runs.Service
	// Addresses finds what a name or a host leads to. Nil without any.
	Addresses *addresses.Service
}

// ErrNoProject means that no project has a name.
var ErrNoProject = errors.New("gateway: no such project")

// Register mounts the gateway under /run.
func (h *Handler) Register(r chi.Router) {
	r = r.With(h.Guard.CallFunctions)
	input := &docs.RequestBody{Content: map[string]docs.Content{"application/json": {Schema: docs.Schema{Type: "object"}}}}
	answers := map[string]docs.Response{"200": {Description: "What the function returned"}, "404": {Description: "No such function, or you may not call it"}}
	docs.Register("POST", "/call/{project}/{alias}/{function}", docs.RouteMeta{ID: "InvokeFunction", Summary: "Call a function by its name; the project is a name or an id",
		RequestBody: input, Responses: answers})
	docs.Register("POST", "/call/{project}/preview/{owner}/{name}/{pr}/{function}", docs.RouteMeta{ID: "InvokePreviewFunction", Summary: "Call a function of a pull request preview",
		RequestBody: input, Responses: answers})
	// By name, for functions that call others: the body is the function's input.
	r.Post("/call/{project}/preview/{owner}/{name}/{pr}/{function}", h.Call)
	r.Post("/call/{project}/{alias}/{function}", h.Call)
	// Pull request previews are named <owner>/<project>/<number>, which a single
	// path segment cannot hold. "preview" is therefore a reserved alias name.
	r.HandleFunc("/run/{project}/preview/{owner}/{name}/{pr}", h.Serve)
	r.HandleFunc("/run/{project}/preview/{owner}/{name}/{pr}/*", h.Serve)
	r.HandleFunc("/run/{project}/{alias}", h.Serve)
	r.HandleFunc("/run/{project}/{alias}/*", h.Serve)
	if h.Addresses != nil {
		r.HandleFunc("/a/{project}/preview/{owner}/{name}/{pr}", h.ServeNamed)
		r.HandleFunc("/a/{project}/preview/{owner}/{name}/{pr}/*", h.ServeNamed)
		r.HandleFunc("/a/{project}/{alias}", h.ServeNamed)
		r.HandleFunc("/a/{project}/{alias}/*", h.ServeNamed)
	}
	h.registerConnections(r)
	if h.Runs != nil {
		h.registerRuns(r)
	}
}

// aliasOf returns the alias a request addresses, or false for a malformed one.
func aliasOf(r *http.Request) (string, bool) {
	owner := chi.URLParam(r, "owner")
	if owner == "" {
		return chi.URLParam(r, "alias"), true
	}
	pr := chi.URLParam(r, "pr")
	if n, err := strconv.Atoi(pr); err != nil || n <= 0 {
		return "", false
	}
	return owner + "/" + chi.URLParam(r, "name") + "/" + pr, true
}

type errorBody struct {
	Error *endpoint.Error `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Error: &endpoint.Error{Code: code, Message: msg}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Serve handles one invocation request.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request) {
	project, err := uuid.Parse(chi.URLParam(r, "project"))
	if err != nil {
		writeError(w, http.StatusNotFound, "project_not_found", "no such project")
		return
	}
	alias, ok := aliasOf(r)
	if !ok {
		writeError(w, http.StatusNotFound, "alias_not_found", "no such alias")
		return
	}

	h.route(w, r, invoke.Request{Project: ingest.ProjectCRN(project), Alias: alias, Method: r.Method, Path: "/" + chi.URLParam(r, "*")})
}

// Call handles a call of a function by its name. Whatever is missing, the answer
// is the same: it must not tell which projects and functions exist.
func (h *Handler) Call(w http.ResponseWriter, r *http.Request) {
	fn := chi.URLParam(r, "function")
	if chi.URLParam(r, "project") == own && chi.URLParam(r, "alias") == own {
		h.callOwn(w, r, fn)
		return
	}
	missing := func() { writeError(w, http.StatusNotFound, "route_not_found", "no such route") }
	alias, ok := aliasOf(r)
	if !ok || h.ProjectID == nil {
		missing()
		return
	}
	name, err := url.PathUnescape(chi.URLParam(r, "project"))
	if err != nil {
		missing()
		return
	}
	id, err := h.ProjectID(r.Context(), name)
	if errors.Is(err, ErrNoProject) {
		missing()
		return
	}
	project, perr := uuid.Parse(id)
	if err != nil || perr != nil {
		log.Printf("gateway: finding a project: %v", errors.Join(err, perr))
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the project cannot be looked up")
		return
	}
	h.invoke(w, r, invoke.Request{Project: ingest.ProjectCRN(project), Alias: alias, Function: fn})
}

// own stands for the project and the environment of the calling function.
const own = "-"

// callOwn calls a function next to the one that asks, so that code does not have
// to name the environment it runs in.
func (h *Handler) callOwn(w http.ResponseWriter, r *http.Request, function string) {
	from := auth.From(r.Context()).Caller().Subject.Function
	if from == nil {
		writeError(w, http.StatusNotFound, "route_not_found", "no such route")
		return
	}
	project, err := uuid.Parse(from.ID.Project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
		return
	}
	h.invoke(w, r, invoke.Request{Project: ingest.ProjectCRN(project), Alias: from.ID.Environment, Function: function})
}

// invoke completes a request, runs it and writes the answer.
func (h *Handler) invoke(w http.ResponseWriter, r *http.Request, req invoke.Request) {
	req.Settings = h.Invoker.ReadSettings(r.Context(), req.Project)
	body, payload, status, code, msg := payload(w, r, req.Settings)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	req.Caller = auth.From(r.Context()).Caller()
	req.Event = endpoint.Event{
		Payload: payload,
		HTTP:    &endpoint.HTTPRequest{Query: r.URL.RawQuery, Header: rawHeader(r), Body: body},
		Headers: headersOf(r),
		Debug:   r.Header.Get("X-Cactus-Debug") == "1",
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	req.Event.ID = crn.NewUUID().String()
	out := &stream{w: w, out: http.NewResponseController(w), invocation: req.Event.ID, own: originOf(r).own, leave: cancel, beat: func() time.Duration {
		set, _ := req.Settings() // read by now, and the default is fine otherwise
		return set.Duration(settings.StreamHeartbeat)
	}}
	defer out.close()
	req.Event.Stream = out
	resp, err := h.Invoker.Invoke(ctx, req)
	if resp.Result.Streamed {
		if err != nil || resp.Result.Error != nil {
			panic(http.ErrAbortHandler) // the only way left to tell the client that something is missing
		}
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
		return
	}

	h.answer(w, r, req, resp)
}

// headersOf returns the first value of every header, by its name in lower case.
func headersOf(r *http.Request) map[string]string {
	headers := map[string]string{}
	for k, v := range r.Header {
		if len(v) > 0 {
			headers[strings.ToLower(k)] = v[0]
		}
	}
	return headers
}

// answer writes a reply that is complete.
func (h *Handler) answer(w http.ResponseWriter, r *http.Request, req invoke.Request, resp invoke.Response) {
	res := resp.Result
	if resp.Seen != nil {
		explain(w.Header(), resp.Seen)
	}
	if resp.Cached != nil {
		writeCached(w, r, res.ID, resp.Cached)
		return
	}
	if (req.Function != "" || originOf(r).named) && res.Error != nil && res.Error.Code == "alias_not_found" {
		res.Error = &endpoint.Error{Code: "route_not_found", Message: "no such route"}
	}
	if len(resp.Allowed) > 0 {
		w.Header().Set("Allow", strings.Join(resp.Allowed, ", "))
	}
	if res.ID != "" {
		w.Header().Set("X-Cactus-Invocation-Id", res.ID)
	}
	st := res.Status
	if st == 0 {
		st = http.StatusOK
	}
	if res.Error != nil {
		writeJSON(w, st, errorBody{Error: res.Error})
		return
	}
	if res.HTTP != nil {
		writeRaw(w, st, res.HTTP, originOf(r).own)
		return
	}
	value := res.Payload
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(st)
	_, _ = w.Write(value)
}

// rawHeader is the request header as functions taking the raw request see it.
func rawHeader(r *http.Request) map[string][]string {
	h := r.Header.Clone()
	h.Set("Host", r.Host)
	return h
}

// blockedHeaders are never taken from a function: connection management, and cookies,
// which would be set on the origin shared with the platform API. A function on a host of
// its own may set those.
var blockedHeaders = map[string]bool{
	"Connection": true, "Content-Length": true, "Keep-Alive": true, "Proxy-Authenticate": true,
	"Proxy-Connection": true, "Set-Cookie": true, "Strict-Transport-Security": true, "Te": true,
	"Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// writeRaw sends a response the function chose. Documents are never sniffed. Where
// functions share an origin with the platform, they are also sandboxed away from it.
func writeRaw(w http.ResponseWriter, status int, res *endpoint.HTTPResponse, own bool) {
	if status < 200 || status > 599 {
		writeError(w, http.StatusBadGateway, "bad_response", "function returned an invalid status")
		return
	}
	setHeader(w.Header(), res.Header, own)
	w.WriteHeader(status)
	_, _ = w.Write(res.Body)
}

func setHeader(out http.Header, chosen map[string][]string, own bool) {
	for k, values := range chosen {
		k = http.CanonicalHeaderKey(k)
		if own && k == "Set-Cookie" {
			out[k] = append(out[k], ownCookies(values)...)
			continue
		}
		if blockedHeaders[k] || strings.HasPrefix(k, "X-Cactus-") {
			continue
		}
		for _, v := range values {
			out.Add(k, v)
		}
	}
	if !own {
		out.Add("Content-Security-Policy", "sandbox allow-scripts allow-forms")
	}
	out.Set("X-Content-Type-Options", "nosniff")
}

// payload reads the body and builds the event payload: the body, or the query
// string as an object when there is no body. Whether the payload must be JSON
// depends on the function, so the invoker checks it after routing. A non-zero
// status means the request is rejected.
func payload(w http.ResponseWriter, r *http.Request, read func() (settings.Set, error)) ([]byte, json.RawMessage, int, string, string) {
	var body []byte
	if r.Body != nil && r.Body != http.NoBody { // only a body has to wait for its limit
		set, err := read()
		if err != nil {
			log.Printf("gateway: settings: %v", err)
			return nil, nil, http.StatusServiceUnavailable, "unavailable", "the settings cannot be read"
		}
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, set.Get(settings.CallMaxBody)))
		if err == nil {
			return withBody(r, body)
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return nil, nil, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large"
		}
		return nil, nil, http.StatusBadRequest, "bad_request", "cannot read request body"
	}
	return withBody(r, body)
}

func withBody(r *http.Request, body []byte) ([]byte, json.RawMessage, int, string, string) {
	if len(strings.TrimSpace(string(body))) > 0 {
		return body, json.RawMessage(body), 0, "", ""
	}
	b, _ := json.Marshal(queryOf(r))
	return body, b, 0, "", ""
}

func queryOf(r *http.Request) map[string]string {
	q := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			q[k] = v[0]
		}
	}
	return q
}
