// Package cache provides a small key/value cache abstraction backed by Redis
// (OWLETLY_REDIS_URL) or process memory (fallback, tests), plus a token-bucket
// rate limiter.
//
// Keys are global: prefix them with your module id and tenant
// ("closer:<tenant>:typing:<conv>") to avoid collisions.
package cache

import (
	"context"
	"errors"
	"time"
)

// ErrMiss is never returned by Get (it returns ok=false); exported for adapters.
var ErrMiss = errors.New("cache: miss")

// Cache is implemented by Memory and Redis.
type Cache interface {
	// Get returns the value and whether it was present.
	Get(ctx context.Context, key string) ([]byte, bool, error)
	// Set stores val; ttl <= 0 means no expiry.
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
	// Del removes keys (missing keys are ignored).
	Del(ctx context.Context, keys ...string) error
	// Incr atomically increments an integer counter, creating it at 1 with
	// the given ttl (if > 0) when absent.
	Incr(ctx context.Context, key string, ttl time.Duration) (int64, error)
	// TTL returns the remaining time to live: -1 no expiry, -2 missing.
	TTL(ctx context.Context, key string) (time.Duration, error)
}

// Rate describes a token bucket: Burst tokens capacity, refilled at
// Limit tokens per Per.
type Rate struct {
	Limit int
	Per   time.Duration
	Burst int
}

// PerMinute is a convenience constructor (burst = limit).
func PerMinute(n int) Rate { return Rate{Limit: n, Per: time.Minute, Burst: n} }

// Decision is the result of a rate-limit check.
type Decision struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// bucketer is implemented by caches with an atomic native token bucket.
type bucketer interface {
	takeToken(ctx context.Context, key string, r Rate) (Decision, error)
}

// RateLimit consumes one token from the bucket at key. Caches implementing
// an atomic bucket (Memory, Redis) are used natively.
func RateLimit(ctx context.Context, c Cache, key string, r Rate) (Decision, error) {
	if r.Limit <= 0 || r.Per <= 0 {
		return Decision{Allowed: true, Remaining: -1}, nil
	}
	if r.Burst <= 0 {
		r.Burst = r.Limit
	}
	if b, ok := c.(bucketer); ok {
		return b.takeToken(ctx, "rl:"+key, r)
	}
	// Fallback: fixed window counter.
	n, err := c.Incr(ctx, "rlw:"+key, r.Per)
	if err != nil {
		return Decision{}, err
	}
	if int(n) > r.Limit {
		ttl, _ := c.TTL(ctx, "rlw:"+key)
		if ttl < 0 {
			ttl = r.Per
		}
		return Decision{Allowed: false, RetryAfter: ttl}, nil
	}
	return Decision{Allowed: true, Remaining: r.Limit - int(n)}, nil
}
