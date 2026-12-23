package replies

import (
	"cmaestro-api/internal/store"
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cactus-platform/cactus/serve/invoke"
)

func TestReplies(t *testing.T) {
	server := miniredis.RunT(t)
	client := store.Open(context.Background(), store.Config{Addr: server.Addr()})
	defer client.Close()
	s, ctx := Store{Client: client}, context.Background()

	in := invoke.Reply{Status: 200, Header: map[string][]string{"A": {"b", "c"}}, Body: []byte{0, 255, 1}, Gzip: true, ETag: `W/"x"`, Stored: time.UnixMilli(1000)}
	s.Put(ctx, "k", in, time.Minute)
	if out, ok := s.Get(ctx, "k", nil); !ok || !reflect.DeepEqual(in, out) {
		t.Errorf("got %+v, want %+v", out, in)
	}
	if out, ok := s.Get(ctx, "k", func(etag string) bool { return etag == in.ETag }); !ok || out.Body != nil {
		t.Errorf("a client that has the body does not need it: %+v", out)
	}
	if out, ok := s.Get(ctx, "k", func(string) bool { return false }); !ok || len(out.Body) != 3 {
		t.Errorf("%+v", out)
	}
	s.Put(ctx, "raw", invoke.Reply{Status: 200, Header: map[string][]string{}}, time.Minute)
	s.Put(ctx, "json", invoke.Reply{Status: 200}, time.Minute)
	raw, ok := s.Get(ctx, "raw", nil)
	value, ok2 := s.Get(ctx, "json", nil)
	if !ok || !ok2 || raw.Header == nil || value.Header != nil {
		t.Error("a response without headers is not a JSON value")
	}
	server.FastForward(2 * time.Minute)
	if _, ok := s.Get(ctx, "k", nil); ok {
		t.Error("it must expire")
	}
	server.Close()
	if _, ok := s.Get(ctx, "k", nil); ok {
		t.Error("a store that is down has nothing")
	}
	s.Put(ctx, "k", in, time.Minute) // and does not hurt
}
