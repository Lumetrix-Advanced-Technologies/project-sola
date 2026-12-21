// Package metaapi records the lifetimes of Meta's API versions and the version owletly pins (D-793), so a version
// setting can refuse an unknown or expired version and ops is warned before the pin expires (2026-12-05;
// kb/architecture/integrations/meta.md §2).
//
// One version string ("v26.0") serves two families with different lifetimes:
//
//   - Graph API (messaging, onboarding: Send API, subscribed_apps, debug_token, /me/accounts, WhatsApp register, the
//     Facebook Login dialog and code exchange): "Each version will remain for at least 2 years from release" — in
//     practice it expires two years after the NEXT version's release.
//   - Marketing API (the Conversions API /{dataset}/events, the catalog's items_batch / product sets, pulse's ads
//     insights and campaigns): about 12-13 months (v24.0: 2025-10-08 → 2026-11-10; v25.0: 2026-02-18 → 2027-02-23).
//
// Sources (Meta's own pages, read 2026-12-05):
//
//   - Graph API changelog, version table: https://developers.facebook.com/docs/graph-api/changelog
//   - Graph API versioning policy (at least 2 years; calls to an expired version go to the next oldest usable one):
//     https://developers.facebook.com/docs/graph-api/guides/versioning
//   - Marketing API changelog, version table: https://developers.facebook.com/docs/marketing-api/marketing-api-changelog
//   - Marketing API versioning (90-day grace after a new version; then the old one stops or is auto-upgraded):
//     https://developers.facebook.com/docs/marketing-api/overview/versioning
//
// Adding a version Meta released, or a date Meta announced, is one row of the table below (and meta.md §2). A version
// whose expiry Meta has not announced ("TBD") is given a conservative estimate (Graph: release + 2 years, the
// policy's floor; Marketing: release + 12 months, the shortest lifetime observed) so the warnings come early, never
// late; the estimate is labelled as such.
package metaapi

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Family is an API family sharing Meta's version numbers.
type Family string

// The families.
const (
	Graph     Family = "graph"
	Marketing Family = "marketing"
)

// Families lists both families (a setting used by both checks both).
var Families = []Family{Graph, Marketing}

// Pinned is the version every Meta integration of owletly pins (D-793): closer's messaging and onboarding, the
// Conversions API, the Meta catalog and pulse's ads. Move it once a year, before the Marketing expiry Meta announces.
const Pinned = "v26.0"

// GraphPin and MarketingPin are the pinned versions per family (both Pinned today; separate so one can move alone).
const (
	GraphPin     = Pinned
	MarketingPin = Pinned
)

// Warning thresholds in days before a version expires (ops health and the closer.meta_api_version.expiry_warned
// event): notice at 90, warning at 30, critical at 7.
const (
	NoticeDays   = 90
	WarningDays  = 30
	CriticalDays = 7
)

// Version is one row of Meta's version tables.
type Version struct {
	Version  string
	Released time.Time
	// GraphExpires / MarketingExpires: the date Meta announced the version stops working ("" in Meta's table → zero).
	GraphExpires     time.Time
	MarketingExpires time.Time
	// MarketingExpiredBy: Meta's current Marketing table no longer lists the version; it expired no later than
	// MarketingExpires (the expiry of the oldest version still listed).
	MarketingExpiredBy bool
}

func day(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic("metaapi: bad date " + s)
	}
	return t
}

// table: Meta's version tables as read on 2026-12-05 (sources in the package comment). Columns: version, released,
// Graph API expiry, Marketing API expiry ("" = TBD in Meta's table). v20.0-v23.0 are no longer in Meta's Marketing
// table: they expired no later than v24.0 did (2026-11-10).
var table = func() []Version {
	rows := []struct {
		v, released, graph, marketing string
		expiredBy                     bool
	}{
		{"v20.0", "2024-05-21", "2026-09-24", "2026-11-10", true},
		{"v21.0", "2024-10-02", "2027-01-21", "2026-11-10", true},
		{"v22.0", "2025-01-21", "2027-05-20", "2026-11-10", true},
		{"v23.0", "2025-05-29", "2027-10-08", "2026-11-10", true},
		{"v24.0", "2025-10-08", "2028-02-18", "2026-11-10", false},
		{"v25.0", "2026-02-18", "2028-07-29", "2027-02-23", false},
		{"v26.0", "2026-07-29", "", "", false},
		{"v27.0", "2026-11-04", "", "", false},
	}
	out := make([]Version, 0, len(rows))
	for _, r := range rows {
		out = append(out, Version{Version: r.v, Released: day(r.released), GraphExpires: day(r.graph), MarketingExpires: day(r.marketing),
			MarketingExpiredBy: r.expiredBy})
	}
	return out
}()

var versionRe = regexp.MustCompile(`^v([0-9]{1,2})\.([0-9]{1,2})$`)

// Lookup returns the table row of v ("v26.0").
func Lookup(v string) (Version, bool) {
	v = strings.TrimSpace(v)
	for _, r := range table {
		if r.Version == v {
			return r, true
		}
	}
	return Version{}, false
}

// Known lists the versions of the table, oldest first.
func Known() []string {
	out := make([]string, 0, len(table))
	for _, r := range table {
		out = append(out, r.Version)
	}
	return out
}

// Newest is the newest version in the table.
func Newest() string { return table[len(table)-1].Version }

