package history

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
)

// server returns an empty database. The tests need a ClickHouse, whose address
// is in CACTUS_TEST_CLICKHOUSE, for example http://default:secret@host:8123.
func server(t *testing.T) *ClickHouse {
	t.Helper()
	address := os.Getenv("CACTUS_TEST_CLICKHOUSE")
	if address == "" {
		t.Skip("CACTUS_TEST_CLICKHOUSE is not set")
	}
	c := &ClickHouse{URL: address, Database: "test_" + telemetry.TraceOf(crn.NewUUID().String())}
	c.Writer = User{Name: "default", Password: os.Getenv("CACTUS_TEST_CLICKHOUSE_PASSWORD")}
	if err := c.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.exec(context.Background(), "DROP DATABASE "+c.Database, nil) })
	return c
}

func TestHistory(t *testing.T) {
	c, ctx := server(t), context.Background()
	if err := c.Create(ctx); err != nil {
		t.Fatalf("creating twice: %v", err)
	}
	project, other := crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject), crn.New(crn.ServiceProject, "", crn.Nil, crn.TypeProject)
	now := time.Now()
	call := func(p crn.CRN, fn string, status int, took time.Duration, start string) telemetry.Kept[telemetry.Call] {
		id := crn.NewUUID().String()
		return telemetry.Kept[telemetry.Call]{Row: telemetry.Call{Invocation: id, Trace: telemetry.TraceOf(id), Time: now, Project: p.ID.String(), Environment: "staging", Function: fn,
			Status: status, Total: took.Microseconds(), Start: start}, Expires: now.Add(time.Hour)}
	}
	awkward := "it's a \\ \"line\"\twith\nall of it {x:String} é"
	b := telemetry.Batch{Calls: []telemetry.Kept[telemetry.Call]{
		call(project, "a", 200, 10*time.Millisecond, "warm"), call(project, "a", 502, 3*time.Second, "cold"), call(project, "b", 200, time.Millisecond, "warm"), call(other, "a", 200, time.Millisecond, "warm"),
	}}
	first := b.Calls[0].Row
	b.Spans = []telemetry.Kept[telemetry.Span]{{Row: telemetry.Span{Trace: first.Trace, ID: "1", Invocation: first.Invocation, Project: first.Project, Name: "a", Time: now, Took: 5}, Expires: now.Add(time.Hour)}}
	b.Logs = []telemetry.Kept[telemetry.LogLine]{
		{Row: telemetry.LogLine{Seq: 1, Time: now, Project: project, Environment: "staging", Function: "a", Version: project, Invocation: first.Invocation, Level: "error", Message: awkward}, Expires: now.Add(time.Hour)},
		{Row: telemetry.LogLine{Seq: 2, Time: now.Add(time.Millisecond), Project: project, Environment: "staging", Function: "a", Version: project, Message: "second"}, Expires: now.Add(time.Hour)},
		{Row: telemetry.LogLine{Seq: 3, Time: now, Project: project, Message: "too old"}, Expires: now.Add(-time.Hour)},
	}
	if err := c.Write(ctx, b); err != nil {
		t.Fatal(err)
	}

	base := Filter{Project: project.ID.String(), Limit: 10}
	calls := func(change func(*Filter)) int {
		f := base
		change(&f)
		got, err := c.Calls(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	for name, c := range map[string]struct {
		want   int
		change func(*Filter)
	}{
		"project":    {3, func(*Filter) {}},
		"function":   {1, func(f *Filter) { f.Function = "b" }},
		"error":      {1, func(f *Filter) { f.Outcome = "error" }},
		"slow":       {1, func(f *Filter) { f.Outcome, f.Slow = "slow", time.Second }},
		"invocation": {1, func(f *Filter) { f.Invocation = first.Invocation }},
		"trace":      {1, func(f *Filter) { f.Trace = first.Trace }},
		"future":     {0, func(f *Filter) { f.Since = now.Add(time.Minute) }},
		"injection":  {0, func(f *Filter) { f.Function = "' OR 1=1 --" }},
	} {
		if got := calls(c.change); got != c.want {
			t.Errorf("%s: %d calls, want %d", name, got, c.want)
		}
	}
	got, _ := c.Calls(ctx, Filter{Project: first.Project, Invocation: first.Invocation, Limit: 1})
	if len(got) != 1 || got[0].Total != 10000 || got[0].Time.UnixMicro() != now.UnixMicro() {
		t.Errorf("%+v", got)
	}

	lines, err := c.Lines(ctx, base)
	if err != nil || len(lines) != 2 || lines[0].Message != awkward || lines[1].Message != "second" {
		t.Errorf("%v %+v", err, lines)
	}
	f := base
	f.Contains = "a \\ \"line\"\twith\nall"
	if lines, err := c.Lines(ctx, f); err != nil || len(lines) != 1 {
		t.Errorf("contains: %v %+v", err, lines)
	}
	f = base
	f.Trace = first.Trace
	if lines, err := c.Lines(ctx, f); err != nil || len(lines) != 1 || lines[0].Level != "error" {
		t.Errorf("trace: %v %+v", err, lines)
	}
	if spans, err := c.Spans(ctx, first.Trace); err != nil || len(spans) != 1 || spans[0].Took != 5 {
		t.Errorf("%v %+v", err, spans)
	}

	f = base
	f.Since, f.Until = now.Add(-time.Hour), now.Add(time.Hour)
	stats, err := c.Stats(ctx, f, 0)
	if err != nil || len(stats) != 2 || stats[0].Function != "a" || stats[0].Calls != 2 || stats[0].Errors != 1 || stats[0].Cold != 1 || stats[0].P99 < 1e6 {
		t.Errorf("%v %+v", err, stats)
	}
	if series, err := c.Stats(ctx, f, 5*time.Minute); err != nil || len(series) != 2 || series[0].Time == nil {
		t.Errorf("%v %+v", err, series)
	}
	if err := c.WriteUsage(ctx, []UsageRow{{Time: now, Project: first.Project, Function: "a", Instance: "i", CPU: 12.5, Memory: 1 << 20, Expires: now.Add(time.Hour).Unix()}}); err != nil {
		t.Fatal(err)
	}
	if usage, err := c.Usage(ctx, base); err != nil || len(usage) != 1 || usage[0].CPU != 12.5 {
		t.Errorf("%v %+v", err, usage)
	}

	if err := c.Forget(ctx, first.Project); err != nil {
		t.Fatal(err)
	}
	if n := calls(func(*Filter) {}); n != 0 {
		t.Errorf("%d calls are left", n)
	}
	if n := calls(func(f *Filter) { f.Project = other.ID.String() }); n != 1 {
		t.Error("another project lost its calls")
	}
}

func TestLinks(t *testing.T) {
	c, ctx := server(t), context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	mine, other, third := crn.NewUUID().String(), crn.NewUUID().String(), crn.NewUUID().String()
	now := time.Now()
	var b telemetry.Batch
	call := func(project, environment, function, parent string, status int, at time.Time) string {
		id := crn.NewUUID().String()
		b.Calls = append(b.Calls, telemetry.Kept[telemetry.Call]{Row: telemetry.Call{Invocation: id, Parent: parent, Time: at, Project: project, Environment: environment,
			Function: function, Status: status, Total: 1000}, Expires: now.Add(time.Hour)})
		return id
	}
	web := call(mine, "prod", "web", "", 200, now.Add(-20*time.Minute)) // it began before the period
	orders := call(mine, "prod", "orders", web, 200, now)
	call(mine, "prod", "orders", web, 502, now)
	call(mine, "prod", "web", orders, 200, now) // a loop
	call(other, "prod", "stock", orders, 200, now)
	theirs := call(other, "prod", "shop", "", 200, now)
	call(mine, "prod", "web", theirs, 200, now)
	call(third, "prod", "far", theirs, 200, now)                                  // has nothing to do with it
	call(mine, "prod", "orders", crn.NewUUID().String(), 200, now)                // its caller was not kept
	call(mine, "prod", "web", web, 200, now.Add(-30*time.Minute))                 // too old
	call(mine, "dev", "orders", call(mine, "dev", "web", "", 200, now), 200, now) // another environment
	if err := c.Write(ctx, b); err != nil {
		t.Fatal(err)
	}
	links, err := c.Links(ctx, Filter{Project: mine, Environment: "prod", Since: now.Add(-15 * time.Minute), Until: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Link{}
	for _, l := range links {
		got[l.FromFunction+">"+l.Function] = l
	}
	if len(got) != 4 || got["web>orders"].Calls != 2 || got["web>orders"].Errors != 1 || got["web>orders"].P95 != 1000 ||
		got["orders>web"].Calls != 1 || got["orders>stock"].Project != other || got["shop>web"].FromProject != other {
		t.Errorf("%+v", links)
	}
	if all, err := c.Links(ctx, Filter{Project: mine, Since: now.Add(-15 * time.Minute), Until: now.Add(time.Minute)}); err != nil || len(all) != 5 {
		t.Errorf("all environments: %v %+v", err, all)
	}
}

func TestErrorsDoNotShowTheQuery(t *testing.T) {
	c := &ClickHouse{URL: "http://127.0.0.1:1", Writer: User{"u", "hunter2"}}
	_, err := c.Calls(context.Background(), Filter{Project: "p", Function: "secret-name", Limit: 1})
	if err == nil || strings.Contains(err.Error(), "secret-name") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("%v", err)
	}
}
