// Package factory renders per-function build contexts (RuntimeFactory).
// Rendering is pure and deterministic: the same inputs always give the same
// files and the same content hash, which is what makes builds idempotent.
package factory

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"sort"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/lookup"
)

// Input is everything needed to render one function's image.
type Input struct {
	Source  fs.FS
	Runtime discovery.RuntimeSpec
	Spec    lookup.Spec
	// Omit are files that the function does not need, relative to the root of the
	// source. They stay out of its image, so that using one after all is an error and
	// not old code.
	Omit map[string]bool
}

// File is one file of a build context.
type File struct {
	Path string // slash separated, relative to the context root
	Mode int64
	Data []byte
}

// BuildContext is the rendered, hash-addressed context of one image.
type BuildContext struct {
	Files      []File // sorted by Path; always contains "Dockerfile"
	Hash       string // sha256 hex of all files
	Dockerfile string
}

// Adapter renders build contexts for one language.
type Adapter interface {
	Language() string
	Render(in Input) (BuildContext, error)
}

// Runtime dispatches to the adapter registered for a language.
type Runtime struct {
	adapters map[string]Adapter
}

// New builds a Runtime factory from adapters.
func New(adapters ...Adapter) *Runtime {
	r := &Runtime{adapters: map[string]Adapter{}}
	for _, a := range adapters {
		r.adapters[a.Language()] = a
	}
	return r
}

// Render renders the build context for in.
func (r *Runtime) Render(in Input) (BuildContext, error) {
	a, ok := r.adapters[in.Runtime.Language]
	if !ok {
		return BuildContext{}, fmt.Errorf("factory: no adapter for language %q", in.Runtime.Language)
	}
	return a.Render(in)
}

// Finalize sorts files and computes the hash. Adapters call it last.
func Finalize(files []File) BuildContext {
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	h := sha256.New()
	var dockerfile string
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%o\x00%d\x00", f.Path, f.Mode, len(f.Data))
		h.Write(f.Data)
		if f.Path == "Dockerfile" {
			dockerfile = string(f.Data)
		}
	}
	return BuildContext{Files: files, Hash: hex.EncodeToString(h.Sum(nil)), Dockerfile: dockerfile}
}

// Tar returns the context as a tar stream, the form docker and BuildKit accept.
// Timestamps are zeroed so the archive itself is reproducible.
func (c BuildContext) Tar() (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range c.Files {
		if err := tw.WriteHeader(&tar.Header{Name: f.Path, Mode: f.Mode, Size: int64(len(f.Data)), Format: tar.FormatPAX}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}
