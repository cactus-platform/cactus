package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/serve/endpoint"
)

// park leaves one idle instance of key in the pool.
func park(t *testing.T, p *Pool, key string, s LaunchSpec) {
	t.Helper()
	inst, _, err := p.Acquire(context.Background(), key, s)
	if err != nil {
		t.Fatal(err)
	}
	p.Release(key, inst)
}

type fakeInstance struct {
	mu           sync.Mutex
	dead, closed bool
}

func (f *fakeInstance) Invoke(context.Context, endpoint.Event) (endpoint.Result, error) {
	return endpoint.Result{Status: 200}, nil
}
func (f *fakeInstance) InitTime() time.Duration { return 0 }
func (f *fakeInstance) Since() time.Time        { return time.Time{} }
func (f *fakeInstance) ID() string              { return "" }
func (f *fakeInstance) Dead() bool              { f.mu.Lock(); defer f.mu.Unlock(); return f.dead }
func (f *fakeInstance) die()                    { f.mu.Lock(); defer f.mu.Unlock(); f.dead = true }
func (f *fakeInstance) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dead, f.closed = true, true
	return nil
}

type fakeProvider struct {
	mu       sync.Mutex
	launched []*fakeInstance
	names    map[string]bool
	attempts int
	fail     bool
	gate     chan struct{} // when set, launches wait for it
}

func (f *fakeProvider) Launch(_ context.Context, s LaunchSpec) (Instance, error) {
	f.mu.Lock()
	f.attempts++
	f.mu.Unlock()
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("no capacity")
	}
	if f.names[s.Name] {
		return nil, fmt.Errorf("name %s is taken", s.Name)
	}
	if f.names == nil {
		f.names = map[string]bool{}
	}
	f.names[s.Name] = true
	i := &fakeInstance{}
	f.launched = append(f.launched, i)
	return i, nil
}

func (f *fakeProvider) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.attempts }

