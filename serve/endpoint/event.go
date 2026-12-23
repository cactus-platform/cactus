// Package endpoint defines how work enters and leaves the platform: the
// normalized Event every entry point produces, the Result every exit receives,
// and the HTTP route table.
package endpoint

import "encoding/json"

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
	// HTTP describes the request of an HTTP entry.
	HTTP *HTTPRequest `json:"http,omitempty"`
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
}

// OK reports whether the invocation succeeded.
func (r Result) OK() bool { return r.Error == nil && r.Status < 400 }
