// Package settings lists every number that can be changed while Cactus runs, with
// its default and the range it may have. No other code holds such a number.
//
// It knows nothing of databases: the API loads the values, and hands a Set to
// whoever needs one. The zero Set has the defaults.
package settings

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind says how the value of a key is written.
type Kind int

const (
	Count    Kind = iota // 20
	Duration             // 30s
	Size                 // 1MiB
	Percent              // 80%
)

// Key is one setting. Values are whole numbers: nanoseconds, bytes, percents.
type Key struct {
	Name              string
	Kind              Kind
	Default, Min, Max int64
	// Platform keys are about the whole platform: a project cannot have its own.
	Platform bool
	// Locked keys keep their default in cactus.yaml until an admin sets a maximum.
	Locked bool
	About  string
}

const (
	kib = 1 << 10
	mib = 1 << 20

	second = int64(time.Second)
	minute = int64(time.Minute)
	hour   = int64(time.Hour)
)

// The keys. The protocol between Cactus and a function has lines of 16 MiB at
// most, in which bytes take a third more room: hence the 10 MiB.
var (
	CallTimeout     = Key{Name: "call.timeout", Kind: Duration, Default: 30 * second, Min: second, Max: 24 * hour, About: "how long a call may take when the function does not say"}
	CallMaxBody     = Key{Name: "call.max_body", Kind: Size, Default: mib, Min: kib, Max: 10 * mib, About: "largest request body"}
	CallMaxResponse = Key{Name: "call.max_response", Kind: Size, Default: 6 * mib, Min: kib, Max: 10 * mib, About: "largest response that is not streamed; for Python, only when set"}

	PoolMaxIdle = Key{Name: "pool.max_idle", Kind: Count, Default: 4, Min: 0, Max: 256, About: "idle instances kept per function and environment"}
	PoolIdleTTL = Key{Name: "pool.idle_ttl", Kind: Duration, Default: 5 * minute, Min: second, Max: 24 * hour, About: "how long an instance may stay idle"}
	PoolMaxWarm = Key{Name: "pool.max_warm", Kind: Count, Default: 16, Min: 0, Max: 256, About: "most instances that 'warm' can keep alive per function and environment"}

	CacheMaxTTL        = Key{Name: "cache.max_ttl", Kind: Duration, Default: 24 * hour, Min: 0, Max: 30 * 24 * hour, About: "longest time a reply may stay cached; 0s turns the cache off"}
	CacheMaxReply      = Key{Name: "cache.max_reply", Kind: Size, Default: mib, Min: kib, Max: 10 * mib, About: "largest reply that is cached"}
	CacheCompressAbove = Key{Name: "cache.compress_above", Kind: Size, Default: kib, Min: 0, Max: 10 * mib, About: "cached text above this size is stored compressed"}

	StreamMaxOpen   = Key{Name: "stream.max_open", Kind: Count, Default: 20, Min: 0, Max: 10000, About: "open streams per function and environment; each holds an instance"}
	StreamHeartbeat = Key{Name: "stream.heartbeat", Kind: Duration, Default: 15 * second, Min: second, Max: hour, About: "how often an idle event stream or WebSocket shows that it is alive"}

	WebSocketMaxStateful = Key{Name: "websocket.max_stateful", Kind: Count, Default: 20, Min: 0, Max: 10000, About: "open connections per stateful function and environment; each holds an instance"}
	WebSocketMaxMessage  = Key{Name: "websocket.max_message", Kind: Size, Default: mib, Min: kib, Max: 10 * mib, About: "largest message in either direction"}

	SessionMaxSize      = Key{Name: "session.max_size", Kind: Size, Default: 64 * kib, Min: 2, Max: 10 * mib, About: "largest session of one connection, as JSON"}
	SessionProjectShare = Key{Name: "session.project_share", Kind: Percent, Default: 50, Min: 0, Max: 100, About: "how much of the store the sessions of a project may fill before its new connections are refused"}
	SessionRefuseAbove  = Key{Name: "session.refuse_above", Kind: Percent, Default: 80, Min: 0, Max: 100, Platform: true, About: "how full of sessions the store may be before every new connection is refused"}

	RunsMaxDepth = Key{Name: "runs.max_depth", Kind: Count, Default: 10, Min: 0, Max: 1000, About: "Runs that may lead to one another, one after the other"}
	RunsTimeout  = Key{Name: "runs.timeout", Kind: Duration, Default: hour, Min: second, Max: 30 * 24 * hour, About: "how long Runs may go on leading to others; requested delays do not count"}
	RunsMaxTotal = Key{Name: "runs.max_total", Kind: Count, Default: 1000, Min: 1, Max: 1000000, About: "Runs that one may lead to, counting every branch"}

	WorkflowTimeout  = Key{Name: "workflow.timeout", Kind: Duration, Default: 30 * 24 * hour, Min: second, Max: 365 * 24 * hour, About: "how long a workflow may take, its waits included"}
	WorkflowMaxSteps = Key{Name: "workflow.max_steps", Kind: Count, Default: 1000, Min: 1, Max: 100000, About: "steps that one workflow may begin"}

	// Telemetry is off until an admin allows it, and a project or the admin asks for it.
	TelemetryCallsKeep    = Key{Name: "telemetry.calls_keep", Kind: Duration, Default: 0, Min: 0, Max: 365 * 24 * hour, Locked: true, About: "how long the history of calls and their traces is kept; 0s keeps none"}
	TelemetryLogsKeep     = Key{Name: "telemetry.logs_keep", Kind: Duration, Default: 0, Min: 0, Max: 365 * 24 * hour, Locked: true, About: "how long the output of functions is kept; 0s keeps only the last lines, in memory"}
	TelemetryTracesSample = Key{Name: "telemetry.traces_sample", Kind: Percent, Default: 0, Min: 0, Max: 100, Locked: true, About: "how many traces are kept, besides failed and slow calls; 0% keeps none at all"}
	TelemetryDebugKeep    = Key{Name: "telemetry.debug_keep", Kind: Duration, Default: 0, Min: 0, Max: hour, Locked: true, About: "how long the X-ray of a debug call is kept; 0s refuses debug calls"}
	TelemetrySlow         = Key{Name: "telemetry.slow", Kind: Duration, Default: second, Min: int64(time.Millisecond), Max: 24 * hour, About: "calls that take longer count as slow, and keep their trace"}
	TelemetryUsageEvery   = Key{Name: "telemetry.usage_every", Kind: Duration, Default: 0, Min: 0, Max: hour, Platform: true, About: "how often the CPU and memory of instances are measured; 0s never does"}

	EnvRefresh = Key{Name: "env.refresh", Kind: Duration, Default: 30 * second, Min: second, Max: hour, Platform: true, About: "how soon a rotated secret reaches new instances"}
)

