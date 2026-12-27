// Package endpoint defines how work enters and leaves the platform: the
// normalized Event every entry point produces, the Result every exit receives,
// and the HTTP route table.
package endpoint

import (
	"context"
	"encoding/json"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

// Entry kinds.
const (
	EntryHTTP    = "http"
	EntryGraphQL = "graphql"
	EntryCLI     = "cli"
	EntryKafka   = "kafka"
	EntryCron    = "cron"
	EntryWebhook = "webhook"
	EntryQueue   = "queue"
	EntryGRPC    = "grpc"
	// EntryFunction is a Run that names its function: a destination, or one that
	// someone started by hand.
	EntryFunction = "function"
	// EntryStep is a Run that a workflow asked for.
	EntryStep = "step"
)

// Event is the normalized invocation input, whatever the entry point was.
type Event struct {
	ID       string            `json:"id"`
	Entry    string            `json:"entry"`
	Alias    string            `json:"alias"`
	Payload  json.RawMessage   `json:"payload,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Params   map[string]string `json:"params,omitempty"` // path parameters
	Identity string            `json:"identity,omitempty"`
	TraceID  string            `json:"trace_id,omitempty"`
	Debug    bool              `json:"debug,omitempty"`
	// MaxResponse limits a reply that is not streamed, in bytes. Zero leaves it to
	// the shim.
	MaxResponse int `json:"max_response,omitempty"`
	// Run is set when the call is an attempt at a Run.
	Run *Run `json:"run,omitempty"`
	// Workflow is set when the function is a workflow: what became of its steps.
	Workflow *Replay `json:"workflow,omitempty"`
	// HTTP describes the request of an HTTP entry.
	HTTP *HTTPRequest `json:"http,omitempty"`
	// Stream, when set, receives a reply that the function sends in parts. Without
	// one, the shim collects the parts.
	Stream Stream `json:"-"`
	// Socket, when set, is the connection that the call serves.
	Socket Socket `json:"-"`
	// Seen, when set, takes the measurements of the call. Only the goroutine that
	// runs the call writes to it.
	Seen *telemetry.Observation `json:"-"`
}

// Run is what a function may know about the Run it works for.
type Run struct {
	ID          string `json:"id"`      // the same for every attempt
	Attempt     int    `json:"attempt"` // from 1
	Queue       string `json:"queue,omitempty"`
	ScheduledAt string `json:"scheduled_at,omitempty"` // RFC 3339
}

// Replay is what a function with steps gets every time it runs, in the order they began.
type Replay struct {
	Steps []PastStep `json:"steps"`
}

// PastStep is a step that the function asked for before.
type PastStep struct {
	Name   string          `json:"name"`
	Kind   string          `json:"kind"`             // call, wait or sleep
	Target string          `json:"target,omitempty"` // the function or the event
	State  string          `json:"state"`            // running, succeeded or failed
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// NewStep is one that the function asks for now.
type NewStep struct {
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Target  string          `json:"target,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	Retries *int            `json:"retries,omitempty"` // those that the function says when nil
	Timeout float64         `json:"timeout,omitempty"` // seconds
}

// Stream receives a reply while a function writes it. An error ends the call.
type Stream interface {
	// Open comes first and once. ctx is the one of the call.
	Open(ctx context.Context, status int, header map[string][]string) error
	// Write sends a part; more says that another one is waiting already.
	Write(part []byte, more bool) error
}

// Binding parameters and methods of HTTP entries.
const (
	MethodAny    = "ANY"     // matches every method
	ParamRequest = "request" // set to RequestRaw by analyzers
	RequestRaw   = "raw"     // the function takes the HTTP request itself
)

// HTTPRequest is the request line of an HTTP invocation. Header and Body are
// only set for functions that take the raw request.
type HTTPRequest struct {
	Method string              `json:"method"`
	Path   string              `json:"path"` // below the function's route prefix
	Query  string              `json:"query,omitempty"`
	Raw    bool                `json:"raw,omitempty"`
	Header map[string][]string `json:"header,omitempty"`
	Body   []byte              `json:"body,omitempty"`
}

// HTTPResponse is a response whose headers and body the function chose.
type HTTPResponse struct {
	Header map[string][]string `json:"header,omitempty"`
	Body   []byte              `json:"body,omitempty"`
}

// Error describes a failed invocation. Details (stack) only appear in debug mode.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
}

// Result is what exit points receive.
type Result struct {
	ID      string          `json:"id"`
	Status  int             `json:"status"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	// HTTP, when set, is written to the client instead of Payload.
	HTTP *HTTPResponse `json:"http,omitempty"`
	// Session, Data and Close only come from WebSocket functions: the session when
	// the call changed it, a binary message instead of Payload, and the wish to end
	// the connection.
	Session json.RawMessage `json:"session,omitempty"`
	Data    *[]byte         `json:"data,omitempty"`
	Close   *Close          `json:"close,omitempty"`
	// Suspended says that a workflow stopped until one of its steps is done. Steps are
	// those that it asks for now.
	Suspended bool      `json:"suspended,omitempty"`
	Steps     []NewStep `json:"steps,omitempty"`
	// Final says that the error comes again whenever the function is tried again.
	Final bool `json:"final,omitempty"`
	// Streamed says that the reply, or its beginning, went to Event.Stream.
	Streamed bool `json:"-"`
}

// OK reports whether the invocation succeeded.
func (r Result) OK() bool { return r.Error == nil && r.Status < 400 }
