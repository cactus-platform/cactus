package telemetry

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

func project() crn.CRN { return crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject) }

func line(p crn.CRN, fn, msg string) LogLine {
	return LogLine{Project: p, Function: fn, Message: msg, Invocation: "inv-" + fn}
}

func recv(t *testing.T, ch <-chan LogLine) LogLine {
	t.Helper()
	select {
	case l, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return l
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a log line")
		return LogLine{}
	}
}

func none(t *testing.T, ch <-chan LogLine) {
	t.Helper()
	select {
	case l := <-ch:
		t.Fatalf("unexpected line %+v", l)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestFilterMatch(t *testing.T) {
	p, q := project(), project()
	l := line(p, "Orders.create", "order 42 created")
	cases := []struct {
		f    Filter
		want bool
	}{
		{Filter{}, true},
		{Filter{Project: p}, true},
		{Filter{Project: q}, false},
		{Filter{Function: "Orders.create"}, true},
		{Filter{Function: "ping"}, false},
		{Filter{Invocation: "inv-Orders.create"}, true},
		{Filter{Invocation: "other"}, false},
		{Filter{Contains: "42"}, true},
		{Filter{Contains: "99"}, false},
		{Filter{Project: p, Function: "Orders.create", Contains: "created"}, true},
	}
	for i, c := range cases {
		if got := c.f.Match(l); got != c.want {
			t.Errorf("case %d: %v, want %v", i, got, c.want)
		}
	}
}

func TestLiveDeliveryFilteredAndOrdered(t *testing.T) {
	bus := &Memory{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, q := project(), project()
	ch := bus.Subscribe(ctx, Subscription{Filter: Filter{Project: p}})

	bus.Publish(line(q, "x", "other project"))
	bus.Publish(line(p, "x", "one"))
	bus.Publish(line(p, "x", "two"))
	a, b := recv(t, ch), recv(t, ch)
	if a.Message != "one" || b.Message != "two" || a.Seq >= b.Seq || a.Time.IsZero() {
		t.Fatalf("got %+v %+v", a, b)
	}
	none(t, ch)
}

func TestBacklogAndResume(t *testing.T) {
	bus := &Memory{}
	p := project()
	for i := 1; i <= 5; i++ {
		bus.Publish(line(p, "f", fmt.Sprint("m", i)))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := bus.Subscribe(ctx, Subscription{Filter: Filter{Project: p}, Backlog: 2})
	if a, b := recv(t, ch), recv(t, ch); a.Message != "m4" || b.Message != "m5" {
		t.Fatalf("backlog: %s %s", a.Message, b.Message)
	}
	bus.Publish(line(p, "f", "m6"))
	if l := recv(t, ch); l.Message != "m6" || l.Seq != 6 {
		t.Fatalf("live after replay: %+v", l)
	}

	// Resuming after seq 4 replays exactly what was missed.
	ch2 := bus.Subscribe(ctx, Subscription{Filter: Filter{Project: p}, After: 4})
	if a, b := recv(t, ch2), recv(t, ch2); a.Message != "m5" || b.Message != "m6" {
		t.Fatalf("resume: %s %s", a.Message, b.Message)
	}
	none(t, ch2)

	// Backlog 0 with no resume point means live only.
	ch3 := bus.Subscribe(ctx, Subscription{Filter: Filter{Project: p}})
	none(t, ch3)
}

func TestHistoryIsBounded(t *testing.T) {
	bus := &Memory{History: 3}
	p := project()
	for i := 1; i <= 10; i++ {
		bus.Publish(line(p, "f", fmt.Sprint(i)))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := bus.Subscribe(ctx, Subscription{Backlog: 100})
	first := recv(t, ch)
	if first.Message != "8" {
		t.Fatalf("oldest retained = %s, want 8", first.Message)
	}
}

func TestSlowSubscriberDropsInsteadOfBlocking(t *testing.T) {
	bus := &Memory{Buffer: 2}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := bus.Subscribe(ctx, Subscription{})
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			bus.Publish(line(project(), "f", "x"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish must never block on a slow subscriber")
	}
	if bus.Dropped() != 98 {
		t.Fatalf("dropped = %d, want 98", bus.Dropped())
	}
	_ = ch
}

func TestCancelClosesChannelAndUnsubscribes(t *testing.T) {
	bus := &Memory{}
	ctx, cancel := context.WithCancel(context.Background())
	ch := bus.Subscribe(ctx, Subscription{})
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected closed channel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel not closed after cancel")
	}
	bus.Publish(line(project(), "f", "after")) // must not panic on the removed subscriber
	bus.mu.Lock()
	n := len(bus.subs)
	bus.mu.Unlock()
	if n != 0 {
		t.Fatalf("subscribers = %d", n)
	}
}

func TestProjectsDoNotPushOutEachOther(t *testing.T) {
	m := &Memory{History: 3, Projects: 2}
	quiet, loud, third := crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject), crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject), crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject)
	read := func(p crn.CRN) (out string) {
		lines, _ := m.Recent(context.Background(), Filter{Project: p}, 10)
		for _, l := range lines {
			out += l.Message
		}
		return out
	}
	m.Publish(LogLine{Project: quiet, Message: "q"})
	for _, s := range []string{"1", "2", "3", "4", "5"} {
		m.Publish(LogLine{Project: loud, Message: s})
	}
	if read(quiet) != "q" || read(loud) != "345" || read(crn.CRN{}) != "q345" {
		t.Fatalf("%q %q %q", read(quiet), read(loud), read(crn.CRN{}))
	}
	m.Publish(LogLine{Project: third, Message: "t"})
	if read(quiet) != "" || read(loud) != "345" || read(third) != "t" {
		t.Fatal("the project that was silent for longest has to go")
	}
}

func TestLevelOf(t *testing.T) {
	for line, want := range map[string]string{`{"level":"ERROR","message":"x"}`: "error", `{"severity":"warn"}`: "warning", `{"a":1}`: "", `{oops`: "", `level=error`: ""} {
		if got := LevelOf(line); got != want {
			t.Errorf("%s: %q", line, got)
		}
	}
}
