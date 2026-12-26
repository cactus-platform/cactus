package history

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/google/uuid"
)

type callRow struct {
	telemetry.Call
	Expires int64 `json:"expires"`
}

type spanRow struct {
	telemetry.Span
	Expires int64 `json:"expires"`
}

// Line is a log line as the history keeps it.
type Line struct {
	Seq         uint64    `json:"seq"`
	Time        time.Time `json:"time"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Version     string    `json:"version"`
	Invocation  string    `json:"invocation"`
	Level       string    `json:"level"`
	Message     string    `json:"message"`
}

type lineRow struct {
	Line
	Expires int64 `json:"expires"`
}

// UsageRow is what one instance used at a time.
type UsageRow struct {
	Time        time.Time `json:"time"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Instance    string    `json:"instance"`
	CPU         float64   `json:"cpu_percent"` // of one core
	Memory      int64     `json:"memory"`
	Expires     int64     `json:"expires"`
}

// Write stores a batch. The kinds do not depend on each other: one that fails
// does not stop the others.
func (c *ClickHouse) Write(ctx context.Context, b telemetry.Batch) error {
	calls := make([]callRow, len(b.Calls))
	for i, r := range b.Calls {
		calls[i] = callRow{r.Row, r.Expires.Unix()}
	}
	spans := make([]spanRow, len(b.Spans))
	for i, r := range b.Spans {
		spans[i] = spanRow{r.Row, r.Expires.Unix()}
	}
	lines := make([]lineRow, len(b.Logs))
	for i, r := range b.Logs {
		l := r.Row
		lines[i] = lineRow{Line{Seq: l.Seq, Time: l.Time.UTC(), Project: l.Project.ID.String(), Environment: l.Environment, Function: l.Function,
			Version: l.Version.ID.String(), Invocation: l.Invocation, Level: l.Level, Message: l.Message}, r.Expires.Unix()}
	}
	return errors.Join(insert(ctx, c, "calls", calls), insert(ctx, c, "spans", spans), insert(ctx, c, "logs", lines))
}

// WriteUsage stores measurements of instances.
func (c *ClickHouse) WriteUsage(ctx context.Context, rows []UsageRow) error {
	return insert(ctx, c, "usage", rows)
}

// Filter selects calls or lines of one project. Zero fields match everything.
type Filter struct {
	Project     string
	Environment string
	Function    string
	Invocation  string
	Trace       string
	Level       string // lines only
	Contains    string // lines only
	Outcome     string // calls only: "error", "refused", "slow" or "cold"
	Slow        time.Duration
	Since       time.Time
	Until       time.Time
	Limit       int
}

// where returns the conditions of f, which always name the project.
func (f Filter) where() (string, params) {
	p := params{"project": f.Project}
	parts := []string{"project = {project:UUID}", "expires > now()"}
	add := func(name, value, condition string) {
		if value != "" {
			p[name] = value
			parts = append(parts, condition)
		}
	}
	add("environment", f.Environment, "environment = {environment:String}")
	add("function", f.Function, "function = {function:String}")
	add("level", f.Level, "level = {level:String}")
	add("contains", f.Contains, "position(message, {contains:String}) > 0")
	if !f.Since.IsZero() {
		add("since", micros(f.Since), "time >= fromUnixTimestamp64Micro({since:Int64}, 'UTC')")
	}
	if !f.Until.IsZero() {
		add("until", micros(f.Until), "time < fromUnixTimestamp64Micro({until:Int64}, 'UTC')")
	}
	switch f.Outcome {
	case "error":
		parts = append(parts, "status >= 500")
	case "refused":
		parts = append(parts, "failed != ''")
	case "cold":
		parts = append(parts, "start = 'cold'")
	case "slow":
		add("slow", strconv.FormatInt(f.Slow.Microseconds(), 10), "total_us > {slow:Int64}")
	}
	return strings.Join(parts, " AND "), p
}

func micros(t time.Time) string { return strconv.FormatInt(t.UnixMicro(), 10) }

