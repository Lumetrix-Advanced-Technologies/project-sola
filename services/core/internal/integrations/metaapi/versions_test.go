package metaapi

import (
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// The table is Meta's (graph-api/changelog and marketing-api-changelog, read 2026-12-05): ordered, plausible, and
// the pin is in it.
func TestVersionTable(t *testing.T) {
	prev := ""
	for _, r := range table {
		if prev != "" && Compare(prev, r.Version) >= 0 {
			t.Fatalf("table not ordered at %s", r.Version)
		}
		prev = r.Version
		if !r.GraphExpires.IsZero() && !r.GraphExpires.After(r.Released.AddDate(2, 0, 0).Add(-24*time.Hour)) {
			t.Errorf("%s Graph lives less than the policy's 2 years", r.Version)
		}
		if !r.MarketingExpires.IsZero() && !r.MarketingExpiredBy && r.MarketingExpires.Before(r.Released.AddDate(0, 11, 0)) {
			t.Errorf("%s Marketing lifetime looks wrong", r.Version)
		}
	}
	for _, v := range []string{Pinned, GraphPin, MarketingPin} {
		if _, ok := Lookup(v); !ok {
			t.Fatalf("the pin %s is not in the table", v)
		}
	}
	if Newest() != "v27.0" || Known()[0] != "v20.0" {
		t.Fatalf("known %v", Known())
	}
	// Meta's dates as published
	for v, want := range map[string][2]string{"v21.0": {"2027-01-21", "2026-11-10"}, "v24.0": {"2028-02-18", "2026-11-10"}, "v25.0": {"2028-07-29", "2027-02-23"}} {
		r, _ := Lookup(v)
		if g, _ := r.Expiry(Graph); g.Format(time.DateOnly) != want[0] {
			t.Errorf("%s Graph expiry %s", v, g)
		}
		if m, ok := r.Expiry(Marketing); m.Format(time.DateOnly) != want[1] || !ok {
			t.Errorf("%s Marketing expiry %s", v, m)
		}
	}
	// TBD: conservative estimates (Graph release + 2 years, Marketing release + 12 months)
	r, _ := Lookup("v26.0")
	if g, ok := r.Expiry(Graph); ok || g.Format(time.DateOnly) != "2028-07-29" {
		t.Errorf("v26.0 Graph estimate %s %v", g, ok)
	}
	if m, ok := r.Expiry(Marketing); ok || m.Format(time.DateOnly) != "2027-07-29" {
		t.Errorf("v26.0 Marketing estimate %s %v", m, ok)
	}
}

// Warnings at 90, 30 and 7 days before an expiry, then expired (Meta's date) — per family.
func TestAssessThresholds(t *testing.T) {
	// v25.0 Marketing expires 2027-02-23 (announced)
	for date, want := range map[string]struct {
		level     Level
		threshold int
	}{
		"2026-11-01": {LevelOK, -1},
		"2026-11-25": {LevelNotice, 90}, // 90 days left
		"2027-01-24": {LevelWarning, 30},
		"2027-02-16": {LevelCritical, 7},
		"2027-02-22": {LevelCritical, 7},
		"2027-02-23": {LevelExpired, 0},
		"2027-06-01": {LevelExpired, 0},
	} {
		st := Assess("v25.0", Marketing, at(date))
		if st.Level != want.level || st.Threshold != want.threshold || !st.Announced || st.ExpiresOn != "2027-02-23" {
			t.Errorf("%s: %+v, want %s/%d", date, st, want.level, want.threshold)
		}
	}
	// the same version is fine for the Graph API until 2028
	if st := Assess("v25.0", Graph, at("2027-02-23")); st.Level != LevelOK || st.ExpiresOn != "2028-07-29" {
		t.Errorf("v25.0 Graph %+v", st)
	}
	// the pin today (2026-12-05): Marketing estimated about 2027-07-29, no warning yet; notice from 2027-04-30
	if st := Assess(Pinned, Marketing, at("2026-12-05")); st.Level != LevelOK || st.Announced || st.DaysLeft != 236 {
		t.Errorf("pin today %+v", st)
	}
	if st := Assess(Pinned, Marketing, at("2027-04-30")); st.Level != LevelNotice || !strings.Contains(st.Sentence(), "estimated") {
		t.Errorf("pin in April 2027 %+v %s", st, st.Sentence())
	}
	// an estimate that passed is critical, never "expired" (Meta did not say so)
	if st := Assess(Pinned, Marketing, at("2027-09-01")); st.Level != LevelCritical || st.DaysLeft != 0 {
		t.Errorf("passed estimate %+v", st)
	}
	if st := Assess("v99.0", Graph, at("2026-12-05")); st.Level != LevelUnknown || st.Level.Rank() != LevelExpired.Rank() {
		t.Errorf("unknown %+v", st)
	}
	if !strings.Contains(Assess("v24.0", Marketing, at("2026-12-05")).Sentence(), "expired on 2026-11-10") {
		t.Error("sentence of an expired version")
	}
}

// Check is what the settings use: unknown and (announced) expired versions are refused, per family.
func TestCheck(t *testing.T) {
	now := at("2026-12-05")
	for _, c := range []struct {
		v    string
		fams []Family
		ok   bool
		msg  string
	}{
		{"v26.0", []Family{Graph}, true, ""},
		{"v26.0", Families, true, ""},
		{"v27.0", []Family{Marketing}, true, ""},
		{"v25.0", []Family{Marketing}, true, ""},
		{"v24.0", []Family{Graph}, true, ""},                           // Graph until 2028
		{"v24.0", []Family{Marketing}, false, "expired on 2026-11-10"}, // Marketing retired
		{"v21.0", []Family{Marketing}, false, "expired"},
		{"v21.0", []Family{Graph}, true, ""},         // Graph until 2027-01-21
		{"v20.0", []Family{Graph}, false, "expired"}, // Graph 2026-09-24
		{"v24.0", Families, false, "Marketing"},
		{"v99.0", []Family{Graph}, false, "not a Meta API version owletly knows"},
		{"v19.0", []Family{Graph}, false, "not a Meta API version owletly knows"},
		{"26.0", []Family{Graph}, false, "such as v26.0"},
		{"", []Family{Graph}, false, "such as v26.0"},
	} {
		err := Check(c.v, c.fams, now)
		if (err == nil) != c.ok || (err != nil && !strings.Contains(err.Error(), c.msg)) {
			t.Errorf("Check(%q, %v) = %v", c.v, c.fams, err)
		}
	}
	// v25.0 Marketing works today and is refused once Meta's date has passed
	if err := Check("v25.0", []Family{Marketing}, at("2027-02-23")); err == nil {
		t.Error("v25.0 Marketing accepted after 2027-02-23")
	}
}

// The settings checks (registered under CheckGraph / CheckMarketing / CheckBoth for "x-check").
func TestSettingsChecks(t *testing.T) {
	if settingsCheck(Graph)(123, time.Now()) == "" {
		t.Fatal("a non-string version accepted")
	}
	if msg := settingsCheck(Marketing)("v24.0", at("2026-12-05")); !strings.Contains(msg, "expired") {
		t.Fatalf("marketing check %q", msg)
	}
	if msg := settingsCheck(Graph)("v24.0", at("2026-12-05")); msg != "" {
		t.Fatalf("graph check %q", msg)
	}
	if msg := settingsCheck(Graph, Marketing)("v24.0", at("2026-12-05")); msg == "" {
		t.Fatal("both-families check accepted a retired Marketing version")
	}
}
