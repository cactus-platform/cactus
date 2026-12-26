package sandbox

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/settings"
)

type idle struct {
	inst  Instance
	since time.Time
}

// Reasons for a cold start.
const (
	WhyFirst   = "first call of this version, or since Cactus started"
	WhyBusy    = "every instance was serving a call"
	WhyExpired = "the idle instances had expired (pool.idle_ttl)"
	WhyDied    = "the last instance had ended"
)

// Pool keeps idle instances per key (a function version) so repeat calls are
// warm. Instances are never shared between concurrent invocations.
type Pool struct {
	Provider Provider
	// MaxIdle and IdleTTL apply to the keys whose LaunchSpec has no Keep.
	MaxIdle int           // idle instances kept per key, more if KeepWarm asks
	IdleTTL time.Duration // idle instances older than this are closed
	Now     func() time.Time

	mu     sync.Mutex
	idle   map[string][]idle // oldest first
	busy   map[string]int    // instances serving a call
	warm   map[string]*warm
	keep   map[string]Keep   // from the last LaunchSpec of a key
	past   map[string]string // why a key lost its last instance
	live   sync.Map          // instance name -> Owner
	closed bool
	fills  sync.WaitGroup
}

// warm is the number of instances to keep alive for a key.
type warm struct {
	n        int
	newSpec  func() LaunchSpec
	filling  bool // one goroutine launches at a time
	failures int
	retry    time.Time // no launch before this, after failures
}

func (p *Pool) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// limits says how many idle instances of key to keep, and how long. Callers hold mu.
func (p *Pool) limits(key string) (int, time.Duration) {
	if k, ok := p.keep[key]; ok {
		return k.MaxIdle, k.IdleTTL
	}
	var defaults settings.Set
	max, ttl := p.MaxIdle, p.IdleTTL
	if max == 0 {
		max = defaults.Int(settings.PoolMaxIdle)
	}
	if ttl == 0 {
		ttl = defaults.Duration(settings.PoolIdleTTL)
	}
	return max, ttl
}

// remember takes the limits of a spec for key. Callers hold mu.
func (p *Pool) remember(key string, spec LaunchSpec) {
	if spec.Keep == nil {
		return
	}
	if p.keep == nil {
		p.keep = map[string]Keep{}
	}
	p.keep[key] = *spec.Keep
}

// forget drops the limits of a key that has no instance left. Callers hold mu.
func (p *Pool) forget(key string) {
	if len(p.idle[key]) == 0 && p.busy[key] == 0 && p.warm[key] == nil {
		delete(p.keep, key)
	}
}

// target is how many instances of key are kept warm. Callers hold mu.
func (p *Pool) target(key string) int {
	if w := p.warm[key]; w != nil {
		return w.n
	}
	return 0
}

// sweep removes the idle instances of key that exited or are too old and
// returns them for closing. Age never takes a key below its warm target.
// Callers hold mu.
func (p *Pool) sweep(key string) []Instance {
	_, ttl := p.limits(key)
	list := p.idle[key]
	var gone []Instance
	alive := list[:0]
	for _, e := range list {
		if e.inst.Dead() {
			gone = append(gone, e.inst)
		} else {
			alive = append(alive, e)
		}
	}
	spare := len(alive) + p.busy[key] - p.target(key)
	kept := alive[:0]
	for _, e := range alive { // oldest first
		if spare > 0 && p.now().Sub(e.since) > ttl {
			gone = append(gone, e.inst)
			spare--
		} else {
			kept = append(kept, e)
		}
	}
	p.setIdle(key, kept)
	return gone
}

func (p *Pool) setIdle(key string, list []idle) {
	if len(list) == 0 {
		delete(p.idle, key)
		return
	}
	if p.idle == nil {
		p.idle = map[string][]idle{}
	}
	p.idle[key] = list
}

// serving counts an instance in or out of use. Callers hold mu.
func (p *Pool) serving(key string, delta int) {
	if p.busy == nil {
		p.busy = map[string]int{}
	}
	if p.busy[key] += delta; p.busy[key] <= 0 {
		delete(p.busy, key)
	}
}

