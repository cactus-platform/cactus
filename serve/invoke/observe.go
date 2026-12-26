package invoke

import (
	"context"
	"sync"

	"github.com/cactus-platform/cactus/access"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/settings"
)

// observations are used again, so that measuring a call allocates nothing.
var observations = sync.Pool{New: func() any { return new(telemetry.Observation) }}

// observed serves a call and reports what it measured.
func (i *Invoker) observed(ctx context.Context, req Request) (Response, error) {
	o := observations.Get().(*telemetry.Observation)
	defer observations.Put(o)
	o.Begin()
	o.Invocation, o.Connection, o.Project, o.Environment = req.Event.ID, req.Connection, req.Project, req.Alias
	o.Parent, o.Trace = req.Caller.Invocation, req.trace()
	o.Caller = kindOf(req.Caller.Subject)
	o.BytesIn = len(req.Event.Payload)
	if h := req.Event.HTTP; h != nil && len(h.Body) > 0 {
		o.BytesIn = len(h.Body)
	}

	resp, err := i.serve(ctx, req, o)

	o.End()
	o.Status, o.BytesOut = resp.Result.Status, size(resp.Result)
	if resp.Cached != nil {
		o.BytesOut = len(resp.Cached.Reply.Body)
	}
	if err != nil {
		o.Status = 500
	}
	if o.Status == 0 {
		o.Status = 200
	}
	if e := resp.Result.Error; e != nil {
		o.ErrorCode = e.Code
	}
	if o.Release.IsZero() { // no such environment: anyone can ask for those
		return resp, err
	}
	if i.Observe != nil {
		i.Observe(o)
	}
	if o.Debug && req.Event.Debug && o.ErrorCode != "route_not_found" {
		seen := *o
		resp.Seen = &seen
	}
	return resp, err
}

// trace is the trace a call belongs to, empty when it begins one.
func (r *Request) trace() string {
	if r.Caller.Trace != "" || r.Caller.Invocation == "" {
		return r.Caller.Trace
	}
	return telemetry.TraceOf(r.Caller.Invocation)
}

func kindOf(s access.Subject) string {
	switch {
	case s.Function != nil && s.Person != nil:
		return "function for a person"
	case s.Function != nil:
		return "function"
	case s.Person != nil:
		return "person"
	}
	return "unknown"
}

// SwitchesOf reads what may be kept about the calls of a project.
func SwitchesOf(set settings.Set) telemetry.Switches {
	return telemetry.Switches{
		Calls: set.Duration(settings.TelemetryCallsKeep), Logs: set.Duration(settings.TelemetryLogsKeep),
		Sample: set.Int(settings.TelemetryTracesSample), Debug: set.Duration(settings.TelemetryDebugKeep),
		Slow: set.Duration(settings.TelemetrySlow),
	}
}

// mayDebug decides whether a call gets an X-ray. A call made by a debug call gets
// one as well, where the project it reaches allows it: whoever reads the X-ray has
// to have the right to.
func (i *Invoker) mayDebug(req Request, alias catalog.Alias, release catalog.Release, o *telemetry.Observation) bool {
	if i.Restricted == nil || i.Restricted(alias, release) {
		return false
	}
	set, err := req.Settings()
	if err != nil || set.Duration(settings.TelemetryDebugKeep) == 0 {
		return false
	}
	o.Switches, o.Known = SwitchesOf(set), true
	if !req.Event.Debug {
		return true
	}
	on := access.Resource{Project: req.Project.ID.String(), Environment: req.Alias, Function: o.Function}
	return access.Allow(req.Caller.Subject, access.LogRead, on).Allowed
}
