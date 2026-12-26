// Package xray keeps the reports of debug calls for a short time. They may be
// lost, so they are in the store, or in memory without one.
package xray

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/redis/go-redis/v9"
)

// ErrNotFound means that there is no report, or not any more.
var ErrNotFound = errors.New("xray: no such report")

// Reports keeps X-rays.
type Reports interface {
	Save(ctx context.Context, r *telemetry.Report, keep time.Duration) error
	Get(ctx context.Context, invocation string) (*telemetry.Report, error)
	// OfTrace returns the reports of a trace, in no order.
	OfTrace(ctx context.Context, trace string) ([]*telemetry.Report, error)
}

const (
	// largest is the size of a report: the store is shared with sessions and
	// cached replies.
	largest = 256 << 10
	// mostOfTrace bounds what one report can bring along.
	mostOfTrace = 200
)

// encode writes a report. One that is too large loses its oldest lines first.
func encode(r *telemetry.Report) ([]byte, error) {
	short := *r
	for {
		b, err := json.Marshal(short)
		if err != nil || len(b) <= largest {
			return b, err
		}
		switch {
		case len(short.Logs) > 0:
			short.Logs = short.Logs[(len(short.Logs)+1)/2:]
		case len(short.Stack) > 1000 || len(short.ErrorText) > 1000:
			short.Stack, short.ErrorText = short.Stack[:min(len(short.Stack), 1000)], short.ErrorText[:min(len(short.ErrorText), 1000)]
		default:
			short.Code = nil
			return json.Marshal(short)
		}
	}
}

// Store keeps reports in Redis.
type Store struct{ Client *redis.Client }

func key(invocation string) string { return "xray:" + invocation }
func traceKey(trace string) string { return "xray-trace:" + trace }

// Save implements Reports.
func (s Store) Save(ctx context.Context, r *telemetry.Report, keep time.Duration) error {
	b, err := encode(r)
	if err != nil {
		return err
	}
	_, err = s.Client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, key(r.Invocation), b, keep)
		p.SAdd(ctx, traceKey(r.Trace), r.Invocation)
		p.Expire(ctx, traceKey(r.Trace), keep)
		return nil
	})
	return err
}

// Get implements Reports.
func (s Store) Get(ctx context.Context, invocation string) (*telemetry.Report, error) {
	b, err := s.Client.Get(ctx, key(invocation)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return decode(b)
}

func decode(b []byte) (*telemetry.Report, error) {
	r := &telemetry.Report{}
	return r, json.Unmarshal(b, r)
}

// OfTrace implements Reports.
func (s Store) OfTrace(ctx context.Context, trace string) ([]*telemetry.Report, error) {
	ids, err := s.Client.SRandMemberN(ctx, traceKey(trace), mostOfTrace).Result()
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	for i := range ids {
		ids[i] = key(ids[i])
	}
	found, err := s.Client.MGet(ctx, ids...).Result()
	if err != nil {
		return nil, err
	}
	var out []*telemetry.Report
	for _, f := range found {
		if text, ok := f.(string); ok {
			if r, err := decode([]byte(text)); err == nil {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// Memory keeps the last reports of this process.
type Memory struct {
	mu   sync.Mutex
	kept []kept // oldest first
}

type kept struct {
	invocation, trace string
	report            []byte
	until             time.Time
}

const mostInMemory = 200

// Save implements Reports.
func (m *Memory) Save(_ context.Context, r *telemetry.Report, keep time.Duration) error {
	b, err := encode(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.kept) >= mostInMemory {
		m.kept = append([]kept(nil), m.kept[1:]...)
	}
	m.kept = append(m.kept, kept{r.Invocation, r.Trace, b, time.Now().Add(keep)})
	return nil
}

func (m *Memory) find(match func(kept) bool) ([]*telemetry.Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*telemetry.Report
	for _, k := range m.kept {
		if match(k) && time.Now().Before(k.until) {
			r, err := decode(k.report)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// Get implements Reports.
func (m *Memory) Get(_ context.Context, invocation string) (*telemetry.Report, error) {
	found, err := m.find(func(k kept) bool { return k.invocation == invocation })
	if err == nil && len(found) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return found[0], nil
}

// OfTrace implements Reports.
func (m *Memory) OfTrace(_ context.Context, trace string) ([]*telemetry.Report, error) {
	return m.find(func(k kept) bool { return k.trace == trace })
}

// Tree puts the reports of a trace under the calls that made them, starting with
// root. Those that may is false for are left out, with what is below them.
func Tree(root *telemetry.Report, all []*telemetry.Report, may func(*telemetry.Report) bool) {
	children := map[string][]*telemetry.Report{}
	for _, r := range all {
		if r.Parent != "" && r.Invocation != root.Invocation {
			children[r.Parent] = append(children[r.Parent], r)
		}
	}
	seen := map[string]bool{root.Invocation: true}
	var fill func(*telemetry.Report)
	fill = func(r *telemetry.Report) {
		r.Calls = []*telemetry.Report{}
		for _, c := range children[r.Invocation] {
			if !seen[c.Invocation] && may(c) {
				seen[c.Invocation] = true
				r.Calls = append(r.Calls, c)
				fill(c)
			}
		}
	}
	fill(root)
}
