package commerce

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Rate-limit hints. Adapters return *RateLimitError when the platform throttles (HTTP 429, a cost bucket that is
// empty, Daraz ApiCallLimit); connect then defers the job by RetryAfter (jobs.RetryAfter), records the connection's
// rate-limit state for ops and slows its push rate. Never busy-retry inside an adapter.

// MaxRetryAfter caps what a platform may ask us to wait for one call (a longer pause is a platform problem the
// connection health shows, not something a worker should sleep through).
const MaxRetryAfter = 15 * time.Minute

// RateLimitError is a throttled call.
type RateLimitError struct {
	Platform   string
	RetryAfter time.Duration
	// Cost-based buckets (GraphQL): what the call needed and what is left.
	Requested, Available, RestoreRate float64
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s: rate limited, retry after %s", orDefault(e.Platform, "channel"), e.RetryAfter)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// RetryAfterOf extracts the wait of a *RateLimitError (anywhere in the chain).
func RetryAfterOf(err error) (time.Duration, bool) {
	var rl *RateLimitError
	if errors.As(err, &rl) {
		d := rl.RetryAfter
		if d <= 0 {
			d = time.Second
		}
		return min(d, MaxRetryAfter), true
	}
	return 0, false
}

func isUnavailable(err error) bool { return errors.Is(err, ikit.ErrUnavailable) }

// ParseRetryAfter parses a Retry-After header (seconds or an HTTP date); 0 when absent or unparsable.
func ParseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
		return min(time.Duration(secs*float64(time.Second)), MaxRetryAfter)
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return min(d, MaxRetryAfter)
		}
	}
	return 0
}

// CostHint is a cost-based bucket (Shopify GraphQL extensions.cost.throttleStatus).
type CostHint struct {
	Requested   float64 // cost of the call
	Available   float64 // currentlyAvailable
	Max         float64 // maximumAvailable
	RestoreRate float64 // points per second
}

// Wait is how long until the bucket holds the requested cost (0 when it already does).
func (c CostHint) Wait() time.Duration {
	if c.Requested <= c.Available || c.RestoreRate <= 0 {
		return 0
	}
	secs := (c.Requested - c.Available) / c.RestoreRate
	return min(time.Duration(math.Ceil(secs*1000))*time.Millisecond, MaxRetryAfter)
}

// Throttled builds the RateLimitError of a cost bucket that cannot serve the call.
func (c CostHint) Throttled(platform string) *RateLimitError {
	return &RateLimitError{Platform: platform, RetryAfter: c.Wait(), Requested: c.Requested, Available: c.Available, RestoreRate: c.RestoreRate}
}

// FromResponse turns a 429 / 503-with-Retry-After response into a *RateLimitError (nil otherwise).
func FromResponse(platform string, resp *http.Response, now time.Time) *RateLimitError {
	if resp == nil {
		return nil
	}
	if resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "") {
		d := ParseRetryAfter(resp.Header.Get("Retry-After"), now)
		if d <= 0 {
			d = 2 * time.Second
		}
		return &RateLimitError{Platform: platform, RetryAfter: d}
	}
	return nil
}
