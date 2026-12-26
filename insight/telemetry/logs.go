// Package telemetry carries what happened at run time, starting with logs.
package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// LogLine is one line of function output, tagged with the CRNs every other
// telemetry signal also carries so views can pivot between them.
type LogLine struct {
	Seq         uint64    `json:"seq"` // assigned by the bus, increases per bus
	Time        time.Time `json:"time"`
	Project     crn.CRN   `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Version     crn.CRN   `json:"version"`
	Invocation  string    `json:"invocation,omitempty"`
	Level       string    `json:"level,omitempty"` // of a line that is JSON and has one
	Message     string    `json:"message"`
}

// Filter selects log lines. Zero fields match everything.
type Filter struct {
	Project     crn.CRN // zero matches all projects
	Environment string
	Function    string
	Invocation  string
	Contains    string
	Level       string
	Since       time.Time
	Until       time.Time
}

// Match reports whether l passes the filter.
func (f Filter) Match(l LogLine) bool {
	if !f.Project.IsZero() && f.Project != l.Project {
		return false
	}
	if f.Environment != "" && f.Environment != l.Environment {
		return false
	}
	if f.Function != "" && f.Function != l.Function {
		return false
	}
	if f.Invocation != "" && f.Invocation != l.Invocation {
		return false
	}
	if f.Level != "" && f.Level != l.Level || !f.Since.IsZero() && l.Time.Before(f.Since) || !f.Until.IsZero() && !l.Time.Before(f.Until) {
		return false
	}
	return f.Contains == "" || strings.Contains(l.Message, f.Contains)
}

// Subscription describes what a subscriber wants.
type Subscription struct {
	Filter Filter
	// After replays retained lines with Seq greater than this before going live.
	// Zero replays Backlog most recent matching lines instead (see Backlog).
	After uint64
	// Backlog is how many recent matching lines to replay when After is zero.
	Backlog int
}

// LevelOf reads the level of a structured line, such as {"level": "error", ...}.
func LevelOf(message string) string {
	if !strings.HasPrefix(message, "{") {
		return ""
	}
	var l struct {
		Level    string `json:"level"`
		Severity string `json:"severity"`
	}
	if json.Unmarshal([]byte(message), &l) != nil {
		return ""
	}
	level := strings.ToLower(cmp.Or(l.Level, l.Severity))
	if level == "warn" {
		level = "warning"
	}
	return level[:min(len(level), 16)]
}

// Bus distributes log lines. The in-memory Bus serves one process; a Kafka
// backed implementation (partitioned by tenant and function) serves a cluster.
type Bus interface {
	// Publish never blocks the caller.
	Publish(l LogLine)
	// Subscribe returns lines until ctx ends, then closes the channel.
	Subscribe(ctx context.Context, s Subscription) <-chan LogLine
	// Recent returns the last n retained lines that match, oldest first.
	Recent(ctx context.Context, f Filter, n int) ([]LogLine, error)
}