// Acquire returns a warm instance when one is idle, otherwise launches one.
// Every acquired instance must be given back with Release.
func (p *Pool) Acquire(ctx context.Context, key string, spec LaunchSpec) (Instance, StartKind, error) {
	p.mu.Lock()
	p.remember(key, spec)
	gone := p.sweep(key)
	if spec.Seen != nil {
		spec.Seen.Why = p.why(key, gone)
	}
	var inst Instance
	if list := p.idle[key]; len(list) > 0 {
		inst = list[len(list)-1].inst
		p.setIdle(key, list[:len(list)-1])
	}
	p.serving(key, 1)
	p.mu.Unlock()
	closeAll(gone)
	if inst != nil {
		if spec.Seen != nil {
			spec.Seen.Why = ""
		}
		return inst, StartWarm, nil
	}

	inst, err := p.launch(ctx, spec)
	if err != nil {
		p.mu.Lock()
		p.serving(key, -1)
		p.mu.Unlock()
		return nil, "", err
	}
	return inst, StartCold, nil
}

// launch starts an instance, and knows whose it is until it ends.
func (p *Pool) launch(ctx context.Context, spec LaunchSpec) (Instance, error) {
	name := spec.Instance
	if name != "" {
		cleanup := spec.Cleanup
		spec.Cleanup = func() {
			p.live.Delete(name)
			if cleanup != nil {
				cleanup()
			}
		}
	}
	inst, err := p.Provider.Launch(ctx, spec)
	if err == nil && name != "" {
		p.live.Store(name, spec.Owner)
	}
	return inst, err
}

// Live returns the containers or pods that run, by name.
func (p *Pool) Live() map[string]Owner {
	out := map[string]Owner{}
	p.live.Range(func(k, v any) bool { out[k.(string)] = v.(Owner); return true })
	return out
}

// Stats counts the instances that are idle, that serve a call, and that are asked
// to be kept warm.
func (p *Pool) Stats() (idle, busy, warm int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.idle {
		idle += len(l)
	}
	for _, n := range p.busy {
		busy += n
	}
	for _, w := range p.warm {
		warm += w.n
	}
	return idle, busy, warm
}

// why tells what a cold start of key is due to. gone are the instances that were
// just swept. Callers hold mu.
func (p *Pool) why(key string, gone []Instance) string {
	for _, i := range gone {
		if !i.Dead() {
			return WhyExpired
		}
	}
	switch {
	case len(gone) > 0:
		return WhyDied
	case p.busy[key] > 0:
		return WhyBusy
	case p.past[key] != "":
		return p.past[key]
	}
	return WhyFirst
}

// mostPast bounds how many keys past remembers.
const mostPast = 4096

// left notes why key has no idle instance any more. Callers hold mu.
func (p *Pool) left(key, why string) {
	if p.past == nil || len(p.past) >= mostPast {
		p.past = map[string]string{}
	}
	p.past[key] = why
}

// Release returns an instance to the pool, or closes it when it is dead or the
// pool for key is full.
func (p *Pool) Release(key string, inst Instance) {
	dead := inst.Dead()
	p.mu.Lock()
	p.serving(key, -1)
	// Keys that are never used again (a rotated secret, a replaced release) would
	// otherwise keep their idle instances forever: sweep every key.
	var gone []Instance
	for k := range p.idle {
		if old := p.sweep(k); len(old) > 0 {
			gone = append(gone, old...)
			if len(p.idle[k]) == 0 {
				p.left(k, WhyExpired)
			}
		}
	}
	if dead {
		p.left(key, WhyDied)
	}
	if dead || !p.add(key, inst) {
		gone = append(gone, inst)
	}
	p.fill(key) // replaces an instance that died, e.g. on a timeout
	for k := range p.keep {
		p.forget(k)
	}
	p.mu.Unlock()
	closeAll(gone)
}

// add makes inst idle, unless the pool is closed or has enough. Callers hold mu.
func (p *Pool) add(key string, inst Instance) bool {
	max, _ := p.limits(key)
	if n := p.target(key); n > max {
		max = n
	}
	if p.closed || len(p.idle[key]) >= max {
		return false
	}
	p.setIdle(key, append(p.idle[key], idle{inst: inst, since: p.now()}))
	return true
}

