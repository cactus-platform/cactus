package telemetry

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// Memory is an in-process Bus with a bounded history and bounded subscribers.
// A slow subscriber loses lines (counted in Dropped) instead of slowing down
// the functions that produce them.
type Memory struct {
	// History is how many lines are retained per project for replay (default 1000),
	// so that one project cannot push out the lines of another.
	History int
	// Projects is how many projects have a history (default 100). The one that was
	// silent for longest loses its own first.
	Projects int
	// Buffer is each subscriber's channel size (default 256).
	Buffer int
	Now    func() time.Time
	// Tap gets every line, with its number and time. It must not wait. Optional.
	Tap func(LogLine)

	mu      sync.Mutex
	seq     uint64
	rings   map[crn.CRN]*ring
	subs    map[*subscriber]struct{}
	dropped atomic.Uint64
}

type ring struct {
	lines []LogLine // a circle once it is full, whose oldest line is at next
	next  int
}

// each calls f with the retained lines of a project, or of all, oldest first.
// Callers hold mu.
func (m *Memory) each(project crn.CRN, f func(LogLine)) {
	if !project.IsZero() {
		if r := m.rings[project]; r != nil {
			r.each(f)
		}
		return
	}
	var all []LogLine
	for _, r := range m.rings {
		r.each(func(l LogLine) { all = append(all, l) })
	}
	slices.SortFunc(all, func(a, b LogLine) int { return cmp.Compare(a.Seq, b.Seq) })
	for _, l := range all {
		f(l)
	}
}

func (r *ring) each(f func(LogLine)) {
	for i := range r.lines {
		f(r.lines[(r.next+i)%len(r.lines)])
	}
}

func (r *ring) last() uint64 { return r.lines[(r.next+len(r.lines)-1)%len(r.lines)].Seq }

// retain adds l to the history of its project. Callers hold mu.
func (m *Memory) retain(l LogLine) {
	size, most := m.History, m.Projects
	if size == 0 {
		size = 1000
	}
	if most == 0 {
		most = 100
	}
	r := m.rings[l.Project]
	if r == nil {
		if len(m.rings) >= most {
			var quiet crn.CRN
			oldest := ^uint64(0)
			for p, r := range m.rings {
				if r.last() < oldest {
					quiet, oldest = p, r.last()
				}
			}
			delete(m.rings, quiet)
		}
		if m.rings == nil {
			m.rings = map[crn.CRN]*ring{}
		}
		r = &ring{}
		m.rings[l.Project] = r
	}
	if len(r.lines) < size {
		r.lines = append(r.lines, l)
		return
	}
	r.lines[r.next] = l
	r.next = (r.next + 1) % size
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
	m.retain(l)
	if m.Tap != nil {
		m.Tap(l)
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
	m.each(sub.Filter.Project, func(l LogLine) {
		if sub.Filter.Match(l) && (sub.After == 0 || l.Seq > sub.After) {
			replay = append(replay, l)
		}
	})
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
	m.each(f.Project, func(l LogLine) {
		if f.Match(l) {
			out = append(out, l)
		}
	})
	out = out[max(0, len(out)-n):]
	return out, nil
}
