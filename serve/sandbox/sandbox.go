// Package sandbox starts and reuses isolated function instances.
package sandbox

import (
	"context"
	"io"
	"time"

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
	Name string   // for logs and metrics
	Cmd  []string // process providers: command line
	Dir  string
	Env  []string
	Logs io.Writer // receives stderr line by line, as it is produced
	// Cleanup runs once after the instance is closed or killed, for resources
	// the process cannot release itself (e.g. a container left by a killed client).
	Cleanup func()
}

// Instance is one running function process, microVM or pod.
type Instance interface {
	// Invoke runs one event and returns its result. Calls on one instance are
	// serialized. If ctx ends first, the instance is killed and a timeout
	// result is returned; the instance is then Dead.
	Invoke(ctx context.Context, ev endpoint.Event) (endpoint.Result, error)
	// InitTime is how long the function took to load.
	InitTime() time.Duration
	Dead() bool
	Close() error
}

// Provider launches instances (process, pod, warm-pool, microvm...).
type Provider interface {
	Launch(ctx context.Context, spec LaunchSpec) (Instance, error)
}
