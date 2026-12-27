package invoke

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/insight/telemetry"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/cactus-platform/cactus/settings"
)

// Cache keeps replies of functions that allow it. It may lose any of them.
type Cache interface {
	// Get finds a reply. When known is not nil and accepts its ETag, the caller
	// has the body already, and Get may leave it out.
	Get(ctx context.Context, key string, known func(etag string) bool) (Reply, bool)
	Put(ctx context.Context, key string, r Reply, ttl time.Duration)
}

// Reply is a reply that can be served more than once.
type Reply struct {
	Status int
	// Header is what the function chose. Nil for a JSON value.
	Header map[string][]string
	Body   []byte
	Gzip   bool // Body is compressed by Cactus
	ETag   string
	Stored time.Time // zero for a reply that comes from the function
}

// StartCache is the StartKind of a call that no instance had to serve.
const StartCache sandbox.StartKind = "cache"

// Cached is the part of a Response that a function with a cache adds.
type Cached struct {
	Reply Reply
	// NotModified says that the client has this reply already.
	NotModified bool
	Vary        []string
}

// call is a request on its way to a function.
type call struct {
	req     Request
	release crn.CRN
	target  endpoint.Target
	ev      endpoint.Event
	set     settings.Set
	key     string // of the instances that can serve it
	newSpec func() sandbox.LaunchSpec
}

// shared reports whether the reply may go to other callers as well.
func (c *call) shared() bool {
	if c.ev.HTTP == nil {
		return false
	}
	m := c.ev.HTTP.Method
	return c.target.Spec.Cache != "" && (m == http.MethodGet || m == http.MethodHead)
}

// anonymize hides from the function what the cache does not tell apart. It is
// done without a cache too, so that a function behaves the same everywhere.
func (c *call) anonymize() {
	vary := c.target.Spec.Vary
	headers := map[string]string{}
	for _, name := range vary {
		if v, ok := c.ev.Headers[name]; ok {
			headers[name] = v
		}
	}
	c.ev.Headers = headers
	if c.ev.HTTP.Header != nil {
		header := http.Header{}
		for _, name := range append([]string{"host"}, vary...) {
			if v := http.Header(c.ev.HTTP.Header).Values(name); len(v) > 0 {
				header[http.CanonicalHeaderKey(name)] = v
			}
		}
		c.ev.HTTP.Header = header
	}
	c.req.Caller.User = ""
}

// cacheKey tells apart everything the reply can depend on: the release with its
// variables, the versions of its secrets, and all that the function receives.
func (c *call) cacheKey() string {
	h := sha256.New()
	add := func(parts ...string) {
		var n [8]byte
		for _, p := range parts { // with its length, so that parts cannot run into each other
			binary.BigEndian.PutUint64(n[:], uint64(len(p)))
			h.Write(n[:])
			h.Write([]byte(p))
		}
	}
	e := c.ev
	add(c.release.String(), c.target.Version.String(), c.key, e.HTTP.Method, e.HTTP.Path, e.HTTP.Query, string(e.HTTP.Body), string(e.Payload))
	for _, m := range []any{e.Params, e.Headers, e.HTTP.Header} {
		b, _ := json.Marshal(m) // sorts the keys
		add(string(b))
	}
	return c.req.Project.ID.String() + ":" + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// flight is a call that others with the same key wait for.
type flight struct {
	done  chan struct{}
	res   endpoint.Result
	reply Reply
	fit   fitness
	err   error
	seen  *telemetry.Observation // of the call that runs, until done
}

type fitness int

const (
	storable  fitness = iota
	shareable         // with who asked at the same time, such as an error
	personal          // the function says it is for one caller
)

// throughCache answers a call from the cache, or runs it once for everyone who
// asks for the same at this moment.
func (i *Invoker) throughCache(ctx context.Context, c *call, ttl time.Duration, ifNoneMatch string) (Response, error) {
	var known func(string) bool
	if ifNoneMatch != "" {
		known = func(etag string) bool { return matches(ifNoneMatch, etag) }
	}
	answer := func(r Reply) Response {
		return Response{Result: endpoint.Result{Status: r.Status}, Cached: &Cached{Reply: r, NotModified: matches(ifNoneMatch, r.ETag), Vary: c.target.Spec.Vary}}
	}
	key := c.cacheKey()
	start := time.Now()
	o := c.ev.Seen
	o.Enter(telemetry.StageCache)
	hit := func() {
		if o != nil {
			o.Reached, o.Start = true, string(StartCache)
		}
	}
	if r, ok := i.Cache.Get(ctx, key, known); ok {
		hit()
		i.record(c, StartCache, endpoint.Result{Status: r.Status}, time.Since(start))
		return answer(r), nil
	}

	i.mu.Lock()
	f, waiting := i.flights[key]
	if !waiting {
		if i.flights == nil {
			i.flights = map[string]*flight{}
		}
		f = &flight{done: make(chan struct{})}
		i.flights[key] = f
		flying := *c
		if o != nil { // the flight may outlast this call, so it measures on its own
			own := *o
			f.seen, flying.ev.Seen = &own, &own
		}
		// The others still want the reply when the one who asked first leaves.
		go i.fly(context.WithoutCancel(ctx), &flying, key, f, ttl)
	}
	i.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return fail(499, "canceled", "the client left"), nil
	}
	if !waiting && o != nil {
		*o = *f.seen
	}
	switch {
	case waiting && f.fit == personal:
		res, err := i.execute(ctx, c)
		return Response{Result: res}, err
	case f.err != nil || f.fit != storable:
		return Response{Result: f.res}, f.err
	}
	if waiting {
		hit()
		i.record(c, StartCache, endpoint.Result{Status: f.reply.Status}, time.Since(start))
	}
	out := answer(f.reply)
	if !waiting {
		out.Result.ID = f.res.ID
	}
	return out, nil
}

