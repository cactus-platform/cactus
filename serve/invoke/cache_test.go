package invoke

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/settings"
)

type memoryCache struct {
	mu   sync.Mutex
	all  map[string]Reply
	ttls []time.Duration
}

func (m *memoryCache) Get(_ context.Context, key string, _ func(string) bool) (Reply, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.all[key]
	return r, ok
}

func (m *memoryCache) Put(_ context.Context, key string, r Reply, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.all == nil {
		m.all = map[string]Reply{}
	}
	m.all[key], m.ttls = r, append(m.ttls, ttl)
}

func (m *memoryCache) len() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.all) }

func cachedFixture(method string) (*fixture, *memoryCache) {
	t := target("f", "", method, "/", lookup.Resources{})
	t.Spec.Cache, t.Spec.Vary = "5m", []string{"accept-language"}
	f, c := newFixture(t), &memoryCache{}
	f.inv.Cache = c
	return f, c
}

// landed waits until no reply is on its way to the cache.
func (f *fixture) landed() {
	for {
		f.inv.mu.Lock()
		n := len(f.inv.flights)
		f.inv.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *fixture) get(ev endpoint.Event) Response {
	defer f.landed()
	return f.do("GET", "/f", ev)
}

func TestCacheHit(t *testing.T) {
	f, c := cachedFixture("GET")
	input := endpoint.Event{Payload: json.RawMessage(`{"q":"1"}`)}
	miss, hit := f.get(input), f.get(input)
	if len(f.runner.events) != 1 || miss.Cached == nil || hit.Cached == nil || string(hit.Cached.Reply.Body) != `{"ok":true}` {
		t.Fatalf("%d calls, %+v %+v", len(f.runner.events), miss, hit)
	}
	if !miss.Cached.Reply.Stored.IsZero() || hit.Cached.Reply.Stored.IsZero() || miss.Result.Status != 200 || hit.Result.Status != 200 {
		t.Errorf("%+v %+v", miss.Cached, hit.Cached)
	}
	if c.ttls[0] != 5*time.Minute || len(f.records) != 2 || f.records[1].Start != StartCache {
		t.Errorf("%v %+v", c.ttls, f.records)
	}
	again := f.get(endpoint.Event{Payload: input.Payload, Headers: map[string]string{"if-none-match": `"x", ` + hit.Cached.Reply.ETag}})
	if !again.Cached.NotModified {
		t.Error("the client has this reply")
	}
}

// What must never be answered with the reply of another request.
func TestCacheKeepsRequestsApart(t *testing.T) {
	f, _ := cachedFixture("ANY")
	calls := func(want int, what string, do func()) {
		t.Helper()
		before := len(f.runner.events)
		do()
		f.landed()
		if got := len(f.runner.events) - before; got != want {
			t.Errorf("%s: %d calls, want %d", what, got, want)
		}
	}
	lang := func(l string) endpoint.Event {
		return endpoint.Event{Headers: map[string]string{"accept-language": l, "authorization": "secret " + l, "x": l}}
	}
	calls(1, "first", func() { f.get(lang("fr")) })
	calls(0, "same", func() { f.get(lang("fr")) })
	calls(1, "vary", func() { f.get(lang("en")) })
	calls(1, "payload", func() { f.get(endpoint.Event{Payload: json.RawMessage(`{"a":1}`)}) })
	calls(1, "HEAD", func() { f.do("HEAD", "/f", lang("fr")) })
	calls(2, "POST", func() { f.do("POST", "/f", lang("fr")); f.do("POST", "/f", lang("fr")) })
	f.inv.AllowDebug = func(string) bool { return true }
	calls(1, "debug", func() { ev := lang("fr"); ev.Debug = true; f.get(ev) })

	ev := f.runner.events[0]
	if len(ev.Headers) != 1 || ev.Headers["accept-language"] != "fr" {
		t.Errorf("the function must only see what the cache tells apart: %v", ev.Headers)
	}
	if post := f.runner.events[4]; post.Headers["authorization"] == "" {
		t.Errorf("a POST is not cached and sees everything: %v", post.Headers)
	}
}

func TestCacheKeyParts(t *testing.T) {
	key := func(change func(*call)) string {
		c := &call{key: "k", ev: endpoint.Event{HTTP: &endpoint.HTTPRequest{Method: "GET", Path: "/a", Query: "b"}}}
		change(c)
		return c.cacheKey()
	}
	seen := map[string]int{key(func(*call) {}): -1}
	for i, change := range []func(*call){
		func(c *call) { c.key = "rotated" },
		func(c *call) { c.ev.HTTP.Path, c.ev.HTTP.Query = "/ab", "" },
		func(c *call) { c.ev.HTTP.Body = []byte("x") },
		func(c *call) { c.ev.Params = map[string]string{"id": "1"} },
		func(c *call) { c.ev.Headers = map[string]string{"id": "1"} },
		func(c *call) { c.ev.HTTP.Header = map[string][]string{"Id": {"1"}} },
	} {
		k := key(change)
		if other, dup := seen[k]; dup {
			t.Errorf("%d has the key of %d", i, other)
		}
		seen[k] = i
	}
}

func TestCacheStoresOnlyWhatItMay(t *testing.T) {
	raw := func(header string, value string) endpoint.Result {
		return endpoint.Result{Status: 200, HTTP: &endpoint.HTTPResponse{Header: map[string][]string{header: {value}}, Body: []byte("hello")}}
	}
	for name, c := range map[string]struct {
		res    endpoint.Result
		stored int
	}{
		"raw":     {raw("content-type", "text/plain"), 1},
		"private": {raw("cache-control", "Private, max-age=5"), 0},
		"cookie":  {raw("set-cookie", "a=b"), 0},
		"vary":    {raw("Vary", "*"), 0},
		"events":  {raw("Content-Type", "text/event-stream"), 0},
		"404":     {endpoint.Result{Status: 404}, 0},
		"error":   {endpoint.Result{Status: 500, Error: &endpoint.Error{Code: "x"}}, 0},
		"large":   {endpoint.Result{Status: 200, Payload: json.RawMessage(`"` + strings.Repeat("a", 2<<20) + `"`)}, 0},
	} {
		f, cache := cachedFixture("GET")
		f.runner.result = c.res
		r := f.get(endpoint.Event{})
		if cache.len() != c.stored || r.Result.Status != c.res.Status {
			t.Errorf("%s: %d stored, %+v", name, cache.len(), r.Result)
		}
	}
	f, cache := cachedFixture("GET")
	f.runner.result.Payload = json.RawMessage(`"` + strings.Repeat("a", 5000) + `"`)
	if r := f.get(endpoint.Event{}); r.Cached.Reply.Gzip || len(r.Cached.Reply.Body) != 5002 {
		t.Error("the first reply is sent as it is")
	}
	if r := f.get(endpoint.Event{}); !r.Cached.Reply.Gzip || len(r.Cached.Reply.Body) > 500 {
		t.Error("the stored one is compressed")
	}
	_ = cache
}

func TestCacheSettings(t *testing.T) {
	f, c := cachedFixture("GET")
	set := settings.Set{}.With(settings.CacheMaxTTL, int64(time.Minute))
	f.inv.Settings = func(context.Context, string) (settings.Set, error) { return set, nil }
	f.get(endpoint.Event{})
	if len(c.ttls) != 1 || c.ttls[0] != time.Minute {
		t.Errorf("%v", c.ttls)
	}
	set = set.With(settings.CacheMaxTTL, 0)
	if r := f.get(endpoint.Event{}); r.Cached != nil || len(f.runner.events) != 2 {
		t.Error("0s turns the cache off")
	}
}

func TestCacheRunsOnceForManyAtATime(t *testing.T) {
	for name, private := range map[string]bool{"shared": false, "private": true} {
		t.Run(name, func(t *testing.T) {
			f, _ := cachedFixture("GET")
			f.inv.Record = nil
			f.runner.block = make(chan struct{})
			if private {
				f.runner.result = endpoint.Result{Status: 200, HTTP: &endpoint.HTTPResponse{Header: map[string][]string{"Cache-Control": {"no-store"}}}}
			}
			ctx, leave := context.WithCancel(context.Background())
			first := make(chan Response, 1)
			go func() {
				r, _ := f.inv.Invoke(ctx, Request{Project: f.project, Alias: "prod", Method: "GET", Path: "/f"})
				first <- r
			}()
			calls := func() int { f.runner.mu.Lock(); defer f.runner.mu.Unlock(); return len(f.runner.events) }
			for calls() == 0 {
				time.Sleep(time.Millisecond)
			}
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					if r := f.do("GET", "/f", endpoint.Event{}); r.Result.Status != 200 {
						t.Errorf("%+v", r)
					}
				})
			}
			time.Sleep(50 * time.Millisecond)
			leave() // the first to ask gives up; the others must not notice
			if r := <-first; r.Result.Status != 499 {
				t.Errorf("%+v", r)
			}
			close(f.runner.block)
			wg.Wait()
			if n := calls(); !private && n != 1 || private && n != 21 {
				t.Errorf("%d calls", n)
			}
		})
	}
}

func TestMatches(t *testing.T) {
	for header, want := range map[string]bool{"": false, `"a"`: true, `W/"a"`: true, `"b", W/"a"`: true, `"b"`: false, "*": true} {
		if matches(header, `W/"a"`) != want {
			t.Errorf("%q", header)
		}
	}
}
