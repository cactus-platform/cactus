package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/secrets/envconn"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/source/projectconfig"
)

// Manifests builds the environment manifest of every environment that cactus.yaml
// declares variables for. Only references are kept, never secret values.
// project prefixes the default secret paths (<project>/<env>/<NAME>); the
// runner passes the project id, so cactus.yaml's own project name does not
// matter and the API can address the same paths when it writes a secret.
func Manifests(project string, cfg *projectconfig.Config) map[string]envconn.Manifest {
	out := map[string]envconn.Manifest{}
	if cfg == nil {
		return out
	}
	for env, vars := range cfg.Env {
		m := envconn.FromConfig(project, env, vars)
		for _, e := range m.Entries {
			// a connector declared with type github is the platform's GitHub connector
			if e.Ref != nil && cfg.Connectors[e.Ref.Connector].Type == "github" {
				e.Ref.Connector = "github"
			}
		}
		out[env] = m
	}
	for env := range cfg.Environments {
		if Restricted(env) || cfg.Environments[env].Restricted {
			m, ok := out[env]
			if !ok {
				m = envconn.Manifest{Project: project, Env: env}
			}
			m.Restricted = true
			out[env] = m
		}
	}
	for env, m := range out { // one that has variables, and is not declared otherwise
		if Restricted(env) {
			m.Restricted = true
			out[env] = m
		}
	}
	return out
}

// Restricted reports whether the name alone says that an environment serves real
// users.
func Restricted(environment string) bool {
	return strings.EqualFold(environment, "prod") || strings.EqualFold(environment, "production")
}

// RestrictedAlias reports whether debug calls are refused for what alias serves.
// Tags always are: they keep serving what production once did. Previews are when
// they run with the variables of a restricted environment.
func RestrictedAlias(alias catalog.Alias, release catalog.Release) bool {
	if Restricted(alias.Name) || alias.Kind == catalog.AliasTag {
		return true
	}
	if len(release.Env) == 0 {
		return false
	}
	var all map[string]envconn.Manifest
	if err := json.Unmarshal(release.Env, &all); err != nil {
		return true // when in doubt
	}
	return all[alias.Name].Restricted || Restricted(all[alias.Name].Env)
}

// EncodeManifests serializes manifests for storage on a release.
func EncodeManifests(m map[string]envconn.Manifest) (json.RawMessage, error) {
	if len(m) == 0 {
		return nil, nil
	}
	return json.Marshal(m)
}

// ErrEnvironment marks failures to resolve a release's environment.
var ErrEnvironment = errors.New("environment cannot be resolved")

// CheckEnvironment dry-runs the manifest of env: every reference must resolve.
// The returned error names the failing variables, never their values.
func CheckEnvironment(ctx context.Context, reg envconn.Registry, m map[string]envconn.Manifest, env string) error {
	manifest, ok := m[env]
	if !ok {
		return nil
	}
	problems := envconn.Check(ctx, reg, manifest)
	if len(problems) == 0 {
		return nil
	}
	names := make([]string, len(problems))
	for i, p := range problems {
		names[i] = p.Name
	}
	sort.Strings(names)
	return fmt.Errorf("%w: %q needs %v", ErrEnvironment, env, names)
}

// ReleaseResolver is implemented by catalog.Catalog.
type ReleaseResolver interface {
	Resolve(ctx context.Context, project crn.CRN, alias string) (catalog.Release, error)
}

// EnvSource implements invoke.EnvSource: the variables of an alias come from the
// manifest stored on the release it currently serves.
type EnvSource struct {
	Catalog  ReleaseResolver
	Registry envconn.Registry
}

var _ invoke.EnvSource = EnvSource{}

func (e EnvSource) manifest(ctx context.Context, project crn.CRN, alias string) (envconn.Manifest, error) {
	rel, err := e.Catalog.Resolve(ctx, project, alias)
	if err != nil {
		return envconn.Manifest{}, err
	}
	if len(rel.Env) == 0 {
		return envconn.Manifest{}, nil
	}
	var all map[string]envconn.Manifest
	if err := json.Unmarshal(rel.Env, &all); err != nil {
		return envconn.Manifest{}, fmt.Errorf("release %s: bad env manifest: %w", rel.ID, err)
	}
	return all[alias], nil
}

// Names implements invoke.EnvSource.
func (e EnvSource) Names(ctx context.Context, project crn.CRN, alias string) ([]string, error) {
	m, err := e.manifest(ctx, project, alias)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return nil, nil // the invoker reports the missing alias itself
		}
		return nil, err
	}
	names := make([]string, len(m.Entries))
	for i, en := range m.Entries {
		names[i] = en.Name
	}
	return names, nil
}

// Resolve implements invoke.EnvSource.
func (e EnvSource) Resolve(ctx context.Context, project crn.CRN, alias string) (invoke.Vars, error) {
	m, err := e.manifest(ctx, project, alias)
	if err != nil {
		return invoke.Vars{}, err
	}
	r, err := envconn.Resolve(ctx, e.Registry, m)
	if err != nil {
		return invoke.Vars{}, err
	}
	return invoke.Vars{Env: r.Env, Secrets: r.Secrets}, nil
}

// Fingerprint implements invoke.EnvSource: a digest of the versions of every
// referenced value, so a rotation changes it. Literal-only environments have no
// fingerprint. Values are read to learn their version and discarded at once.
func (e EnvSource) Fingerprint(ctx context.Context, project crn.CRN, alias string) (string, error) {
	m, err := e.manifest(ctx, project, alias)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	h := sha256.New()
	refs := 0
	for _, en := range m.Entries { // manifest entries are sorted by name
		if en.Ref == nil {
			continue
		}
		c, err := e.Registry.Get(en.Ref.Connector)
		if err != nil {
			return "", err
		}
		v, err := c.Resolve(ctx, *en.Ref)
		if err != nil {
			return "", fmt.Errorf("%s: %w", en.Name, err)
		}
		refs++
		fmt.Fprintf(h, "%s=%s\n", en.Name, v.Version)
	}
	if refs == 0 {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}
