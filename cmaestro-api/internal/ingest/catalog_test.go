package ingest

import (
	"cmaestro-api/internal/deployments"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/source/projectconfig"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

// memCatalogRepo mimics the uniqueness and upsert semantics of the SQL repository.
type memCatalogRepo struct {
	funcs    map[uuid.UUID]*models.CatalogFunction
	versions []*models.CatalogFunctionVersion
	releases map[uuid.UUID]*models.CatalogRelease
	aliases  map[string]*models.CatalogAlias
}

func newMemRepo() *memCatalogRepo {
	return &memCatalogRepo{funcs: map[uuid.UUID]*models.CatalogFunction{}, releases: map[uuid.UUID]*models.CatalogRelease{}, aliases: map[string]*models.CatalogAlias{}}
}

func (m *memCatalogRepo) FunctionByName(_ context.Context, p uuid.UUID, n string) (*models.CatalogFunction, error) {
	for _, f := range m.funcs {
		if f.ProjectID == p && f.Name == n {
			return f, nil
		}
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) FunctionByID(_ context.Context, p, id uuid.UUID) (*models.CatalogFunction, error) {
	if f, ok := m.funcs[id]; ok && f.ProjectID == p {
		return f, nil
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) SaveFunction(_ context.Context, f *models.CatalogFunction) error {
	m.funcs[f.ID] = f
	return nil
}
func (m *memCatalogRepo) VersionByHash(_ context.Context, fn uuid.UUID, h string) (*models.CatalogFunctionVersion, error) {
	for _, v := range m.versions {
		if v.FunctionID == fn && v.ContentHash == h {
			return v, nil
		}
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) VersionByID(_ context.Context, id uuid.UUID) (*models.CatalogFunctionVersion, error) {
	for _, v := range m.versions {
		if v.ID == id {
			return v, nil
		}
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) SaveVersion(_ context.Context, v *models.CatalogFunctionVersion) error {
	m.versions = append(m.versions, v)
	return nil
}
func (m *memCatalogRepo) DeleteAlias(_ context.Context, project uuid.UUID, name string) error {
	delete(m.aliases, project.String()+name)
	return nil
}

func (m *memCatalogRepo) SaveRelease(_ context.Context, r *models.CatalogRelease) error {
	m.releases[r.ID] = r
	return nil
}
func (m *memCatalogRepo) GetRelease(_ context.Context, id uuid.UUID) (*models.CatalogRelease, error) {
	if r, ok := m.releases[id]; ok {
		return r, nil
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) GetAlias(_ context.Context, p uuid.UUID, n string) (*models.CatalogAlias, error) {
	if a, ok := m.aliases[p.String()+n]; ok {
		return a, nil
	}
	return nil, coreRepositories.ErrCatalogNotFound
}
func (m *memCatalogRepo) SaveAlias(_ context.Context, a *models.CatalogAlias) error {
	key := a.ProjectID.String() + a.Name
	if old, ok := m.aliases[key]; ok { // upsert: keep id, move release
		old.ReleaseID, old.ExpiresAt, old.UpdatedAt = a.ReleaseID, a.ExpiresAt, a.UpdatedAt
		return nil
	}
	m.aliases[key] = a
	return nil
}

func TestCatalogThroughStore(t *testing.T) {
	ctx := context.Background()
	repo := newMemRepo()
	c := catalog.Catalog{Store: CatalogStore{Repo: repo}, Now: func() time.Time { return time.Unix(1_750_000_000, 0) }}
	project := ProjectCRN(uuid.New())
	change := crn.New(crn.ServiceChange, "", crn.Nil, crn.TypeChange)

	builds := []catalog.Build{{
		Spec:  lookup.Spec{Name: "Orders.create", Entries: []lookup.Binding{{Kind: "http", Params: map[string]string{"method": "POST"}}}},
		Image: "reg/o:h-1", Digest: "sha256:1", ContentHash: "1",
	}}
	r1, err := c.Publish(ctx, project, change, builds)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := c.Publish(ctx, project, change, builds)
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.versions) != 1 || r1.ID == r2.ID || r1.Versions[0] != r2.Versions[0] {
		t.Fatalf("version must be reused: versions=%d", len(repo.versions))
	}
	if repo.versions[0].Spec == "" {
		t.Fatal("spec must be stored as json")
	}

	if _, err := c.MoveAlias(ctx, project, "prod", catalog.AliasEnv, r1.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.MoveAlias(ctx, project, "prod", catalog.AliasEnv, r2.ID, 0); err != nil {
		t.Fatal(err)
	}
	got, err := c.Resolve(ctx, project, "prod")
	if err != nil || got.ID != r2.ID || len(got.Versions) != 1 || got.Versions[0] != r1.Versions[0] {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	if _, err := c.Resolve(ctx, project, "staging"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("unknown alias: %v", err)
	}

	// The stored version reads back with its spec intact.
	fn, _ := (CatalogStore{Repo: repo}).FunctionByName(ctx, project, "Orders.create")
	v, err := (CatalogStore{Repo: repo}).VersionByHash(ctx, fn.ID, "1")
	if err != nil || v.Spec.Entries[0].Params["method"] != "POST" || v.Spec.CRN != (crn.CRN{}) {
		t.Fatalf("version: %+v %v", v, err)
	}
	byID, err := (CatalogStore{Repo: repo}).Version(ctx, v.ID)
	if err != nil || byID.Image != "reg/o:h-1" || byID.Function.ID != fn.ID.ID {
		t.Fatalf("by id: %+v %v", byID, err)
	}
	if _, err := (CatalogStore{Repo: repo}).Version(ctx, crn.New(crn.ServiceFunction, "", crn.Nil, crn.TypeFunctionVersion)); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("unknown version: %v", err)
	}
}

type recPublisher struct {
	kind    catalog.AliasKind
	ttl     time.Duration
	release catalog.Release
	builds  []catalog.Build
	alias   string
	err     error
}

func (r *recPublisher) Publish(_ context.Context, p, ch crn.CRN, b []catalog.Build, opts ...catalog.PublishOption) (catalog.Release, error) {
	r.builds = b
	rel := catalog.Release{ID: crn.New(crn.ServiceRelease, "", p.Tenant, crn.TypeRelease), Project: p}
	for _, o := range opts {
		o(&rel)
	}
	r.release = rel
	return rel, r.err
}
func (r *recPublisher) MoveAlias(_ context.Context, _ crn.CRN, name string, kind catalog.AliasKind, _ crn.CRN, ttl time.Duration) (catalog.Alias, error) {
	r.alias, r.kind, r.ttl = name, kind, ttl
	return catalog.Alias{}, nil
}

func TestRunnerPublishes(t *testing.T) {
	out := pipeline.Outcome{
		Config:    &projectconfig.Config{Environments: map[string]projectconfig.Environment{"staging": {}, "dev": {}}},
		Functions: []pipeline.Built{{Spec: lookup.Spec{Name: "f"}, Image: "i", Digest: "d", ContentHash: "h"}},
	}
	pub := &recPublisher{}
	log := &statusLog{}
	r := &Runner{Processor: fakeProcessor{out: out}, Status: log, Catalog: pub}
	r.Start(&models.Repository{ID: uuid.New(), Name: "shop"}, zipBytes(t), Target{})
	r.Wait()
	if len(pub.builds) != 1 || pub.builds[0].ContentHash != "h" || pub.alias != "dev" {
		t.Fatalf("published %+v alias=%q", pub.builds, pub.alias)
	}
	if got := log.s[len(log.s)-1]; got != StatusReady {
		t.Fatalf("status = %s", got)
	}

	failing := &recPublisher{err: errors.New("db down")}
	log = &statusLog{}
	r = &Runner{Processor: fakeProcessor{out: out}, Status: log, Catalog: failing}
	r.Start(&models.Repository{ID: uuid.New()}, zipBytes(t), Target{})
	r.Wait()
	if got := log.s[len(log.s)-1]; got != StatusFailed || failing.alias != "" {
		t.Fatalf("publish failure must fail ingest without moving alias: %s %q", got, failing.alias)
	}
}

func TestOnlyEnvironmentsAreReportedLive(t *testing.T) {
	var live []string
	r := &Runner{Catalog: &recPublisher{}, Live: func(_ context.Context, _ crn.CRN, alias string) error {
		live = append(live, alias)
		return errors.New("warming never fails a deploy")
	}}
	repo := &models.Repository{ID: uuid.New()}
	for _, target := range []Target{{}, {Alias: "v1", Kind: catalog.AliasTag}, {Alias: "acme/shop/1", Kind: catalog.AliasPreview}} {
		if err := r.publish(context.Background(), repo, pipeline.Outcome{}, target, &deployments.Deployment{ProjectID: repo.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if len(live) != 1 || live[0] != "prod" {
		t.Fatalf("live = %v", live)
	}
}

func TestTargetEnvironment(t *testing.T) {
	envs := func(names ...string) *projectconfig.Config {
		c := &projectconfig.Config{Environments: map[string]projectconfig.Environment{}}
		for _, n := range names {
			c.Environments[n] = projectconfig.Environment{}
		}
		return c
	}
	cases := []struct {
		cfg  *projectconfig.Config
		want string
	}{
		{nil, "prod"}, {envs(), "prod"}, {envs("staging", "prod"), "prod"}, {envs("staging", "dev"), "dev"},
	}
	for i, c := range cases {
		if got := TargetEnvironment(c.cfg); got != c.want {
			t.Errorf("case %d: %q, want %q", i, got, c.want)
		}
	}
}

func TestReleaseEnvManifestRoundTripsThroughStore(t *testing.T) {
	ctx := context.Background()
	c := catalog.Catalog{Store: CatalogStore{Repo: newMemRepo()}}
	project := ProjectCRN(uuid.New())
	raw := json.RawMessage(`{"prod":{"Project":"shop","Env":"prod","Entries":[]}}`)
	rel, err := c.Publish(ctx, project, crn.New(crn.ServiceChange, "", crn.Nil, crn.TypeChange),
		[]catalog.Build{{Spec: lookup.Spec{Name: "f"}, Image: "r/f:1", Digest: "sha256:1", ContentHash: "1"}}, catalog.WithEnv(raw))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Store.Release(ctx, rel.ID)
	if err != nil || string(got.Env) != string(raw) {
		t.Fatalf("env must survive storage: %s %v", got.Env, err)
	}
}

func TestRetireThroughStore(t *testing.T) {
	ctx := context.Background()
	c := catalog.Catalog{Store: CatalogStore{Repo: newMemRepo()}}
	project := ProjectCRN(uuid.New())
	rel, err := c.Publish(ctx, project, crn.New(crn.ServiceChange, "", crn.Nil, crn.TypeChange),
		[]catalog.Build{{Spec: lookup.Spec{Name: "f"}, Image: "r/f:1", Digest: "sha256:1", ContentHash: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.MoveAlias(ctx, project, "acme/shop/1", catalog.AliasPreview, rel.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := c.Retire(ctx, project, "acme/shop/1", catalog.AliasPreview); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(ctx, project, "acme/shop/1"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("the alias must be gone after retirement: %v", err)
	}
}
