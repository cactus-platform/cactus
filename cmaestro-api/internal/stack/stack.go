// Package stack tells which of the services that Cactus runs on work.
package stack

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// State is whether a service works.
type State string

const (
	OK   State = "ok"
	Down State = "down"
	Off  State = "not_set_up" // not an error: it is optional
)

const (
	defaultTimeout = 2 * time.Second
	defaultKeep    = 5 * time.Second
)

// Check looks at one service.
type Check struct {
	Name string
	// Needed is what does not work without it.
	Needed string
	// Probe fails when the service does not work. Nil means that there is none.
	Probe func(ctx context.Context) error
}

// Service is the result of a Check. It has no address and no error text: those
// can name hosts and accounts, and go to the log of the server.
type Service struct {
	Name   string  `json:"name"`
	State  State   `json:"state"`
	TookMS float64 `json:"took_ms"`
	Needed string  `json:"needed_for"`
}

// Report is the state of all services at one time.
type Report struct {
	Version  string    `json:"version,omitempty"` // of this API
	Checked  time.Time `json:"checked_at"`
	Services []Service `json:"services"`
}

// Stack checks services, and keeps the result for a moment: many people may look
// at the same time.
type Stack struct {
	Version string
	Checks  []Check
	Timeout time.Duration // of one check, 2 seconds by default
	Keep    time.Duration // 5 seconds by default

	mu   sync.Mutex
	last Report
	down map[string]bool
}

// Read returns the state of every service, in the order of Checks.
func (s *Stack) Read(ctx context.Context) Report {
	timeout, keep := s.Timeout, s.Keep
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if keep == 0 {
		keep = defaultKeep
	}
	s.mu.Lock() // whoever comes during the checks gets their result
	defer s.mu.Unlock()
	if !s.last.Checked.IsZero() && time.Since(s.last.Checked) < keep {
		return s.last
	}
	// The result is for others too: it must not depend on this caller staying.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	out := make([]Service, len(s.Checks))
	errs := make([]error, len(s.Checks))
	var wait sync.WaitGroup
	for i, c := range s.Checks {
		out[i] = Service{Name: c.Name, State: Off, Needed: c.Needed}
		if c.Probe == nil {
			continue
		}
		wait.Go(func() {
			start := time.Now()
			out[i].State = OK
			if errs[i] = probe(ctx, c.Probe); errs[i] != nil {
				out[i].State = Down
			}
			out[i].TookMS = float64(time.Since(start).Microseconds()) / 1000
		})
	}
	wait.Wait()

	down := map[string]bool{}
	for i, c := range s.Checks {
		if errs[i] != nil {
			down[c.Name] = true
			if !s.down[c.Name] { // once, not every few seconds
				log.Printf("stack: %s does not work: %v", c.Name, errs[i])
			}
		} else if s.down[c.Name] {
			log.Printf("stack: %s works again", c.Name)
		}
	}
	s.down = down
	s.last = Report{Version: s.Version, Checked: time.Now().UTC(), Services: out}
	return s.last
}

// probe stops waiting at the end of ctx even if f does not know about it.
func probe(ctx context.Context, f func(context.Context) error) error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("panic: %v", p)
			}
		}()
		done <- f(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.New("no answer in time")
	}
}
