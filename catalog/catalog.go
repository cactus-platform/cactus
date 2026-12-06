// Package catalog records what exists (functions, versions, releases) and
// which release each alias (environment, tag, preview) currently serves.
package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

// Function is the stable identity of a cactuized function. Its name may change
// over time; its CRN never does.
type Function struct {
	ID      crn.CRN
	Project crn.CRN
	Name    string // Controller.method or plain name
}

// FunctionVersion is one immutable build of a function.
type FunctionVersion struct {
	ID          crn.CRN
	Function    crn.CRN
	Change      crn.CRN
	ContentHash string
	Image       string
	Digest      string
	Spec        lookup.Spec
	CreatedAt   time.Time
}

// Release is the immutable set of function versions produced by one Change.
type Release struct {
	ID       crn.CRN
	Project  crn.CRN
	Change   crn.CRN
	Versions []crn.CRN // FunctionVersion CRNs
	// Env is opaque JSON describing the release's environment manifests,
	// keyed by environment name. References only, never secret values.
	Env       json.RawMessage
	CreatedAt time.Time
}

// AliasKind says what an alias represents.
type AliasKind string

const (
	AliasEnv     AliasKind = "env"     // moves on every release of its branch
	AliasTag     AliasKind = "tag"     // immutable once created
	AliasPreview AliasKind = "preview" // moves, expires
)

// Alias points a name at a release.
type Alias struct {
	ID        crn.CRN
	Project   crn.CRN
	Name      string // "prod", "v1.4.2", "acme/shop/142"
	Kind      AliasKind
	Release   crn.CRN
	UpdatedAt time.Time
	ExpiresAt time.Time // zero means never
}

// Errors.
var (
	ErrNotFound     = errors.New("catalog: not found")
	ErrTagImmutable = errors.New("catalog: tag aliases are immutable")
	ErrWrongProject = errors.New("catalog: release belongs to another project")
	ErrAliasExpired = errors.New("catalog: alias expired")
	ErrNameConflict = errors.New("catalog: two functions resolve to the same name")
	ErrInvalidAlias = errors.New("catalog: invalid alias")
)

// Store persists catalog records. Postgres in production, memory in tests.
type Store interface {
	FunctionByName(ctx context.Context, project crn.CRN, name string) (Function, error)
	FunctionByID(ctx context.Context, project crn.CRN, id crn.UUID) (Function, error)
	SaveFunction(ctx context.Context, f Function) error

	VersionByHash(ctx context.Context, function crn.CRN, hash string) (FunctionVersion, error)
	Version(ctx context.Context, id crn.CRN) (FunctionVersion, error)
	SaveVersion(ctx context.Context, v FunctionVersion) error

	SaveRelease(ctx context.Context, r Release) error
	Release(ctx context.Context, id crn.CRN) (Release, error)

	Alias(ctx context.Context, project crn.CRN, name string) (Alias, error)
	SaveAlias(ctx context.Context, a Alias) error
	// DeleteAlias removes an alias; removing a missing one is not an error.
	DeleteAlias(ctx context.Context, project crn.CRN, name string) error
}
