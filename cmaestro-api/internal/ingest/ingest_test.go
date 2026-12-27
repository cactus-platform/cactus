package ingest

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/imagebuild"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/pipeline"
	"github.com/cactus-platform/cactus/source/change"
	"github.com/cactus-platform/cmaestro-core/models"
	coreRepositories "github.com/cactus-platform/cmaestro-core/repositories"
	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
)

type fakeChangeRepo struct{ saved []*models.Change }

func (f *fakeChangeRepo) FindChangeByHash(_ context.Context, p uuid.UUID, h string) (*models.Change, error) {
	for _, c := range f.saved {
		if c.ProjectID == p && c.Hash == h {
			return c, nil
		}
	}
	return nil, coreRepositories.ErrChangeNotFound
}
func (f *fakeChangeRepo) CreateChange(_ context.Context, c *models.Change) (*models.Change, error) {
	f.saved = append(f.saved, c)
	return c, nil
}

func TestChangesRoundTrip(t *testing.T) {
	repo := &fakeChangeRepo{}
	idx := Changes{Repo: repo}
	project := ProjectCRN(uuid.New())
	if _, err := idx.Find(context.Background(), project, "h"); !errors.Is(err, change.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	in := change.Change{
		ID: crn.New(crn.ServiceChange, "", crn.Nil, crn.TypeChange), Project: project,
		Kind: change.KindZip, Hash: "h", Size: 7, SnapshotKey: "k", CreatedAt: time.Unix(10, 0),
	}
	if err := idx.Save(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	got, err := idx.Find(context.Background(), project, "h")
	if err != nil || got.ID != in.ID || got.Project != project || got.Kind != change.KindZip || got.SnapshotKey != "k" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

type fakeBuildRepo struct{ m map[string]string }

func (f *fakeBuildRepo) FindFunctionBuild(_ context.Context, r, h string) (*models.FunctionBuild, error) {
	if d, ok := f.m[r+h]; ok {
		return &models.FunctionBuild{Repository: r, Hash: h, Digest: d}, nil
	}
	return nil, coreRepositories.ErrFunctionBuildNotFound
}
func (f *fakeBuildRepo) SaveFunctionBuild(_ context.Context, b *models.FunctionBuild) error {
	f.m[b.Repository+b.Hash] = b.Digest
	return nil
}

func TestBuildsIndex(t *testing.T) {
	b := Builds{Repo: &fakeBuildRepo{m: map[string]string{}}}
	if _, err := b.Find(context.Background(), "r", "h"); !errors.Is(err, imagebuild.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if err := b.Save(context.Background(), "r", "h", "sha256:x"); err != nil {
		t.Fatal(err)
	}
	if d, err := b.Find(context.Background(), "r", "h"); err != nil || d != "sha256:x" {
		t.Fatalf("got %q, %v", d, err)
	}
}

// A rebuild is what later deploys reuse. It needs a Postgres, see deployments.TestStores.
func TestBuildsKeepTheLatest(t *testing.T) {
	port, _ := strconv.Atoi(os.Getenv("CACTUS_TEST_POSTGRES"))
	if port == 0 {
		t.Skip("CACTUS_TEST_POSTGRES is not set")
	}
	db, err := sql.New(sql.Config{Endpoint: "127.0.0.1", Port: port, Username: "test", Password: "test", Database: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.FunctionBuild{}); err != nil {
		t.Fatal(err)
	}
	b, repository := Builds{Repo: coreRepositories.NewFunctionBuildRepository(db), DB: db}, uuid.NewString()
	for _, digest := range []string{"sha256:1", "sha256:2"} {
		if err := b.Save(context.Background(), repository, "h", digest); err != nil {
			t.Fatal(err)
		}
		if got, err := b.Find(context.Background(), repository, "h"); err != nil || got != digest {
			t.Fatalf("%q %v", got, err)
		}
	}
}

func TestImageRepository(t *testing.T) {
	id := uuid.New()
	got := ImageRepository("localhost:5001", ProjectCRN(id), "orders-create")
	if got != "localhost:5001/"+id.String()+"/orders-create" {
		t.Fatalf("got %q", got)
	}
}

type fakeProcessor struct {
	err error
	out pipeline.Outcome
}

func (f fakeProcessor) Process(context.Context, crn.CRN, string, change.Source, ...pipeline.Option) (pipeline.Outcome, error) {
	return f.out, f.err
}

type statusLog struct {
	mu sync.Mutex
	s  []models.IngestStatus
}

func (l *statusLog) Update(_ context.Context, _ *models.Repository, s models.IngestStatus) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.s = append(l.s, s)
	return nil
}

func zipBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("app.py")
	w.Write([]byte("x"))
	zw.Close()
	return buf.Bytes()
}

func statuses(t *testing.T, p Processor, archive []byte) string {
	t.Helper()
	log := &statusLog{}
	r := &Runner{Processor: p, Status: log, Timeout: time.Second}
	r.Start(&models.Repository{ID: uuid.New(), Name: "shop"}, archive, Target{})
	r.Wait()
	var parts []string
	for _, s := range log.s {
		parts = append(parts, string(s))
	}
	return strings.Join(parts, ",")
}

func TestRunnerStatuses(t *testing.T) {
	if got := statuses(t, fakeProcessor{}, zipBytes(t)); got != "building,ready" {
		t.Fatalf("success: %s", got)
	}
	if got := statuses(t, fakeProcessor{err: pipeline.ErrInvalid}, zipBytes(t)); got != "building,failed" {
		t.Fatalf("invalid: %s", got)
	}
	if got := statuses(t, fakeProcessor{err: errors.New("docker down")}, zipBytes(t)); got != "building,failed" {
		t.Fatalf("error: %s", got)
	}
	if got := statuses(t, fakeProcessor{}, []byte("not a zip")); got != "building,failed" {
		t.Fatalf("bad zip: %s", got)
	}
}
