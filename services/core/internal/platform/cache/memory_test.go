package cache

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// A flood of distinct keys (client addresses during a Redis outage, when a Limiter runs on a Memory) must not grow
// the bucket map for the life of the process: a bucket that has sat idle long enough to refill is dropped by the
// sweep, a bucket still in use is kept with its tokens.
func TestMemorySweepEvictsRefilledBuckets(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	m := NewMemory(clk)
	ctx := context.Background()
	rate := Rate{Limit: 3, Per: time.Minute, Burst: 3}

	// a client in the middle of its budget
	for i := 0; i < 2; i++ {
		if d, _ := RateLimit(ctx, m, "busy", rate); !d.Allowed {
			t.Fatalf("busy take %d refused", i)
		}
	}
	// ten sweep intervals' worth of one-off addresses, spread over time so each has long refilled by the end
	n := 10 * sweepEvery
	for i := 0; i < n; i++ {
		if i%sweepEvery == 0 {
			clk.Advance(rate.Per) // one refill window per sweep interval
		}
		RateLimit(ctx, m, fmt.Sprintf("flood:%d", i), rate)
	}
	// the final sweep happened within the last interval; everything older than a refill window is gone
	if got := len(m.buckets); got > 2*sweepEvery {
		t.Fatalf("%d buckets kept after %d distinct keys, want at most %d (one refill window plus one sweep interval)", got, n, 2*sweepEvery)
	}
	// the busy client was idle through all of it and has refilled: dropped, and a fresh bucket serves it in full
	if _, ok := m.buckets["rl:busy"]; ok {
		t.Fatal("a bucket idle for ten refill windows was kept")
	}
	for i := 0; i < 3; i++ {
		if d, _ := RateLimit(ctx, m, "busy", rate); !d.Allowed {
			t.Fatalf("refilled client refused at take %d", i)
		}
	}
	if d, _ := RateLimit(ctx, m, "busy", rate); d.Allowed {
		t.Fatal("fourth take within the window allowed")
	}

	// a client that is still inside its window keeps its (empty) bucket across a sweep
	for i := 0; i < sweepEvery; i++ {
		RateLimit(ctx, m, fmt.Sprintf("more:%d", i), rate)
	}
	if b, ok := m.buckets["rl:busy"]; !ok || b.tokens >= 1 {
		t.Fatalf("an in-use bucket was dropped or refilled by the sweep: %+v %v", b, ok)
	}
	if d, _ := RateLimit(ctx, m, "busy", rate); d.Allowed {
		t.Fatal("the sweep handed an exhausted client a fresh budget")
	}
}

func TestRefillAfterIsAtLeastThePeriod(t *testing.T) {
	// burst 20 at 60/min refills in 20 s, but the window is a minute: keep the bucket the minute
	if got := refillAfter(Rate{Limit: 60, Per: time.Minute, Burst: 20}, 1); got != time.Minute {
		t.Fatalf("refillAfter(60/min, burst 20) = %v, want 1m", got)
	}
	// burst 300 at 60/min takes five minutes to refill
	if got := refillAfter(Rate{Limit: 60, Per: time.Minute, Burst: 300}, 1); got != 5*time.Minute {
		t.Fatalf("refillAfter(60/min, burst 300) = %v, want 5m", got)
	}
}
