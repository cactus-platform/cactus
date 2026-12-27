package sources

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
)

func pack(t *testing.T, files ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < len(files); i += 2 {
		w, _ := zw.Create(files[i])
		w.Write([]byte(files[i+1]))
	}
	zw.Close()
	return buf.Bytes()
}

func h(s string) string { return Hash([]byte(s)) }

// Both stores must behave alike. See deployments.TestStores about the Postgres.
func TestStores(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testStore(t, &Memory{}) })
	t.Run("sql", func(t *testing.T) {
		port, _ := strconv.Atoi(os.Getenv("CACTUS_TEST_POSTGRES"))
		if port == 0 {
			t.Skip("CACTUS_TEST_POSTGRES is not set")
		}
		db, err := sql.New(sql.Config{Endpoint: "127.0.0.1", Port: port, Username: "test", Password: "test", Database: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&File{}); err != nil {
			t.Fatal(err)
		}
		s, project, ctx := SQL{DB: db}, uuid.New(), context.Background()
		testStore(t, s)

		if err := s.Save(ctx, project, map[string][]byte{h("old"): []byte("old"), h("used"): []byte("used")}); err != nil {
			t.Fatal(err)
		}
		db.Model(&File{}).Where("project_id = ?", project).Update("used_at", time.Now().Add(-Keep-time.Hour))
		if _, err := s.Has(ctx, project, []string{h("used")}); err != nil {
			t.Fatal(err)
		}
		if err := s.Save(ctx, project, nil); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Load(ctx, project, []string{h("old"), h("used")}); err != nil || len(got) != 1 || string(got[h("used")]) != "used" {
			t.Errorf("only what nobody used for long goes: %v %v", got, err)
		}
	})
}

func testStore(t *testing.T, s Store) {
	ctx, project, other := context.Background(), uuid.New(), uuid.New()
	first := pack(t, "app.py", "one", "lib/b.py", "two", "empty", "")
	if err := Remember(ctx, s, project, first); err != nil {
		t.Fatal(err)
	}
	if err := Remember(ctx, s, project, first); err != nil {
		t.Fatal("twice:", err)
	}
	m := Manifest{"app.py": h("changed"), "lib/b.py": h("two"), "copy.py": h("two"), "empty": h("")}
	if got, err := Missing(ctx, s, project, m); err != nil || !slices.Equal(got, []string{"app.py"}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, _ := Missing(ctx, s, other, m); len(got) != 4 {
		t.Errorf("another project does not learn what this one has: %v", got)
	}
	archive, err := Complete(ctx, s, project, m, pack(t, "app.py", "changed"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	zr, _ := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	var names []string
	for _, f := range zr.File {
		data, _ := fs.ReadFile(zr, f.Name)
		names = append(names, f.Name+"="+string(data))
	}
	if got := strings.Join(names, " "); got != "app.py=changed copy.py=two empty= lib/b.py=two" {
		t.Error(got)
	}
	if _, err := Complete(ctx, s, project, m, pack(t), 1<<20); !errors.Is(err, ErrMissing) {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := Complete(ctx, s, project, m, pack(t, "app.py", "something else"), 1<<20); !errors.Is(err, ErrMissing) {
		t.Errorf("content that is not what the manifest says: %v", err)
	}
	if _, err := Complete(ctx, s, project, m, pack(t, "app.py", "changed"), 10); !errors.Is(err, ErrInvalid) {
		t.Errorf("the limit is about the whole project: %v", err)
	}
	if err := s.Forget(ctx, project.String()); err != nil {
		t.Fatal(err)
	}
	if got, _ := Missing(ctx, s, project, m); len(got) != 4 {
		t.Errorf("forgotten: %v", got)
	}
}

func TestManifestCheck(t *testing.T) {
	for name, ok := range map[string]bool{"a/b.py": true, "../a": false, "/a": false, "a//b": false, ".": false, "": false, `a\b`: false} {
		if err := (Manifest{name: h("")}).Check(); (err == nil) != ok {
			t.Errorf("%q: %v", name, err)
		}
	}
	if (Manifest{}).Check() == nil || (Manifest{"a": "abc"}).Check() == nil {
		t.Error("an empty manifest, or a bad hash")
	}
}

func TestUnpackLimits(t *testing.T) {
	bomb := pack(t, "a", strings.Repeat("a", maxTotal/2+1), "b", strings.Repeat("b", maxTotal/2+1))
	if _, err := unpack(bomb); err == nil {
		t.Errorf("%d bytes became more than %d", len(bomb), maxTotal)
	}
}
