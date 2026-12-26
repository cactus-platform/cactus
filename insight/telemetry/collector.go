package telemetry

import (
	"context"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// Call is one invocation as the history keeps it.
type Call struct {
	Invocation  string    `json:"invocation"`
	Trace       string    `json:"trace"`
	Parent      string    `json:"parent"`
	Connection  string    `json:"connection"`
	Time        time.Time `json:"time"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Version     string    `json:"version"`
	Release     string    `json:"release"`
	Method      string    `json:"method"`
	Route       string    `json:"route"`
	Caller      string    `json:"caller"`
	Start       string    `json:"start"`
	Why         string    `json:"why"`
	Container   string    `json:"container"` // or pod
	Failed      string    `json:"failed"`    // the stage where a call ended that reached no function
	Status      int       `json:"status"`
	ErrorCode   string    `json:"error_code"`
	Exit        string    `json:"exit"`
	Total       int64     `json:"total_us"`
	Instance    int64     `json:"instance_us"`
	Handler     int64     `json:"handler_us"`
	FirstByte   int64     `json:"first_byte_us"`
	BytesIn     int       `json:"bytes_in"`
	BytesOut    int       `json:"bytes_out"`
	CPU         int64     `json:"cpu_us"`
	Memory      int64     `json:"memory"`
}

// Span is one timed step of a trace.
type Span struct {
	Trace       string    `json:"trace"`
	ID          string    `json:"span"`
	Parent      string    `json:"parent"`
	Invocation  string    `json:"invocation"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Function    string    `json:"function"`
	Name        string    `json:"name"`
	Time        time.Time `json:"time"`
	Took        int64     `json:"took_us"`
	Error       string    `json:"error"`
}

// Kept is a row of the history with the time it may be removed.
type Kept[T any] struct {
	Row     T
	Expires time.Time
}

// Batch is what the history stores at once.
type Batch struct {
	Calls []Kept[Call]
	Spans []Kept[Span]
	Logs  []Kept[LogLine]
}

func (b *Batch) size() int { return len(b.Calls) + len(b.Spans) + len(b.Logs) }

// Report is the X-ray of a call.
type Report struct {
	Call
	Decision  string       `json:"decision"`
	Age       int64        `json:"instance_age_us"`
	Timeout   int64        `json:"timeout_us"`
	Steps     []ReportStep `json:"steps"`
	ErrorText string       `json:"error,omitempty"`
	Stack     string       `json:"stack,omitempty"`
	Logs      []LogLine    `json:"logs"`
	// Code is what is known about the version that ran.
	Code any `json:"code,omitempty"`
	// Calls are the reports of the calls that the function made.
	Calls []*Report `json:"calls"`
}

// ReportStep is a stage of a call. Part marks the stages of a launch.
type ReportStep struct {
	Stage string `json:"stage"`
	Part  bool   `json:"part,omitempty"`
	At    int64  `json:"at_us"`
	Took  int64  `json:"took_us"`
}

// Collector receives observations and log lines, and hands them on in the
// background. Its methods never wait: what does not fit is dropped and counted.
type Collector struct {
	// Switches returns those of a project.
	Switches func(ctx context.Context, project string) (Switches, error)
	// History stores batches. Optional.
	History func(ctx context.Context, b Batch) error
	// Export sends spans to another tool. Optional.
	Export func(ctx context.Context, spans []Span) error
	// Report keeps the X-ray of a debug call. Optional.
	Report func(ctx context.Context, r *Report, keep time.Duration) error
	// Count adds up calls for the metrics. It runs in the background. Optional.
	Count func(o *Observation)

	start   sync.Once
	stop    context.CancelFunc
	done    sync.WaitGroup
	calls   chan Observation
	lines   chan LogLine
	batches chan Batch
	reports chan reportJob
	dropped [4]atomic.Uint64

	known map[string]knownSwitches // used by the worker only
}

type reportJob struct {
	report *Report
	keep   time.Duration
}

type knownSwitches struct {
	Switches
	at time.Time
}

// What the collector can drop.
const (
	DroppedCalls = iota
	DroppedLines
	DroppedRows
	DroppedReports
)

const (
	flushEvery    = time.Second
	flushAt       = 10000 // rows
	switchesFresh = 5 * time.Second
	mostKnown     = 10000
	writeTimeout  = 10 * time.Second
	longestLine   = 16 << 10
	// mostLines is how many lines of a function are kept per flush.
	mostLines = 2000
)

// Start begins the background work. Without it everything is ignored.
func (c *Collector) Start() {
	c.start.Do(func() {
		ctx, stop := context.WithCancel(context.Background())
		c.calls, c.lines = make(chan Observation, 2048), make(chan LogLine, 8192)
		c.batches, c.reports = make(chan Batch, 4), make(chan reportJob, 128)
		c.known = map[string]knownSwitches{}
		c.stop = stop
		c.done.Add(3)
		go c.collect(ctx)
		go c.write()
		go c.explain()
	})
}

// Close hands on what was received, and stops. Nothing may be observed after it.
func (c *Collector) Close() {
	if c.stop != nil {
		c.stop()
		c.done.Wait()
	}
}

// Dropped is how much of a kind was lost.
func (c *Collector) Dropped(kind int) uint64 { return c.dropped[kind].Load() }

// Observe takes a copy of o.
func (c *Collector) Observe(o *Observation) {
	if c.calls == nil || c.Count == nil && o.Known && o.Switches.Off() {
		return
	}
	select {
	case c.calls <- *o:
	default:
		c.dropped[DroppedCalls].Add(1)
	}
}

// Line takes a log line, whose secrets are redacted already.
func (c *Collector) Line(l LogLine) {
	if c.lines == nil || c.History == nil {
		return
	}
	select {
	case c.lines <- l:
	default:
		c.dropped[DroppedLines].Add(1)
	}
}

type lineKey struct {
	project               crn.CRN
	environment, function string
}

func (c *Collector) collect(ctx context.Context) {
	defer c.done.Done()
	defer close(c.batches)
	defer close(c.reports)
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	var b Batch
	written := map[lineKey]int{}
	flush := func() {
		for k, n := range written {
			if n > mostLines {
				c.keepLine(&b, LogLine{Time: time.Now(), Project: k.project, Environment: k.environment, Function: k.function, Level: "warning",
					Message: fmt.Sprintf("cactus: %d lines were not kept, more than %d arrived at once", n-mostLines, mostLines)})
			}
		}
		clear(written)
		if b.size() == 0 {
			return
		}
		select {
		case c.batches <- b:
		default:
			c.dropped[DroppedRows].Add(uint64(b.size()))
		}
		b = Batch{}
	}
	line := func(l LogLine) {
		k := lineKey{l.Project, l.Environment, l.Function}
		if written[k]++; written[k] <= mostLines {
			c.keepLine(&b, l)
		}
	}
	for {
		select {
		case o := <-c.calls:
			c.call(&b, &o)
		case l := <-c.lines:
			line(l)
		case <-tick.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case o := <-c.calls:
					c.call(&b, &o)
				case l := <-c.lines:
					line(l)
				default:
					flush()
					return
				}
			}
		}
		if b.size() >= flushAt {
			flush()
		}
	}
}

