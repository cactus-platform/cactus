// Package metrics counts calls and writes them the way Prometheus reads them.
package metrics

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

// bounds of the histogram, in seconds.
var bounds = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60}

// mostFunctions bounds the number of series. The others are counted together.
const mostFunctions = 2000

type function struct{ project, environment, name string }

type outcome struct {
	function
	status string // 2xx, 4xx, ...
	start  string
}

type histogram struct {
	buckets []uint64 // not added up
	sum     float64
	count   uint64
}

// Gauge is a value that is read when Prometheus asks.
type Gauge struct {
	Name, Help string
	Counter    bool // it only grows
	Read       func() float64
}

// Metrics counts calls.
type Metrics struct {
	Gauges []Gauge

	mu       sync.Mutex
	known    map[function]bool
	calls    map[outcome]uint64
	duration map[function]*histogram
}

// Count adds a call.
func (m *Metrics) Count(o *telemetry.Observation) {
	f := function{o.Project.ID.String(), o.Environment, o.Function}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.known == nil {
		m.known, m.calls, m.duration = map[function]bool{}, map[outcome]uint64{}, map[function]*histogram{}
	}
	if !m.known[f] {
		if len(m.known) >= mostFunctions {
			f = function{"other", "other", "other"}
		}
		m.known[f] = true
	}
	start := o.Start
	if !o.Reached {
		start = "refused"
	}
	m.calls[outcome{f, strconv.Itoa(o.Status/100) + "xx", start}]++
	h := m.duration[f]
	if h == nil {
		h = &histogram{buckets: make([]uint64, len(bounds))}
		m.duration[f] = h
	}
	took := o.Total.Seconds()
	if i, _ := slices.BinarySearch(bounds, took); i < len(bounds) {
		h.buckets[i]++
	}
	h.sum += took
	h.count++
}

var quote = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func (f function) labels() string {
	return fmt.Sprintf(`project="%s",environment="%s",function="%s"`, quote.Replace(f.project), quote.Replace(f.environment), quote.Replace(f.name))
}

func (f function) compare(g function) int {
	return cmp.Or(cmp.Compare(f.project, g.project), cmp.Compare(f.environment, g.environment), cmp.Compare(f.name, g.name))
}

// Write writes every metric.
func (m *Metrics) Write(out io.Writer) error {
	w := bufio.NewWriter(out)
	number := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	for _, g := range m.Gauges {
		kind := "gauge"
		if g.Counter {
			kind = "counter"
		}
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %s\n", g.Name, g.Help, g.Name, kind, g.Name, number(g.Read()))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fmt.Fprint(w, "# HELP cactus_calls_total Calls of functions, refused ones included.\n# TYPE cactus_calls_total counter\n")
	for _, o := range slices.SortedFunc(maps.Keys(m.calls), func(a, b outcome) int {
		return cmp.Or(a.compare(b.function), cmp.Compare(a.status, b.status), cmp.Compare(a.start, b.start))
	}) {
		fmt.Fprintf(w, "cactus_calls_total{%s,status=\"%s\",start=\"%s\"} %d\n", o.labels(), o.status, o.start, m.calls[o])
	}
	fmt.Fprint(w, "# HELP cactus_call_duration_seconds How long calls took.\n# TYPE cactus_call_duration_seconds histogram\n")
	for _, f := range slices.SortedFunc(maps.Keys(m.duration), function.compare) {
		h, labels, below := m.duration[f], f.labels(), uint64(0)
		for i, b := range bounds {
			below += h.buckets[i]
			fmt.Fprintf(w, "cactus_call_duration_seconds_bucket{%s,le=\"%s\"} %d\n", labels, number(b), below)
		}
		fmt.Fprintf(w, "cactus_call_duration_seconds_bucket{%s,le=\"+Inf\"} %d\ncactus_call_duration_seconds_sum{%s} %s\ncactus_call_duration_seconds_count{%s} %d\n", labels, h.count, labels, number(h.sum), labels, h.count)
	}
	return w.Flush()
}

// ServeHTTP answers Prometheus.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_ = m.Write(w)
}
