package change

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// ErrNotFound is returned by Index.Find when no Change matches.
var ErrNotFound = errors.New("change: not found")

// Blobs stores snapshot archives (SeaweedFS through the S3 API in production).
type Blobs interface {
	Put(ctx context.Context, key string, data []byte) error
}

// Index persists Changes and finds them by content.
type Index interface {
	// Find returns the Change of project with the given snapshot hash, or ErrNotFound.
	Find(ctx context.Context, project crn.CRN, hash string) (Change, error)
	Save(ctx context.Context, c Change) error
}

// Archiver is implemented by sources that can hand over their raw snapshot archive.
type Archiver interface {
	Archive() []byte
}

// Recorder turns a Source into a stored, immutable Change.
type Recorder struct {
	Blobs Blobs
	Index Index
	Now   func() time.Time // defaults to time.Now
}

// Record snapshots src for project. Recording the same content twice returns the
// existing Change, so retries and duplicate webhook deliveries are safe.
func (r Recorder) Record(ctx context.Context, project crn.CRN, src Source) (Change, error) {
	_, meta, err := src.Snapshot(ctx)
	if err != nil {
		return Change{}, err
	}
	if existing, err := r.Index.Find(ctx, project, meta.Hash); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Change{}, fmt.Errorf("change: looking up snapshot: %w", err)
	}

	arch, ok := src.(Archiver)
	if !ok {
		return Change{}, errors.New("change: source cannot provide an archive")
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	id := crn.New(crn.ServiceChange, "", project.Tenant, crn.TypeChange)
	key := fmt.Sprintf("%s/%s/%s.zip", project.Tenant, project.ID, id.ID)
	if err := r.Blobs.Put(ctx, key, arch.Archive()); err != nil {
		return Change{}, fmt.Errorf("change: storing snapshot: %w", err)
	}
	c := Change{
		ID: id, Project: project, Kind: meta.Kind, Ref: meta.Ref, SHA: meta.SHA,
		Hash: meta.Hash, Size: meta.Size, SnapshotKey: key, CreatedAt: now(),
	}
	if err := r.Index.Save(ctx, c); err != nil {
		return Change{}, fmt.Errorf("change: saving: %w", err)
	}
	return c, nil
}
