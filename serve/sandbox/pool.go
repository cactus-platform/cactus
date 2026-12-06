package sandbox

import (
	"context"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/serve/endpoint"
)

type idle struct {
	inst  Instance
	since time.Time
}

// Pool keeps idle instances per key (a function version) so repeat calls are
// warm. Instances are never shared between concurrent invocations.
type Pool struct {
	Provider Provider
	MaxIdle  int           // idle instances kept per key (default 4)
	IdleTTL  time.Duration // idle instances older than this are closed (default 5m)
	Now      func() time.Time

	mu   sync.Mutex
	idle map[string][]idle
}

func (p *Pool) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pool) limits() (int, time.Duration) {
	max, ttl := p.MaxIdle, p.IdleTTL
	if max == 0 {
		max = 4
	}
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	return max, ttl
}

// Acquire returns a warm instance when one is idle, otherwise launches one.
func (p *Pool) Acquire(ctx context.Context, key string, spec LaunchSpec) (Instance, StartKind, error) {
	_, ttl := p.limits()
	p.mu.Lock()
	var expired []Instance
	list := p.idle[key]
	for len(list) > 0 {
		last := list[len(list)-1]
		list = list[:len(list)-1]
		if last.inst.Dead() || p.now().Sub(last.since) > ttl {
			expired = append(expired, last.inst)
			continue
		}
		p.idle[key] = list
		p.mu.Unlock()
		closeAll(expired)
		return last.inst, StartWarm, nil
	}
	if p.idle != nil {
		p.idle[key] = list
	}
	p.mu.Unlock()
	closeAll(expired)

	inst, err := p.Provider.Launch(ctx, spec)
	if err != nil {
		return nil, "", err
	}
	return inst, StartCold, nil
}

// Release returns an instance to the pool, or closes it when it is dead or the
// pool for key is full.
func (p *Pool) Release(key string, inst Instance) {
	max, _ := p.limits()
	if inst.Dead() {
		_ = inst.Close()
		return
	}
	_, ttl := p.limits()
	p.mu.Lock()
	if p.idle == nil {
		p.idle = map[string][]idle{}
	}
	// Keys that are never used again (a rotated secret, a replaced release) would
	// otherwise keep their idle instances forever: sweep every expired one.
	var expired []Instance
	for k, l := range p.idle {
		kept := l[:0]
		for _, e := range l {
			if p.now().Sub(e.since) > ttl {
				expired = append(expired, e.inst)
			} else {
				kept = append(kept, e)
			}
		}
		if len(kept) == 0 {
			delete(p.idle, k)
		} else {
			p.idle[k] = kept
		}
	}
	if len(p.idle[key]) >= max {
		p.mu.Unlock()
		closeAll(expired)
		_ = inst.Close()
		return
	}
	p.idle[key] = append(p.idle[key], idle{inst: inst, since: p.now()})
	p.mu.Unlock()
	closeAll(expired)
}

// Invoke runs ev on a pooled instance and reports whether the start was cold.
func (p *Pool) Invoke(ctx context.Context, key string, spec LaunchSpec, ev endpoint.Event) (endpoint.Result, StartKind, error) {
	inst, kind, err := p.Acquire(ctx, key, spec)
	if err != nil {
		return endpoint.Result{}, "", err
	}
	res, err := inst.Invoke(ctx, ev)
	p.Release(key, inst)
	return res, kind, err
}

// Prewarm launches instances until n are idle for key (the "warm=N" setting).
func (p *Pool) Prewarm(ctx context.Context, key string, spec LaunchSpec, n int) error {
	for {
		p.mu.Lock()
		have := len(p.idle[key])
		p.mu.Unlock()
		if have >= n {
			return nil
		}
		inst, err := p.Provider.Launch(ctx, spec)
		if err != nil {
			return err
		}
		p.Release(key, inst)
	}
}

// Idle reports how many idle instances are kept for key.
func (p *Pool) Idle(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.idle[key])
}

// RetireMatching closes the idle instances of every key for which match is
// true. Instances currently serving are not touched; they are closed instead of
// pooled if the key is retired again, or age out through IdleTTL.
func (p *Pool) RetireMatching(match func(key string) bool) {
	p.mu.Lock()
	var gone []Instance
	for k, l := range p.idle {
		if !match(k) {
			continue
		}
		for _, i := range l {
			gone = append(gone, i.inst)
		}
		delete(p.idle, k)
	}
	p.mu.Unlock()
	closeAll(gone)
}

// Close closes every idle instance.
func (p *Pool) Close() {
	p.mu.Lock()
	var all []Instance
	for k, l := range p.idle {
		for _, i := range l {
			all = append(all, i.inst)
		}
		delete(p.idle, k)
	}
	p.mu.Unlock()
	closeAll(all)
}

func closeAll(list []Instance) {
	for _, i := range list {
		_ = i.Close()
	}
}
