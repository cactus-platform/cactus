// Package envconn resolves environment variables and secrets through
// connectors (OpenBao by default, Vault, GitHub). Configuration only ever holds
// references; values are fetched when an instance starts and never stored,
// logged or sent through Kafka.
package envconn

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// DefaultConnector is the name of the platform-managed connector.
const DefaultConnector = "default"

// Errors returned by connectors.
var (
	ErrNotFound = errors.New("envconn: not found")
	ErrDenied   = errors.New("envconn: access denied")
	ErrUnknown  = errors.New("envconn: unknown connector")
)

// Ref points at one value inside a connector.
type Ref struct {
	Connector string // registry name, "default" when empty
	Path      string // location in the store, e.g. "shop/prod/db"
	Key       string // field inside the secret, e.g. "url"; "value" when empty
	Name      string // variable name for connectors that address by name (GitHub)
	Version   string // pin a version; empty means latest
}

// Value is a resolved value and the version it came from.
type Value struct {
	Data    string
	Version string
}

// Connector reads values from one backend.
type Connector interface {
	Kind() string // "openbao", "vault", "github", ...
	Resolve(ctx context.Context, ref Ref) (Value, error)
}

// Registry maps connector names to connectors.
type Registry map[string]Connector

// Get returns the connector for name ("" means the default one).
func (r Registry) Get(name string) (Connector, error) {
	if name == "" {
		name = DefaultConnector
	}
	c, ok := r[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknown, name)
	}
	return c, nil
}

// Names lists registered connector names, sorted.
func (r Registry) Names() []string {
	out := make([]string, 0, len(r))
	for n := range r {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
