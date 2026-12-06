package change

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"
)

func providerZip(t *testing.T, entries map[string]string, order []string, mod time.Time) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range order {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: mod})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(entries[name]))
	}
	zw.Close()
	return buf.Bytes()
}

var files = map[string]string{
	"acme-shop-0123abc/":               "",
	"acme-shop-0123abc/cactus.yaml":    "version: 1\nproject: shop\n",
	"acme-shop-0123abc/src/app.py":     "print('hi')\n",
	"acme-shop-0123abc/src/helpers.py": "x = 1\n",
}

func TestGitSourceStripsTheTopLevelDirectory(t *testing.T) {
	src, err := NewGitSource(bytes.NewReader(providerZip(t, files, []string{"acme-shop-0123abc/", "acme-shop-0123abc/cactus.yaml", "acme-shop-0123abc/src/app.py", "acme-shop-0123abc/src/helpers.py"}, time.Now())), "refs/heads/main", "0123abc")
	if err != nil {
		t.Fatal(err)
	}
	fsys, meta, err := src.Snapshot(context.Background())
	if err != nil || meta.Kind != KindGit || meta.Ref != "refs/heads/main" || meta.SHA != "0123abc" || meta.Hash == "" {
		t.Fatalf("%+v %v", meta, err)
	}
	b, err := fs.ReadFile(fsys, "cactus.yaml")
	if err != nil || !strings.Contains(string(b), "project: shop") {
		t.Fatalf("cactus.yaml must be at the root: %v", err)
	}
	if _, err := fs.ReadFile(fsys, "src/app.py"); err != nil {
		t.Fatal(err)
	}
}

func TestSameCommitSameHashRegardlessOfOrderAndTimestamps(t *testing.T) {
	a, _ := NewGitSource(bytes.NewReader(providerZip(t, files, []string{"acme-shop-0123abc/cactus.yaml", "acme-shop-0123abc/src/app.py", "acme-shop-0123abc/src/helpers.py"}, time.Unix(1000, 0))), "r", "s")
	b, _ := NewGitSource(bytes.NewReader(providerZip(t, files, []string{"acme-shop-0123abc/src/helpers.py", "acme-shop-0123abc/cactus.yaml", "acme-shop-0123abc/src/app.py"}, time.Unix(9000, 0))), "r", "s")
	_, ma, _ := a.Snapshot(context.Background())
	_, mb, _ := b.Snapshot(context.Background())
	if ma.Hash != mb.Hash {
		t.Fatal("the hash must depend on content only, or every delivery would rebuild")
	}
	changed := map[string]string{"acme-shop-0123abc/cactus.yaml": "version: 1\nproject: other\n"}
	c, _ := NewGitSource(bytes.NewReader(providerZip(t, changed, []string{"acme-shop-0123abc/cactus.yaml"}, time.Unix(1000, 0))), "r", "s")
	if _, mc, _ := c.Snapshot(context.Background()); mc.Hash == ma.Hash {
		t.Fatal("different content must hash differently")
	}
}

func TestGitSourceRefusesUnsafeArchives(t *testing.T) {
	bad := map[string]string{"x/": "", "x/../../etc/passwd": "boom"}
	if _, err := NewGitSource(bytes.NewReader(providerZip(t, bad, []string{"x/", "x/../../etc/passwd"}, time.Now())), "r", "s"); err == nil {
		t.Fatal("path traversal must be refused")
	}
	if _, err := NewGitSource(strings.NewReader("not a zip"), "r", "s"); err == nil {
		t.Fatal("garbage must be refused")
	}
}

func TestGitSourceKeepsRootFilesWhenThereIsNoWrapperDirectory(t *testing.T) {
	flat := map[string]string{"cactus.yaml": "version: 1\n", "app.py": "x=1\n"}
	src, err := NewGitSource(bytes.NewReader(providerZip(t, flat, []string{"cactus.yaml", "app.py"}, time.Now())), "r", "s")
	if err != nil {
		t.Fatal(err)
	}
	fsys, _, _ := src.Snapshot(context.Background())
	if _, err := fs.ReadFile(fsys, "app.py"); err != nil {
		t.Fatal(err)
	}
}
