package httpx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// deadCache is a Cache whose every call fails: Redis is down.
type deadCache struct{}

var errRedisDown = errors.New("redis: dial tcp: connection refused")

func (deadCache) Get(context.Context, string) ([]byte, bool, error) { return nil, false, errRedisDown }
func (deadCache) Set(context.Context, string, []byte, time.Duration) error {
	return errRedisDown
}
func (deadCache) Del(context.Context, ...string) error                       { return errRedisDown }
func (deadCache) Incr(context.Context, string, time.Duration) (int64, error) { return 0, errRedisDown }
func (deadCache) TTL(context.Context, string) (time.Duration, error)         { return 0, errRedisDown }

// E5: with the cache down, the public and hook per-IP limits do not fail open: the per-replica in-memory bucket
// enforces the same rate, one warning is logged when it engages (not one per request) and the metrics show it.
func TestRateLimitByIPFallsBackToMemoryWhenTheCacheIsDown(t *testing.T) {
	var logs bytes.Buffer
	metrics := telemetry.New()
	rate := cache.Rate{Limit: 3, Per: time.Minute, Burst: 3}
	h := RealIP(RateLimitByIP(deadCache{}, "public:testmod", rate,
		WithRateLimitLogger(slog.New(slog.NewJSONHandler(&logs, nil))), WithRateLimitMetrics(metrics))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	do := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/public/v1/testmod/ping", nil)
		req.RemoteAddr = ip + ":40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for i := 0; i < 3; i++ {
		if rec := do("203.0.113.9"); rec.Code != http.StatusNoContent {
			t.Fatalf("request %d with the cache down: %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := do("203.0.113.9")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "rate_limited") {
		t.Fatalf("the fallback did not enforce the limit: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	// the limit is per client address
	if rec := do("198.51.100.4"); rec.Code != http.StatusNoContent {
		t.Fatalf("another client limited: %d", rec.Code)
	}
	// one engage line, not one per request; it names the scope and the cause
	if n := strings.Count(logs.String(), "in-memory limits engaged"); n != 1 {
		t.Fatalf("engage lines = %d:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), `"scope":"public:testmod"`) || !strings.Contains(logs.String(), "connection refused") {
		t.Fatalf("engage line lacks the scope or the cause:\n%s", logs.String())
	}
	if got := sample(t, metrics, "http_rate_limit_fallback_total", "public:testmod"); got != 5 {
		t.Fatalf("http_rate_limit_fallback_total = %v, want 5 (every request was decided by the fallback)", got)
	}
	if got := sample(t, metrics, "http_rate_limit_fallback_engaged", "public:testmod"); got != 1 {
		t.Fatalf("http_rate_limit_fallback_engaged = %v, want 1", got)
	}
}

// sample reads one labelled metric value from the registry (-1 when absent).
func sample(t *testing.T, m *telemetry.Metrics, name, scope string) float64 {
	t.Helper()
	samples, err := m.Summary(name)
	must.NoErr(t, err)
	for _, s := range samples {
		if s.Name == name && s.Labels["scope"] == scope {
			return s.Value
		}
	}
	return -1
}

// A healthy cache is the shared limiter as before: no fallback metric, no log line.
func TestRateLimitByIPHealthyCacheDoesNotFallBack(t *testing.T) {
	var logs bytes.Buffer
	metrics := telemetry.New()
	h := RealIP(RateLimitByIP(cache.NewMemory(nil), "hooks:testmod", cache.Rate{Limit: 1, Per: time.Minute, Burst: 1},
		WithRateLimitLogger(slog.New(slog.NewJSONHandler(&logs, nil))), WithRateLimitMetrics(metrics))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	for i, want := range []int{http.StatusNoContent, http.StatusTooManyRequests} {
		req := httptest.NewRequest("POST", "/hooks/testmod/x", nil)
		req.RemoteAddr = "203.0.113.9:40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("request %d: %d want %d", i, rec.Code, want)
		}
	}
	if logs.Len() != 0 {
		t.Fatalf("unexpected log lines: %s", logs.String())
	}
	if got := sample(t, metrics, "http_rate_limit_fallback_total", "hooks:testmod"); got != 0 {
		t.Fatalf("http_rate_limit_fallback_total = %v, want 0", got)
	}
}

// A mount without WithRateLimitLogger / WithRateLimitMetrics (the identity module's OAuth endpoints) still logs through
// the router's request logger and counts in the router's registry: Observe puts both in the request context.
func TestRateLimitByIPWithoutOptionsUsesTheRequestLoggerAndMetrics(t *testing.T) {
	var logs bytes.Buffer
	metrics := telemetry.New()
	rate := cache.Rate{Limit: 2, Per: time.Minute, Burst: 2}
	h := RequestIDMiddleware(RealIP(Observe(slog.New(slog.NewJSONHandler(&logs, nil)), metrics)(
		RateLimitByIP(deadCache{}, "oauth:token", rate)(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))))
	for i, want := range []int{http.StatusNoContent, http.StatusNoContent, http.StatusTooManyRequests} {
		req := httptest.NewRequest("POST", "/oauth/token", nil)
		req.RemoteAddr = "203.0.113.9:40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("request %d: %d want %d", i, rec.Code, want)
		}
	}
	// the engage line went to the router's JSON logger, once, carrying the request id Observe attached
	engage := ""
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(line, "in-memory limits engaged") {
			if engage != "" {
				t.Fatalf("more than one engage line:\n%s", logs.String())
			}
			engage = line
		}
	}
	if engage == "" || !strings.Contains(engage, `"scope":"oauth:token"`) || !strings.Contains(engage, `"request_id":"`) {
		t.Fatalf("engage line missing from the request logger or lacking scope / request_id:\n%s", logs.String())
	}
	if got := sample(t, metrics, "http_rate_limit_fallback_total", "oauth:token"); got != 3 {
		t.Fatalf("http_rate_limit_fallback_total{oauth:token} = %v, want 3", got)
	}
	if got := sample(t, metrics, "http_rate_limit_fallback_engaged", "oauth:token"); got != 1 {
		t.Fatalf("http_rate_limit_fallback_engaged{oauth:token} = %v, want 1", got)
	}
}

// Outside a router (no Observe) a mount without options still limits; it just has nowhere to count.
func TestRateLimitByIPWithoutOptionsOutsideARouterStillLimits(t *testing.T) {
	h := RealIP(RateLimitByIP(deadCache{}, "oauth:register", cache.Rate{Limit: 1, Per: time.Minute, Burst: 1})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	for i, want := range []int{http.StatusNoContent, http.StatusTooManyRequests} {
		req := httptest.NewRequest("POST", "/oauth/register", nil)
		req.RemoteAddr = "203.0.113.9:40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("request %d: %d want %d", i, rec.Code, want)
		}
	}
	if Metrics(context.Background()) != nil {
		t.Fatal("Metrics(ctx) outside Observe should be nil")
	}
}
