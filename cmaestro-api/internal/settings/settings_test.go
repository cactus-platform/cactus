package settings

import (
	"cmaestro-api/internal/store"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cactus-platform/cactus/settings"
)

var ctx = context.Background()

func fixture(t *testing.T) (*Settings, *Memory, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	table := &Memory{}
	s := &Settings{Table: table, Store: store.Open(ctx, store.Config{Addr: server.Addr()})}
	t.Cleanup(func() { _ = s.Store.Close() })
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return s, table, server
}

func open(t *testing.T, s *Settings, project string) int {
	t.Helper()
	set, err := s.For(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	return set.Int(settings.StreamMaxOpen)
}

func TestReadsComeFromTheStore(t *testing.T) {
	s, table, _ := fixture(t)
	if err := s.Set(ctx, "p1", settings.Project, "stream.max_open", "50", "ada"); err != nil {
		t.Fatal(err)
	}
	if open(t, s, "p1") != 50 || open(t, s, "p2") != 20 {
		t.Error("the next call must see the change, and other projects must not")
	}
	table.Down = true
	if open(t, s, "p1") != 50 || table.Reads != 0 {
		t.Errorf("calls must not read the table: %d reads", table.Reads)
	}
}

func TestEmptiedOrStoppedStore(t *testing.T) {
	s, table, server := fixture(t)
	if err := s.Set(ctx, "p1", settings.Project, "stream.max_open", "50", "ada"); err != nil {
		t.Fatal(err)
	}
	server.FlushAll()
	if open(t, s, "p1") != 50 || table.Reads != 1 {
		t.Error("an emptied store must not look like one without settings")
	}
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if open(t, s, "p1") != 50 || table.Reads != 1 {
		t.Error("loading fills it again")
	}
	server.Close()
	if open(t, s, "p1") != 50 {
		t.Error("without the store, calls read the table")
	}
	if err := s.Set(ctx, "p1", settings.Project, "stream.max_open", "60", "ada"); err != nil {
		t.Errorf("a change is saved while the store is down: %v", err)
	}
	if err := server.Restart(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // the client tries again after a second
	if err := s.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if reads := table.Reads; open(t, s, "p1") != 60 || table.Reads != reads {
		t.Error("the missed change must reach the store")
	}
	server.Close()
	table.Down = true
	if _, err := s.For(ctx, "p1"); err == nil {
		t.Error("without both, a call must fail rather than run with wrong limits")
	}
}

func TestChanges(t *testing.T) {
	s, _, _ := fixture(t)
	var problem *ErrKey
	for _, c := range [][3]string{{"", "nope", "1"}, {"p1", "env.refresh", "5s"}, {"", "stream.max_open", "lots"}} {
		if err := s.Set(ctx, c[0], settings.Project, c[1], c[2], "ada"); !errors.As(err, &problem) {
			t.Errorf("%v: %v", c, err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.Set(ctx, "", settings.Maximum, "stream.max_open", "30", "ada"))
	problems, _, err := s.Check(ctx, "p1", map[string]string{"stream.max_open": "40"})
	if err != nil || len(problems) != 1 {
		t.Errorf("%v %v", problems, err)
	}
	must(s.SetFile(ctx, "p1", map[string]string{"stream.max_open": "25", "pool.max_idle": "1"}))
	if open(t, s, "p1") != 25 {
		t.Error("the file applies")
	}
	must(s.SetFile(ctx, "p1", map[string]string{"pool.max_idle": "1"}))
	if open(t, s, "p1") != 20 {
		t.Error("a deploy replaces the whole file, removed settings included")
	}
	must(s.Set(ctx, "p1", settings.Project, "stream.max_open", "7", "ada"))
	must(s.Reset(ctx, "p1", settings.Project, "stream.max_open"))
	if open(t, s, "p1") != 20 {
		t.Error("a reset goes back to the next layer")
	}
	must(s.Forget(ctx, "p1"))
	if set, _ := s.For(ctx, "p1"); set.Int(settings.PoolMaxIdle) != 4 {
		t.Error("a deleted project leaves nothing")
	}
}
