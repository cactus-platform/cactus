package change

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"strings"
	"testing"
)

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZipSourceSnapshot(t *testing.T) {
	data := makeZip(t, map[string]string{"app.py": "print('hi')", "cactus.yaml": "version: 1"})
	src, err := NewZipSource(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	fsys, meta, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if meta.Kind != KindZip || meta.Size != int64(len(data)) || len(meta.Hash) != 64 {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	b, err := fs.ReadFile(fsys, "app.py")
	if err != nil || string(b) != "print('hi')" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	_, meta2, _ := src.Snapshot(context.Background())
	if meta.Hash != meta2.Hash {
		t.Fatal("hash must be stable")
	}
}

func TestZipSourceRejectsGarbage(t *testing.T) {
	if _, err := NewZipSource(strings.NewReader("not a zip")); err == nil {
		t.Fatal("want error for invalid zip")
	}
}
