package collection

import (
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/runs"
	"cmaestro-api/internal/stack"
	"context"
	"os"
	"runtime/debug"
)

// newStack lists the services that Cactus runs on, and what needs each of them.
func newStack(conns *Connections, registry string, past *history.ClickHouse, scheduler runs.Scheduler) *stack.Stack {
	s := &stack.Stack{Version: version(), Checks: []stack.Check{
		{Name: "api", Needed: "everything", Probe: func(context.Context) error { return nil }},
		{Name: "database", Needed: "everything: projects, access and what environments serve", Probe: func(ctx context.Context) error {
			db, err := conns.SQL.DB.DB()
			if err != nil {
				return err
			}
			return db.PingContext(ctx)
		}},
		{Name: "redis", Needed: "webhooks, and the status of builds", Probe: func(context.Context) error {
			_, err := conns.KeyVal.Exists("cactus-check")
			return err
		}},
		{Name: "store", Needed: "cached replies, WebSocket sessions and X-rays"},
		// It only writes when the bucket is empty or gone, as the start of the API does.
		{Name: "artifacts", Needed: "deployments: it keeps the source code", Probe: func(ctx context.Context) error {
			return conns.ArtifactStore.EnsureInitialRoot(ctx)
		}},
		{Name: "secrets", Needed: "secret variables, for deployments and cold starts"},
		{Name: "registry", Needed: "deployments and cold starts: it keeps the images", Probe: stack.Registry("", registry)},
		{Name: "builder", Needed: "deployments: it builds the images", Probe: stack.Builder("")},
		{Name: "history", Needed: "past calls, traces, graphs and the map"},
		{Name: "scheduler", Needed: "cron and queue triggers"},
	}}
	probe := func(name string, f func(context.Context) error) {
		for i := range s.Checks {
			if s.Checks[i].Name == name {
				s.Checks[i].Probe = f
			}
		}
	}
	if conns.Store != nil {
		probe("store", func(ctx context.Context) error { return conns.Store.Ping(ctx).Err() })
	}
	if addr := os.Getenv("CMAESTRO_OPENBAO_ADDR"); addr != "" {
		probe("secrets", stack.OpenBao(addr))
	}
	if scheduler.Installed() {
		probe("scheduler", scheduler.Ping)
	}
	if past != nil {
		probe("history", past.Ping)
	}
	return s
}

// version is the commit or the tag that this program was built from, if it knows.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}
