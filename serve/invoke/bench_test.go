package invoke

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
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
