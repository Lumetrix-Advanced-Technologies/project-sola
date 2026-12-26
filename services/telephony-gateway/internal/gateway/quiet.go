package gateway

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// QuietHours is a daily window (minutes after local midnight) in which no call is placed (ai.md §8: 21:00-09:00).
// Start == End is no window at all.
type QuietHours struct {
	Start, End int
	Loc        *time.Location
}

// ParseQuietHours reads "HH:MM-HH:MM" ("" or "off" = none).
func ParseQuietHours(s string, loc *time.Location) (QuietHours, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "off") {
		return QuietHours{Loc: loc}, nil
	}
	a, b, ok := strings.Cut(s, "-")
	start, err1 := minutes(a)
	end, err2 := minutes(b)
	if !ok || err1 != nil || err2 != nil {
		return QuietHours{}, fmt.Errorf("OWLETLY_VOICE_QUIET_HOURS must be HH:MM-HH:MM (or off), not %q", s)
	}
	return QuietHours{Start: start, End: end, Loc: loc}, nil
}

func minutes(s string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	return hh*60 + mm, nil
}

// Off reports whether there is no window.
func (q QuietHours) Off() bool { return q.Start == q.End }

// Inside reports whether t falls in the window, and when the window ends.
func (q QuietHours) Inside(t time.Time) (bool, time.Time) {
	if q.Off() {
		return false, time.Time{}
	}
	loc := q.Loc
	if loc == nil {
		loc = time.UTC
	}
	lt := t.In(loc)
	m := lt.Hour()*60 + lt.Minute()
	midnight := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	endToday := midnight.Add(time.Duration(q.End) * time.Minute)
	if q.Start < q.End { // a window inside one day (13:00-14:00)
		return m >= q.Start && m < q.End, endToday
	}
	// across midnight (21:00-09:00)
	switch {
	case m >= q.Start:
		return true, endToday.AddDate(0, 0, 1)
	case m < q.End:
		return true, endToday
	}
	return false, time.Time{}
}

// String is the window as written.
func (q QuietHours) String() string {
	if q.Off() {
		return "off"
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", q.Start/60, q.Start%60, q.End/60, q.End%60)
}
