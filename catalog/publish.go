package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/id/crn"
)

// Build is one built function, as produced by the pipeline.
type Build struct {
	Spec        lookup.Spec
	Image       string
	Digest      string
	ContentHash string
}

// Catalog turns builds into versions and releases and moves aliases.
type Catalog struct {
	Store  Store
	Region string
	Now    func() time.Time // defaults to time.Now
}

func (c Catalog) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// PublishOption customizes a Publish call.
type PublishOption func(*Release)

// WithEnv attaches the release's environment manifests (opaque JSON).
func WithEnv(raw json.RawMessage) PublishOption {
	return func(r *Release) { r.Env = raw }
}

// Publish records builds of a change as function versions and a release.
//
// A function keeps its identity across renames: an explicit id in the spec
// wins, then the name, then renamed_from. Versions are reused when a function
// already has one with the same content hash, so republishing is idempotent
// at the version level (each call still creates a new release).
func (c Catalog) Publish(ctx context.Context, project, change crn.CRN, builds []Build, opts ...PublishOption) (Release, error) {
	seen := map[crn.CRN]string{}
	var versions []crn.CRN
	for _, b := range builds {
		fn, err := c.resolveFunction(ctx, project, b.Spec)
		if err != nil {
			return Release{}, err
		}
		if other, dup := seen[fn.ID]; dup {
			return Release{}, fmt.Errorf("%w: %q and %q", ErrNameConflict, other, b.Spec.Name)
		}
		seen[fn.ID] = b.Spec.Name

		v, err := c.Store.VersionByHash(ctx, fn.ID, b.ContentHash)
		if errors.Is(err, ErrNotFound) {
			v = FunctionVersion{
				ID:       crn.New(crn.ServiceFunction, c.Region, project.Tenant, crn.TypeFunctionVersion),
				Function: fn.ID, Change: change, ContentHash: b.ContentHash,
				Image: b.Image, Digest: b.Digest, Spec: b.Spec, CreatedAt: c.now(),
			}
			err = c.Store.SaveVersion(ctx, v)
		}
		if err != nil {
			return Release{}, err
		}
		versions = append(versions, v.ID)
	}
	rel := Release{
		ID:      crn.New(crn.ServiceRelease, c.Region, project.Tenant, crn.TypeRelease),
		Project: project, Change: change, Versions: versions, CreatedAt: c.now(),
	}
	for _, o := range opts {
		o(&rel)
	}
	if err := c.Store.SaveRelease(ctx, rel); err != nil {
		return Release{}, err
	}
	return rel, nil
}

func (c Catalog) resolveFunction(ctx context.Context, project crn.CRN, spec lookup.Spec) (Function, error) {
	if spec.ID != "" {
		uid, err := crn.ParseUUID(spec.ID)
		if err != nil {
			return Function{}, fmt.Errorf("function %q: invalid id: %w", spec.Name, err)
		}
		f, err := c.Store.FunctionByID(ctx, project, uid)
		switch {
		case err == nil:
			return c.rename(ctx, f, spec.Name)
		case errors.Is(err, ErrNotFound):
			return c.create(ctx, project, spec.Name, uid)
		default:
			return Function{}, err
		}
	}
	f, err := c.Store.FunctionByName(ctx, project, spec.Name)
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Function{}, err
	}
	if spec.RenamedFrom != "" {
		old, err := c.Store.FunctionByName(ctx, project, spec.RenamedFrom)
		if err == nil {
			return c.rename(ctx, old, spec.Name)
		}
		if !errors.Is(err, ErrNotFound) {
			return Function{}, err
		}
	}
	return c.create(ctx, project, spec.Name, crn.NewUUID())
}

func (c Catalog) rename(ctx context.Context, f Function, name string) (Function, error) {
	if f.Name == name {
		return f, nil
	}
	f.Name = name
	return f, c.Store.SaveFunction(ctx, f)
}

func (c Catalog) create(ctx context.Context, project crn.CRN, name string, id crn.UUID) (Function, error) {
	f := Function{
		ID:      crn.CRN{Service: crn.ServiceFunction, Region: c.Region, Tenant: project.Tenant, Type: crn.TypeFunction, ID: id},
		Project: project, Name: name,
	}
	return f, c.Store.SaveFunction(ctx, f)
}

// MoveAlias points an alias at a release, creating it when new.
//
// Tag aliases may be created once and never moved. Preview aliases take an
// expiry (ttl > 0) that is extended on every move.
func (c Catalog) MoveAlias(ctx context.Context, project crn.CRN, name string, kind AliasKind, release crn.CRN, ttl time.Duration) (Alias, error) {
	if name == "" {
		return Alias{}, fmt.Errorf("%w: empty name", ErrInvalidAlias)
	}
	switch kind {
	case AliasEnv, AliasTag, AliasPreview:
	default:
		return Alias{}, fmt.Errorf("%w: unknown kind %q", ErrInvalidAlias, kind)
	}
	rel, err := c.Store.Release(ctx, release)
	if err != nil {
		return Alias{}, fmt.Errorf("release %s: %w", release, err)
	}
	if rel.Project != project {
		return Alias{}, ErrWrongProject
	}

	a, err := c.Store.Alias(ctx, project, name)
	switch {
	case errors.Is(err, ErrNotFound):
		a = Alias{ID: crn.New(crn.ServiceFunction, c.Region, project.Tenant, crn.TypeAlias), Project: project, Name: name, Kind: kind}
	case err != nil:
		return Alias{}, err
	case a.Kind == AliasTag:
		if a.Release == release {
			return a, nil // idempotent retry
		}
		return Alias{}, ErrTagImmutable
	case a.Kind != kind:
		return Alias{}, fmt.Errorf("%w: %q is a %s alias, not %s", ErrInvalidAlias, name, a.Kind, kind)
	}
	a.Release, a.UpdatedAt = release, c.now()
	if kind == AliasPreview && ttl > 0 {
		a.ExpiresAt = a.UpdatedAt.Add(ttl)
	}
	return a, c.Store.SaveAlias(ctx, a)
}

// Release returns a release by its id.
func (c Catalog) Release(ctx context.Context, id crn.CRN) (Release, error) {
	return c.Store.Release(ctx, id)
}

// Resolve returns the release an alias currently serves.
func (c Catalog) Resolve(ctx context.Context, project crn.CRN, name string) (Release, error) {
	_, r, err := c.Lookup(ctx, project, name)
	return r, err
}

// Lookup returns an alias and the release it currently serves.
func (c Catalog) Lookup(ctx context.Context, project crn.CRN, name string) (Alias, Release, error) {
	a, err := c.Store.Alias(ctx, project, name)
	if err != nil {
		return Alias{}, Release{}, err
	}
	if !a.ExpiresAt.IsZero() && !c.now().Before(a.ExpiresAt) {
		return Alias{}, Release{}, ErrAliasExpired
	}
	r, err := c.Store.Release(ctx, a.Release)
	return a, r, err
}

// Retire removes an alias of the given kind. Retiring a missing alias is not an
// error, so repeated webhook deliveries are harmless. Tag aliases are immutable
// and are never removed, and an alias is only removed as the kind it really is
// (a preview teardown can never delete an environment).
func (c Catalog) Retire(ctx context.Context, project crn.CRN, name string, kind AliasKind) error {
	a, err := c.Store.Alias(ctx, project, name)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	case a.Kind == AliasTag:
		return ErrTagImmutable
	case a.Kind != kind:
		return fmt.Errorf("%w: %q is a %s alias, not %s", ErrInvalidAlias, name, a.Kind, kind)
	}
	return c.Store.DeleteAlias(ctx, project, name)
}
