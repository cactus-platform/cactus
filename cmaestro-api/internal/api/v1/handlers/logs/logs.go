// Package logs serves the live-tail endpoint: function output as Server-Sent
// Events, filtered by project, function or invocation.
package logs

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/ingest"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	defaultBacklog = 50
	maxBacklog     = 1000
)

// Handler streams log lines from a bus.
type Handler struct {
	Bus       telemetry.Bus
	Heartbeat time.Duration // comment line interval keeping proxies from closing the stream (default 15s)
}

// RegisterRoutes mounts GET /logs.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	h := &Handler{Bus: app.Services.Logs}
	allowed := app.Services.Guard.RequireOn(access.LogRead, resource)
	r.With(allowed).Get("/", h.Stream)
	r.With(allowed).Get("/lines", h.Lines)

	filters := []docs.Query{
		{Name: "project", Description: "id of a project; required unless you may read every log"},
		{Name: "environment"}, {Name: "function"}, {Name: "invocation"},
		{Name: "contains", Description: "text that the lines contain"},
	}
	docs.Register("GET", base, docs.RouteMeta{ID: "StreamLogs", Summary: "Follow the output of functions, as server-sent events",
		Query: append(filters[:len(filters):len(filters)], docs.Query{Name: "backlog", Description: "how many past lines come first"}), Responses: map[string]docs.Response{"200": {Description: "A stream of log lines"}}})
	docs.Register("GET", base+"/lines", docs.RouteMeta{ID: "ReadLogs", Summary: "Read the last lines that functions wrote",
		Query: append(filters[:len(filters):len(filters)], docs.Query{Name: "limit", Description: "how many lines, 50 by default and 1000 at most"}), Responses: map[string]docs.Response{"200": {Description: "Log lines, oldest first"}}})
}

// resource is what a request asks the logs of. It matches the filter, so someone
// with rights on one environment can read that one.
func resource(r *http.Request) access.Resource {
	q := r.URL.Query()
	id, err := uuid.Parse(q.Get("project"))
	if err != nil {
		return access.Resource{}
	}
	return access.Resource{Project: id.String(), Environment: q.Get("environment"), Function: q.Get("function")}
}

func filter(q url.Values) (telemetry.Filter, error) {
	var f telemetry.Filter
	if p := q.Get("project"); p != "" {
		id, err := uuid.Parse(p)
		if err != nil {
			return f, err
		}
		f.Project = ingest.ProjectCRN(id)
	}
	f.Environment, f.Function, f.Invocation, f.Contains = q.Get("environment"), q.Get("function"), q.Get("invocation"), q.Get("contains")
	return f, nil
}

// Lines handles GET /logs/lines: the retained lines that match, without a stream.
func (h *Handler) Lines(w http.ResponseWriter, r *http.Request) {
	bad := func(msg string) {
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: msg})
	}
	f, err := filter(r.URL.Query())
	if err != nil {
		bad("project must be a project id")
		return
	}
	limit := defaultBacklog
	if s := r.URL.Query().Get("limit"); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 {
			bad("limit must be a positive number")
			return
		}
	}
	lines, err := h.Bus.Recent(r.Context(), f, min(limit, maxBacklog))
	if err != nil {
		log.Printf("logs: %v", err)
		response.Fail(w, response.ErrInternalServer)
		return
	}
	response.OK(w, lines)
}

// Stream handles GET /logs?project=<uuid>&function=&invocation=&contains=&backlog=
// as an event stream. A reconnecting client sends Last-Event-ID and receives
// exactly the lines it missed (within the retained history).
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, err := filter(q)
	if err != nil {
		http.Error(w, "invalid project", http.StatusBadRequest)
		return
	}

	sub := telemetry.Subscription{Filter: f, Backlog: defaultBacklog}
	if b := q.Get("backlog"); b != "" {
		n, err := strconv.Atoi(b)
		if err != nil || n < 0 {
			http.Error(w, "invalid backlog", http.StatusBadRequest)
			return
		}
		sub.Backlog = min(n, maxBacklog)
	}
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		n, err := strconv.ParseUint(last, 10, 64)
		if err != nil {
			http.Error(w, "invalid Last-Event-ID", http.StatusBadRequest)
			return
		}
		sub.After = n
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	hb := h.Heartbeat
	if hb == 0 {
		hb = 15 * time.Second
	}
	ticker := time.NewTicker(hb)
	defer ticker.Stop()

	lines := h.Bus.Subscribe(r.Context(), sub)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return
			}
			data, _ := json.Marshal(l)
			fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", l.Seq, data)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
