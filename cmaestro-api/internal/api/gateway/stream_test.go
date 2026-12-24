package gateway

import (
	"bufio"
	"cmaestro-api/internal/ingest"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/cactus-platform/cactus/settings"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// kit skips a test that needs the cactuskit library.
func kit(tb testing.TB) {
	tb.Helper()
	if os.Getenv("CACTUSKIT_PYTHON") != "" {
		return
	}
	next, _ := filepath.Abs("../../../../../cactuskit/python")
	if _, err := os.Stat(filepath.Join(next, "cactuskit", "web.py")); err != nil {
		tb.Skip("cactuskit not found; set CACTUSKIT_PYTHON")
	}
	if tt, ok := tb.(*testing.T); ok {
		tt.Setenv("CACTUSKIT_PYTHON", next)
	}
}

const streams = `
import os, time
from cactuskit import Response, cactuize

@cactuize()
def ticks(n: int = 3, wait: float = 0, fail: str = "", mark: str = ""):
    try:
        for i in range(int(n)):
            yield {"n": i}
            time.sleep(float(wait))
        if fail:
            raise ValueError("secret detail")
    finally:
        pass

@cactuize()
def blob():
    return Response(iter([b"\xff\x00", "text"]), headers={"content-type": "application/x-thing", "set-cookie": "a=b"})
`

func streamServer(t *testing.T, set settings.Set, change ...func(*lookup.Spec)) (*invoke.Invoker, func(ctx context.Context, path string) *http.Response) {
	t.Helper()
	kit(t)
	ticks, blob := httpSpec("ticks", "GET"), httpSpec("blob", "GET")
	for _, c := range change {
		c(&ticks)
	}
	inv := realInvoker(t, streams, ticks, blob)
	inv.Settings = func(context.Context, string) (settings.Set, error) { return set, nil }
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	(&Handler{Invoker: inv}).Register(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return inv, func(ctx context.Context, path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/run/"+ingest.ProjectCRN(project).ID.String()+"/prod/"+path, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = res.Body.Close() })
		return res
	}
}

func TestStream(t *testing.T) {
	_, get := streamServer(t, settings.Set{})
	start := time.Now()
	res := get(context.Background(), "ticks?n=2&wait=0.4")
	first, _ := bufio.NewReader(res.Body).ReadString('\n')
	if took := time.Since(start); first != "data: {\"n\":0}\n" || took > 700*time.Millisecond {
		t.Errorf("the first event must not wait for the last: %q after %s", first, took)
	}
	h := res.Header
	if res.StatusCode != 200 || h.Get("Content-Type") != "text/event-stream" || h.Get("Cache-Control") != "no-cache" || h.Get("X-Cactus-Invocation-Id") == "" {
		t.Errorf("%d %v", res.StatusCode, h)
	}
	all, err := io.ReadAll(get(context.Background(), "ticks?n=3").Body)
	if err != nil || strings.Count(string(all), "\n\n") != 3 {
		t.Errorf("%q %v", all, err)
	}
	res = get(context.Background(), "blob")
	all, err = io.ReadAll(res.Body)
	if err != nil || string(all) != "\xff\x00text" || res.Header.Get("Set-Cookie") != "" || res.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("%q %v %v", all, err, res.Header)
	}
}

func TestBrokenStreamIsNoCompleteReply(t *testing.T) {
	_, get := streamServer(t, settings.Set{})
	all, err := io.ReadAll(get(context.Background(), "ticks?n=1&fail=x").Body)
	if err == nil || !strings.Contains(string(all), `"n":0`) || strings.Contains(string(all), "secret") {
		t.Errorf("%q %v", all, err)
	}
	all, err = io.ReadAll(get(context.Background(), "ticks?n=1").Body)
	if err != nil {
		t.Errorf("the next call is fine: %q %v", all, err)
	}
}

func TestStreamHeartbeat(t *testing.T) {
	_, get := streamServer(t, settings.Set{}.With(settings.StreamHeartbeat, int64(50*time.Millisecond)))
	all, err := io.ReadAll(get(context.Background(), "ticks?n=2&wait=0.3").Body)
	if text := string(all); err != nil || strings.Count(text, ": keep-alive\n\n") < 4 || strings.Count(text, "data: ") != 2 {
		t.Errorf("%q %v", all, err)
	}
}

func TestStreamLimitAndLeaving(t *testing.T) {
	var mu sync.Mutex
	var records []invoke.Record
	inv, get := streamServer(t, settings.Set{}.With(settings.StreamMaxOpen, 1))
	inv.Record = func(r invoke.Record) { mu.Lock(); defer mu.Unlock(); records = append(records, r) }
	ctx, leave := context.WithCancel(context.Background())
	open := get(ctx, "ticks?n=100&wait=0.2")
	if open.StatusCode != 200 {
		t.Fatal(open.Status)
	}
	if res := get(context.Background(), "ticks"); res.StatusCode != 429 {
		t.Errorf("a second stream: %s", res.Status)
	}
	leave()
	for range 100 {
		time.Sleep(20 * time.Millisecond)
		if res := get(context.Background(), "ticks"); res.StatusCode == 200 {
			mu.Lock()
			defer mu.Unlock()
			for _, r := range records {
				if r.Status == 499 && r.ErrorCode == "canceled" {
					return
				}
			}
			t.Fatalf("no record of the client that left: %+v", records)
		}
	}
	t.Error("a client that leaves must free its place")
}

func TestStreamTimeout(t *testing.T) {
	_, get := streamServer(t, settings.Set{}, func(s *lookup.Spec) { s.Resources.Timeout = "1s" })
	start := time.Now()
	_, err := io.ReadAll(get(context.Background(), "ticks?n=100&wait=0.1").Body)
	if took := time.Since(start); err == nil || took > 3*time.Second {
		t.Errorf("%v after %s", err, took)
	}
}

func TestStreamOfACachedFunctionIsNotKept(t *testing.T) {
	_, get := streamServer(t, settings.Set{}, func(s *lookup.Spec) { s.Cache = "1m" })
	res := get(context.Background(), "ticks?n=2")
	all, _ := io.ReadAll(res.Body)
	if res.Header.Get("X-Cactus-Cache") != "" || strings.Count(string(all), "data: ") != 2 {
		t.Errorf("%v %q", res.Header, all)
	}
}
