package sessions

import (
	"cmaestro-api/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/cactus-platform/cactus/settings"
)

func open(t *testing.T, addr string) Store {
	t.Helper()
	c := store.Open(context.Background(), store.Config{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	return Store{Client: c}
}

func TestSessions(t *testing.T) {
	server := miniredis.RunT(t)
	s, ctx := open(t, server.Addr()), context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	counted := func(project string, want string) {
		t.Helper()
		if got := server.HGet(used, project); got != want {
			t.Errorf("%s uses %q, want %q", project, got, want)
		}
	}
	if _, err := s.Load(ctx, "a"); !errors.Is(err, ErrLost) {
		t.Errorf("%v", err)
	}
	must(s.Save(ctx, "p", "a", json.RawMessage(`{"n":1}`)))
	must(s.Save(ctx, "q", "b", json.RawMessage(`{}`)))
	must(s.Save(ctx, "p", "a", json.RawMessage(`{"n":12}`)))
	if got, err := s.Load(ctx, "a"); err != nil || string(got) != `{"n":12}` {
		t.Errorf("%s %v", got, err)
	}
	counted("p", "158")
	counted(total, "310")
	if server.TTL(prefix+"a") != 0 {
		t.Error("a session with an expiry could be evicted")
	}
	must(s.Delete(ctx, "p", "a"))
	must(s.Delete(ctx, "p", "a"))
	counted("p", "")
	counted(total, "152")
	must(s.Client.Set(ctx, "reply:x", "1", 0).Err())
	must(s.Clear(ctx))
	if keys := server.Keys(); len(keys) != 1 || keys[0] != "reply:x" {
		t.Errorf("only sessions are removed: %v", keys)
	}
	server.Close()
	if s.Room(ctx, "p", settings.Set{}) == nil {
		t.Error("a store that is down has no room")
	}
}

func TestMaxMemory(t *testing.T) {
	if got := maxMemory("# Memory\r\nused_memory:12\r\nmaxmemory:1048576\r\nmaxmemory_human:1M\r\n"); got != 1<<20 {
		t.Errorf("%d", got)
	}
}

// TestFullStore needs a real server, whose memory it limits: CMAESTRO_TEST_STORE.
func TestFullStore(t *testing.T) {
	addr := os.Getenv("CMAESTRO_TEST_STORE")
	if addr == "" {
		t.Skip("CMAESTRO_TEST_STORE is not set")
	}
	s, ctx := open(t, addr), context.Background()
	c := s.Client
	if err := c.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	c.ConfigSet(ctx, "maxmemory-policy", "volatile-lru")
	c.ConfigSet(ctx, "maxmemory", "8mb")
	t.Cleanup(func() { c.ConfigSet(ctx, "maxmemory", "0"); c.FlushDB(ctx) })

	for i := range 100 { // cached replies, which make room
		c.Set(ctx, fmt.Sprintf("reply:%d", i), strings.Repeat("r", 20<<10), 1<<40)
	}
	session := json.RawMessage(`"` + strings.Repeat("s", 60<<10) + `"`)
	var saved []string
	add := func(project string) error {
		id := fmt.Sprintf("%s-%d", project, len(saved))
		err := s.Save(ctx, project, id, session)
		if err == nil {
			saved = append(saved, id)
		}
		return err
	}
	set := settings.Set{}.With(settings.SessionProjectShare, 20).With(settings.SessionRefuseAbove, 40)
	for s.Room(ctx, "p", set) == nil {
		if err := add("p"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Room(ctx, "p", set); !errors.Is(err, ErrShare) {
		t.Errorf("%v", err)
	}
	for s.Room(ctx, "q", set) == nil {
		if err := add("q"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Room(ctx, "r", set); !errors.Is(err, ErrFull) {
		t.Errorf("%v", err)
	}
	// Open connections go on until nothing is left, and then keep what they had.
	for add("p") == nil {
		if len(saved) > 1000 {
			t.Fatal("the store has no limit")
		}
	}
	for _, id := range saved {
		if got, err := s.Load(ctx, id); err != nil || len(got) != len(session) {
			t.Fatalf("the session of %s was lost: %v", id, err)
		}
	}
	if err := s.Save(ctx, "p", saved[0], json.RawMessage(`"`+strings.Repeat("t", 200<<10)+`"`)); err == nil {
		t.Error("there is no room for this")
	}
	if got, _ := s.Load(ctx, saved[0]); string(got) != string(session) {
		t.Error("a save that fails must leave the old session")
	}
}
