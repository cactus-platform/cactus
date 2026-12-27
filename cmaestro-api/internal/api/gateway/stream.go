package gateway

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

// stream sends a reply while a function writes it.
type stream struct {
	w          http.ResponseWriter
	out        *http.ResponseController
	invocation string
	own        bool                 // the host is only for functions
	beat       func() time.Duration // how often to write when the function does not

	mu     sync.Mutex
	events bool   // an event stream: comments are allowed between events
	tail   []byte // the last bytes sent
	timer  *time.Timer
	over   bool
	leave  context.CancelFunc // ends the call when the client is gone
}

var keepAlive = []byte(": keep-alive\n\n")

// Open implements endpoint.Stream.
func (s *stream) Open(ctx context.Context, status int, header map[string][]string) error {
	if status < 200 || status > 599 {
		return errors.New("gateway: the function returned an invalid status")
	}
	h := s.w.Header()
	setHeader(h, header, s.own)
	s.events = strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "text/event-stream")
	if s.events && h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-cache")
	}
	h.Set("X-Accel-Buffering", "no") // some proxies wait for the whole reply otherwise
	h.Set("X-Cactus-Invocation-Id", s.invocation)
	if deadline, ok := ctx.Deadline(); ok { // a client that stops reading must not outlast the call
		_ = s.out.SetWriteDeadline(deadline.Add(time.Second))
	}
	s.w.WriteHeader(status)
	if err := s.out.Flush(); err != nil {
		return err
	}
	if s.events {
		beat := s.beat()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.timer = time.AfterFunc(beat, func() { s.keepAlive(beat) })
	}
	return nil
}

// Explain implements invoke.Explainer.
func (s *stream) Explain(o *telemetry.Observation) { explain(s.w.Header(), o) }

// Write implements endpoint.Stream.
func (s *stream) Write(part []byte, more bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Reset(s.beat())
	}
	if _, err := s.w.Write(part); err != nil {
		return err
	}
	s.tail = append(s.tail, part[max(0, len(part)-4):]...)
	s.tail = s.tail[max(0, len(s.tail)-4):]
	if more { // sent together with the next part
		return nil
	}
	return s.out.Flush()
}

func (s *stream) keepAlive(beat time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return
	}
	s.timer.Reset(beat)
	if len(s.tail) > 0 && !bytes.HasSuffix(s.tail, []byte("\n\n")) && !bytes.HasSuffix(s.tail, []byte("\r\n\r\n")) {
		return // in the middle of an event
	}
	_, err := s.w.Write(keepAlive)
	if err = errors.Join(err, s.out.Flush()); err != nil {
		s.leave()
	}
}

// close makes sure that nothing is written after the handler returns.
func (s *stream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over = true
	if s.timer != nil {
		s.timer.Stop()
	}
}
