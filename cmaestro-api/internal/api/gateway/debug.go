package gateway

import (
	"net/http"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

// XrayPath is where the X-ray of a debug call is, followed by its invocation.
const XrayPath = "/api/v1/telemetry/xray/"

// explain adds what a debug call tells its caller. Functions cannot set headers
// that begin with X-Cactus-, so what these say comes from Cactus.
func explain(h http.Header, o *telemetry.Observation) {
	set := func(name, value string) {
		if value != "" {
			h.Set("X-Cactus-"+name, value)
		}
	}
	trace := o.Trace
	if trace == "" {
		trace = telemetry.TraceOf(o.Invocation)
	}
	set("Function", o.Function)
	set("Environment", o.Environment)
	if !o.Version.IsZero() {
		set("Version", o.Version.ID.String())
	}
	set("Release", o.Release.ID.String())
	set("Start", o.Start)
	set("Error-Code", o.ErrorCode)
	if !o.Reached {
		set("Failed-Stage", o.Failed.String())
	}
	set("Trace-Id", trace)
	set("Xray", XrayPath+o.Invocation)
	if t := o.ServerTiming(); t != "" {
		h.Add("Server-Timing", t)
	}
	h.Set("Cache-Control", "no-store")
}