// uniqueSpecs names every launch differently, as docker and pod specs do.
func uniqueSpecs() func() LaunchSpec {
	var mu sync.Mutex
	n := 0
	return func() LaunchSpec {
		mu.Lock()
		defer mu.Unlock()
		n++
		return LaunchSpec{Name: fmt.Sprint("c", n)}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

func TestKeepWarmAboveMaxIdle(t *testing.T) {
	prov := &fakeProvider{}
	pool := &Pool{Provider: prov} // MaxIdle defaults to 4
	defer pool.Close()
	pool.KeepWarm("k", uniqueSpecs(), 6)
	eventually(t, "6 idle", func() bool { return pool.Idle("k") == 6 })
	if _, kind, _ := pool.Acquire(context.Background(), "k", LaunchSpec{}); kind != StartWarm {
		t.Fatal("a kept instance must be warm")
	}
	pool.KeepWarm("k", uniqueSpecs(), 6) // the busy one counts
	time.Sleep(20 * time.Millisecond)
	if n := prov.count(); n != 6 {
		t.Fatalf("launched %d, want 6", n)
	}
}

func TestKeepOfASpec(t *testing.T) {
	now := time.Now()
	pool := &Pool{Provider: &fakeProvider{}, Now: func() time.Time { return now }}
	defer pool.Close()
	fresh := uniqueSpecs()
	spec := func() LaunchSpec {
		s := fresh()
		s.Keep = &Keep{MaxIdle: 1, IdleTTL: time.Second}
		return s
	}
	a, _, _ := pool.Acquire(context.Background(), "k", spec())
	b, _, _ := pool.Acquire(context.Background(), "k", spec())
	pool.Release("k", a)
	pool.Release("k", b)
	if n := pool.Idle("k"); n != 1 {
		t.Errorf("%d idle, want 1", n)
	}
	now = now.Add(2 * time.Second)
	c, kind, _ := pool.Acquire(context.Background(), "k", spec())
	if kind != StartCold {
		t.Error("an instance that was idle for longer than IdleTTL must be gone")
	}
	pool.Release("k", c)
	pool.RetireMatching(func(string) bool { return true })
	d, _, _ := pool.Acquire(context.Background(), "other", fresh())
	pool.Release("other", d)
	if len(pool.keep) != 0 {
		t.Errorf("limits of keys without instances must go: %v", pool.keep)
	}
}

func TestKeepWarmOutlivesIdleTTL(t *testing.T) {
	now := time.Unix(0, 0)
	prov := &fakeProvider{}
	pool := &Pool{Provider: prov, IdleTTL: time.Minute, Now: func() time.Time { return now }}
	defer pool.Close()
	// Three idle, one of which is kept warm.
	var taken []Instance
	for i := range 3 {
		inst, _, _ := pool.Acquire(context.Background(), "k", LaunchSpec{Name: fmt.Sprint("x", i)})
		taken = append(taken, inst)
	}
	for _, i := range taken {
		pool.Release("k", i)
	}
	pool.KeepWarm("k", uniqueSpecs(), 1)
	now = now.Add(time.Hour)
	inst, kind, _ := pool.Acquire(context.Background(), "k", LaunchSpec{Name: "cold"})
	if kind != StartWarm {
		t.Fatal("the kept instance must not expire")
	}
	pool.Release("k", inst)
	if pool.Idle("k") != 1 {
		t.Fatalf("idle = %d, the two others must expire", pool.Idle("k"))
	}
	pool.KeepWarm("k", nil, 0)
	now = now.Add(time.Hour)
	if _, kind, _ := pool.Acquire(context.Background(), "k", LaunchSpec{Name: "cold2"}); kind != StartCold {
		t.Fatal("once released, it ages out like any other")
	}
}

func TestDeadInstancesAreReplacedAndNeverHandedOut(t *testing.T) {
	prov := &fakeProvider{}
	pool := &Pool{Provider: prov}
	defer pool.Close()
	specs := uniqueSpecs()
	pool.KeepWarm("k", specs, 1)
	eventually(t, "1 idle", func() bool { return pool.Idle("k") == 1 })
	first := prov.launched[0]
	first.die() // crashed while idle
	pool.KeepWarm("k", specs, 1)
	eventually(t, "a replacement", func() bool { return prov.count() == 2 })
	eventually(t, "it is idle", func() bool { return pool.Idle("k") >= 1 })
	inst, kind, _ := pool.Acquire(context.Background(), "k", LaunchSpec{Name: "cold"})
	if inst == Instance(first) || kind != StartWarm {
		t.Fatalf("got the dead one or a cold start: %v", kind)
	}
	inst.(*fakeInstance).die() // killed by a timeout
	pool.Release("k", inst)
	eventually(t, "a second replacement", func() bool { return pool.Idle("k") == 1 && prov.count() == 3 })
}

func TestFailedLaunchesBackOff(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(0, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); now = now.Add(d) }
	prov := &fakeProvider{fail: true}
	pool := &Pool{Provider: prov, Now: clock}
	defer pool.Close()
	specs := uniqueSpecs()
	for range 5 {
		pool.KeepWarm("k", specs, 2)
		time.Sleep(5 * time.Millisecond)
	}
	if n := prov.count(); n != 1 {
		t.Fatalf("%d attempts, want 1 until the wait is over", n)
	}
	prov.mu.Lock()
	prov.fail = false
	prov.mu.Unlock()
	advance(6 * time.Second)
	pool.KeepWarm("k", specs, 2)
	eventually(t, "recovery", func() bool { return pool.Idle("k") == 2 })
}

func TestLaunchThatFinishesTooLateIsClosed(t *testing.T) {
	prov := &fakeProvider{gate: make(chan struct{})}
	pool := &Pool{Provider: prov}
	pool.KeepWarm("k", uniqueSpecs(), 1)
	eventually(t, "the launch starts", func() bool { return prov.count() == 1 })
	pool.RetireMatching(func(string) bool { return true }) // the secret rotated meanwhile
	close(prov.gate)
	pool.fills.Wait()
	if pool.Idle("k") != 0 || len(prov.launched) != 1 || !prov.launched[0].closed {
		t.Fatalf("idle=%d launched=%d", pool.Idle("k"), len(prov.launched))
	}
}

func TestCloseKeepsNothing(t *testing.T) {
	prov := &fakeProvider{}
	pool := &Pool{Provider: prov}
	inst, _, _ := pool.Acquire(context.Background(), "k", LaunchSpec{})
	pool.Close()
	pool.KeepWarm("k", uniqueSpecs(), 2)
	pool.Release("k", inst)
	if !prov.launched[0].closed || prov.count() != 1 {
		t.Fatal("a closed pool must not keep or launch instances")
	}
}

func TestProcessThatExitsBetweenCallsIsDead(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	pool := &Pool{Provider: ProcessProvider{}}
	defer pool.Close()
	s := LaunchSpec{Name: "x", Cmd: []string{"sh", "-c", `echo '{"ready":true}'; sleep 0.1`}}
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the exit is noticed", inst.Dead)
	if err := inst.Close(); err != nil {
		t.Fatal(err)
	}
}
