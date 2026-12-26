package cache

import (
	"context"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Memory is an in-process Cache (dev without Redis, tests). Expired entries
// are evicted lazily and by a periodic sweep on writes; a token bucket that
// has sat idle long enough to refill is evicted by the same sweep, so the
// map is bounded by the keys active within one refill window plus one sweep
// interval, not by every address ever seen (a Limiter falls back to a
// Memory during a Redis outage, when a flood of distinct client addresses
// must not become a memory leak).
type Memory struct {
	mu      sync.Mutex
	clk     clock.Clock
	items   map[string]memItem
	buckets map[string]*bucket
	writes  int
}

type memItem struct {
	val []byte
	exp time.Time // zero = no expiry
}

type bucket struct {
	tokens float64
	last   time.Time
	// idle is how long the bucket may go untouched before it is full again
	// (max(Per, Burst/rate)); after that it is indistinguishable from a
	// fresh one and the sweep drops it.
	idle time.Duration
}

// sweepEvery is how many writes (Set, Incr, token takes) pass between two
// sweeps; between sweeps at most this many new buckets can appear.
const sweepEvery = 1024

// NewMemory returns an empty in-memory cache using clk (nil = real clock).
func NewMemory(clk clock.Clock) *Memory {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Memory{clk: clk, items: map[string]memItem{}, buckets: map[string]*bucket{}}
}

func (m *Memory) live(key string, now time.Time) (memItem, bool) {
	it, ok := m.items[key]
	if !ok {
		return memItem{}, false
	}
	if !it.exp.IsZero() && !now.Before(it.exp) {
		delete(m.items, key)
		return memItem{}, false
	}
	return it, true
}

func (m *Memory) sweep(now time.Time) {
	m.writes++
	if m.writes%sweepEvery != 0 {
		return
	}
	for k, it := range m.items {
		if !it.exp.IsZero() && !now.Before(it.exp) {
			delete(m.items, k)
		}
	}
	for k, b := range m.buckets {
		if now.Sub(b.last) >= b.idle {
			delete(m.buckets, k)
		}
	}
}

// Get implements Cache.
func (m *Memory) Get(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.live(key, m.clk.Now())
	if !ok {
		return nil, false, nil
	}
	out := make([]byte, len(it.val))
	copy(out, it.val)
	return out, true, nil
}

// Set implements Cache.
func (m *Memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	it := memItem{val: append([]byte(nil), val...)}
	if ttl > 0 {
		it.exp = now.Add(ttl)
	}
	m.items[key] = it
	m.sweep(now)
	return nil
}

// Del implements Cache.
func (m *Memory) Del(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.items, k)
		delete(m.buckets, k)
	}
	return nil
}

// Incr implements Cache.
func (m *Memory) Incr(_ context.Context, key string, ttl time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	it, ok := m.live(key, now)
	var n int64
	if ok {
		v, err := strconv.ParseInt(string(it.val), 10, 64)
		if err != nil {
			return 0, err
		}
		n = v
	} else if ttl > 0 {
		it.exp = now.Add(ttl)
	}
	n++
	it.val = []byte(strconv.FormatInt(n, 10))
	m.items[key] = it
	m.sweep(now)
	return n, nil
}

// TTL implements Cache.
func (m *Memory) TTL(_ context.Context, key string) (time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	it, ok := m.live(key, now)
	if !ok {
		return -2, nil
	}
	if it.exp.IsZero() {
		return -1, nil
	}
	return it.exp.Sub(now), nil
}

func (m *Memory) takeToken(_ context.Context, key string, r Rate) (Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clk.Now()
	rate := float64(r.Limit) / r.Per.Seconds() // tokens per second
	b, ok := m.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(r.Burst), last: now}
		m.buckets[key] = b
	}
	b.idle = refillAfter(r, rate)
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(float64(r.Burst), b.tokens+elapsed*rate)
		b.last = now
	}
	m.sweep(now) // after the touch, so the bucket in hand is never the one swept
	if b.tokens >= 1 {
		b.tokens--
		return Decision{Allowed: true, Remaining: int(b.tokens)}, nil
	}
	wait := time.Duration((1 - b.tokens) / rate * float64(time.Second))
	return Decision{Allowed: false, Remaining: 0, RetryAfter: wait}, nil
}

// refillAfter is how long an idle bucket at rate r takes to be full again:
// the time Burst tokens need at rate tokens per second, and at least Per.
// RateLimit only calls takeToken with a positive Limit, Per and Burst.
func refillAfter(r Rate, rate float64) time.Duration {
	full := time.Duration(float64(r.Burst) / rate * float64(time.Second))
	if full < r.Per {
		return r.Per
	}
	return full
}
