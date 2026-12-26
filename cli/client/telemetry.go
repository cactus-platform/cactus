package client

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"
)

// Call is one past call of a function. Times are in microseconds.
type Call struct {
	Invocation  string    `json:"invocation"`
	Trace       string    `json:"trace"`
	Parent      string    `json:"parent"`
	Time        time.Time `json:"time"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Version     string    `json:"version"`
	Release     string    `json:"release"`
	Method      string    `json:"method"`
	Route       string    `json:"route"`
	Start       string    `json:"start"`  // cold, warm or cache
	Why         string    `json:"why"`    // the reason of a cold start
	Failed      string    `json:"failed"` // the stage that refused it
	Status      int       `json:"status"`
	ErrorCode   string    `json:"error_code"`
	Exit        string    `json:"exit"` // how the instance ended, if it did
	Total       int64     `json:"total_us"`
	Handler     int64     `json:"handler_us"`
	BytesIn     int64     `json:"bytes_in"`
	BytesOut    int64     `json:"bytes_out"`
	CPU         int64     `json:"cpu_us"`
	Memory      int64     `json:"memory"`
}

// Xray is everything about a debug call.
type Xray struct {
	Call
	Decision string `json:"decision"` // why it was allowed or not
	Age      int64  `json:"instance_age_us"`
	Steps    []struct {
		Stage string `json:"stage"`
		Part  bool   `json:"part"` // of the start of an instance
		At    int64  `json:"at_us"`
		Took  int64  `json:"took_us"`
	} `json:"steps"`
	Error string          `json:"error"`
	Stack string          `json:"stack"`
	Logs  []LogLine       `json:"logs"`
	Code  json.RawMessage `json:"code"`
	Calls []*Xray         `json:"calls"` // that the function made
}

// Span is one step of a trace.
type Span struct {
	Trace       string    `json:"trace"`
	ID          string    `json:"span"`
	Parent      string    `json:"parent"`
	Invocation  string    `json:"invocation"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Name        string    `json:"name"`
	Time        time.Time `json:"time"`
	Took        int64     `json:"took_us"`
	Error       string    `json:"error"`
}

// Stat sums up the calls of a function. Time is set in a series.
type Stat struct {
	Time        *time.Time `json:"time"`
	Environment string     `json:"environment"`
	Function    string     `json:"function"`
	Calls       uint64     `json:"calls"`
	Errors      uint64     `json:"errors"`
	Refused     uint64     `json:"refused"`
	Cold        uint64     `json:"cold"`
	Cached      uint64     `json:"cached"`
	P50         float64    `json:"p50_us"`
	P95         float64    `json:"p95_us"`
	P99         float64    `json:"p99_us"`
}

// Usage is what an instance used at a time.
type Usage struct {
	Time        time.Time `json:"time"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Instance    string    `json:"instance"`
	CPU         float64   `json:"cpu_percent"` // of one core
	Memory      int64     `json:"memory"`
}

// Past selects what happened. Since and Until are times (RFC 3339), or how long
// ago, such as "2h".
type Past struct {
	Project, Environment, Function string
	Invocation, Trace              string
	Outcome                        string // of calls: error, refused, slow or cold
	Contains, Level                string // of log lines
	Since, Until                   string
	Step                           string // of a series, such as "5m"
	Limit                          int
}

func (p Past) query() string {
	q := url.Values{}
	for k, v := range map[string]string{"project": p.Project, "environment": p.Environment, "function": p.Function, "invocation": p.Invocation, "trace": p.Trace,
		"outcome": p.Outcome, "contains": p.Contains, "level": p.Level, "since": p.Since, "until": p.Until, "step": p.Step} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return "?" + q.Encode()
}

// Calls lists past calls, newest first.
func (c *Client) Calls(ctx context.Context, p Past) (out []Call, err error) {
	return out, c.Do(ctx, "GET", "/telemetry/calls"+p.query(), nil, &out)
}

// Stats sums up calls per function.
func (c *Client) Stats(ctx context.Context, p Past) (out []Stat, err error) {
	return out, c.Do(ctx, "GET", "/telemetry/stats"+p.query(), nil, &out)
}

// Usage lists the CPU and memory of instances, newest first.
func (c *Client) Usage(ctx context.Context, p Past) (out []Usage, err error) {
	return out, c.Do(ctx, "GET", "/telemetry/usage"+p.query(), nil, &out)
}

// Lines lists past log lines, oldest first.
func (c *Client) Lines(ctx context.Context, p Past) (out []LogLine, err error) {
	return out, c.Do(ctx, "GET", "/logs/lines"+p.query(), nil, &out)
}

// Trace returns the spans of a trace that the caller may see. An invocation id
// finds the trace that began with it.
func (c *Client) Trace(ctx context.Context, id string) (out []Span, err error) {
	return out, c.Do(ctx, "GET", "/telemetry/traces/"+url.PathEscape(id), nil, &out)
}

// Xray returns everything about a debug call. It is written after the reply, so
// this asks again until it is there.
func (c *Client) Xray(ctx context.Context, invocation string) (*Xray, error) {
	for {
		out := &Xray{}
		if err := c.Do(ctx, "GET", "/telemetry/xray/"+url.PathEscape(invocation), nil, out); err != nil {
			return nil, err
		}
		if out.Invocation != "" {
			return out, nil
		}
		select { // it is being written; after some seconds the API says that there is none
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
