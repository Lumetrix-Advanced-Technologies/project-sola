package clock

import (
	"testing"
	"time"
)

func TestQuietUntil(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, Dhaka) }
	cases := []struct {
		now        time.Time
		start, end string
		quiet      bool
		until      time.Time
	}{
		{at(23, 30), "22:00", "09:00", true, time.Date(2026, 12, 8, 9, 0, 0, 0, Dhaka)},
		{at(2, 0), "22:00", "09:00", true, at(9, 0)},
		{at(9, 0), "22:00", "09:00", false, time.Time{}},
		{at(21, 59), "22:00", "09:00", false, time.Time{}},
		{at(13, 15), "13:00", "14:00", true, at(14, 0)},
		{at(14, 0), "13:00", "14:00", false, time.Time{}},
		{at(3, 0), "22:00", "22:00", false, time.Time{}},
		{at(3, 0), "bad", "09:00", false, time.Time{}},
		{at(3, 0), "24:00", "09:00", false, time.Time{}},
	}
	for i, c := range cases {
		until, quiet := QuietUntil(c.now.UTC(), Dhaka, c.start, c.end)
		if quiet != c.quiet || (quiet && !until.Equal(c.until)) {
			t.Errorf("case %d: got %v %v, want %v %v", i, quiet, until, c.quiet, c.until)
		}
	}
	if until, quiet := QuietUntil(time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC), nil, "22:00", "06:00"); !quiet ||
		!until.Equal(time.Date(2026, 12, 8, 6, 0, 0, 0, time.UTC)) {
		t.Errorf("nil location is UTC: %v %v", quiet, until)
	}
}

func TestParseHHMM(t *testing.T) {
	for s, want := range map[string]int{"00:00": 0, "09:30": 570, "23:59": 1439} {
		if got, ok := ParseHHMM(s); !ok || got != want {
			t.Errorf("%s = %d %v, want %d", s, got, ok, want)
		}
	}
	for _, s := range []string{"", "9:30", "24:00", "12:60", "12-30", "ab:cd"} {
		if _, ok := ParseHHMM(s); ok {
			t.Errorf("%q parsed", s)
		}
	}
}
