// Package sandbox starts and reuses isolated function instances.
package sandbox

import (
	"context"
	"io"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

// StartKind says whether an invocation paid for a new instance.
type StartKind string

const (
	StartCold StartKind = "cold" // a new instance was launched
	StartWarm StartKind = "warm" // an idle instance was reused
)

// LaunchSpec describes the instance to start.
type LaunchSpec struct {
	Name string // for logs and metrics
	// Instance names the container or pod. Empty for a plain process.
	Instance string
	// Owner is whose instance it is, to tell what each uses.
	Owner Owner
	Cmd   []string // process providers: command line
	Dir   string
	Env   []string
	Logs  io.Writer // receives stderr line by line, as it is produced
	// EnvFunc, when set, returns extra KEY=VALUE variables for the process. It is
	// called only when an instance is actually started (never for a warm reuse),
	// and its values go into the process environment, not the command line.
	EnvFunc func(ctx context.Context) ([]string, error)
	// LogSink, when set, receives each stderr line with the id of the invocation
	// that was running when it was written (empty between invocations or during
	// startup). Instances serve one call at a time, so the attribution is exact.
	LogSink func(invocationID, line string)
	// Before, when set, runs after EnvFunc and before the process starts, with the
	// variables EnvFunc returned. Providers that must create something first (a
	// pod and its secret) do it here; if it fails the instance is not started.
	Before func(ctx context.Context, env []string) error
	// Ping makes the provider send {"ping": true} until the shim answers ready,
	// for transports that can miss the first ready line (kubectl attach).
	Ping bool
	// Keep, when set, says how many idle instances of the spec's key a Pool keeps.
	Keep *Keep
	// Cleanup runs once after the instance is closed or killed, for resources
	// the process cannot release itself (e.g. a container left by a killed client).
	Cleanup func()
	// Exit, when set, tells why the instance ended by itself. It runs before Cleanup.
	Exit func() string
	// Seen, when set, takes how long the parts of the launch took.
	Seen *telemetry.Observation
}

// Owner is the function that an instance runs.
type Owner struct{ Project, Environment, Function string }

// Keep are the limits of the idle instances of one key.
type Keep struct {
	MaxIdle int
	IdleTTL time.Duration
}

// Instance is one running function process, microVM or pod.
type Instance interface {
	// Invoke runs one event and returns its result. Calls on one instance are
	// serialized. If ctx ends first, the instance is killed and a timeout
	// result is returned; the instance is then Dead.
	Invoke(ctx context.Context, ev endpoint.Event) (endpoint.Result, error)
	// InitTime is how long the function took to load.
	InitTime() time.Duration
	// Since is when the instance was started.
	Since() time.Time
	// ID names the container or pod, empty for a plain process.
	ID() string
	Dead() bool
	Close() error
}

// Provider launches instances (process, pod, warm-pool, microvm...).
type Provider interface {
	Launch(ctx context.Context, spec LaunchSpec) (Instance, error)
}
