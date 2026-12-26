package telemetry

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

func observation(p crn.CRN, s Switches) *Observation {
	return &Observation{Invocation: crn.NewUUID().String(), Project: p, Function: "f", Release: p, Started: time.Now(), Total: 5 * time.Millisecond, Reached: true, Status: 200, Switches: s, Known: true,
		Steps: [stages]Step{StageInstance: {time.Millisecond, 3 * time.Millisecond}, StageReady: {2 * time.Millisecond, time.Millisecond}, StageHandler: {4 * time.Millisecond, time.Millisecond}}}
}

func collected(t *testing.T, s Switches, feed func(*Collector)) (out Batch, reports []*Report) {
	t.Helper()
	c := &Collector{
		Switches: func(context.Context, string) (Switches, error) { return s, nil },
		History: func(_ context.Context, b Batch) error {
			out.Calls, out.Spans, out.Logs = append(out.Calls, b.Calls...), append(out.Spans, b.Spans...), append(out.Logs, b.Logs...)
			return nil
		},
		Report: func(_ context.Context, r *Report, _ time.Duration) error { reports = append(reports, r); return nil },
	}
	c.Start()
	feed(c)
	c.Close()
	return out, reports
}

func TestNothingIsKeptByDefault(t *testing.T) {
	b, reports := collected(t, Switches{}, func(c *Collector) {
		o := observation(project(), Switches{})
		o.Debug, o.Status = true, 500
		c.Observe(o)
		o.Known = false // refused before the settings were read
		c.Observe(o)
		c.Line(line(o.Project, "f", "secret"))
	})
	if b.size() != 0 || len(reports) != 0 {
		t.Fatalf("%+v %v", b, reports)
	}
}

func TestEachSwitchKeepsItsOwn(t *testing.T) {
	feed := func(s Switches) func(*Collector) {
		return func(c *Collector) {
			o := observation(project(), s)
			o.Debug = true
			c.Observe(o)
			c.Line(line(o.Project, "f", "hello"))
		}
	}
	for name, c := range map[string]struct {
		s                           Switches
		calls, spans, logs, reports int
	}{
		"calls":  {Switches{Calls: time.Hour}, 1, 0, 0, 0},
		"logs":   {Switches{Logs: time.Hour}, 0, 0, 1, 0},
		"traces": {Switches{Calls: time.Hour, Sample: 100}, 1, 4, 0, 0},
		"debug":  {Switches{Debug: time.Minute}, 0, 0, 0, 1},
	} {
		b, reports := collected(t, c.s, feed(c.s))
		if len(b.Calls) != c.calls || len(b.Spans) != c.spans || len(b.Logs) != c.logs || len(reports) != c.reports {
			t.Errorf("%s: %d calls, %d spans, %d lines, %d reports", name, len(b.Calls), len(b.Spans), len(b.Logs), len(reports))
		}
	}
}

func TestErrorsAndSlowCallsKeepTheirTrace(t *testing.T) {
	s := Switches{Calls: time.Hour, Sample: 1, Slow: time.Second}
	kept := func(change func(*Observation)) int {
		o := observation(project(), s)
		for sampled(TraceOf(o.Invocation), 1) {
			o.Invocation = crn.NewUUID().String()
		}
		change(o)
		b, _ := collected(t, s, func(c *Collector) { c.Observe(o) })
		return len(b.Spans)
	}
	if kept(func(*Observation) {}) != 0 || kept(func(o *Observation) { o.Status = 502 }) == 0 || kept(func(o *Observation) { o.Total = 2 * time.Second }) == 0 {
		t.Fatal("wrong traces are kept")
	}
}

func TestSpansFormATree(t *testing.T) {
	o := observation(project(), Switches{})
	o.Parent = crn.NewUUID().String()
	c := o.call()
	spans := o.spans(&c)
	byName := map[string]Span{}
	for _, s := range spans {
		if len(s.ID) != 16 || len(s.Trace) != 32 {
			t.Errorf("ids: %+v", s)
		}
		byName[s.Name] = s
	}
	if root := byName["f"]; root.Parent != SpanOf(o.Parent) || byName["instance"].Parent != root.ID || byName["ready"].Parent != byName["instance"].ID || byName["handler"].Parent != root.ID {
		t.Errorf("%+v", byName)
	}
}

func TestObservingNeverWaits(t *testing.T) {
	block := make(chan struct{})
	c := &Collector{
		Switches: func(context.Context, string) (Switches, error) {
			return Switches{Calls: time.Hour, Logs: time.Hour}, nil
		},
		History: func(context.Context, Batch) error { <-block; return errors.New("down") },
	}
	c.Start()
	o := observation(project(), Switches{Calls: time.Hour})
	start := time.Now()
	for range 200000 {
		c.Observe(o)
		c.Line(line(o.Project, "f", "x"))
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a stuck database slows calls down: %s", took)
	}
	close(block)
	c.Close()
	if c.Dropped(DroppedCalls)+c.Dropped(DroppedLines)+c.Dropped(DroppedRows) == 0 {
		t.Error("what is lost must be counted")
	}
}

func TestNoisyFunctionSaysWhatIsMissing(t *testing.T) {
	b, _ := collected(t, Switches{Logs: time.Hour}, func(c *Collector) {
		p := project()
		for range mostLines + 500 {
			c.Line(line(p, "f", "x"))
		}
	})
	last := b.Logs[len(b.Logs)-1].Row.Message
	if len(b.Logs) != mostLines+1 || !strings.Contains(last, "500 lines") {
		t.Errorf("%d lines, the last is %q", len(b.Logs), last)
	}
}

func TestServerTiming(t *testing.T) {
	if got := observation(project(), Switches{}).ServerTiming(); got != "instance;dur=3, ready;dur=1, handler;dur=1" {
		t.Error(got)
	}
}
