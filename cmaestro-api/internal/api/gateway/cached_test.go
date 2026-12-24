package gateway

import (
	"cmaestro-api/internal/ingest"
	"cmaestro-api/internal/replies"
	"cmaestro-api/internal/store"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
)

// TestCacheOverHTTP goes through all of it: a function in Python, and a store.
func TestCacheOverHTTP(t *testing.T) {
	spec := httpSpec("page", "GET")
	spec.Cache, spec.Vary = "1m", []string{"accept-language"}
	inv := realInvoker(t, "n = 0\ndef page(size=1):\n    global n\n    n += 1\n    return {'n': n, 'x': 'x' * int(size)}\n", spec)
	server := miniredis.RunT(t)
	client := store.Open(context.Background(), store.Config{Addr: server.Addr()})
	defer client.Close()
	inv.Cache = replies.Store{Client: client}
	r := chi.NewRouter()
	(&Handler{Invoker: inv}).Register(r)
	get := func(query string, header ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "/run/"+ingest.ProjectCRN(project).ID.String()+"/prod/page?"+query, nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	stored := func(n int) {
		t.Helper()
		for range 200 {
			if len(server.Keys()) == n {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%d replies stored, want %d", len(server.Keys()), n)
	}

	first := get("size=1")
	stored(1)
	second := get("size=1")
	if first.Header().Get("X-Cactus-Cache") != "miss" || second.Header().Get("X-Cactus-Cache") != "hit" ||
		first.Body.String() != second.Body.String() || second.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%v %s\n%v %s", first.Header(), first.Body, second.Header(), second.Body)
	}
	if h := second.Header(); h.Get("Cache-Control") != "no-cache" || strings.Join(h.Values("Vary"), ",") != "Accept-Encoding,Accept-Language" || h.Get("Age") == "" {
		t.Errorf("%v", h)
	}
	if w := get("size=1", "If-None-Match", first.Header().Get("Etag")); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := get("size=1", "Accept-Language", "fr"); w.Header().Get("X-Cactus-Cache") != "miss" {
		t.Error("another language is another reply")
	}
	stored(2)

	large := get("size=5000").Body.String()
	stored(3)
	zipped := get("size=5000", "Accept-Encoding", "br, gzip;q=0.5")
	plain, err := gunzip(zipped.Body.Bytes())
	if zipped.Header().Get("Content-Encoding") != "gzip" || err != nil || string(plain) != large {
		t.Errorf("%v %v", zipped.Header(), err)
	}
	if w := get("size=5000", "Accept-Encoding", "gzip;q=0"); w.Header().Get("Content-Encoding") != "" || w.Body.String() != large {
		t.Errorf("a client without gzip gets plain text: %v", w.Header())
	}
	server.Close()
	if w := get("size=1"); w.Code != 200 || w.Header().Get("X-Cactus-Cache") != "miss" {
		t.Errorf("without the store the function answers: %d %v", w.Code, w.Header())
	}
}

// BenchmarkCacheHit is what the cache is for: compare it with BenchmarkCall.
func BenchmarkCacheHit(b *testing.B) {
	spec := httpSpec("echo", "GET")
	spec.Cache = "1h"
	inv := realInvoker(b, "def echo(x=None):\n    return {'x': x}\n", spec)
	client := store.Open(context.Background(), store.Config{Addr: miniredis.RunT(b).Addr()})
	defer client.Close()
	inv.Cache = replies.Store{Client: client}
	r := chi.NewRouter()
	(&Handler{Invoker: inv}).Register(r)
	for b.Loop() {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/run/"+ingest.ProjectCRN(project).ID.String()+"/prod/echo?x=a", nil))
		if w.Code != 200 {
			b.Fatal(w.Code, w.Body)
		}
	}
}