// Keys lists every key, in the order they are shown.
var Keys = []Key{
	CallTimeout, CallMaxBody, CallMaxResponse,
	PoolMaxIdle, PoolIdleTTL, PoolMaxWarm,
	CacheMaxTTL, CacheMaxReply, CacheCompressAbove,
	StreamMaxOpen, StreamHeartbeat,
	WebSocketMaxStateful, WebSocketMaxMessage,
	SessionMaxSize, SessionProjectShare, SessionRefuseAbove,
	RunsMaxDepth, RunsTimeout, RunsMaxTotal,
	WorkflowTimeout, WorkflowMaxSteps,
	TelemetryCallsKeep, TelemetryLogsKeep, TelemetryTracesSample, TelemetryDebugKeep, TelemetrySlow, TelemetryUsageEvery,
	EnvRefresh,
}

// Find returns the key of a name.
func Find(name string) (Key, bool) {
	i := slices.IndexFunc(Keys, func(k Key) bool { return k.Name == name })
	if i < 0 {
		return Key{}, false
	}
	return Keys[i], true
}

var units = []struct {
	name string
	size int64
}{{"KiB", kib}, {"MiB", mib}, {"GiB", 1 << 30}, {"Ki", kib}, {"Mi", mib}, {"Gi", 1 << 30}, {"B", 1}, {"", 1}}

// Parse reads a value as people write it, and checks its range.
func (k Key) Parse(s string) (int64, error) {
	s = strings.TrimSpace(s)
	var v int64
	var err error
	want := "a whole number"
	switch k.Kind {
	case Duration:
		want = "a duration such as 30s or 5m"
		var d time.Duration
		d, err = time.ParseDuration(s)
		v = int64(d)
	case Size:
		want = "a size such as 64KiB or 1MiB"
		for _, u := range units {
			if number, ok := strings.CutSuffix(s, u.name); ok {
				if v, err = strconv.ParseInt(strings.TrimSpace(number), 10, 64); err == nil && v > math.MaxInt64/u.size {
					err = strconv.ErrRange
				}
				v *= u.size
				break
			}
		}
	case Percent:
		want = "a percentage such as 80%"
		v, err = strconv.ParseInt(strings.TrimSuffix(s, "%"), 10, 64)
	default:
		v, err = strconv.ParseInt(s, 10, 64)
	}
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not %s", k.Name, s, want)
	}
	if v < k.Min || v > k.Max {
		return 0, fmt.Errorf("%s: %s is not between %s and %s", k.Name, s, k.Format(k.Min), k.Format(k.Max))
	}
	return v, nil
}

// Format writes a value so that Parse reads it back.
func (k Key) Format(v int64) string {
	switch k.Kind {
	case Duration:
		s := time.Duration(v).String()
		if strings.HasSuffix(s, "m0s") {
			s = strings.TrimSuffix(s, "0s")
		}
		if strings.HasSuffix(s, "h0m") {
			s = strings.TrimSuffix(s, "0m")
		}
		return s
	case Size:
		switch {
		case v >= mib && v%mib == 0:
			return fmt.Sprintf("%dMiB", v/mib)
		case v >= kib && v%kib == 0:
			return fmt.Sprintf("%dKiB", v/kib)
		}
		return fmt.Sprintf("%dB", v)
	case Percent:
		return fmt.Sprintf("%d%%", v)
	}
	return strconv.FormatInt(v, 10)
}

// Set holds the values that apply to one project, or to the platform.
type Set struct{ values map[string]int64 }

// Get returns the value of a key, its default when nothing sets it.
func (s Set) Get(k Key) int64 {
	if v, ok := s.values[k.Name]; ok {
		return v
	}
	return k.Default
}

// Int is Get for counts, sizes and percents.
func (s Set) Int(k Key) int { return int(s.Get(k)) }

// Duration is Get for durations.
func (s Set) Duration(k Key) time.Duration { return time.Duration(s.Get(k)) }

// Has reports whether something sets the key.
func (s Set) Has(k Key) bool {
	_, ok := s.values[k.Name]
	return ok
}

// With returns a copy of s in which a key has a value.
func (s Set) With(k Key, v int64) Set {
	out := Set{values: map[string]int64{k.Name: v}}
	for name, v := range s.values {
		if name != k.Name {
			out.values[name] = v
		}
	}
	return out
}
