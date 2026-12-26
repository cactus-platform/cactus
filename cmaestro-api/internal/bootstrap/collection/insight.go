package collection

import (
	"cmaestro-api/internal/config"
	"cmaestro-api/internal/history"
	"cmaestro-api/internal/metrics"
	"cmaestro-api/internal/otlp"
	"cmaestro-api/internal/settings"
	"cmaestro-api/internal/usage"
	"cmaestro-api/internal/xray"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/serve/sandbox"
	keys "github.com/cactus-platform/cactus/settings"
	"github.com/redis/go-redis/v9"
)

// insight is everything that watches calls. None of it is in their way.
type insight struct {
	collector *telemetry.Collector
	history   *history.ClickHouse // nil when nothing is kept
	reports   xray.Reports
	stop      context.CancelFunc
	server    *http.Server
}

// longestLogs is how many lines an X-ray has.
const longestLogs = 200

func newInsight(cfg config.InsightRuntimeConfig, store *redis.Client, numbers *settings.Settings, logs *telemetry.Memory, pool *sandbox.Pool, versions catalog.Store) (*insight, error) {
	ctx, stop := context.WithCancel(context.Background())
	switches := func(ctx context.Context, project string) (telemetry.Switches, error) {
		set, err := numbers.For(ctx, project)
		return invoke.SwitchesOf(set), err
	}
	in := &insight{stop: stop, reports: &xray.Memory{}, collector: &telemetry.Collector{Switches: switches}}
	if store != nil {
		in.reports = xray.Store{Client: store}
	}
	in.collector.Report = func(ctx context.Context, r *telemetry.Report, keep time.Duration) error {
		if lines, err := logs.Recent(ctx, telemetry.Filter{Invocation: r.Invocation}, longestLogs); err == nil {
			r.Logs = lines
		}
		r.Code = codeOf(ctx, versions, r.Version)
		return in.reports.Save(ctx, r, keep)
	}

	if cfg.ClickHouse != "" {
		in.history = &history.ClickHouse{URL: cfg.ClickHouse, Database: cfg.Database, Writer: history.User(cfg.Writer), Reader: history.User(cfg.Reader),
			Client: &http.Client{Timeout: 30 * time.Second}}
		in.collector.History = in.history.Write
		logs.Tap = in.collector.Line
		go in.history.CreateSoon(ctx, func(err error) { log.Printf("WARNING: the history of calls is not ready: %v", err) })
	}
	if cfg.OTLP != "" {
		header, err := otlp.Headers(cfg.OTLPHeaders)
		if err != nil {
			stop()
			return nil, err
		}
		in.collector.Export = (&otlp.Exporter{URL: cfg.OTLP, Header: header}).Export
	}
	if cfg.Metrics != "" {
		m := &metrics.Metrics{Gauges: gauges(in.collector, logs, pool)}
		in.collector.Count = m.Count
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m)
		in.server = &http.Server{Addr: cfg.Metrics, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go func() {
			if err := in.server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				log.Printf("WARNING: metrics are not served: %v", err)
			}
		}()
	}
	log.Printf("Insight: history=%t export=%t metrics=%t", in.history != nil, cfg.OTLP != "", cfg.Metrics != "")
	in.collector.Start()
	if in.history != nil {
		sampler := &usage.Sampler{
			Every: func(ctx context.Context) time.Duration {
				set, err := numbers.For(ctx, "")
				if err != nil {
					return 0
				}
				return set.Duration(keys.TelemetryUsageEvery)
			},
			Live: pool.Live, Read: usageReader(), Switches: switches, Store: in.history.WriteUsage,
		}
		go sampler.Run(ctx)
	}
	return in, nil
}

// close writes what is still waiting.
func (in *insight) close() {
	in.collector.Close()
	in.stop()
	if in.server != nil {
		_ = in.server.Close()
	}
}

func usageReader() func(context.Context) (map[string]usage.Reading, error) {
	if os.Getenv("CMAESTRO_SANDBOX") == "pod" {
		return usage.Pods(os.Getenv("CMAESTRO_KUBECTL_BIN"), os.Getenv("CMAESTRO_KUBE_CONTEXT"), firstEnv("CMAESTRO_FUNCTIONS_NAMESPACE", "cactus-functions"))
	}
	return usage.Docker(os.Getenv("CMAESTRO_DOCKER_BIN"))
}

// codeOf tells what an X-ray says about the version that ran.
func codeOf(ctx context.Context, versions catalog.Store, version string) any {
	id, err := crn.ParseUUID(version)
	if err != nil {
		return nil // the call did not get as far as a version
	}
	v, err := versions.Version(ctx, crn.CRN{ID: id})
	if err != nil {
		return nil
	}
	return map[string]any{"image": v.Image, "file": v.Spec.File, "line": v.Spec.Line, "network": v.Spec.Network, "isolation": v.Spec.Isolation, "middlewares": v.Spec.Middlewares}
}

func gauges(c *telemetry.Collector, logs *telemetry.Memory, pool *sandbox.Pool) []metrics.Gauge {
	lost := func(kind int) func() float64 { return func() float64 { return float64(c.Dropped(kind)) } }
	return []metrics.Gauge{
		{Name: "cactus_instances_idle", Help: "Instances that wait for a call.", Read: func() float64 { n, _, _ := pool.Stats(); return float64(n) }},
		{Name: "cactus_instances_busy", Help: "Instances that serve a call.", Read: func() float64 { _, n, _ := pool.Stats(); return float64(n) }},
		{Name: "cactus_instances_warm_wanted", Help: "Instances that functions ask to keep warm.", Read: func() float64 { _, _, n := pool.Stats(); return float64(n) }},
		{Name: "cactus_telemetry_dropped_calls_total", Help: "Calls that were not observed because the collector was full.", Counter: true, Read: lost(telemetry.DroppedCalls)},
		{Name: "cactus_telemetry_dropped_lines_total", Help: "Log lines that were not kept because the collector was full.", Counter: true, Read: lost(telemetry.DroppedLines)},
		{Name: "cactus_telemetry_dropped_rows_total", Help: "Rows that the history or the export refused.", Counter: true, Read: lost(telemetry.DroppedRows)},
		{Name: "cactus_telemetry_dropped_reports_total", Help: "X-rays that were not kept.", Counter: true, Read: lost(telemetry.DroppedReports)},
		{Name: "cactus_log_lines_missed_total", Help: "Log lines that slow readers of the live tail missed.", Counter: true, Read: func() float64 { return float64(logs.Dropped()) }},
	}
}