// near limits a search for an invocation to the time that its id contains: ids
// are UUIDs of version 7. A call can last a day, so its lines may come later.
func near(invocation string, p params) (string, error) {
	id, err := uuid.Parse(invocation)
	if err != nil {
		return "", fmt.Errorf("history: %q is not the id of an invocation", invocation)
	}
	if id.Version() != 7 {
		return "true", nil
	}
	sec, nsec := id.Time().UnixTime()
	at := time.Unix(sec, nsec)
	p["from"], p["to"] = micros(at.Add(-time.Minute)), micros(at.Add(25*time.Hour))
	return "time >= fromUnixTimestamp64Micro({from:Int64}, 'UTC') AND time < fromUnixTimestamp64Micro({to:Int64}, 'UTC')", nil
}

const callColumns = "toString(invocation) AS invocation, trace, parent, connection, time, toString(project) AS project, environment, function, version, release, method, route, caller, start, why, container, failed, status, error_code, exit, total_us, instance_us, handler_us, first_byte_us, bytes_in, bytes_out, cpu_us, memory"

// Calls returns the last calls that match, newest first.
func (c *ClickHouse) Calls(ctx context.Context, f Filter) ([]telemetry.Call, error) {
	f.Level, f.Contains = "", ""
	where, p := f.where()
	if f.Trace != "" {
		where, p["trace"] = where+" AND trace = {trace:String}", f.Trace
	}
	if f.Invocation != "" {
		cond, err := near(f.Invocation, p)
		if err != nil {
			return nil, err
		}
		where, p["invocation"] = where+" AND "+cond+" AND invocation = {invocation:UUID}", f.Invocation
	}
	return query[telemetry.Call](ctx, c, "SELECT "+callColumns+" FROM (SELECT * FROM "+c.database()+".calls WHERE "+where+" ORDER BY time DESC LIMIT "+strconv.Itoa(f.Limit)+") ORDER BY time DESC", p)
}

// Lines returns the last lines that match, oldest first.
func (c *ClickHouse) Lines(ctx context.Context, f Filter) ([]Line, error) {
	where, p := f.where()
	if f.Invocation != "" {
		cond, err := near(f.Invocation, p)
		if err != nil {
			return nil, err
		}
		where, p["invocation"] = where+" AND "+cond+" AND invocation = {invocation:String}", f.Invocation
	}
	if f.Trace != "" {
		where, p["trace"] = where+" AND invocation IN (SELECT toString(invocation) FROM "+c.database()+".calls WHERE project = {project:UUID} AND trace = {trace:String})", f.Trace
	}
	return query[Line](ctx, c, "SELECT seq, time, toString(project) AS project, environment, function, version, invocation, level, message FROM (SELECT * FROM "+c.database()+".logs WHERE "+where+" ORDER BY time DESC, seq DESC LIMIT "+strconv.Itoa(f.Limit)+") ORDER BY time, seq", p)
}

// Spans returns a trace, whichever projects it went through: the caller decides
// which of them may be shown.
func (c *ClickHouse) Spans(ctx context.Context, trace string) ([]telemetry.Span, error) {
	return query[telemetry.Span](ctx, c, "SELECT trace, span, parent, toString(invocation) AS invocation, toString(project) AS project, environment, function, name, time, took_us, error FROM (SELECT * FROM "+c.database()+".spans WHERE trace = {trace:String} AND expires > now() ORDER BY time LIMIT 10000) ORDER BY time, took_us DESC", params{"trace": trace})
}

// Stat sums up the calls of a function.
type Stat struct {
	Time        *time.Time `json:"time,omitempty"` // of a series
	Environment string     `json:"environment"`
	Function    string     `json:"function"`
	Calls       uint64     `json:"calls"`
	Errors      uint64     `json:"errors"`
	Refused     uint64     `json:"refused"`
	Cold        uint64     `json:"cold"`
	Cached      uint64     `json:"cached"`
	P50         float64    `json:"p50_us"`
	P95         float64    `json:"p95_us"`
	P99         float64    `json:"p99_us"`
}

