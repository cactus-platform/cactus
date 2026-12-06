// Package gateway serves function invocations over HTTP at
// /run/{project}/{alias}/{route...}.
package gateway

import (
	"cmaestro-api/internal/ingest"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// DefaultMaxBody is the request body limit (1 MiB).
const DefaultMaxBody = 1 << 20

// Invoker is implemented by *invoke.Invoker.
type Invoker interface {
	Invoke(ctx context.Context, req invoke.Request) (invoke.Response, error)
}

// Handler turns HTTP requests into Events and Results back into responses.
type Handler struct {
	Invoker Invoker
	MaxBody int64
}

// Register mounts the gateway under /run.
func (h *Handler) Register(r chi.Router) {
	// Pull request previews are named <owner>/<project>/<number>, which a single
	// path segment cannot hold. "preview" is therefore a reserved alias name.
	r.HandleFunc("/run/{project}/preview/{owner}/{name}/{pr}", h.Serve)
	r.HandleFunc("/run/{project}/preview/{owner}/{name}/{pr}/*", h.Serve)
	r.HandleFunc("/run/{project}/{alias}", h.Serve)
	r.HandleFunc("/run/{project}/{alias}/*", h.Serve)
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

	payload, status, code, msg := h.payload(w, r)
	if status != 0 {
		writeError(w, status, code, msg)
		return
	}
	headers := map[string]string{}
	for k, v := range r.Header {
		if len(v) > 0 {
			headers[strings.ToLower(k)] = v[0]
		}
	}

	resp, err := h.Invoker.Invoke(r.Context(), invoke.Request{
		Project: ingest.ProjectCRN(project),
		Alias:   alias,
		Method:  r.Method,
		Path:    "/" + chi.URLParam(r, "*"),
		Event: endpoint.Event{
			Payload: payload,
			Headers: headers,
			Debug:   r.Header.Get("X-Cactus-Debug") == "1",
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
		return
	}

	res := resp.Result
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
	body := res.Payload
	if len(body) == 0 {
		body = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(st)
	_, _ = w.Write(body)
}

// payload builds the event payload: the JSON body, or the query string as an
// object when there is no body. A non-zero status means the request is rejected.
func (h *Handler) payload(w http.ResponseWriter, r *http.Request) (json.RawMessage, int, string, string) {
	max := h.MaxBody
	if max == 0 {
		max = DefaultMaxBody
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return nil, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large"
		}
		return nil, http.StatusBadRequest, "bad_request", "cannot read request body"
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if !json.Valid(body) {
			return nil, http.StatusBadRequest, "invalid_json", "request body must be valid JSON"
		}
		return json.RawMessage(body), 0, "", ""
	}
	q := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			q[k] = v[0]
		}
	}
	b, _ := json.Marshal(q)
	return b, 0, "", ""
}
