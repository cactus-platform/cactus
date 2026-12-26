package invoke

import (
	"context"
	"errors"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

var errTooManyStreams = errors.New("invoke: too many open streams")

// openStream limits how many streams of a function are open at the same time:
// each one holds an instance for as long as its client listens.
type openStream struct {
	endpoint.Stream
	invoker *Invoker
	key     string
	max     int
	counted bool
	seen    *telemetry.Observation
}

// Explainer is implemented by streams that can tell the client of a debug call
// what is known when the reply begins.
type Explainer interface {
	Explain(*telemetry.Observation)
}

func (s *openStream) Open(ctx context.Context, status int, header map[string][]string) error {
	if !s.invoker.hold(&s.invoker.streams, s.key, s.max) {
		return errTooManyStreams
	}
	s.counted = true
	if s.seen != nil && s.seen.Debug {
		if e, ok := s.Stream.(Explainer); ok {
			e.Explain(s.seen)
		}
	}
	return s.Stream.Open(ctx, status, header)
}

func (s *openStream) done() {
	if s.counted {
		s.invoker.letGo(s.invoker.streams, s.key)
	}
}

// hold counts one more of key in held, unless there are max already.
func (i *Invoker) hold(held *map[string]int, key string, max int) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if (*held)[key] >= max {
		return false
	}
	if *held == nil {
		*held = map[string]int{}
	}
	(*held)[key]++
	return true
}

func (i *Invoker) letGo(held map[string]int, key string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if held[key]--; held[key] <= 0 {
		delete(held, key)
	}
}

// SocketRoute is the function behind the path of a WebSocket.
type SocketRoute struct {
	Function string
	Stateful bool
}

// SocketRoute finds the WebSocket function that the caller of req may connect to.
// Without one the request is an ordinary one, whose answer says why.
func (i *Invoker) SocketRoute(ctx context.Context, req Request) (SocketRoute, bool) {
	alias, release, err := i.Aliases.Lookup(ctx, req.Project, req.Alias)
	if err != nil {
		return SocketRoute{}, false
	}
	table, err := i.table(ctx, release)
	if err != nil {
		return SocketRoute{}, false
	}
	m := table.Match(endpoint.MethodWebSocket, req.Path)
	if m.Route == nil {
		return SocketRoute{}, false
	}
	if d, err := i.decide(ctx, req, alias, m.Route.Target); err != nil || !d.Allowed {
		return SocketRoute{}, false
	}
	return SocketRoute{Function: m.Route.Target.Spec.Name, Stateful: m.Route.Target.Spec.Stateful}, true
}
