package telemetry

import (
	"strings"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// Stage is a step of a call on its way to the function and back.
type Stage uint8

// The stages, in the order a call goes through them. Those of a launch are part
// of StageInstance.
const (
	StageResolve  Stage = iota // the environment, its release and the route
	StageAccess                // whether the caller may
	StageSettings              // waiting for the project's settings
	StageEnv                   // names and versions of the variables
	StageCache                 // looking for a cached reply, or waiting for one
	StageInstance              // an idle instance, or a new one
	StageSecrets               // launch: reading the variables
	StageCreate                // launch: creating the pod or container
	StageReady                 // launch: until the shim answers
	StageHandler               // the function
	StageReply                 // the rest: the way to the shim and back
	stages
)

var stageNames = [stages]string{"resolve", "access", "settings", "environment", "cache", "instance", "secrets", "create", "ready", "handler", "reply"}

func (s Stage) String() string { return stageNames[s] }

// Launching reports whether s is a part of StageInstance.
func (s Stage) Launching() bool { return s == StageSecrets || s == StageCreate || s == StageReady }

// Step is when a stage began, counted from the start of the call, and how long
// it took.
type Step struct{ At, Took time.Duration }

// Observation is what is measured about one call. It is filled in while the call
// runs, so it only holds values: no maps, and nothing to allocate.
type Observation struct {
	Invocation string
	// Trace is the id of the first invocation without dashes, and Parent the
	// invocation that made this call. Both come from a signed pass.
	Trace, Parent string
	Connection    string // the WebSocket it belongs to

	Project           crn.CRN
	Environment       string
	Function          string
	Version, Release  crn.CRN
	Method, Route     string // the pattern of the route, never the path
	Caller            string // kind of caller: nobody, person, function, or function for person
	Decision          string // why access was given or refused
	Failed            Stage  // where a call ended that reached no function
	Reached           bool   // an instance, or the cache, answered
	Started           time.Time
	Total             time.Duration
	Steps             [stages]Step
	Start             string // cold, warm or cache
	Why               string // the reason for a cold start
	Instance          string
	Age               time.Duration // of the instance
	FirstByte         time.Duration // of a streamed reply
	Status            int
	ErrorCode         string
	Timeout           time.Duration
	BytesIn, BytesOut int
	CPU               time.Duration // of this call, when the shim tells
	Memory            int64         // peak of the instance in bytes, when the shim tells
	Exit              string        // why the instance ended

	// Debug says that an X-ray is wanted. ErrorText and Stack are only set then.
	Debug            bool
	ErrorText, Stack string

	Switches Switches
	Known    bool // Switches are set

	now  func() time.Time
	open Stage
	is   bool // a stage is open
}

// Switches say what may be kept about the calls of a project.
type Switches struct {
	Calls, Logs time.Duration // how long; zero keeps nothing
	Sample      int           // percent of the traces
	Debug       time.Duration
	Slow        time.Duration
}

// Off reports whether nothing is to be kept.
func (s Switches) Off() bool { return s.Calls == 0 && s.Logs == 0 && s.Sample == 0 && s.Debug == 0 }

// Begin starts measuring. o is overwritten.
func (o *Observation) Begin() { *o = Observation{Started: time.Now()} }

// Enter ends the stage before and begins s. All methods accept a nil o, which
// measures nothing.
func (o *Observation) Enter(s Stage) {
	if o == nil {
		return
	}
	at := time.Since(o.Started)
	o.leave(at)
	o.open, o.is = s, true
	if o.Steps[s].At == 0 {
		o.Steps[s].At = at
	}
}

func (o *Observation) leave(at time.Duration) {
	if o.is {
		o.Steps[o.open].Took = at - o.Steps[o.open].At
		o.is = false
	}
}

// Set gives a stage that was measured elsewhere.
func (o *Observation) Set(s Stage, at, took time.Duration) {
	if o != nil {
		o.Steps[s] = Step{At: at, Took: took}
	}
}

// End closes the open stage and the call.
func (o *Observation) End() {
	if o == nil {
		return
	}
	o.Total = time.Since(o.Started)
	if !o.Reached {
		o.Failed = o.open
	}
	o.leave(o.Total)
}

// Error reports whether the call failed for a reason that is not the caller's.
func (o *Observation) Error() bool { return o.Status >= 500 }

// TraceOf is the trace that an invocation begins.
func TraceOf(invocation string) string { return strings.ReplaceAll(invocation, "-", "") }
