// Package telemetry serves the history of calls, their traces and sums, and the
// X-rays of debug calls.
package telemetry

import (
	"cmaestro-api/internal/api/transport/http/docs"
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/auth"
	"cmaestro-api/internal/bootstrap"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/xray"
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/settings"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	defaultCalls = 50
	maxCalls     = 1000
	// maxPoints bounds a series.
	maxPoints = 1500
	// writing is how long an X-ray may take to be there after its call.
	writing = 5 * time.Second
)

// History reads what is kept (history.ClickHouse).
type History interface {
	Calls(ctx context.Context, f history.Filter) ([]telemetry.Call, error)
	Spans(ctx context.Context, trace string) ([]telemetry.Span, error)
	Stats(ctx context.Context, f history.Filter, step time.Duration) ([]history.Stat, error)
	Usage(ctx context.Context, f history.Filter) ([]history.UsageRow, error)
	Links(ctx context.Context, f history.Filter) ([]history.Link, error)
}

// Handler serves the routes of this package.
type Handler struct {
	History History // nil when nothing is kept
	Reports xray.Reports
	// Settings are those of a project.
	Settings func(ctx context.Context, project string) (settings.Set, error)
}

// RegisterRoutes mounts the routes.
func RegisterRoutes(r chi.Router, app *bootstrap.App, base string) {
	h := &Handler{Reports: app.Services.Reports, Settings: app.Services.Settings.For}
	if app.Services.History != nil {
		h.History = app.Services.History
	}
	filters := []docs.Query{
		{Name: "project", Description: "id of a project; required"}, {Name: "environment"}, {Name: "function"},
		{Name: "since", Description: "a time such as 2026-01-31T10:00:00Z, or how long ago, such as 2h"}, {Name: "until", Description: "like since"},
	}
	with := func(more ...docs.Query) []docs.Query { return append(filters[:len(filters):len(filters)], more...) }
	answers := func(text string) map[string]docs.Response {
		return map[string]docs.Response{"200": {Description: text}, "403": {Description: "Not allowed"}, "503": {Description: "No history is kept on this platform"}}
	}
	docs.Register("GET", base+"/calls", docs.RouteMeta{ID: "ListCalls", Summary: "List past calls, refused ones included",
		Query: with(docs.Query{Name: "outcome", Description: "error, refused, slow or cold"}, docs.Query{Name: "invocation"}, docs.Query{Name: "trace"}, docs.Query{Name: "limit", Description: "50 by default and 1000 at most"}), Responses: answers("Calls, newest first")})
	docs.Register("GET", base+"/stats", docs.RouteMeta{ID: "ReadStats", Summary: "Sum up calls per function: errors, cold starts, p50, p95 and p99",
		Query: with(docs.Query{Name: "step", Description: "such as 5m, for a series over time"}), Responses: answers("Sums, of the last hour by default")})
	docs.Register("GET", base+"/usage", docs.RouteMeta{ID: "ReadUsage", Summary: "Read the CPU and memory of instances",
		Query: with(docs.Query{Name: "limit", Description: "50 by default and 1000 at most"}), Responses: answers("Measurements, newest first")})
	docs.Register("GET", base+"/map", docs.RouteMeta{ID: "ReadMap", Summary: "Read which functions call each other",
		Query: []docs.Query{{Name: "project", Description: "id of a project; required"}, {Name: "environment"}, {Name: "since", Description: "15m by default and 24h at most"}}, Responses: answers("Functions with their traffic, and the calls between them")})
	docs.Register("GET", base+"/traces/{trace}", docs.RouteMeta{ID: "ReadTrace", Summary: "Read a trace, as far as you may see it", Responses: answers("Spans, in the order they began")})
	docs.Register("GET", base+"/xray/{invocation}", docs.RouteMeta{ID: "ReadXray", Summary: "Read everything about a debug call", Responses: map[string]docs.Response{
		"200": {Description: "The report"}, "202": {Description: "It is still being written: ask again in a moment"}, "404": {Description: "No such report, or not any more, or you may not read it"}}})
	h.routes(r, app.Services.Guard)
}

func (h *Handler) routes(r chi.Router, g auth.Guard) {
	r.With(g.RequireOn(access.TelemetryRead, resource)).Get("/calls", h.calls)
	r.With(g.RequireOn(access.TelemetryRead, resource)).Get("/stats", h.stats)
	r.With(g.RequireOn(access.TelemetryRead, resource)).Get("/usage", h.usage)
	r.With(g.RequireOn(access.TelemetryRead, func(r *http.Request) access.Resource {
		on := resource(r)
		on.Function = "" // it is about all of them
		return on
	})).Get("/map", h.links)
	r.With(g.RequireScope(access.TelemetryRead)).Get("/traces/{trace}", h.trace)
	r.With(g.RequireScope(access.LogRead)).Get("/xray/{invocation}", h.xray)
}

func resource(r *http.Request) access.Resource {
	q := r.URL.Query()
	id, err := uuid.Parse(q.Get("project"))
	if err != nil {
		return access.Resource{}
	}
	return access.Resource{Project: id.String(), Environment: q.Get("environment"), Function: q.Get("function")}
}

func bad(w http.ResponseWriter, message string) {
	response.Fail(w, response.APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: message})
}

func missing(w http.ResponseWriter, message string) {
	response.Fail(w, response.APIError{Status: http.StatusNotFound, Code: "not_found", Message: message})
}

func broken(w http.ResponseWriter, err error) {
	log.Printf("telemetry: %v", err)
	response.Fail(w, response.APIError{Status: http.StatusBadGateway, Code: "history_unavailable", Message: "The history cannot be read now"})
}

