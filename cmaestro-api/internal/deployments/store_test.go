package deployments

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cmaestro-core/storage/sql"
	"github.com/google/uuid"
)

// Both stores must behave alike. SQL needs a Postgres on this machine, whose port
// is in CACTUS_TEST_POSTGRES, with "test" as its user, password and database.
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
		for range 2 {
			if err := db.AutoMigrate(&Deployment{}); err != nil {
				t.Fatal(err)
			}
		}
		testStore(t, SQL{DB: db})
	})
}

func testStore(t *testing.T, s Store) {
	ctx, project, other := context.Background(), uuid.New(), uuid.New()
	add := func(project uuid.UUID, alias, release string, status Status) *Deployment {
		d := &Deployment{ID: uuid.New(), ProjectID: project, Alias: alias, Kind: "env", Release: release, Status: status, StartedAt: time.Now().Truncate(time.Millisecond)}
		if err := s.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	one := add(project, "prod", "r1", Building)
	add(project, "prod", "r2", Ready)
	add(project, "dev", "r1", Ready)
	add(other, "prod", "r1", Ready)

	end := time.Now().Truncate(time.Millisecond)
	one.Status, one.Reason, one.Output, one.Dirty, one.FinishedAt, one.From = Ready, "why", "output", true, &end, &other
	one.Settings, one.Stages, one.Diagnostics = map[string]string{"call.timeout": "5s"}, []string{"dev", "prod"}, []string{"d"}
	if err := s.Save(ctx, one); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, project, one.ID)
	if err != nil || got.Number != 1 || got.Reason != "why" || got.Output != "output" || !got.Dirty || !got.FinishedAt.Equal(end) || *got.From != other ||
		got.Settings["call.timeout"] != "5s" || !slices.Equal(got.Stages, one.Stages) || !slices.Equal(got.Diagnostics, one.Diagnostics) || !got.StartedAt.Equal(one.StartedAt) {
		t.Fatalf("%v %+v", err, got)
	}
	one.Dirty, one.Reason = false, ""
	_ = s.Save(ctx, one)
	if got, _ = s.Get(ctx, project, one.ID); got.Dirty || got.Reason != "" {
		t.Errorf("empty values are saved too: %+v", got)
	}
	if _, err := s.Get(ctx, other, one.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("it is of another project: %v", err)
	}

	for name, c := range map[string]struct {
		q    Query
		want []int
	}{
		"all, newest first": {Query{}, []int{3, 2, 1}},
		"an environment":    {Query{Alias: "prod", Kind: "env"}, []int{2, 1}},
		"a release":         {Query{Alias: "prod", Release: "r1", Status: Ready}, []int{1}},
		"not a release":     {Query{Alias: "prod", NotRelease: "r2"}, []int{1}},
		"a page":            {Query{Before: 3, Limit: 1}, []int{2}},
	} {
		c.q.Project = project
		found, err := s.Find(ctx, c.q)
		var numbers []int
		for _, d := range found {
			numbers = append(numbers, d.Number)
			if d.Output != "" {
				t.Errorf("%s: a list has no output", name)
			}
		}
		if err != nil || !slices.Equal(numbers, c.want) {
			t.Errorf("%s: %v %v", name, err, numbers)
		}
	}

	var wait sync.WaitGroup
	for range 20 {
		wait.Go(func() {
			if err := s.Create(ctx, &Deployment{ID: uuid.New(), ProjectID: project, StartedAt: time.Now()}); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	all, _ := s.Find(ctx, Query{Project: project})
	for i, d := range all {
		if d.Number != len(all)-i {
			t.Fatalf("numbers are given once: %d at %d", d.Number, i)
		}
	}

	if err := s.Forget(ctx, project.String()); err != nil {
		t.Fatal(err)
	}
	_ = s.Save(ctx, one) // a build that ends after the project was deleted
	if left, _ := s.Find(ctx, Query{Project: project}); len(left) != 0 {
		t.Errorf("%d are left", len(left))
	}
	if left, _ := s.Find(ctx, Query{Project: other}); len(left) != 1 {
		t.Error("another project lost its deployments")
	}
}
