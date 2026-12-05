package change

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
)

// ZipSource is a Source backed by an uploaded ZIP archive.
type ZipSource struct {
	data []byte
}

// NewZipSource reads the whole archive from r and validates it.
func NewZipSource(r io.Reader) (*ZipSource, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("change: reading zip: %w", err)
	}
	if _, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err != nil {
		return nil, fmt.Errorf("change: invalid zip: %w", err)
	}
	return &ZipSource{data: data}, nil
}

// Snapshot implements Source.
func (z *ZipSource) Snapshot(context.Context) (fs.FS, Meta, error) {
	zr, err := zip.NewReader(bytes.NewReader(z.data), int64(len(z.data)))
	if err != nil {
		return nil, Meta{}, fmt.Errorf("change: invalid zip: %w", err)
	}
	sum := sha256.Sum256(z.data)
	return zr, Meta{Kind: KindZip, Hash: hex.EncodeToString(sum[:]), Size: int64(len(z.data))}, nil
}

// Archive returns the raw archive bytes, used to store the snapshot.
func (z *ZipSource) Archive() []byte { return z.data }
