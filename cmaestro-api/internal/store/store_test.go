package store

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// open returns a client of an in-memory server, or of the one that
// CMAESTRO_TEST_STORE names, whose data it deletes.
func open(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("CMAESTRO_TEST_STORE")
	if addr == "" {
		addr = miniredis.RunT(t).Addr()
	}
	c := Open(context.Background(), Config{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	if err := c.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpenWithoutServer(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	start := time.Now()
	c := Open(context.Background(), Config{Addr: "127.0.0.1:1", Timeout: 50 * time.Millisecond})
	defer c.Close()
	if !strings.Contains(logs.String(), "does not answer") {
		t.Errorf("a store that is down is worth a warning: %q", logs.String())
	}
	for range 100 {
		if err := c.Get(context.Background(), "x").Err(); err == nil {
			t.Fatal("an operation must fail")
		}
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("an outage must not cost a timeout per call: %s", took)
	}
}
