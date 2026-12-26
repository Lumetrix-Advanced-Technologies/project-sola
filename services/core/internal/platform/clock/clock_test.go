package clock

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"testing"
	"time"
)

func TestDhakaHelpers(t *testing.T) {
	// 2026-11-17 20:30 UTC is 2026-11-18 02:30 in Dhaka (UTC+6, no DST).
	utc := time.Date(2026, 11, 17, 20, 30, 0, 0, time.UTC)
	if DhakaDate(utc) != "2026-11-18" {
		t.Fatal(DhakaDate(utc))
	}
	sod := StartOfDayDhaka(utc)
	if !sod.Equal(time.Date(2026, 11, 17, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("start of Dhaka day = %v", sod.UTC())
	}
	d, err := ParseDhakaDate("2026-01-01")
	if err != nil || !d.Equal(time.Date(2025, 12, 31, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("ParseDhakaDate = %v %v", d, err)
	}
}

func TestFixed(t *testing.T) {
	f := NewFixed(time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("x", 3600)))
	if f.Now().Location() != time.UTC {
		t.Fatal("Fixed must be UTC")
	}
	f.Advance(time.Hour)
	if f.Now().Hour() != 0 { // 23:00 UTC + 1h
		t.Fatalf("advance: %v", f.Now())
	}
	var _ Clock = Real{}
}

// BUG-1043: business days in the workspace's zone (Sydney keeps daylight saving), Dhaka unchanged.
func TestZoneHelpers(t *testing.T) {
	syd, err := LoadZone("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	// 2026-12-12 13:30 UTC is Sunday 2026-12-13 00:30 in Sydney (AEDT, UTC+11) and Saturday 19:30 in Dhaka.
	at := time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC)
	if got := DateIn(at, syd); got != "2026-12-13" {
		t.Fatalf("Sydney date = %s", got)
	}
	if got := DateIn(at, Dhaka); got != "2026-12-12" {
		t.Fatalf("Dhaka date = %s", got)
	}
	if sod := StartOfDayIn(at, syd); !sod.Equal(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("start of Sydney day = %v", sod.UTC())
	}
	// the first Sunday of April 2026 is 25 hours long in Sydney (AEDT → AEST): AddDate keeps local midnight
	d, err := ParseDateIn("2026-04-05", syd)
	must.NoErr(t, err)
	if next := d.AddDate(0, 0, 1); next.Sub(d) != 25*time.Hour || DateIn(next, syd) != "2026-04-06" {
		t.Fatalf("DST day: %v → %v", d, next)
	}
	for _, name := range []string{"", DhakaZone} {
		if loc, err := LoadZone(name); err != nil || loc != Dhaka || ZoneName(loc) != DhakaZone {
			t.Fatalf("LoadZone(%q) = %v %v", name, loc, err)
		}
	}
	if ZoneName(syd) != "Australia/Sydney" {
		t.Fatal(ZoneName(syd))
	}
	if _, err := LoadZone("Mars/Olympus"); err == nil {
		t.Fatal("unknown zone accepted")
	}
}
