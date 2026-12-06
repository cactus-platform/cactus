package change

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
	"path"
	"sort"
	"strings"
	"time"
)

// Limits on a fetched repository archive.
const (
	maxEntries      = 50_000
	maxUncompressed = 512 << 20
)

// GitSource is a Source backed by the archive of one commit, as providers serve
// it (a ZIP with a single top-level directory, e.g. "acme-shop-0123abc/").
// The archive is normalized: the top-level directory is removed, entries are
// sorted and timestamps cleared, so the same commit always yields the same hash.
type GitSource struct {
	data []byte
	ref  string
	sha  string
}

// NewGitSource normalizes the provider archive read from r.
func NewGitSource(r io.Reader, ref, sha string) (*GitSource, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("change: reading git archive: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("change: invalid git archive: %w", err)
	}
	if len(zr.File) > maxEntries {
		return nil, errors.New("change: git archive has too many entries")
	}

	prefix := commonDir(zr.File)
	type entry struct {
		name string
		f    *zip.File
	}
	var entries []entry
	var total uint64
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, prefix)
		clean := path.Clean(name)
		if name == "" || strings.HasSuffix(f.Name, "/") || f.Mode()&fs.ModeSymlink != 0 {
			continue // directories are implied; symlinks never leave the snapshot
		}
		if clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
			return nil, fmt.Errorf("change: unsafe path %q in git archive", f.Name)
		}
		total += f.UncompressedSize64
		if total > maxUncompressed {
			return nil, errors.New("change: git archive is too large")
		}
		entries = append(entries, entry{clean, f})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate, Modified: time.Unix(0, 0).UTC()}
		h.SetMode(e.f.Mode().Perm())
		w, err := zw.CreateHeader(h)
		if err != nil {
			return nil, err
		}
		rc, err := e.f.Open()
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(w, io.LimitReader(rc, maxUncompressed))
		rc.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &GitSource{data: buf.Bytes(), ref: ref, sha: sha}, nil
}

// commonDir returns "dir/" when every entry lives below one top-level directory.
func commonDir(files []*zip.File) string {
	prefix := ""
	for _, f := range files {
		i := strings.IndexByte(f.Name, '/')
		if i < 0 {
			return "" // a file at the root: nothing to strip
		}
		top := f.Name[:i+1]
		if prefix == "" {
			prefix = top
		} else if prefix != top {
			return ""
		}
	}
	return prefix
}

// Snapshot implements Source.
func (g *GitSource) Snapshot(context.Context) (fs.FS, Meta, error) {
	zr, err := zip.NewReader(bytes.NewReader(g.data), int64(len(g.data)))
	if err != nil {
		return nil, Meta{}, err
	}
	sum := sha256.Sum256(g.data)
	return zr, Meta{Kind: KindGit, Ref: g.ref, SHA: g.sha, Hash: hex.EncodeToString(sum[:]), Size: int64(len(g.data))}, nil
}

// Archive implements Archiver.
func (g *GitSource) Archive() []byte { return g.data }
