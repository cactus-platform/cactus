// Package logs serves the live-tail endpoint: function output as Server-Sent
// Events, filtered by project, function or invocation.
package logs

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/ingest"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/id/crn"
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
	History   History       // optional: lines that the bus does not have any more
	Heartbeat time.Duration // comment line interval keeping proxies from closing the stream (default 15s)
}

// History reads lines that were kept (history.ClickHouse).
type History interface {
	Lines(ctx context.Context, f history.Filter) ([]history.Line, error)
}

// RegisterRoutes mounts GET /logs.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	h := &Handler{Bus: app.Services.Logs}
	if app.Services.History != nil {
		h.History = app.Services.History
	}
	allowed := app.Services.Guard.RequireOn(access.LogRead, resource)
	r.With(allowed).Get("/", h.Stream)
	r.With(allowed).Get("/lines", h.Lines)

	filters := []docs.Query{
		{Name: "project", Description: "id of a project; required unless you may read every log"},
		{Name: "environment"}, {Name: "function"}, {Name: "invocation"},
		{Name: "contains", Description: "text that the lines contain"},
		{Name: "level", Description: "such as error, for lines that are JSON and have a level"},
	}
	docs.Register("GET", base, docs.RouteMeta{ID: "StreamLogs", Summary: "Follow the output of functions, as server-sent events",
		Query: append(filters[:len(filters):len(filters)], docs.Query{Name: "backlog", Description: "how many past lines come first"}), Responses: map[string]docs.Response{"200": {Description: "A stream of log lines"}}})
	docs.Register("GET", base+"/lines", docs.RouteMeta{ID: "ReadLogs", Summary: "Read the last lines that functions wrote",
		Query: append(filters[:len(filters):len(filters)], docs.Query{Name: "since", Description: "a time such as 2026-01-31T10:00:00Z, or how long ago, such as 2h"}, docs.Query{Name: "until", Description: "like since"}, docs.Query{Name: "limit", Description: "how many lines, 50 by default and 1000 at most"}), Responses: map[string]docs.Response{"200": {Description: "Log lines, oldest first"}}})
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
	f.Environment, f.Function, f.Invocation, f.Contains, f.Level = q.Get("environment"), q.Get("function"), q.Get("invocation"), q.Get("contains"), q.Get("level")
	return f, nil
}

// past reads the lines that were kept and adds the recent ones, which are not all
// written yet. Without a project there is only what the bus has.
func (h *Handler) past(ctx context.Context, f telemetry.Filter, limit int) ([]telemetry.LogLine, error) {
	recent, err := h.Bus.Recent(ctx, f, limit)
	if err != nil || h.History == nil || f.Project.IsZero() {
		return recent, err
	}
	if _, err := uuid.Parse(f.Invocation); f.Invocation != "" && err != nil {
		return recent, nil
	}
	kept, err := h.History.Lines(ctx, history.Filter{Project: f.Project.ID.String(), Environment: f.Environment, Function: f.Function, Invocation: f.Invocation,
		Contains: f.Contains, Level: f.Level, Since: f.Since, Until: f.Until, Limit: limit})
	if err != nil {
		return nil, err
	}
	type key struct {
		seq uint64
		at  int64
	}
	seen := map[key]bool{} // a bus counts from 1 again after a restart, so the time tells lines apart too
	for _, l := range recent {
		seen[key{l.Seq, l.Time.UnixMicro()}] = true
	}
	for _, l := range kept {
		if seen[key{l.Seq, l.Time.UnixMicro()}] {
			continue
		}
		one := telemetry.LogLine{Seq: l.Seq, Time: l.Time, Project: f.Project, Environment: l.Environment, Function: l.Function, Invocation: l.Invocation, Level: l.Level, Message: l.Message}
		if id, err := crn.ParseUUID(l.Version); err == nil {
			one.Version = crn.CRN{Service: crn.ServiceFunction, Type: crn.TypeFunctionVersion, ID: id}
		}
		recent = append(recent, one)
	}
	slices.SortStableFunc(recent, func(a, b telemetry.LogLine) int { return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.Seq, b.Seq)) })
	return recent[max(0, len(recent)-limit):], nil
}

// Lines handles GET /logs/lines: the lines that match, without a stream.
func (h *Handler) Lines(w http.ResponseWriter, r *http.Request) {
	bad := func(msg string) {
		response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: msg})
	}
	f, err := filter(r.URL.Query())
	if err != nil {
		bad("project must be a project id")
		return
	}
	for name, t := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if s := r.URL.Query().Get(name); s != "" {
			if *t, err = history.When(s, time.Now()); err != nil {
				bad(name + " must be a time such as 2026-01-31T10:00:00Z, or how long ago, such as 2h")
				return
			}
		}
	}
	limit := defaultBacklog
	if s := r.URL.Query().Get("limit"); s != "" {
		if limit, err = strconv.Atoi(s); err != nil || limit < 1 {
			bad("limit must be a positive number")
			return
		}
	}
	lines, err := h.past(r.Context(), f, min(limit, maxBacklog))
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
