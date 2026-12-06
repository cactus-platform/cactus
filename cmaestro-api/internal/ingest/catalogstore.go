package ingest

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/google/uuid"
)

// CatalogStore implements catalog.Store on the core CatalogRepository. Rows are
// keyed by the UUID of each CRN; the service and type parts are implied by the
// table, tenant and region are stored next to the id.
type CatalogStore struct {
	Repo coreRepositories.CatalogRepository
}

var _ catalog.Store = CatalogStore{}

func nf(err error) error {
	if errors.Is(err, coreRepositories.ErrCatalogNotFound) {
		return catalog.ErrNotFound
	}
	return err
}

func u(id crn.UUID) uuid.UUID { return uuid.UUID(id) }

func mk(service, region string, tenant, id uuid.UUID, typ string) crn.CRN {
	return crn.CRN{Service: service, Region: region, Tenant: crn.UUID(tenant), Type: typ, ID: crn.UUID(id)}
}

func (s CatalogStore) toFunction(m *models.CatalogFunction) catalog.Function {
	return catalog.Function{
		ID:      mk(crn.ServiceFunction, m.Region, m.TenantID, m.ID, crn.TypeFunction),
		Project: mk(crn.ServiceProject, "", m.TenantID, m.ProjectID, crn.TypeProject),
		Name:    m.Name,
	}
}

func (s CatalogStore) FunctionByName(ctx context.Context, project crn.CRN, name string) (catalog.Function, error) {
	m, err := s.Repo.FunctionByName(ctx, u(project.ID), name)
	if err != nil {
		return catalog.Function{}, nf(err)
	}
	return s.toFunction(m), nil
}

func (s CatalogStore) FunctionByID(ctx context.Context, project crn.CRN, id crn.UUID) (catalog.Function, error) {
	m, err := s.Repo.FunctionByID(ctx, u(project.ID), u(id))
	if err != nil {
		return catalog.Function{}, nf(err)
	}
	return s.toFunction(m), nil
}

func (s CatalogStore) SaveFunction(ctx context.Context, f catalog.Function) error {
	return s.Repo.SaveFunction(ctx, &models.CatalogFunction{
		ID: u(f.ID.ID), TenantID: u(f.ID.Tenant), ProjectID: u(f.Project.ID), Region: f.ID.Region, Name: f.Name,
	})
}

func (s CatalogStore) toVersion(m *models.CatalogFunctionVersion) (catalog.FunctionVersion, error) {
	var spec lookup.Spec
	if m.Spec != "" {
		if err := json.Unmarshal([]byte(m.Spec), &spec); err != nil {
			return catalog.FunctionVersion{}, err
		}
	}
	return catalog.FunctionVersion{
		ID:          mk(crn.ServiceFunction, m.Region, m.TenantID, m.ID, crn.TypeFunctionVersion),
		Function:    mk(crn.ServiceFunction, m.Region, m.TenantID, m.FunctionID, crn.TypeFunction),
		Change:      mk(crn.ServiceChange, "", m.TenantID, m.ChangeID, crn.TypeChange),
		ContentHash: m.ContentHash, Image: m.Image, Digest: m.Digest, Spec: spec, CreatedAt: m.CreatedAt,
	}, nil
}

func (s CatalogStore) Version(ctx context.Context, id crn.CRN) (catalog.FunctionVersion, error) {
	m, err := s.Repo.VersionByID(ctx, u(id.ID))
	if err != nil {
		return catalog.FunctionVersion{}, nf(err)
	}
	return s.toVersion(m)
}

func (s CatalogStore) VersionByHash(ctx context.Context, function crn.CRN, hash string) (catalog.FunctionVersion, error) {
	m, err := s.Repo.VersionByHash(ctx, u(function.ID), hash)
	if err != nil {
		return catalog.FunctionVersion{}, nf(err)
	}
	v, err := s.toVersion(m)
	v.Function = function
	return v, err
}

