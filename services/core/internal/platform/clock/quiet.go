package clock

import (
	"strconv"
	"time"
)

// Quiet hours (notify's member preferences, the autopilot's owner policies): a daily window, given as "HH:MM" local
// times, in which something waits. notify wrote it first (it holds SMS and alerts until the window ends); it lives
// here so every module applies the same rule without importing notify (contract §4).

// ParseHHMM parses "22:00" into minutes after midnight (00:00 to 23:59).
func ParseHHMM(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// QuietUntil returns the end of the quiet window that contains now (in loc), or ok=false when now is outside it.
// The window may wrap past midnight (22:00-09:00). start == end, or a time that does not parse, means no quiet hours.
func QuietUntil(now time.Time, loc *time.Location, start, end string) (time.Time, bool) {
	s, ok1 := ParseHHMM(start)
	e, ok2 := ParseHHMM(end)
	if !ok1 || !ok2 || s == e {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	l := now.In(loc)
	mins := l.Hour()*60 + l.Minute()
	day := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	at := func(base time.Time, m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	if s < e { // same-day window, e.g. 13:00-14:00
		if mins >= s && mins < e {
			return at(day, e), true
		}
		return time.Time{}, false
	}
	// wrapping window, e.g. 22:00-09:00
	switch {
	case mins >= s:
		return at(day.AddDate(0, 0, 1), e), true
	case mins < e:
		return at(day, e), true
	}
	return time.Time{}, false
}
