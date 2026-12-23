// Package logs serves the live-tail endpoint: function output as Server-Sent
// Events, filtered by project, function or invocation.
package logs

import (
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/ingest"
	"encoding/json"
	"fmt"
	"net/http"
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
func RegisterRoutes(r chi.Router, app *bootstrap.App, _ string) {
	h := &Handler{Bus: app.Services.Logs}
	r.With(app.Services.Guard.RequireProject(access.LogRead, func(r *http.Request) string { return r.URL.Query().Get("project") })).Get("/", h.Stream)
}

// Stream handles GET /logs?project=<uuid>&function=&invocation=&contains=&backlog=
// as an event stream. A reconnecting client sends Last-Event-ID and receives
// exactly the lines it missed (within the retained history).
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var f telemetry.Filter
	if p := q.Get("project"); p != "" {
		id, err := uuid.Parse(p)
		if err != nil {
			http.Error(w, "invalid project", http.StatusBadRequest)
			return
		}
		f.Project = ingest.ProjectCRN(id)
	}
	f.Function, f.Invocation, f.Contains = q.Get("function"), q.Get("invocation"), q.Get("contains")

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
