package metrics

import (
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

func TestWrite(t *testing.T) {
	m := &Metrics{Gauges: []Gauge{{Name: "cactus_x", Help: "x.", Read: func() float64 { return 2 }}}}
	for _, took := range []time.Duration{5 * time.Millisecond, 20 * time.Millisecond, 2 * time.Minute} {
		m.Count(&telemetry.Observation{Environment: `a"b`, Function: "f", Status: 200, Start: "warm", Reached: true, Total: took})
	}
	m.Count(&telemetry.Observation{Environment: `a"b`, Function: "f", Status: 404})
	var b strings.Builder
	if err := m.Write(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"cactus_x 2\n", `environment="a\"b",function="f",status="2xx",start="warm"} 3`, `status="4xx",start="refused"} 1`,
		`le="0.005"} 2`, `le="0.025"} 3`, `le="60"} 3`, `le="+Inf"} 4`, `_count{`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%s is missing in\n%s", want, b.String())
		}
	}
}
