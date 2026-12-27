package gateway

import (
	"bytes"
	"compress/gzip"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/serve/invoke"
)

// writeCached sends a reply of a function that has a cache, from there or not.
// Clients may keep it but ask again each time: only Cactus knows when a new
// release replaces it. A reply that did not change costs them no body.
func writeCached(w http.ResponseWriter, r *http.Request, invocation string, c *invoke.Cached) {
	reply, h := c.Reply, w.Header()
	if reply.Header != nil {
		setHeader(h, reply.Header, originOf(r).own)
		h.Del("Set-Cookie") // the reply is for more than one caller
	} else {
		h.Set("Content-Type", "application/json")
	}
	h.Set("Etag", reply.ETag)
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-cache")
	}
	for _, name := range append([]string{"accept-encoding"}, c.Vary...) {
		h.Add("Vary", http.CanonicalHeaderKey(name))
	}
	if invocation != "" {
		h.Set("X-Cactus-Invocation-Id", invocation)
	}
	if reply.Stored.IsZero() {
		h.Set("X-Cactus-Cache", "miss")
	} else {
		h.Set("X-Cactus-Cache", "hit")
		h.Set("Age", strconv.Itoa(max(0, int(time.Since(reply.Stored).Seconds()))))
	}
	if c.NotModified {
		h.Del("Content-Type")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := reply.Body
	if reply.Gzip {
		if acceptsGzip(r) {
			h.Set("Content-Encoding", "gzip")
		} else {
			plain, err := gunzip(body)
			if err != nil {
				log.Printf("gateway: a cached reply cannot be read: %v", err)
				for k := range h {
					h.Del(k)
				}
				writeError(w, http.StatusBadGateway, "unavailable", "the cached reply cannot be read")
				return
			}
			body = plain
		}
	}
	w.WriteHeader(reply.Status)
	_, _ = w.Write(body)
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func acceptsGzip(r *http.Request) bool {
	for one := range strings.SplitSeq(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		name, weight, _ := strings.Cut(one, ";")
		if name = strings.TrimSpace(name); !strings.EqualFold(name, "gzip") && name != "*" {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(weight), "q="), 64)
		return err != nil || q > 0
	}
	return false
}
