// Package runs is the API's side of queued work. The scheduler decides when a Run
// begins, and keeps it; this package tells it what there is to start, executes a Run
// when it asks, and creates Runs for functions and people.
package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// MaxData is the largest input or result of a Run.
const MaxData = 1 << 20

// Destination is where the result of a Run goes.
type Destination struct {
	Queue    string `json:"queue,omitempty"`
	Function string `json:"function,omitempty"`
}

// Policy is what a function declares about its Runs.
type Policy struct {
	Retries   int           `json:"retries"`
	OnSuccess []Destination `json:"on_success,omitempty"`
	OnError   []Destination `json:"on_error,omitempty"`
}

// Run is a Run as the scheduler keeps it.
type Run struct {
	ID          uuid.UUID       `json:"id"`
	Project     uuid.UUID       `json:"project"`
	Environment string          `json:"environment"`
	Kind        string          `json:"kind"`
	Function    string          `json:"function,omitempty"`
	Queue       string          `json:"queue,omitempty"`
	ScheduledAt *time.Time      `json:"scheduled_at,omitempty"`
	State       string          `json:"state"`
	Input       json.RawMessage `json:"input,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
	Error       string          `json:"error,omitempty"`
	Creator     string          `json:"creator,omitempty"`
	Parent      *uuid.UUID      `json:"parent,omitempty"`
	Root        uuid.UUID       `json:"root"`
	Depth       int             `json:"depth"`
	Attempts    int             `json:"attempts"`
	DueAt       time.Time       `json:"due_at"`
	Canceling   bool            `json:"canceling,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	FinishedAt  *time.Time      `json:"finished_at,omitempty"`
	// History has the attempts, the newest first. Only Get returns it.
	History []Attempt `json:"history,omitempty"`
	// Workflow is the Run that this one is a step of, and Step its name there.
	Workflow *uuid.UUID `json:"workflow,omitempty"`
	Step     string     `json:"step,omitempty"`
	// Steps are those of a workflow, in the order they began. Only Get returns them.
	Steps []Step `json:"steps,omitempty"`
}

// Step is one call or wait of a workflow, as far as it got.
type Step struct {
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`  // call, wait or sleep
	State      string          `json:"state"` // running, succeeded, failed, skipped or canceled
	Function   string          `json:"function,omitempty"`
	Event      string          `json:"event,omitempty"`
	Run        *uuid.UUID      `json:"run,omitempty"` // of a call: its attempts
	Result     json.RawMessage `json:"result,omitempty"`
	ErrorCode  string          `json:"error_code,omitempty"`
	Error      string          `json:"error,omitempty"`
	Until      *time.Time      `json:"until,omitempty"` // when a wait ends
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}

// Attempt is one try at a Run.
type Attempt struct {
	Number     int        `json:"number"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	Status     int        `json:"status,omitempty"`
	ErrorCode  string     `json:"error_code,omitempty"`
	Error      string     `json:"error,omitempty"`
	Invocation string     `json:"invocation,omitempty"`
}

// New is a Run to create.
type New struct {
	ID          uuid.UUID       `json:"id"`
	Project     uuid.UUID       `json:"project"`
	Environment string          `json:"environment"`
	Kind        string          `json:"kind,omitempty"` // webhook, or what the others say
	Function    string          `json:"function,omitempty"`
	Queue       string          `json:"queue,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"`
	Policy      Policy          `json:"policy"`
	Creator     string          `json:"creator,omitempty"`
	Root        uuid.UUID       `json:"root"`
	Depth       int             `json:"depth"`
	Since       time.Time       `json:"since"`
	DueAt       time.Time       `json:"due_at"`
	MaxTotal    int             `json:"max_total"`
}

// Query selects Runs.
type Query struct {
	Environment, Function, State, Before string
	Limit                                int
}

// Error is an answer of the scheduler that says no.
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return "scheduler: " + e.Code + ": " + e.Message }

