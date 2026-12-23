package telemetry

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Memory is an in-process Bus with a bounded history and bounded subscribers.
// A slow subscriber loses lines (counted in Dropped) instead of slowing down
// the functions that produce them.
type Memory struct {
	// History is how many lines are retained for replay (default 1000).
	History int
	// Buffer is each subscriber's channel size (default 256).
	Buffer int
	Now    func() time.Time

	mu      sync.Mutex
	seq     uint64
	ring    []LogLine
	subs    map[*subscriber]struct{}
	dropped atomic.Uint64
}

type subscriber struct {
	filter Filter
	ch     chan LogLine
}

// Publish implements Bus.
func (m *Memory) Publish(l LogLine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	l.Seq = m.seq
	if l.Time.IsZero() {
		if m.Now != nil {
			l.Time = m.Now()
		} else {
			l.Time = time.Now()
		}
	}
	hist := m.History
	if hist == 0 {
		hist = 1000
	}
	m.ring = append(m.ring, l)
	if len(m.ring) > hist {
		m.ring = append([]LogLine(nil), m.ring[len(m.ring)-hist:]...)
	}
	for s := range m.subs {
		if !s.filter.Match(l) {
			continue
		}
		select {
		case s.ch <- l:
		default:
			m.dropped.Add(1)
		}
	}
}

// Dropped is how many lines slow subscribers have missed.
func (m *Memory) Dropped() uint64 { return m.dropped.Load() }

// Subscribe implements Bus. History replay and live registration happen under
// one lock, so no line is missed or repeated in between.
func (m *Memory) Subscribe(ctx context.Context, sub Subscription) <-chan LogLine {
	buf := m.Buffer
	if buf == 0 {
		buf = 256
	}
	s := &subscriber{filter: sub.Filter, ch: make(chan LogLine, buf)}

	m.mu.Lock()
	var replay []LogLine
	for _, l := range m.ring {
		if !sub.Filter.Match(l) {
			continue
		}
		if sub.After > 0 && l.Seq <= sub.After {
			continue
		}
		replay = append(replay, l)
	}
	if sub.After == 0 && sub.Backlog >= 0 && len(replay) > sub.Backlog {
		replay = replay[len(replay)-sub.Backlog:]
	}
	if len(replay) > buf { // the channel must hold the replay; keep the newest
		m.dropped.Add(uint64(len(replay) - buf))
		replay = replay[len(replay)-buf:]
	}
	for _, l := range replay {
		s.ch <- l
	}
	if m.subs == nil {
		m.subs = map[*subscriber]struct{}{}
	}
	m.subs[s] = struct{}{}
	m.mu.Unlock()

	go func() {
		<-ctx.Done()
		m.mu.Lock()
		delete(m.subs, s)
		m.mu.Unlock()
		close(s.ch)
	}()
	return s.ch
}

// Recent implements Bus.
func (m *Memory) Recent(_ context.Context, f Filter, n int) ([]LogLine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []LogLine{}
	for i := len(m.ring) - 1; i >= 0 && len(out) < n; i-- {
		if f.Match(m.ring[i]) {
			out = append(out, m.ring[i])
		}
	}
	slices.Reverse(out)
	return out, nil
}
