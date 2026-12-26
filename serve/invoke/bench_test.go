package invoke

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/settings"
)

// instantRunner answers at once, so that only the platform's own work is measured.
type instantRunner struct{ result endpoint.Result }

func (r instantRunner) Invoke(context.Context, string, sandbox.LaunchSpec, endpoint.Event) (endpoint.Result, sandbox.StartKind, error) {
	return r.result, sandbox.StartWarm, nil
}

func benchCall() (*Invoker, Request) {
	f := newFixture(target("Orders.get", "orders", "GET", "/{id}", lookup.Resources{}))
	f.inv.Runner = instantRunner{endpoint.Result{Status: 200, Payload: json.RawMessage(`{"ok":true}`)}}
	f.inv.Record = nil
	return f.inv, Request{Project: f.project, Alias: "prod", Method: "GET", Path: "/orders/42"}
}

// BenchmarkInvoke is what Cactus adds to a warm call, without the network, the
// databases and the function.
func BenchmarkInvoke(b *testing.B) {
	inv, req := benchCall()
	b.ReportAllocs()
	for b.Loop() {
		if r, err := inv.Invoke(context.Background(), req); err != nil || r.Result.Status != 200 {
			b.Fatal(r, err)
		}
	}
}

// BenchmarkInvokeObserved is the same with telemetry wired but every switch off,
// which is how Cactus runs by default.
func BenchmarkInvokeObserved(b *testing.B) {
	inv, req := benchCall()
	inv.Observe = func(o *telemetry.Observation) {
		if !o.Switches.Off() {
			b.Fatal("a switch is on")
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if r, err := inv.Invoke(context.Background(), req); err != nil || r.Result.Status != 200 {
			b.Fatal(r, err)
		}
	}
}

func TestObservingAllocatesNothing(t *testing.T) {
	inv, req := benchCall()
	run := func() { _, _ = inv.Invoke(context.Background(), req) }
	plain := testing.AllocsPerRun(2000, run)
	inv.Observe = func(*telemetry.Observation) {}
	if with := testing.AllocsPerRun(2000, run); with > plain {
		t.Errorf("observing a call takes %v allocations, without it %v", with, plain)
	}
}

// BenchmarkInvokeKept keeps everything about every call, except that nothing is
// sent. With -cpu 1 it includes the work that is done in the background.
func BenchmarkInvokeKept(b *testing.B) {
	inv, req := benchCall()
	on := settings.Resolve(settings.Rows{settings.Platform: {
		settings.TelemetryCallsKeep.Name: "1h", settings.TelemetryLogsKeep.Name: "1h", settings.TelemetryTracesSample.Name: "100%",
	}}, nil)
	if sw := SwitchesOf(on); sw.Calls == 0 || sw.Sample != 100 {
		b.Fatalf("%+v", sw)
	}
	inv.Settings = func(context.Context, string) (settings.Set, error) { return on, nil }
	kept := 0
	c := &telemetry.Collector{
		Switches: func(context.Context, string) (telemetry.Switches, error) { return SwitchesOf(on), nil },
		History:  func(_ context.Context, batch telemetry.Batch) error { kept += len(batch.Calls); return nil },
	}
	c.Start()
	inv.Observe = c.Observe
	b.ReportAllocs()
	for b.Loop() {
		if r, err := inv.Invoke(context.Background(), req); err != nil || r.Result.Status != 200 {
			b.Fatal(r, err)
		}
	}
	b.StopTimer()
	c.Close()
	if kept == 0 {
		b.Fatal("nothing was kept")
	}
	b.ReportMetric(float64(c.Dropped(telemetry.DroppedCalls))/float64(b.N), "dropped/op")
}
