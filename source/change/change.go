// Package change captures code as an immutable Change: a content-addressed
// snapshot of a project's source, coming either from a ZIP upload or from git.
package change

import (
	"context"
	"io/fs"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

// Kind is where a Change's code comes from.
type Kind string

const (
	KindZip Kind = "zip"
	KindGit Kind = "git"
)

// Meta describes a snapshot as produced by a Source.
type Meta struct {
	Kind Kind
	Ref  string // branch, tag or pull request ref (git only)
	SHA  string // commit sha (git only)
	Hash string // sha256 of the snapshot content, hex encoded
	Size int64  // size of the snapshot archive in bytes
}

// Change is an immutable record of one captured snapshot of a project.
type Change struct {
	ID          crn.CRN
	Project     crn.CRN
	Kind        Kind
	Ref         string
	SHA         string
	Hash        string
	Size        int64
	SnapshotKey string // object key of the stored snapshot archive
	CreatedAt   time.Time
}

// Source produces snapshots of a project's code.
type Source interface {
	// Snapshot returns the code tree and its metadata.
	Snapshot(ctx context.Context) (fs.FS, Meta, error)
}