// Expiry is when v stops working for f: the date Meta announced (announced true), else the conservative estimate
// (Graph: release + 2 years; Marketing: release + 12 months).
func (v Version) Expiry(f Family) (at time.Time, announced bool) {
	switch f {
	case Marketing:
		if !v.MarketingExpires.IsZero() {
			return v.MarketingExpires, true
		}
		return v.Released.AddDate(1, 0, 0), false
	default:
		if !v.GraphExpires.IsZero() {
			return v.GraphExpires, true
		}
		return v.Released.AddDate(2, 0, 0), false
	}
}

// Level grades how close a version is to its expiry.
type Level string

// Levels, mildest first.
const (
	LevelOK       Level = "ok"
	LevelNotice   Level = "notice"   // within NoticeDays
	LevelWarning  Level = "warning"  // within WarningDays
	LevelCritical Level = "critical" // within CriticalDays
	LevelExpired  Level = "expired"  // the announced expiry has passed (an estimate that passed stays critical)
	LevelUnknown  Level = "unknown"  // not a version of the table
)

// Rank orders levels (higher is worse).
func (l Level) Rank() int {
	switch l {
	case LevelNotice:
		return 1
	case LevelWarning:
		return 2
	case LevelCritical:
		return 3
	case LevelExpired, LevelUnknown:
		return 4
	}
	return 0
}

// Status is the assessment of one version for one family.
type Status struct {
	Version   string `json:"version"`
	Family    Family `json:"family"`
	Released  string `json:"released,omitempty"`
	ExpiresOn string `json:"expires_on,omitempty"`
	// Announced: ExpiresOn is Meta's date; false = owletly's conservative estimate (Meta's table says TBD).
	Announced bool  `json:"announced"`
	DaysLeft  int   `json:"days_left"`
	Level     Level `json:"level"`
	// Threshold is the warning threshold reached (90, 30, 7; 0 = expired; -1 = none): one warning event per threshold.
	Threshold int `json:"threshold"`
}

// Assess grades v for f at now.
func Assess(v string, f Family, now time.Time) Status {
	r, ok := Lookup(v)
	if !ok {
		return Status{Version: strings.TrimSpace(v), Family: f, Level: LevelUnknown, Threshold: -1}
	}
	at, announced := r.Expiry(f)
	st := Status{Version: r.Version, Family: f, Released: r.Released.Format(time.DateOnly), ExpiresOn: at.Format(time.DateOnly),
		Announced: announced, Threshold: -1}
	left := at.Sub(now)
	st.DaysLeft = int(left / (24 * time.Hour))
	switch {
	case left <= 0 && announced:
		st.Level, st.Threshold, st.DaysLeft = LevelExpired, 0, min(st.DaysLeft, 0)
	case left <= 0 || st.DaysLeft <= CriticalDays:
		st.Level, st.Threshold = LevelCritical, CriticalDays
		st.DaysLeft = max(st.DaysLeft, 0)
	case st.DaysLeft <= WarningDays:
		st.Level, st.Threshold = LevelWarning, WarningDays
	case st.DaysLeft <= NoticeDays:
		st.Level, st.Threshold = LevelNotice, NoticeDays
	default:
		st.Level = LevelOK
	}
	return st
}

// Sentence says the status in plain words (ops health, logs, the event).
func (st Status) Sentence() string {
	name := "Graph API"
	if st.Family == Marketing {
		name = "Marketing API (Conversions API, catalog, ad insights)"
	}
	when := st.ExpiresOn
	if !st.Announced {
		when = "about " + st.ExpiresOn + " (estimated; Meta has not announced the date)"
	}
	switch st.Level {
	case LevelUnknown:
		return fmt.Sprintf("%s is not a Meta API version owletly knows (known %s to %s)", st.Version, table[0].Version, Newest())
	case LevelExpired:
		return fmt.Sprintf("Meta's %s %s expired on %s: calls fail or are moved to another version; move to %s", name, st.Version, when, Newest())
	case LevelOK:
		return fmt.Sprintf("Meta's %s %s works until %s", name, st.Version, when)
	}
	return fmt.Sprintf("Meta's %s %s expires on %s (%d days): move to %s before then", name, st.Version, when, st.DaysLeft, Newest())
}

// Check refuses a version for a setting used by fams: not in the table, or past an expiry Meta announced for any of
// them. A version whose estimated expiry passed is still accepted (Meta has not announced it; ops is warned). The
// error text is a sentence for the settings form.
func Check(v string, fams []Family, now time.Time) error {
	v = strings.TrimSpace(v)
	if !versionRe.MatchString(v) {
		return fmt.Errorf("%q is not a Meta API version such as %s", v, Pinned)
	}
	if _, ok := Lookup(v); !ok {
		return fmt.Errorf("%s is not a Meta API version owletly knows (%s); add a newer version to owletly's version table first (meta.md §2)",
			v, strings.Join(Known(), ", "))
	}
	for _, f := range fams {
		if st := Assess(v, f, now); st.Level == LevelExpired {
			return fmt.Errorf("%s", st.Sentence())
		}
	}
	return nil
}

// Compare orders two version strings numerically ("v9.0" < "v26.0"); unparsable ones sort first.
func Compare(a, b string) int {
	pa, pb := parse(a), parse(b)
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func parse(v string) [2]int {
	m := versionRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return [2]int{-1, -1}
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return [2]int{a, b}
}

// SortStatuses orders statuses worst first, then by days left, version and family.
func SortStatuses(s []Status) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].Level.Rank() != s[j].Level.Rank() {
			return s[i].Level.Rank() > s[j].Level.Rank()
		}
		if s[i].DaysLeft != s[j].DaysLeft {
			return s[i].DaysLeft < s[j].DaysLeft
		}
		if c := Compare(s[i].Version, s[j].Version); c != 0 {
			return c < 0
		}
		return s[i].Family < s[j].Family
	})
}
