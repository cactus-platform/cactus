// Package sources keeps the files of the uploads of a project by their hash, so that
// a client only has to send those that changed.
package sources

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// Keep is how long a file stays after the last upload that had it.
	Keep = 30 * 24 * time.Hour
	// MaxFiles is the most files that a manifest may list.
	MaxFiles = 20000
	// maxTotal is the most that the files of one upload have together, unpacked.
	// Larger ones are still deployed, but not kept.
	maxTotal = 64 << 20
)

// Manifest lists every file of an upload: its hash by its path.
type Manifest map[string]string

var hash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Check says what is wrong with a manifest that a client sent.
func (m Manifest) Check() error {
	if len(m) == 0 || len(m) > MaxFiles {
		return fmt.Errorf("a manifest lists 1 to %d files", MaxFiles)
	}
	for name, h := range m {
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
			return fmt.Errorf("%q is not the path of a file", name)
		}
		if !hash.MatchString(h) {
			return fmt.Errorf("the hash of %q is not a SHA-256", name)
		}
	}
	return nil
}

// Hash is how files are named.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Store keeps files of projects. SQL in production, Memory in tests. A project never
// learns whether another one has a file.
type Store interface {
	// Has returns those of the hashes that the project has, and keeps them for longer.
	Has(ctx context.Context, project uuid.UUID, hashes []string) (map[string]bool, error)
	Load(ctx context.Context, project uuid.UUID, hashes []string) (map[string][]byte, error)
	// Save adds files by their hash, and drops those that no upload had for Keep.
	Save(ctx context.Context, project uuid.UUID, files map[string][]byte) error
	Forget(ctx context.Context, project string) error
}

// Missing names the files of a manifest that the project does not have, sorted.
func Missing(ctx context.Context, s Store, project uuid.UUID, m Manifest) ([]string, error) {
	has, err := s.Has(ctx, project, slices.Compact(slices.Sorted(maps.Values(m))))
	if err != nil {
		return nil, err
	}
	out := []string{}
	for name, h := range m {
		if !has[h] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ErrMissing means that a file was neither sent nor kept.
var ErrMissing = errors.New("some files are missing: send all of them")

// ErrInvalid means that the client sent something that does not fit together.
var ErrInvalid = errors.New("sources: invalid upload")

// Complete returns the archive of a manifest: from the files that part has, and the
// ones kept for the project. The same files always give the same archive. It has at
// most limit bytes, packed.
func Complete(ctx context.Context, s Store, project uuid.UUID, m Manifest, part []byte, limit int64) ([]byte, error) {
	if err := m.Check(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	files, err := unpack(part)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var kept []string
	for _, h := range m {
		if _, sent := files[h]; !sent {
			kept = append(kept, h)
		}
	}
	slices.Sort(kept)
	loaded, err := s.Load(ctx, project, slices.Compact(kept))
	if err != nil {
		return nil, err
	}
	maps.Copy(files, loaded)

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	total := 0
	for _, name := range slices.Sorted(maps.Keys(m)) {
		data, ok := files[m[name]]
		if !ok {
			return nil, ErrMissing
		}
		// One file may appear under many names.
		if total += len(data); total > maxTotal {
			return nil, fmt.Errorf("%w: the files have more than %d bytes together", ErrInvalid, maxTotal)
		}
		w, err := zw.Create(name)
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if int64(out.Len()) > limit {
		return nil, fmt.Errorf("%w: the project has more than %d bytes, packed", ErrInvalid, limit)
	}
	return out.Bytes(), nil
}

// Remember keeps the files of an archive for the next upload.
func Remember(ctx context.Context, s Store, project uuid.UUID, archive []byte) error {
	files, err := unpack(archive)
	if err != nil {
		return err
	}
	return s.Save(ctx, project, files)
}

// unpack returns the files of an archive by their hash.
func unpack(archive []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	left := int64(maxTotal)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		// The size in the archive is only what its author says.
		data, err := io.ReadAll(io.LimitReader(r, left+1))
		r.Close()
		if err != nil {
			return nil, err
		}
		if left -= int64(len(data)); left < 0 {
			return nil, fmt.Errorf("its files have more than %d bytes together", maxTotal)
		}
		out[Hash(data)] = data
	}
	return out, nil
}
