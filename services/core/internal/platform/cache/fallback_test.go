package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// flaky is a Cache whose every call fails while down is set (a Redis outage), and otherwise delegates to a Memory.
type flaky struct {
	*Memory
	down  bool
	calls int
}

var errDown = errors.New("redis: connection refused")

func (f *flaky) takeToken(ctx context.Context, key string, r Rate) (Decision, error) {
	f.calls++
	if f.down {
		return Decision{}, errDown
	}
	return f.Memory.takeToken(ctx, key, r)
}

func TestLimiterFallsBackToMemoryWhileThePrimaryErrorsAndRecovers(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	primary := &flaky{Memory: NewMemory(clk)}
	l := NewLimiter(primary, clk)
	var engaged []error
	recovered := 0
	l.Engage = func(_ context.Context, err error) { engaged = append(engaged, err) }
	l.Recover = func(context.Context) { recovered++ }
	rate := Rate{Limit: 2, Per: time.Minute, Burst: 2}
	ctx := context.Background()

	// healthy: decisions come from the primary, nothing falls back
	if d, fb := l.Take(ctx, "k:a", rate); !d.Allowed || fb || l.Engaged() {
		t.Fatalf("healthy take: %+v fellBack=%v engaged=%v", d, fb, l.Engaged())
	}

	// the cache dies: the in-memory bucket takes over at the same rate (2 then 429), Engage is called exactly once
	primary.down = true
	for i := 0; i < 2; i++ {
		if d, fb := l.Take(ctx, "k:b", rate); !d.Allowed || !fb {
			t.Fatalf("fallback take %d: %+v fellBack=%v", i, d, fb)
		}
	}
	if d, fb := l.Take(ctx, "k:b", rate); d.Allowed || !fb || d.RetryAfter <= 0 {
		t.Fatalf("fallback limit not enforced: %+v fellBack=%v", d, fb)
	}
	if len(engaged) != 1 || !errors.Is(engaged[0], errDown) || !l.Engaged() {
		t.Fatalf("Engage calls = %v, engaged = %v", engaged, l.Engaged())
	}
	// while engaged the primary is left alone until the retry interval has passed (one probe, not one per request)
	calls := primary.calls
	for i := 0; i < 5; i++ {
		l.Take(ctx, "k:c", rate)
	}
	if primary.calls != calls {
		t.Fatalf("primary probed %d times within the retry interval", primary.calls-calls)
	}
	clk.Advance(FallbackRetryAfter)
	l.Take(ctx, "k:c", rate)
	l.Take(ctx, "k:c", rate)
	if primary.calls != calls+1 || len(engaged) != 1 {
		t.Fatalf("one probe per interval wanted: probes=%d engage calls=%d", primary.calls-calls, len(engaged))
	}

	// the cache is back: the next probe succeeds, Recover is called once, decisions come from the primary again
	primary.down = false
	clk.Advance(FallbackRetryAfter)
	if d, fb := l.Take(ctx, "k:d", rate); !d.Allowed || fb || l.Engaged() {
		t.Fatalf("recovered take: %+v fellBack=%v engaged=%v", d, fb, l.Engaged())
	}
	if recovered != 1 {
		t.Fatalf("Recover calls = %d", recovered)
	}
	if d, fb := l.Take(ctx, "k:d", rate); !d.Allowed || fb {
		t.Fatalf("steady take after recovery: %+v fellBack=%v", d, fb)
	}
}

func TestLimiterWithoutAPrimaryIsTheMemoryBucket(t *testing.T) {
	l := NewLimiter(nil, clock.NewFixed(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)))
	rate := Rate{Limit: 1, Per: time.Minute, Burst: 1}
	if d, fb := l.Take(context.Background(), "k", rate); !d.Allowed || fb {
		t.Fatalf("first: %+v %v", d, fb)
	}
	if d, fb := l.Take(context.Background(), "k", rate); d.Allowed || fb || l.Engaged() {
		t.Fatalf("second: %+v %v", d, fb)
	}
}

// Engaged reports whether the limiter currently serves from its in-memory buckets.
func (l *Limiter) Engaged() bool { return l.engaged.Load() }