// KeepWarm keeps n instances of key alive, counting those serving a call (the
// "warm=N" setting). They are launched in the background, replaced when they
// die and exempt from IdleTTL. newSpec returns a spec per launch, because a spec
// names the one container or pod it starts. n <= 0 stops keeping them; the idle
// ones then age out. Calling it again with the same n replaces what died.
func (p *Pool) KeepWarm(key string, newSpec func() LaunchSpec, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n <= 0 {
		delete(p.warm, key)
		return
	}
	w := p.warm[key]
	if w == nil {
		w = &warm{}
		if p.warm == nil {
			p.warm = map[string]*warm{}
		}
		p.warm[key] = w
	}
	w.n, w.newSpec = n, newSpec
	p.fill(key)
}

// fill launches what key misses, in the background. Callers hold mu.
func (p *Pool) fill(key string) {
	w := p.warm[key]
	if w == nil || w.filling || p.closed || p.now().Before(w.retry) || !p.short(key, w) {
		return
	}
	w.filling = true
	p.fills.Add(1)
	go func() {
		defer p.fills.Done()
		for p.launchOne(key, w) {
		}
	}()
}

// short reports whether key has fewer live instances than w asks for.
func (p *Pool) short(key string, w *warm) bool {
	live := p.busy[key]
	for _, e := range p.idle[key] {
		if !e.inst.Dead() {
			live++
		}
	}
	return live < w.n
}

// launchOne starts one instance for w and reports whether to go on.
func (p *Pool) launchOne(key string, w *warm) bool {
	p.mu.Lock()
	if p.closed || p.warm[key] != w || !p.short(key, w) {
		w.filling = false
		p.mu.Unlock()
		return false
	}
	newSpec := w.newSpec
	p.mu.Unlock()

	spec := newSpec()
	inst, err := p.launch(context.Background(), spec) // bounded by the provider's ready timeout

	p.mu.Lock()
	p.remember(key, spec)
	if err != nil {
		w.failures++
		wait := min(5*time.Second<<min(w.failures-1, 6), 5*time.Minute)
		w.retry, w.filling = p.now().Add(wait), false
		p.mu.Unlock()
		log.Printf("sandbox: warming %s failed, next try in %s: %v", key, wait, err)
		return false
	}
	w.failures = 0
	// The target may be gone by now: the release was replaced or a secret rotated.
	kept := p.warm[key] == w && p.add(key, inst)
	if !kept {
		w.filling = false
	}
	p.mu.Unlock()
	if !kept {
		_ = inst.Close()
	}
	return kept
}

// Invoke runs ev on a pooled instance and reports whether the start was cold.
func (p *Pool) Invoke(ctx context.Context, key string, spec LaunchSpec, ev endpoint.Event) (endpoint.Result, StartKind, error) {
	o := ev.Seen
	o.Enter(telemetry.StageInstance)
	spec.Seen = o
	inst, kind, err := p.Acquire(ctx, key, spec)
	if err != nil {
		return endpoint.Result{}, "", err
	}
	if o != nil {
		o.Age, o.Instance = time.Since(inst.Since()), inst.ID()
	}
	o.Enter(telemetry.StageHandler)
	res, err := inst.Invoke(ctx, ev)
	p.Release(key, inst)
	return res, kind, err
}

// Idle reports how many idle instances are kept for key.
func (p *Pool) Idle(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.idle[key])
}

// RetireMatching closes the idle instances of every key for which match is
// true and stops keeping those keys warm. Instances currently serving are not touched; they are closed instead of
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
	for k := range p.warm {
		if match(k) {
			delete(p.warm, k)
		}
	}
	p.mu.Unlock()
	closeAll(gone)
}

// Close closes every idle instance. The pool then keeps none: those serving a
// call are closed when it ends.
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	p.warm = nil
	var all []Instance
	for k, l := range p.idle {
		for _, i := range l {
			all = append(all, i.inst)
		}
		delete(p.idle, k)
	}
	p.mu.Unlock()
	closeAll(all)
	p.fills.Wait() // a launch in progress closes its instance itself
}

func closeAll(list []Instance) {
	var wg sync.WaitGroup
	for _, i := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = i.Close()
		}()
	}
	wg.Wait()
}
