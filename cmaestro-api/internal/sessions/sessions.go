// Package sessions keeps in the store what open WebSocket connections remember
// between two messages. Sessions have no expiry, so the store never drops one to
// make room for a cached reply.
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cactus-platform/cactus/settings"
	"github.com/redis/go-redis/v9"
)

// Store keeps sessions by the id of their connection.
type Store struct{ Client *redis.Client }

// Errors for a new connection that finds no room, and for a session that is gone.
var (
	ErrFull  = errors.New("sessions: the store is full of sessions")
	ErrShare = errors.New("sessions: the project has used its share of the store")
	ErrLost  = errors.New("sessions: the session is not in the store")
)

const (
	prefix = "session:"
	// used counts the bytes of all sessions, in one field per project and in total.
	used  = "sessions"
	total = "total"
	// overhead is about what Redis needs for a key besides its value.
	overhead = 150
)

// save replaces a session and keeps the count. The SET comes first: when the store
// is full it fails, and nothing has changed.
var save = redis.NewScript(`
local old = redis.call('STRLEN', KEYS[1])
if old > 0 then old = old + ARGV[3] end
redis.call('SET', KEYS[1], ARGV[1])
local more = string.len(ARGV[1]) + ARGV[3] - old
redis.call('HINCRBY', KEYS[2], ARGV[2], more)
redis.call('HINCRBY', KEYS[2], 'total', more)
return more`)

var remove = redis.NewScript(`
local old = redis.call('STRLEN', KEYS[1])
if old == 0 then return 0 end
redis.call('DEL', KEYS[1])
if redis.call('HINCRBY', KEYS[2], ARGV[1], -(old + ARGV[2])) <= 0 then redis.call('HDEL', KEYS[2], ARGV[1]) end
return redis.call('HINCRBY', KEYS[2], 'total', -(old + ARGV[2]))`)

// Room reports whether a project may open another connection. Only memory counts:
// connections that are open keep their sessions, and have the rest to grow in.
func (s Store) Room(ctx context.Context, project string, set settings.Set) error {
	pipe := s.Client.Pipeline()
	memory := pipe.Info(ctx, "memory")
	counts := pipe.HMGet(ctx, used, total, project)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	limit := maxMemory(memory.Val())
	if limit <= 0 {
		return nil
	}
	bytes := func(i int) int64 {
		text, _ := counts.Val()[i].(string)
		n, _ := strconv.ParseInt(text, 10, 64)
		return n
	}
	if bytes(0)*100 >= limit*set.Get(settings.SessionRefuseAbove) {
		return ErrFull
	}
	if bytes(1)*100 >= limit*set.Get(settings.SessionProjectShare) {
		return ErrShare
	}
	return nil
}

func maxMemory(info string) int64 {
	for line := range strings.Lines(info) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "maxmemory:"); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// Load returns the session of a connection that has one.
func (s Store) Load(ctx context.Context, connection string) (json.RawMessage, error) {
	b, err := s.Client.Get(ctx, prefix+connection).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrLost
	}
	return b, err
}

// Save replaces the session of a connection. When it fails, the old one is whole.
func (s Store) Save(ctx context.Context, project, connection string, session json.RawMessage) error {
	return save.Run(ctx, s.Client, []string{prefix + connection, used}, []byte(session), project, overhead).Err()
}

// Delete forgets the session of a connection that closed.
func (s Store) Delete(ctx context.Context, project, connection string) error {
	return remove.Run(ctx, s.Client, []string{prefix + connection, used}, project, overhead).Err()
}

// Clear removes what an API that stopped left behind: its connections are closed.
func (s Store) Clear(ctx context.Context) error {
	var keys []string
	all := s.Client.Scan(ctx, 0, prefix+"*", 1000).Iterator()
	for all.Next(ctx) {
		if keys = append(keys, all.Val()); len(keys) == 1000 {
			if err := s.Client.Unlink(ctx, keys...).Err(); err != nil {
				return err
			}
			keys = keys[:0]
		}
	}
	if err := all.Err(); err != nil {
		return fmt.Errorf("sessions: %w", err)
	}
	return s.Client.Unlink(ctx, append(keys, used)...).Err()
}
