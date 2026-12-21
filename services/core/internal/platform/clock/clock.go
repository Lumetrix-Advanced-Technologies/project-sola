// Package clock provides an injectable time source plus Asia/Dhaka helpers.
//
// Never call time.Now() in business code: use Deps.Clock.Now() so tests can
// pin time with clock.NewFixed (seasonal pricing, TTLs, backoff, reports).
package clock

import (
	"sync"
	"time"
)

// Clock is the time source used across Owletly.
type Clock interface {
	Now() time.Time
}

// Real is the wall clock (UTC).
type Real struct{}

// Now returns the current UTC time.
func (Real) Now() time.Time { return time.Now().UTC() }

// Fixed is a manually controlled clock for tests. Safe for concurrent use.
type Fixed struct {
	mu sync.Mutex
	t  time.Time
}

// NewFixed returns a Fixed clock pinned at t.
func NewFixed(t time.Time) *Fixed { return &Fixed{t: t.UTC()} }

// Now returns the pinned time.
func (f *Fixed) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

// Set pins the clock at t.
func (f *Fixed) Set(t time.Time) {
	f.mu.Lock()
	f.t = t.UTC()
	f.mu.Unlock()
}

// Advance moves the clock forward by d (negative moves back).
func (f *Fixed) Advance(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
	return f.t
}

// Dhaka is the Asia/Dhaka location (UTC+6, no DST since 2009). If the tz
// database is unavailable a fixed +06:00 zone is used, which is equivalent.
var Dhaka = loadDhaka()

func loadDhaka() *time.Location {
	if loc, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return loc
	}
	return time.FixedZone("BST", 6*60*60)
}

// InDhaka converts t to Asia/Dhaka local time.
func InDhaka(t time.Time) time.Time { return t.In(Dhaka) }

// StartOfDayDhaka returns 00:00 Dhaka time of the Dhaka calendar day containing t.
func StartOfDayDhaka(t time.Time) time.Time {
	d := t.In(Dhaka)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, Dhaka)
}

// DhakaDate returns the Dhaka calendar date of t formatted YYYY-MM-DD
// (the accounting/business date used by books, pulse and reports).
func DhakaDate(t time.Time) string { return t.In(Dhaka).Format("2006-01-02") }

// DhakaMonth returns the Dhaka calendar month of t (seasonal pricing uses this).
func DhakaMonth(t time.Time) time.Month { return t.In(Dhaka).Month() }

// ParseDhakaDate parses YYYY-MM-DD as a Dhaka-local midnight.
func ParseDhakaDate(s string) (time.Time, error) {
	return time.ParseInLocation("2006-01-02", s, Dhaka)
}