// kept reports whether there is a history, and answers if not.
func (h *Handler) kept(w http.ResponseWriter) bool {
	if h.History == nil {
		response.Fail(w, response.APIError{Status: http.StatusServiceUnavailable, Code: "history_off", Message: "This platform keeps no history: an administrator has to set up ClickHouse"})
	}
	return h.History != nil
}

func filter(w http.ResponseWriter, r *http.Request) (history.Filter, bool) {
	q, now := r.URL.Query(), time.Now()
	f := history.Filter{Environment: q.Get("environment"), Function: q.Get("function"), Trace: q.Get("trace"), Limit: defaultCalls}
	id, err := uuid.Parse(q.Get("project"))
	if err != nil {
		bad(w, "project must be a project id")
		return f, false
	}
	f.Project = id.String()
	if s := q.Get("invocation"); s != "" {
		if id, err = uuid.Parse(s); err != nil {
			bad(w, "invocation must be the id of a call")
			return f, false
		}
		f.Invocation = id.String()
	}
	for name, t := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if s := q.Get(name); s != "" {
			if *t, err = history.When(s, now); err != nil {
				bad(w, name+" must be a time such as 2026-01-31T10:00:00Z, or how long ago, such as 2h")
				return f, false
			}
		}
	}
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			bad(w, "limit must be a positive number")
			return f, false
		}
		f.Limit = min(n, maxCalls)
	}
	return f, true
}

func (h *Handler) calls(w http.ResponseWriter, r *http.Request) {
	f, ok := filter(w, r)
	if !ok || !h.kept(w) {
		return
	}
	switch f.Outcome = r.URL.Query().Get("outcome"); f.Outcome {
	case "", "error", "refused", "cold":
	case "slow":
		set, err := h.Settings(r.Context(), f.Project)
		if err != nil {
			broken(w, err)
			return
		}
		f.Slow = set.Duration(settings.TelemetrySlow)
	default:
		bad(w, "outcome must be error, refused, slow or cold")
		return
	}
	calls, err := h.History.Calls(r.Context(), f)
	if err != nil {
		broken(w, err)
		return
	}
	response.OK(w, calls)
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	f, ok := filter(w, r)
	if !ok || !h.kept(w) {
		return
	}
	if f.Until.IsZero() {
		f.Until = time.Now().Add(time.Minute)
	}
	if f.Since.IsZero() {
		f.Since = f.Until.Add(-time.Hour)
	}
	f.Since = f.Since.Truncate(time.Minute)
	var step time.Duration
	if s := r.URL.Query().Get("step"); s != "" {
		var err error
		if step, err = time.ParseDuration(s); err != nil || step < time.Minute || step%time.Minute != 0 {
			bad(w, "step must be whole minutes, such as 5m")
			return
		}
		if f.Until.Sub(f.Since)/step > maxPoints {
			bad(w, "step is too short for this time")
			return
		}
	}
	stats, err := h.History.Stats(r.Context(), f, step)
	if err != nil {
		broken(w, err)
		return
	}
	response.OK(w, stats)
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) {
	f, ok := filter(w, r)
	if !ok || !h.kept(w) {
		return
	}
	rows, err := h.History.Usage(r.Context(), f)
	if err != nil {
		broken(w, err)
		return
	}
	response.OK(w, rows)
}

// may reports whether the caller may do a on what one call is about.
func may(r *http.Request, a access.Action, project, environment, function string) bool {
	return auth.From(r.Context()).May(a, access.Resource{Project: project, Environment: environment, Function: function}).Allowed
}

func (h *Handler) trace(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "trace")) // without dashes, or the invocation that began it
	if err != nil {
		bad(w, "a trace id has 32 hexadecimal digits")
		return
	}
	if !h.kept(w) {
		return
	}
	spans, err := h.History.Spans(r.Context(), strings.ReplaceAll(id.String(), "-", ""))
	if err != nil {
		broken(w, err)
		return
	}
	out := []telemetry.Span{}
	for _, s := range spans { // a trace can go through projects that are not the caller's
		if may(r, access.TelemetryRead, s.Project, s.Environment, s.Function) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		missing(w, "No such trace, or it was not kept")
		return
	}
	response.OK(w, out)
}

func (h *Handler) xray(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "invocation"))
	if err != nil {
		bad(w, "this is not the id of a call")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	allowed := func(x *telemetry.Report) bool {
		return may(r, access.LogRead, x.Project, x.Environment, x.Function)
	}
	report, err := h.Reports.Get(r.Context(), id.String())
	if errors.Is(err, xray.ErrNotFound) {
		if sec, nsec := id.Time().UnixTime(); id.Version() == 7 && time.Since(time.Unix(sec, nsec)).Abs() < writing {
			response.Write(w, http.StatusAccepted, response.Envelope{Error: &response.APIError{Code: "not_yet", Message: "This X-ray may still be being written: ask again in a moment"}})
			return
		}
	}
	if err != nil && !errors.Is(err, xray.ErrNotFound) {
		log.Printf("telemetry: reading an X-ray: %v", err)
		response.Fail(w, response.APIError{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "X-rays cannot be read now"})
		return
	}
	if err != nil || !allowed(report) { // the same answer: ids are not for guessing
		missing(w, "No such X-ray, or not any more")
		return
	}
	all, err := h.Reports.OfTrace(r.Context(), report.Trace)
	if err != nil {
		log.Printf("telemetry: reading the calls of an X-ray: %v", err)
	}
	xray.Tree(report, all, allowed)
	response.OK(w, report)
}
