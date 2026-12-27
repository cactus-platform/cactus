// Package trigger lists everything that can start a function: one table that the
// analyzers, the deploy checks and the serving side agree on. A kind that is not
// in it, or not supported yet, fails the deploy instead of being skipped.
package trigger

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cactus-platform/cactus/build/lookup"
)

// Names of the kinds that other packages refer to.
const (
	HTTP      = "http"
	WebSocket = "websocket"
	Cron      = "cron"
	Queue     = "queue"
	Webhook   = "webhook"
)

// Delivery is how an occurrence of a trigger reaches its function.
type Delivery string

const (
	Direct Delivery = "direct" // someone waits for the answer
	Queued Delivery = "queued" // it becomes a Run, which is tried until it is over
)

// Param is one parameter of a kind.
type Param struct {
	Name     string
	Required bool
	// Internal parameters are set by the analyzers, not written by users.
	Internal bool
}

// Kind is one way to start a function.
type Kind struct {
	Name     string
	Delivery Delivery
	Params   []Param // positional order, as the libraries take them
	// Supported kinds are acted on. The others are named, so that using one gives a
	// clear error.
	Supported bool
}

// Kinds is the table.
var Kinds = []Kind{
	{Name: HTTP, Delivery: Direct, Supported: true, Params: []Param{{Name: "method"}, {Name: "path"}, {Name: "request", Internal: true}}},
	{Name: WebSocket, Delivery: Direct, Supported: true, Params: []Param{{Name: "path"}}},
	{Name: Cron, Delivery: Queued, Supported: true, Params: []Param{{Name: "schedule", Required: true}, {Name: "timezone"}}},
	{Name: Queue, Delivery: Queued, Supported: true, Params: []Param{{Name: "name", Required: true}}},
	{Name: Webhook, Delivery: Queued, Supported: true, Params: []Param{{Name: "provider", Required: true}, {Name: "secret", Required: true}, {Name: "path"}}},
	{Name: "graphql", Delivery: Direct, Params: []Param{{Name: "query"}, {Name: "mutation"}}},
	{Name: "cli", Delivery: Direct, Params: []Param{{Name: "command", Required: true}}},
	{Name: "grpc", Delivery: Direct, Params: []Param{{Name: "method", Required: true}}},
	{Name: "kafka", Delivery: Queued, Params: []Param{{Name: "topic", Required: true}}},
}

// Find returns the kind of a name.
func Find(name string) (Kind, bool) {
	i := slices.IndexFunc(Kinds, func(k Kind) bool { return k.Name == name })
	if i < 0 {
		return Kind{}, false
	}
	return Kinds[i], true
}

// Codes of the diagnostics of Check.
const (
	CodeUnknown     = "TRG101" // no such kind
	CodeUnsupported = "TRG102" // a kind that Cactus cannot serve yet
	CodeParams      = "TRG103" // wrong parameters
	CodeNoEffect    = "TRG104" // an option that does nothing here
	CodeSchedule    = "TRG105" // a schedule that cannot be read
	CodeRequestOnly = "TRG106" // auth, middlewares or arguments that only a request has
	CodeScheduler   = "TRG107" // nothing would start it: there is no scheduler
	CodeQueue       = "TRG108" // two functions of one queue
	CodeDestination = "TRG109" // a destination that does not exist
	CodeSecret      = "TRG110" // a webhook whose secret no environment has
)

// Check reports what is wrong with the triggers of a function. A function must
// never look deployed when something it declares will not happen.
func Check(s lookup.Spec) []lookup.Diagnostic {
	var out []lookup.Diagnostic
	report := func(code, format string, args ...any) {
		out = append(out, lookup.Diagnostic{
			Severity: lookup.SeverityError, Code: code, File: s.File, Line: s.Line, Message: s.Name + ": " + fmt.Sprintf(format, args...),
		})
	}
	for _, b := range s.Entries {
		kind, known := Find(b.Kind)
		switch {
		case !known:
			report(CodeUnknown, "there is no trigger %q", b.Kind)
		case !kind.Supported:
			report(CodeUnsupported, "%s triggers are not supported yet, so this one would never start the function", b.Kind)
		default:
			for _, problem := range kind.check(b.Params) {
				report(CodeParams, "%s: %s", b.Kind, problem)
			}
		}
	}
	return append(out, checkRuns(s)...)
}

// check returns what is wrong with the parameters of a trigger.
func (k Kind) check(params map[string]string) []string {
	var out []string
	for _, p := range k.Params {
		if p.Required && strings.TrimSpace(params[p.Name]) == "" {
			out = append(out, p.Name+" is missing")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !slices.ContainsFunc(k.Params, func(p Param) bool { return p.Name == name }) {
			out = append(out, fmt.Sprintf("unknown parameter %q", name))
		}
	}
	return out
}