func (i *Invoker) fly(ctx context.Context, c *call, key string, f *flight, ttl time.Duration) {
	defer func() {
		i.mu.Lock()
		delete(i.flights, key)
		i.mu.Unlock()
	}()
	f.res, f.err = i.execute(ctx, c)
	if f.fit = fitnessOf(f.res); f.err == nil && f.fit == storable {
		f.reply = newReply(f.res)
	}
	close(f.done)
	// Until it is stored, whoever asks joins the finished flight.
	if f.err != nil || f.fit != storable || int64(len(f.reply.Body)) > c.set.Get(settings.CacheMaxReply) {
		return
	}
	r := f.reply
	if int64(len(r.Body)) > c.set.Get(settings.CacheCompressAbove) && isText(r) {
		r.compress()
	}
	r.Stored = i.now()
	i.Cache.Put(ctx, key, r, ttl)
}

func fitnessOf(r endpoint.Result) fitness {
	if r.HTTP != nil {
		h := canonical(r.HTTP.Header)
		control := strings.ToLower(strings.Join(h.Values("Cache-Control"), ","))
		for _, word := range []string{"no-store", "private", "no-cache"} {
			if strings.Contains(control, word) {
				return personal
			}
		}
		if strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "text/event-stream") {
			return personal
		}
		if len(h.Values("Set-Cookie")) > 0 || slices.Contains(h.Values("Vary"), "*") {
			return personal
		}
	}
	if r.Error != nil || r.Status != 0 && r.Status != http.StatusOK {
		return shareable
	}
	return storable
}

// canonical spells the names of headers as http.Header does.
func canonical(in map[string][]string) http.Header {
	out := http.Header{}
	for k, values := range in {
		for _, v := range values {
			out.Add(k, v)
		}
	}
	return out
}

func newReply(r endpoint.Result) Reply {
	out := Reply{Status: http.StatusOK, Body: r.Payload}
	if r.HTTP != nil {
		out.Header, out.Body = canonical(r.HTTP.Header), r.HTTP.Body
		out.ETag = http.Header(out.Header).Get("Etag")
	} else if len(out.Body) == 0 {
		out.Body = []byte("null")
	}
	if out.ETag == "" {
		sum := sha256.New()
		b, _ := json.Marshal(out.Header)
		sum.Write(b)
		sum.Write(out.Body)
		// Weak: the same reply may be sent compressed or not.
		out.ETag = `W/"` + base64.RawURLEncoding.EncodeToString(sum.Sum(nil)[:16]) + `"`
	}
	return out
}

func isText(r Reply) bool {
	if r.Header == nil {
		return true
	}
	h := http.Header(r.Header)
	kind, _, _ := strings.Cut(strings.ToLower(h.Get("Content-Type")), ";")
	if h.Get("Content-Encoding") != "" {
		return false
	}
	return strings.HasPrefix(kind, "text/") || slices.ContainsFunc([]string{"json", "xml", "javascript"}, func(s string) bool { return strings.HasSuffix(kind, s) })
}

func (r *Reply) compress() {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	_, _ = w.Write(r.Body) // a buffer does not fail
	if w.Close() == nil && b.Len() < len(r.Body) {
		r.Body, r.Gzip = b.Bytes(), true
	}
}

// matches compares the If-None-Match header of a request with an ETag.
func matches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	for one := range strings.SplitSeq(header, ",") {
		one = strings.TrimSpace(one)
		if one == "*" || strings.TrimPrefix(one, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}
