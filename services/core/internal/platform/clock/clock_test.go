package clock

import (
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
