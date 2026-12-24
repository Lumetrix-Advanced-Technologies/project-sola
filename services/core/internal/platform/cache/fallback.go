package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// FallbackRetryAfter is how long a Limiter serves from its in-memory buckets before it tries the primary cache again
// after an error. Short enough that a recovered Redis takes over within seconds; long enough that a dead one does
// not make every public request wait for the client's timeout.
const FallbackRetryAfter = 5 * time.Second

// Limiter takes rate-limit tokens from a primary cache (Redis, shared by every replica) and, while that cache errors,
// from its own in-memory buckets at the same rate, so a Redis outage never leaves a public endpoint without a limit
// (security.md §2.9; beta E5). The fallback is per process: with n api replicas a client gets up to n times the
// budget while it is engaged, which is still a limit where fail-open was none. The first error engages it; the
// primary is retried once per FallbackRetryAfter and the fallback disengages on the first success, so a request pays
// the primary's timeout at most once per interval. Engage and Recover (optional) are called on the transitions, once
// each, with the context of the request that crossed it, for the log line and the metric of the caller. The in-memory
// buckets are bounded: Memory drops a bucket once it has sat idle long enough to refill (memory.go), so a flood of
// distinct client addresses during an outage costs one refill window of buckets, not the process's memory.
type Limiter struct {
	primary Cache
	mem     *Memory
	clk     clock.Clock

	// Engage is called when the fallback engages (the primary's error); Recover when the primary answers again.
	Engage  func(ctx context.Context, err error)
	Recover func(ctx context.Context)

	engaged atomic.Bool
	mu      sync.Mutex // retryAt
	retryAt time.Time
}

// NewLimiter returns a Limiter over primary. clk nil = real clock (tests pass a clock.Fixed to step the buckets).
func NewLimiter(primary Cache, clk clock.Clock) *Limiter {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Limiter{primary: primary, mem: NewMemory(clk), clk: clk}
}

// Engaged reports whether the limiter currently serves from its in-memory buckets.
func (l *Limiter) Engaged() bool { return l.engaged.Load() }

// Take consumes one token for key at rate r. fellBack is true when the decision came from the in-memory bucket. The
// error is never non-nil: a failing primary is what the fallback is for. A nil primary is the in-memory bucket alone
// (dev without Redis), reported as not fallen back.
func (l *Limiter) Take(ctx context.Context, key string, r Rate) (d Decision, fellBack bool) {
	if l.primary == nil {
		d, _ = RateLimit(ctx, l.mem, key, r)
		return d, false
	}
	if l.engaged.Load() && !l.dueForRetry() {
		d, _ = RateLimit(ctx, l.mem, key, r)
		return d, true
	}
	d, err := RateLimit(ctx, l.primary, key, r)
	if err == nil {
		if l.engaged.CompareAndSwap(true, false) && l.Recover != nil {
			l.Recover(ctx)
		}
		return d, false
	}
	l.mu.Lock()
	l.retryAt = l.clk.Now().Add(FallbackRetryAfter)
	l.mu.Unlock()
	if l.engaged.CompareAndSwap(false, true) && l.Engage != nil {
		l.Engage(ctx, err)
	}
	d, _ = RateLimit(ctx, l.mem, key, r)
	return d, true
}

// dueForRetry is true once per FallbackRetryAfter while engaged: the caller then tries the primary.
func (l *Limiter) dueForRetry() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clk.Now()
	if now.Before(l.retryAt) {
		return false
	}
	l.retryAt = now.Add(FallbackRetryAfter) // one probe per interval, whichever request gets here first
	return true
}
