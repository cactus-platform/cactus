// Package imagebuild turns a rendered build context into a pushed image digest.
package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cactus-platform/cactus/build/factory"
)

// Request asks for one image to be built and pushed.
type Request struct {
	Repository string               // e.g. "localhost:5001/t-0192/shop/orders-create"
	Context    factory.BuildContext // rendered by factory.Runtime
	Logs       io.Writer            // build output, streamed as it happens; may be nil
	// Rebuild builds although an image of the same content exists: its base image or
	// its dependencies may be newer now.
	Rebuild bool
}

// Result identifies the pushed image.
type Result struct {
	Image  string // repository:tag
	Digest string // sha256:... as reported by the registry
	Reused bool   // true when an existing image for the same content hash was used
}

// Builder builds and pushes images.
type Builder interface {
	Build(ctx context.Context, req Request) (Result, error)
}

// Tag is the deterministic image tag for a content hash.
func Tag(hash string) string {
	if len(hash) > 32 {
		hash = hash[:32]
	}
	return "h-" + hash
}

// ErrNotFound is returned by Index.Find when a content hash was never built.
var ErrNotFound = errors.New("imagebuild: not found")

// Index remembers which digest was produced for a repository and content hash.
// It is backed by the FunctionVersion table in the catalog.
type Index interface {
	Find(ctx context.Context, repository, hash string) (digest string, err error)
	Save(ctx context.Context, repository, hash, digest string) error
}

// Idempotent skips builds whose content hash already has a digest.
type Idempotent struct {
	Index Index
	Next  Builder
}

// Build implements Builder.
func (i Idempotent) Build(ctx context.Context, req Request) (Result, error) {
	image := req.Repository + ":" + Tag(req.Context.Hash)
	switch d, err := i.Index.Find(ctx, req.Repository, req.Context.Hash); {
	case req.Rebuild:
	case err == nil:
		// After a rebuild, hosts may still have the earlier image under this tag.
		return Result{Image: image + "@" + d, Digest: d, Reused: true}, nil
	case !errors.Is(err, ErrNotFound):
		return Result{}, fmt.Errorf("imagebuild: index lookup: %w", err)
	}
	res, err := i.Next.Build(ctx, req)
	if err != nil {
		return Result{}, err
	}
	if err := i.Index.Save(ctx, req.Repository, req.Context.Hash, res.Digest); err != nil {
		return Result{}, fmt.Errorf("imagebuild: index save: %w", err)
	}
	if req.Rebuild {
		res.Image += "@" + res.Digest
	}
	return res, nil
}