// Stats sums up a project per function, from whole minutes. With a step it
// returns a series instead of one row per function.
func (c *ClickHouse) Stats(ctx context.Context, f Filter, step time.Duration) ([]Stat, error) {
	p := params{"project": f.Project, "since": strconv.FormatInt(f.Since.Unix(), 10), "until": strconv.FormatInt(f.Until.Unix(), 10)}
	where := "project = {project:UUID} AND minute >= toDateTime({since:Int64}, 'UTC') AND minute < toDateTime({until:Int64}, 'UTC')"
	if f.Environment != "" {
		where, p["environment"] = where+" AND environment = {environment:String}", f.Environment
	}
	if f.Function != "" {
		where, p["function"] = where+" AND function = {function:String}", f.Function
	}
	at, group, order := "", "environment, function", "n DESC"
	if step > 0 {
		p["step"] = strconv.FormatInt(int64(step.Seconds()), 10)
		at, group, order = "toDateTime(intDiv(toUnixTimestamp(minute), {step:Int64}) * {step:Int64}, 'UTC') AS at, ", "at, environment, function", "at, n DESC"
	}
	inner := "SELECT " + at + "environment, function, sum(calls) AS n, sum(errors) AS e, sum(refused) AS r, sum(cold) AS k, sum(cached) AS h, quantilesTDigestMerge(0.5, 0.95, 0.99)(took) AS q FROM " +
		c.database() + ".minutes WHERE " + where + " GROUP BY " + group + " ORDER BY " + order + " LIMIT 10000"
	outer := "environment, function, n AS calls, e AS errors, r AS refused, k AS cold, h AS cached, q[1] AS p50_us, q[2] AS p95_us, q[3] AS p99_us"
	if step > 0 {
		outer = "at AS time, " + outer
	}
	return query[Stat](ctx, c, "SELECT "+outer+" FROM ("+inner+")", p)
}

// Link sums up the calls that one function made to another.
type Link struct {
	FromProject     string  `json:"from_project"`
	FromEnvironment string  `json:"from_environment"`
	FromFunction    string  `json:"from_function"`
	Project         string  `json:"project"`
	Environment     string  `json:"environment"`
	Function        string  `json:"function"`
	Calls           uint64  `json:"calls"`
	Errors          uint64  `json:"errors"`
	P95             float64 `json:"p95_us"`
}

// longestCaller is how long before a call the one that made it may have begun.
const longestCaller = time.Hour

// Links returns who called whom, as far as f's project is on either side. Calls
// whose caller was not kept are left out. Links go through other projects: the
// caller decides which of them may be shown.
func (c *ClickHouse) Links(ctx context.Context, f Filter) ([]Link, error) {
	p := params{"project": f.Project, "since": micros(f.Since), "until": micros(f.Until), "before": micros(f.Since.Add(-longestCaller))}
	mine := "project = {project:UUID}"
	if f.Environment != "" {
		mine, p["environment"] = mine+" AND environment = {environment:String}", f.Environment
	}
	calls := c.database() + ".calls"
	until := " AND time < fromUnixTimestamp64Micro({until:Int64}, 'UTC') AND expires > now()"
	during, before := "time >= fromUnixTimestamp64Micro({since:Int64}, 'UTC')"+until, "time >= fromUnixTimestamp64Micro({before:Int64}, 'UTC')"+until
	called := "SELECT parent, project, environment, function, status, total_us FROM " + calls + " WHERE " + during + " AND parent != '' AND ((" + mine + ")" +
		" OR parent IN (SELECT toString(invocation) FROM " + calls + " WHERE " + before + " AND " + mine + "))"
	callers := "SELECT toString(invocation) AS id, project, environment, function FROM " + calls + " WHERE " + before +
		" AND invocation IN (SELECT toUUIDOrZero(parent) FROM (" + called + "))"
	return query[Link](ctx, c, "SELECT toString(a.project) AS from_project, a.environment AS from_environment, a.function AS from_function,"+
		" toString(b.project) AS project, b.environment AS environment, b.function AS function,"+
		" count() AS calls, countIf(b.status >= 500) AS errors, quantileTDigest(0.95)(b.total_us) AS p95_us"+
		" FROM ("+called+") AS b INNER JOIN ("+callers+") AS a ON b.parent = a.id"+
		" GROUP BY a.project, a.environment, a.function, b.project, b.environment, b.function ORDER BY calls DESC LIMIT 2000", p)
}

// Usage returns what the instances of a project used, newest first.
func (c *ClickHouse) Usage(ctx context.Context, f Filter) ([]UsageRow, error) {
	f.Level, f.Contains, f.Outcome = "", "", ""
	where, p := f.where()
	return query[UsageRow](ctx, c, "SELECT time, toString(project) AS project, environment, function, instance, cpu_percent, memory FROM (SELECT * FROM "+c.database()+".usage WHERE "+where+" ORDER BY time DESC LIMIT "+strconv.Itoa(f.Limit)+") ORDER BY time DESC", p)
}

// When reads a time, or how long ago it was.
func When(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Parse(time.RFC3339, s)
}