// switches returns those of a project, at most switchesFresh old. While they
// cannot be read the last ones apply, and nothing is kept without any.
func (c *Collector) switches(project string) Switches {
	k, ok := c.known[project]
	if ok && time.Since(k.at) < switchesFresh || c.Switches == nil {
		return k.Switches
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if s, err := c.Switches(ctx, project); err == nil {
		k.Switches = s
	}
	k.at = time.Now()
	if len(c.known) >= mostKnown {
		clear(c.known)
	}
	c.known[project] = k
	return k.Switches
}

func (c *Collector) keepLine(b *Batch, l LogLine) {
	keep := c.switches(l.Project.ID.String()).Logs
	if keep == 0 {
		return
	}
	if len(l.Message) > longestLine {
		l.Message = l.Message[:longestLine] + "... (cut)"
	}
	b.Logs = append(b.Logs, Kept[LogLine]{l, l.Time.Add(keep)})
}

func (c *Collector) call(b *Batch, o *Observation) {
	if c.Count != nil {
		c.Count(o)
	}
	if !o.Known {
		o.Switches = c.switches(o.Project.ID.String())
	}
	s := o.Switches
	if s.Off() {
		return
	}
	row := o.call()
	if s.Calls > 0 && c.History != nil {
		b.Calls = append(b.Calls, Kept[Call]{row, o.Started.Add(s.Calls)})
	}
	if s.Sample > 0 && (o.Error() || s.Slow > 0 && o.Total > s.Slow || sampled(row.Trace, s.Sample)) && (s.Calls > 0 && c.History != nil || c.Export != nil) {
		for _, span := range o.spans(&row) {
			b.Spans = append(b.Spans, Kept[Span]{span, o.Started.Add(s.Calls)})
		}
	}
	if o.Debug && s.Debug > 0 && c.Report != nil {
		select {
		case c.reports <- reportJob{o.Report(), s.Debug}:
		default:
			c.dropped[DroppedReports].Add(1)
		}
	}
}

// write stores and exports batches. A failure loses the batch: trying again
// would only fill the queues while the database is down.
func (c *Collector) write() {
	defer c.done.Done()
	failing := map[string]bool{}
	try := func(what string, rows int, f func(context.Context) error) {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		err := f(ctx)
		if err != nil {
			c.dropped[DroppedRows].Add(uint64(rows))
			if !failing[what] {
				log.Printf("telemetry: %s fails, and what is collected is lost until it works: %v", what, err)
			}
		} else if failing[what] {
			log.Printf("telemetry: %s works again", what)
		}
		failing[what] = err != nil
	}
	for b := range c.batches {
		if c.Export != nil && len(b.Spans) > 0 {
			spans := make([]Span, len(b.Spans))
			for i, s := range b.Spans {
				spans[i] = s.Row
			}
			try("exporting traces", len(spans), func(ctx context.Context) error { return c.Export(ctx, spans) })
		}
		if c.History == nil {
			continue
		}
		stored := b
		stored.Spans = nil
		for _, s := range b.Spans {
			if s.Expires.After(s.Row.Time) { // the others were only for the export
				stored.Spans = append(stored.Spans, s)
			}
		}
		if n := stored.size(); n > 0 {
			try("storing the history", n, func(ctx context.Context) error { return c.History(ctx, stored) })
		}
	}
}

func (c *Collector) explain() {
	defer c.done.Done()
	for j := range c.reports {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		if err := c.Report(ctx, j.report, j.keep); err != nil {
			c.dropped[DroppedReports].Add(1)
			log.Printf("telemetry: keeping the X-ray of %s: %v", j.report.Invocation, err)
		}
		cancel()
	}
}

// sampled gives every call of a trace the same answer.
func sampled(trace string, percent int) bool {
	h := fnv.New64a()
	_, _ = h.Write([]byte(trace))
	return h.Sum64()%100 < uint64(percent)
}

func (o *Observation) call() Call {
	id := func(c crn.CRN) string {
		if c.IsZero() {
			return ""
		}
		return c.ID.String()
	}
	out := Call{
		Invocation: o.Invocation, Trace: o.Trace, Parent: o.Parent, Connection: o.Connection, Time: o.Started.UTC(),
		Project: o.Project.ID.String(), Environment: o.Environment, Function: o.Function, Version: id(o.Version), Release: id(o.Release),
		Method: o.Method, Route: o.Route, Caller: o.Caller, Start: o.Start, Why: o.Why, Container: o.Instance, Status: o.Status, ErrorCode: o.ErrorCode, Exit: o.Exit,
		Total: o.Total.Microseconds(), Instance: o.Steps[StageInstance].Took.Microseconds(), Handler: o.Steps[StageHandler].Took.Microseconds(),
		FirstByte: o.FirstByte.Microseconds(), BytesIn: o.BytesIn, BytesOut: o.BytesOut, CPU: o.CPU.Microseconds(), Memory: o.Memory,
	}
	if out.Trace == "" {
		out.Trace = TraceOf(o.Invocation)
	}
	if !o.Reached {
		out.Failed = o.Failed.String()
	}
	return out
}

// SpanOf is the id of the span of a whole call, so that the calls it makes can
// name their parent without having seen it: the random end of the invocation id.
func SpanOf(invocation string) string {
	id := TraceOf(invocation)
	return id[max(0, len(id)-16):]
}

func (o *Observation) spans(c *Call) []Span {
	root := Span{Trace: c.Trace, ID: SpanOf(c.Invocation), Invocation: c.Invocation, Project: c.Project, Environment: c.Environment, Function: c.Function,
		Name: c.Function, Time: c.Time, Took: c.Total}
	if root.Name == "" {
		root.Name = "no function"
	}
	if c.Parent != "" {
		root.Parent = SpanOf(c.Parent)
	}
	if o.Error() {
		root.Error = c.ErrorCode
		if root.Error == "" {
			root.Error = strconv.Itoa(c.Status)
		}
	}
	first, _ := strconv.ParseUint(root.ID, 16, 64)
	id := func(s Stage) string { return fmt.Sprintf("%016x", first^(uint64(s)+1)*0x9e3779b97f4a7c15) }
	out := []Span{root}
	for i, step := range o.Steps {
		s := Stage(i)
		if step.Took <= 0 {
			continue
		}
		span := root
		span.ID, span.Parent, span.Name, span.Error = id(s), root.ID, s.String(), ""
		if s.Launching() {
			span.Parent = id(StageInstance)
		}
		span.Time, span.Took = c.Time.Add(step.At), step.Took.Microseconds()
		out = append(out, span)
	}
	return out
}

// Report is what o alone says for an X-ray.
func (o *Observation) Report() *Report {
	r := &Report{Call: o.call(), Decision: o.Decision, Age: o.Age.Microseconds(), Timeout: o.Timeout.Microseconds(), ErrorText: o.ErrorText, Stack: o.Stack, Logs: []LogLine{}, Calls: []*Report{}}
	for i, step := range o.Steps {
		if s := Stage(i); step.Took > 0 {
			r.Steps = append(r.Steps, ReportStep{Stage: s.String(), Part: s.Launching(), At: step.At.Microseconds(), Took: step.Took.Microseconds()})
		}
	}
	return r
}

// ServerTiming is the header of that name, which browsers draw as a timeline.
func (o *Observation) ServerTiming() string {
	out := ""
	for i, step := range o.Steps {
		if step.Took <= 0 {
			continue
		}
		if out != "" {
			out += ", "
		}
		out += Stage(i).String() + ";dur=" + strconv.FormatFloat(math.Round(float64(step.Took.Microseconds()))/1000, 'f', -1, 64)
	}
	return out
}
