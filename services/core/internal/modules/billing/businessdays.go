package billing

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Business days of the pack refund window (founders' D-1133 of 2026-12-11: an untouched token pack is refundable on
// request within 3 business days of its purchase). The rule, exactly:
//
//   - days are the workspace's LOCAL calendar days (its time zone; Asia/Dhaka in Bangladesh);
//   - the purchase day (the day the pack invoice was paid) is day 0 and never counts, whatever time it was paid;
//   - from the next day on, each business day counts once: a day that is not a weekend day of the workspace's country
//     (refunds.weekend_days: Bangladesh Friday and Saturday, so Sunday to Thursday are business days; every other
//     country Saturday and Sunday) and not one of its public holidays (refunds.public_holidays, an operator-kept
//     calendar: empty means none are known, so only weekends are skipped);
//   - the request is in time until the END of the n-th business day (local midnight after it, exclusive).
//
// Example (Bangladesh, n = 3): paid Thursday 10:00 → Sunday (1), Monday (2), Tuesday (3): in time until Tuesday 23:59:59
// Dhaka time. Paid Friday → Sunday, Monday, Tuesday as well.

var countryRe = regexp.MustCompile(`^[A-Z]{2}$`)

var weekdayNames = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

// defaultWeekends are used when the catalogue lists none (Bangladesh's Friday-Saturday weekend, else Saturday-Sunday).
var defaultWeekends = map[string][]string{"BD": {"fri", "sat"}, "default": {"sat", "sun"}}

// weekendOf is the country's weekend days.
func (r TokenRefundRules) weekendOf(country string) map[time.Weekday]bool {
	cc := strings.ToUpper(country)
	days, ok := r.WeekendDays[cc]
	if !ok {
		if days, ok = r.WeekendDays["default"]; !ok || len(r.WeekendDays) == 0 {
			if days, ok = defaultWeekends[cc]; !ok {
				days = defaultWeekends["default"]
			}
		}
	}
	out := map[time.Weekday]bool{}
	for _, d := range days {
		if wd, ok := weekdayNames[d]; ok {
			out[wd] = true
		}
	}
	if len(out) >= 7 { // a broken calendar never makes the window endless
		out = map[time.Weekday]bool{time.Saturday: true, time.Sunday: true}
	}
	return out
}

// businessDay reports whether the local date day (midnight in its location) is a business day of the country.
func (r TokenRefundRules) businessDay(day time.Time, country string, weekend map[time.Weekday]bool) bool {
	if weekend[day.Weekday()] {
		return false
	}
	return !slices.Contains(r.PublicHolidays[strings.ToUpper(country)], day.Format(time.DateOnly))
}

// packRefundDeadline is the end (exclusive) of the window in which a pack paid at paidAt may be refunded on request:
// local midnight after the n-th business day following the purchase day, in loc (nil = UTC). n <= 0: no window (the
// purchase time itself, so nothing is in time).
func (r TokenRefundRules) packRefundDeadline(paidAt time.Time, country string, loc *time.Location, n int) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	if n <= 0 {
		return paidAt
	}
	local := paidAt.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	weekend := r.weekendOf(country)
	for counted, guard := 0, 0; counted < n && guard < 400; guard++ {
		day = day.AddDate(0, 0, 1)
		if r.businessDay(day, country, weekend) {
			counted++
		}
	}
	return day.AddDate(0, 0, 1)
}

// loadLocation resolves an IANA zone (UTC when empty or unknown).
func loadLocation(names ...string) *time.Location {
	for _, n := range names {
		if n == "" {
			continue
		}
		if loc, err := time.LoadLocation(n); err == nil {
			return loc
		}
	}
	return time.UTC
}
