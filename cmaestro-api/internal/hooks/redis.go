package hooks

import "time"

// Counter is the part of the key-value client the deduper needs.
type Counter interface {
	Increment(key string) (int64, error)
	Expire(key string, expiration time.Duration) error
	Delete(key string) error
}

// RedisDeduper uses INCR, which is atomic: only the first caller sees 1.
type RedisDeduper struct{ Client Counter }

func (d RedisDeduper) First(key string, ttl time.Duration) (bool, error) {
	n, err := d.Client.Increment(key)
	if err != nil {
		return false, err
	}
	if n == 1 {
		return true, d.Client.Expire(key, ttl)
	}
	return false, nil
}

func (d RedisDeduper) Forget(key string) { _ = d.Client.Delete(key) }
