package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cmaestro-api/internal/history"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/sandbox"
)

func fake(t *testing.T, output string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat <<'X'\n"+output+"\nX\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReaders(t *testing.T) {
	d, err := Docker(fake(t, "cactus-1\t12.50%\t20.5MiB / 256MiB\nbroken"))(context.Background())
	if err != nil || len(d) != 1 || d["cactus-1"] != (Reading{12.5, 20.5 * (1 << 20)}) {
		t.Errorf("%v %+v", err, d)
	}
	p, err := Pods(fake(t, "cactus-fn-1   250m   23Mi\ncactus-fn-2 1 1Gi"), "", "ns")(context.Background())
	if err != nil || p["cactus-fn-1"] != (Reading{25, 23 << 20}) || p["cactus-fn-2"] != (Reading{100, 1 << 30}) {
		t.Errorf("%v %+v", err, p)
	}
}

func TestOnlyProjectsThatAskAreStored(t *testing.T) {
	var stored []history.UsageRow
	reads := 0
	on := map[string]time.Duration{"yes": time.Hour}
	s := &Sampler{
		Live: func() map[string]sandbox.Owner {
			return map[string]sandbox.Owner{"a": {Project: "yes"}, "b": {Project: "no"}}
		},
		Read: func(context.Context) (map[string]Reading, error) {
			reads++
			return map[string]Reading{"a": {}, "b": {}, "stranger": {}}, nil
		},
		Switches: func(_ context.Context, p string) (telemetry.Switches, error) {
			return telemetry.Switches{Calls: on[p]}, nil
		},
		Store: func(_ context.Context, r []history.UsageRow) error { stored = r; return nil },
	}
	if err := s.once(context.Background()); err != nil || len(stored) != 1 || stored[0].Instance != "a" {
		t.Errorf("%v %+v", err, stored)
	}
	on = nil
	if err := s.once(context.Background()); err != nil || reads != 1 {
		t.Error("nobody asked, so nothing should be measured")
	}
}