func (s CatalogStore) SaveVersion(ctx context.Context, v catalog.FunctionVersion) error {
	spec, err := json.Marshal(v.Spec)
	if err != nil {
		return err
	}
	return s.Repo.SaveVersion(ctx, &models.CatalogFunctionVersion{
		ID: u(v.ID.ID), TenantID: u(v.ID.Tenant), Region: v.ID.Region,
		FunctionID: u(v.Function.ID), ChangeID: u(v.Change.ID),
		ContentHash: v.ContentHash, Image: v.Image, Digest: v.Digest, Spec: string(spec), CreatedAt: v.CreatedAt,
	})
}

func (s CatalogStore) SaveRelease(ctx context.Context, r catalog.Release) error {
	ids := make([]string, len(r.Versions))
	for i, v := range r.Versions {
		ids[i] = v.ID.String()
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return s.Repo.SaveRelease(ctx, &models.CatalogRelease{
		ID: u(r.ID.ID), TenantID: u(r.ID.Tenant), ProjectID: u(r.Project.ID), Region: r.ID.Region,
		ChangeID: u(r.Change.ID), VersionIDs: string(raw), Env: string(r.Env), CreatedAt: r.CreatedAt,
	})
}

func (s CatalogStore) Release(ctx context.Context, id crn.CRN) (catalog.Release, error) {
	m, err := s.Repo.GetRelease(ctx, u(id.ID))
	if err != nil {
		return catalog.Release{}, nf(err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(m.VersionIDs), &ids); err != nil {
		return catalog.Release{}, err
	}
	versions := make([]crn.CRN, len(ids))
	for i, raw := range ids {
		v, err := uuid.Parse(raw)
		if err != nil {
			return catalog.Release{}, err
		}
		versions[i] = mk(crn.ServiceFunction, m.Region, m.TenantID, v, crn.TypeFunctionVersion)
	}
	return catalog.Release{
		ID:       mk(crn.ServiceRelease, m.Region, m.TenantID, m.ID, crn.TypeRelease),
		Project:  mk(crn.ServiceProject, "", m.TenantID, m.ProjectID, crn.TypeProject),
		Change:   mk(crn.ServiceChange, "", m.TenantID, m.ChangeID, crn.TypeChange),
		Versions: versions, Env: json.RawMessage(m.Env), CreatedAt: m.CreatedAt,
	}, nil
}

func (s CatalogStore) Alias(ctx context.Context, project crn.CRN, name string) (catalog.Alias, error) {
	m, err := s.Repo.GetAlias(ctx, u(project.ID), name)
	if err != nil {
		return catalog.Alias{}, nf(err)
	}
	a := catalog.Alias{
		ID:      mk(crn.ServiceFunction, m.Region, m.TenantID, m.ID, crn.TypeAlias),
		Project: project, Name: m.Name, Kind: catalog.AliasKind(m.Kind),
		Release:   mk(crn.ServiceRelease, m.Region, m.TenantID, m.ReleaseID, crn.TypeRelease),
		UpdatedAt: m.UpdatedAt,
	}
	if m.ExpiresAt != nil {
		a.ExpiresAt = *m.ExpiresAt
	}
	return a, nil
}

func (s CatalogStore) DeleteAlias(ctx context.Context, project crn.CRN, name string) error {
	return s.Repo.DeleteAlias(ctx, u(project.ID), name)
}

func (s CatalogStore) SaveAlias(ctx context.Context, a catalog.Alias) error {
	m := &models.CatalogAlias{
		ID: u(a.ID.ID), TenantID: u(a.ID.Tenant), ProjectID: u(a.Project.ID), Region: a.ID.Region,
		Name: a.Name, Kind: string(a.Kind), ReleaseID: u(a.Release.ID), UpdatedAt: a.UpdatedAt,
	}
	if !a.ExpiresAt.IsZero() {
		t := a.ExpiresAt
		m.ExpiresAt = &t
	}
	return s.Repo.SaveAlias(ctx, m)
}