// ErrUnavailable means that there is no scheduler, or that it does not answer.
var ErrUnavailable = errors.New("runs: the scheduler is not available")

// Scheduler talks to the scheduler. The zero value is a platform without one.
type Scheduler struct {
	URL, Token string
	HTTP       *http.Client
}

// Installed reports whether there is one, also while it does not answer.
func (s Scheduler) Installed() bool { return s.URL != "" }

// timeout is enough for anything that the scheduler does for us.
const timeout = 10 * time.Second

func (s Scheduler) send(ctx context.Context, method, path string, in, out any) error {
	if !s.Installed() {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	h := s.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	res, err := h.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return nil
	}
	text, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var answer struct {
		Error struct{ Code, Message string }
	}
	if json.Unmarshal(text, &answer) != nil || answer.Error.Code == "" || res.StatusCode == http.StatusUnauthorized || res.StatusCode >= 500 {
		return fmt.Errorf("%w: status %d: %s", ErrUnavailable, res.StatusCode, text)
	}
	return &Error{res.StatusCode, answer.Error.Code, answer.Error.Message}
}

// Create adds a Run. Doing it again with the same id changes nothing.
func (s Scheduler) Create(ctx context.Context, r New) error {
	var out struct{}
	err := s.send(ctx, http.MethodPost, "/v1/runs", r, &out)
	if errors.Is(err, ErrUnavailable) && s.Installed() && ctx.Err() == nil {
		err = s.send(ctx, http.MethodPost, "/v1/runs", r, &out) // it may be restarting
	}
	return err
}

func of(project uuid.UUID) string { return "/v1/projects/" + project.String() }

// List returns Runs of a project, the newest first, without their data.
func (s Scheduler) List(ctx context.Context, project uuid.UUID, q Query) ([]Run, error) {
	v := url.Values{}
	for name, value := range map[string]string{"environment": q.Environment, "function": q.Function, "state": q.State, "before": q.Before} {
		if value != "" {
			v.Set(name, value)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	var out struct{ Runs []Run }
	err := s.send(ctx, http.MethodGet, of(project)+"/runs?"+v.Encode(), nil, &out)
	return out.Runs, err
}

// Get returns a Run with its data and its attempts.
func (s Scheduler) Get(ctx context.Context, project, id uuid.UUID) (Run, error) {
	var out Run
	err := s.send(ctx, http.MethodGet, of(project)+"/runs/"+id.String(), nil, &out)
	return out, err
}

// Cancel ends a Run.
func (s Scheduler) Cancel(ctx context.Context, project, id uuid.UUID) error {
	var out struct{}
	return s.send(ctx, http.MethodPost, of(project)+"/runs/"+id.String()+"/cancel", nil, &out)
}

// Restart begins a Run that is over again, and returns the id of the new one.
func (s Scheduler) Restart(ctx context.Context, project, id uuid.UUID) (uuid.UUID, error) {
	var out struct{ ID uuid.UUID }
	err := s.send(ctx, http.MethodPost, of(project)+"/runs/"+id.String()+"/restart", nil, &out)
	return out.ID, err
}

// Send gives an event to the Run of a workflow.
func (s Scheduler) Send(ctx context.Context, project, id uuid.UUID, event string, data json.RawMessage) error {
	var out struct{}
	return s.send(ctx, http.MethodPost, of(project)+"/runs/"+id.String()+"/events", map[string]any{"name": event, "data": data}, &out)
}

// Forget removes the Runs and schedules of a project.
func (s Scheduler) Forget(ctx context.Context, project string) error {
	if !s.Installed() {
		return nil
	}
	id, err := uuid.Parse(project)
	if err != nil {
		return err
	}
	var out struct{}
	return s.send(ctx, http.MethodDelete, of(id), nil, &out)
}

// Ping checks that the scheduler and its database answer.
func (s Scheduler) Ping(ctx context.Context) error {
	var out struct{}
	return s.send(ctx, http.MethodGet, "/healthz", nil, &out)
}
