// Package replies keeps cached replies of functions in the store.
package replies

import (
	"cmaestro-api/internal/store"
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/cactus-platform/cactus/serve/invoke"
	"github.com/redis/go-redis/v9"
)

// Store implements invoke.Cache. A reply is a hash, so that its ETag can be read
// without its body.
type Store struct{ Client *redis.Client }

var _ invoke.Cache = Store{}

const (
	prefix    = "reply:"
	fieldETag = "etag"
	fieldMeta = "meta"
	fieldBody = "body"
)

type meta struct {
	Status int                 `json:"status"`
	Header map[string][]string `json:"header,omitempty"`
	Raw    bool                `json:"raw,omitempty"`
	Gzip   bool                `json:"gzip,omitempty"`
	Stored int64               `json:"stored"`
}

// Get implements invoke.Cache. A store that fails has no reply.
func (s Store) Get(ctx context.Context, key string, known func(string) bool) (invoke.Reply, bool) {
	fields := []string{fieldETag, fieldMeta}
	if known == nil {
		fields = append(fields, fieldBody)
	}
	found, err := s.Client.HMGet(ctx, prefix+key, fields...).Result()
	if err != nil || len(found) != len(fields) {
		return invoke.Reply{}, false
	}
	etag, ok := found[0].(string)
	text, ok2 := found[1].(string)
	var m meta
	if !ok || !ok2 || json.Unmarshal([]byte(text), &m) != nil {
		return invoke.Reply{}, false
	}
	r := invoke.Reply{Status: m.Status, Header: m.Header, Gzip: m.Gzip, ETag: etag, Stored: time.UnixMilli(m.Stored)}
	if m.Raw && r.Header == nil {
		r.Header = map[string][]string{}
	}
	if known == nil {
		body, ok := found[2].(string)
		r.Body = []byte(body)
		return r, ok
	}
	if known(etag) {
		return r, true
	}
	r.Body, err = s.Client.HGet(ctx, prefix+key, fieldBody).Bytes()
	return r, err == nil
}

// Put implements invoke.Cache.
func (s Store) Put(ctx context.Context, key string, r invoke.Reply, ttl time.Duration) {
	text, err := json.Marshal(meta{Status: r.Status, Header: r.Header, Raw: r.Header != nil, Gzip: r.Gzip, Stored: r.Stored.UnixMilli()})
	if err != nil {
		return
	}
	key = prefix + key
	_, err = s.Client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, fieldETag, r.ETag, fieldMeta, text, fieldBody, r.Body)
		p.PExpire(ctx, key, ttl)
		return nil
	})
	if err != nil && !errors.Is(err, store.ErrDown) {
		log.Printf("cache: storing a reply: %v", err)
	}
}
