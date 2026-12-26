package telemetry

import (
	"cmaestro-api/internal/api/transport/http/response"
	"cmaestro-api/internal/history"
	"net/http"
	"time"

	"github.com/cactus-platform/cactus/access"
)

const (
	defaultMap = 15 * time.Minute
	longestMap = 24 * time.Hour
)

// end is a function on one side of a call. One that the caller may not see is
// only hidden: its project is not named.
type end struct {
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Function    string `json:"function,omitempty"`
	Hidden      bool   `json:"hidden,omitempty"`
}

type linkView struct {
	From   end     `json:"from"`
	To     end     `json:"to"`
	Calls  uint64  `json:"calls"`
	Errors uint64  `json:"errors"`
	P95    float64 `json:"p95_us"`
}

type mapView struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
	// Functions are those of the project that were called, by anyone.
	Functions []history.Stat `json:"functions"`
	Links     []linkView     `json:"links"`
}

// links handles GET /map.
func (h *Handler) links(w http.ResponseWriter, r *http.Request) {
	f, ok := filter(w, r)
	if !ok {
		return
	}
	now := time.Now()
	f.Function, f.Until = "", now
	if f.Since.IsZero() {
		f.Since = now.Add(-defaultMap)
	}
	if age := now.Sub(f.Since); age > longestMap+time.Minute || age <= 0 {
		bad(w, "since must be 24h ago at most")
		return
	}
	if !h.kept(w) {
		return
	}
	links, err := h.History.Links(r.Context(), f)
	if err != nil {
		broken(w, err)
		return
	}
	sums := f // these are kept by the minute
	sums.Since, sums.Until = f.Since.Truncate(time.Minute), now.Add(time.Minute)
	functions, err := h.History.Stats(r.Context(), sums, 0)
	if err != nil {
		broken(w, err)
		return
	}
	response.OK(w, mapView{Since: f.Since.UTC(), Until: now.UTC(), Functions: functions, Links: visible(links, func(project, environment, function string) bool {
		return may(r, access.TelemetryRead, project, environment, function)
	})})
}

// visible hides the functions that sees refuses, and makes one link of those that
// look the same then. Their p95 is the highest one.
func visible(links []history.Link, sees func(project, environment, function string) bool) []linkView {
	show := func(project, environment, function string) end {
		if !sees(project, environment, function) {
			return end{Hidden: true}
		}
		return end{Project: project, Environment: environment, Function: function}
	}
	out := []linkView{}
	at := map[[2]end]int{}
	for _, l := range links {
		from, to := show(l.FromProject, l.FromEnvironment, l.FromFunction), show(l.Project, l.Environment, l.Function)
		if from.Hidden && to.Hidden {
			continue
		}
		i, ok := at[[2]end{from, to}]
		if !ok {
			i = len(out)
			at[[2]end{from, to}] = i
			out = append(out, linkView{From: from, To: to})
		}
		out[i].Calls, out[i].Errors, out[i].P95 = out[i].Calls+l.Calls, out[i].Errors+l.Errors, max(out[i].P95, l.P95)
	}
	return out
}
