package xray

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/redis/go-redis/v9"
)

func report(id, parent, project string) *telemetry.Report {
	return &telemetry.Report{Call: telemetry.Call{Invocation: id, Parent: parent, Trace: "t", Project: project}}
}

func TestReports(t *testing.T) {
	server := miniredis.RunT(t)
	for name, reports := range map[string]Reports{"store": Store{redis.NewClient(&redis.Options{Addr: server.Addr()})}, "memory": &Memory{}} {
		ctx := context.Background()
		for _, r := range []*telemetry.Report{report("a", "", "p"), report("b", "a", "p"), report("c", "a", "secret"), report("d", "c", "p"), report("e", "b", "p")} {
			if err := reports.Save(ctx, r, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		root, err := reports.Get(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		all, err := reports.OfTrace(ctx, "t")
		if err != nil || len(all) != 5 {
			t.Fatalf("%s: %d %v", name, len(all), err)
		}
		Tree(root, all, func(r *telemetry.Report) bool { return r.Project != "secret" })
		if len(root.Calls) != 1 || root.Calls[0].Invocation != "b" || len(root.Calls[0].Calls) != 1 {
			t.Errorf("%s: %+v", name, root.Calls)
		}
		if _, err := reports.Get(ctx, "x"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	server.FastForward(2 * time.Minute)
	if len(server.Keys()) != 0 {
		t.Errorf("left behind: %v", server.Keys())
	}
}

func TestLargeReportsAreCut(t *testing.T) {
	r := report("a", "", "p")
	r.Stack = strings.Repeat("s", largest)
	for range 100 {
		r.Logs = append(r.Logs, telemetry.LogLine{Message: strings.Repeat("x", 16<<10)})
	}
	if b, err := encode(r); err != nil || len(b) > largest {
		t.Errorf("%d bytes, %v", len(b), err)
	}
}
