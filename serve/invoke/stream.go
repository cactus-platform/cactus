package invoke

import (
	"context"
	"errors"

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
}

func (s *openStream) Open(ctx context.Context, status int, header map[string][]string) error {
	if !s.invoker.hold(&s.invoker.streams, s.key, s.max) {
		return errTooManyStreams
	}
	s.counted = true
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
