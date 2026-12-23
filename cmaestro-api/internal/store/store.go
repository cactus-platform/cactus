// Package store is the client of the Redis store: cached replies, the session
// data of WebSocket connections, and the copy of the settings that calls read.
//
// It is not the Redis that Cactus uses for webhooks and build progress. That one
// evicts any key when it is full. In the store only cached replies may go, which
// needs maxmemory-policy volatile-lru: they have an expiry, nothing else does.
package store

import (
	"context"
	"errors"
	"log"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// DefaultTimeout bounds one operation, so that a slow store cannot hold up calls.
const DefaultTimeout = 250 * time.Millisecond

// ErrDown is returned without trying for a short while after the store did not
// answer, so that an outage costs one timeout per second, not one per call.
var ErrDown = errors.New("store: does not answer")

const retryAfter = time.Second

// Config says how to reach the store.
type Config struct {
	Addr     string // host:port
	Password string
	Timeout  time.Duration // per operation, DefaultTimeout when zero
}

// Open returns a client. It does not fail when the store is down: calls work
// without it, so the API has to start without it as well.
func Open(ctx context.Context, cfg Config) *redis.Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	c := redis.NewClient(&redis.Options{
		Addr: cfg.Addr, Password: cfg.Password,
		DialTimeout: cfg.Timeout, ReadTimeout: cfg.Timeout, WriteTimeout: cfg.Timeout, PoolTimeout: cfg.Timeout,
		MinIdleConns: 4, MaxRetries: 1, DialerRetries: 1, ContextTimeoutEnabled: true,
	})
	c.AddHook(&breaker{})
	// Name the policy only when the server tells: managed ones may refuse CONFIG.
	switch policy, err := c.ConfigGet(ctx, "maxmemory-policy").Result(); {
	case err != nil && c.Ping(ctx).Err() != nil:
		log.Printf("WARNING: the store at %s does not answer; calls work without it, more slowly: %v", cfg.Addr, err)
	case err == nil && policy["maxmemory-policy"] != "" && !strings.HasPrefix(policy["maxmemory-policy"], "volatile-") && policy["maxmemory-policy"] != "noeviction":
		log.Printf("WARNING: the store has maxmemory-policy %s, which can drop live sessions; set volatile-lru", policy["maxmemory-policy"])
	}
	return c
}

// breaker answers ErrDown after a failure of the connection.
type breaker struct{ until atomic.Int64 }

func (b *breaker) run(ctx context.Context, do func() error) error {
	if time.Now().UnixNano() < b.until.Load() {
		return ErrDown
	}
	err := do()
	var network net.Error
	if ctx.Err() == nil && (errors.As(err, &network) || errors.Is(err, redis.ErrPoolTimeout)) {
		b.until.Store(time.Now().Add(retryAfter).UnixNano())
	}
	return err
}

func (b *breaker) DialHook(next redis.DialHook) redis.DialHook { return next }

func (b *breaker) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := b.run(ctx, func() error { return next(ctx, cmd) })
		if err != nil && cmd.Err() == nil {
			cmd.SetErr(err)
		}
		return err
	}
}

func (b *breaker) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		err := b.run(ctx, func() error { return next(ctx, cmds) })
		if errors.Is(err, ErrDown) {
			for _, c := range cmds {
				c.SetErr(err)
			}
		}
		return err
	}
}

// quiet drops the client's own log lines: one per attempt while the store is down.
type quiet struct{}

func (quiet) Printf(context.Context, string, ...any) {}

func init() { redis.SetLogger(quiet{}) }
