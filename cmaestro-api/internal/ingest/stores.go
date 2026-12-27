// Package ingest connects the cactus pipeline to the API's storage: it adapts
// the core repositories and the artifact bucket to the pipeline interfaces and
// runs the pipeline in the background after an upload.
package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/cactus-platform/cmaestro-core/storage/bucket"
	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

// Blobs stores change snapshots in the artifact bucket.
type Blobs struct{ Store *bucket.Client }

// Put implements change.Blobs.
func (b Blobs) Put(ctx context.Context, key string, data []byte) error {
	_, err := b.Store.UploadZip(ctx, bytes.NewReader(data), int64(len(data)), "changes/"+key)
	return err
}

// Changes persists Changes with the core ChangeRepository.
type Changes struct {
	Repo coreRepositories.ChangeRepository
}

// Find implements change.Index.
func (c Changes) Find(ctx context.Context, project crn.CRN, hash string) (change.Change, error) {
	m, err := c.Repo.FindChangeByHash(ctx, uuid.UUID(project.ID), hash)
	if errors.Is(err, coreRepositories.ErrChangeNotFound) {
		return change.Change{}, change.ErrNotFound
	}
	if err != nil {
		return change.Change{}, err
	}
	return fromModel(m, project), nil
}

// Save implements change.Index.
func (c Changes) Save(ctx context.Context, ch change.Change) error {
	_, err := c.Repo.CreateChange(ctx, &models.Change{
		ID:          uuid.UUID(ch.ID.ID),
		TenantID:    uuid.UUID(ch.ID.Tenant),
		ProjectID:   uuid.UUID(ch.Project.ID),
		Kind:        string(ch.Kind),
		Ref:         ch.Ref,
		SHA:         ch.SHA,
		Hash:        ch.Hash,
		Size:        ch.Size,
		SnapshotKey: ch.SnapshotKey,
		CreatedAt:   ch.CreatedAt,
	})
	return err
}

func fromModel(m *models.Change, project crn.CRN) change.Change {
	return change.Change{
		ID:          crn.CRN{Service: crn.ServiceChange, Tenant: crn.UUID(m.TenantID), Type: crn.TypeChange, ID: crn.UUID(m.ID)},
		Project:     project,
		Kind:        change.Kind(m.Kind),
		Ref:         m.Ref,
		SHA:         m.SHA,
		Hash:        m.Hash,
		Size:        m.Size,
		SnapshotKey: m.SnapshotKey,
		CreatedAt:   m.CreatedAt,
	}
}

// Builds remembers image digests with the core FunctionBuildRepository.
type Builds struct {
	Repo coreRepositories.FunctionBuildRepository
	DB   *sql.Client
}

// Find implements imagebuild.Index.
func (b Builds) Find(ctx context.Context, repository, hash string) (string, error) {
	fb, err := b.Repo.FindFunctionBuild(ctx, repository, hash)
	if errors.Is(err, coreRepositories.ErrFunctionBuildNotFound) {
		return "", imagebuild.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return fb.Digest, nil
}

// Save implements imagebuild.Index.
func (b Builds) Save(ctx context.Context, repository, hash, digest string) error {
	build := &models.FunctionBuild{Repository: repository, Hash: hash, Digest: digest}
	if b.DB == nil {
		return b.Repo.SaveFunctionBuild(ctx, build)
	}
	// The repository keeps the first digest, and a rebuild must count from now on.
	return b.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "repository"}, {Name: "hash"}}, DoUpdates: clause.AssignmentColumns([]string{"digest"}),
	}).Create(build).Error
}

// ProjectCRN derives the project CRN of a repository. Tenancy does not exist
// yet, so the tenant is the nil UUID until accounts are introduced.
func ProjectCRN(repositoryID uuid.UUID) crn.CRN {
	return crn.CRN{Service: crn.ServiceProject, Type: crn.TypeProject, ID: crn.UUID(repositoryID)}
}

// ImageRepository returns the registry repository for a function of a project.
func ImageRepository(registry string, project crn.CRN, function string) string {
	return fmt.Sprintf("%s/%s/%s", registry, uuid.UUID(project.ID), function)
}
