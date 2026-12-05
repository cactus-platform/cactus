package crn

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

// ErrNotFound is returned when a name does not resolve to any resource.
var ErrNotFound = errors.New("crn: name not found")

// Scope is the context relative references are resolved against.
type Scope struct {
	Tenant  UUID
	Project string // current project name, may be empty
	Alias   string // current alias name, may be empty
}

// NameIndex looks up resources by their mutable name. Implementations are
// backed by the unique (tenant, project, name) indexes in Postgres.
type NameIndex interface {
	// Lookup returns the CRN of the resource of the given type called name,
	// within project (empty for tenant-level resources).
	Lookup(ctx context.Context, tenant UUID, project, resourceType, name string) (CRN, error)
}

// Resolver turns human-readable references into CRNs.
//
// Accepted forms:
//
//	crn:cactus:...             already a CRN, returned as is
//	Orders.create              name in the scope's project
//	shop/Orders.create         name in an explicit project
type Resolver struct {
	Index NameIndex
}

// Resolve resolves ref to a CRN of the given resource type.
func (r Resolver) Resolve(ctx context.Context, scope Scope, resourceType, ref string) (CRN, error) {
	if strings.HasPrefix(ref, prefix+":") {
		return Parse(ref)
	}
	project, name := scope.Project, ref
	if p, n, ok := strings.Cut(ref, "/"); ok {
		project, name = p, n
	}
	if name == "" {
		return CRN{}, fmt.Errorf("%w: empty name in %q", ErrNotFound, ref)
	}
	c, err := r.Index.Lookup(ctx, scope.Tenant, project, resourceType, name)
	if err != nil {
		return CRN{}, fmt.Errorf("resolving %s %q: %w", resourceType, ref, err)
	}
	return c, nil
}

// MatchName reports whether name matches pattern, where '*' matches any run of
// characters except '/'. It is used by policies and network allowlists, which
// are written on names and expanded to CRNs at deploy time.
func MatchName(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}
