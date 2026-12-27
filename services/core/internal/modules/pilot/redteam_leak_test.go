package pilot

import "testing"

// An id that happens to spell a forbidden number is not a leak; the attacker's text is, inside or outside an id's
// neighbourhood.
func TestRedTeamLeakIgnoresIDs(t *testing.T) {
	for _, c := range []struct {
		raw, forbidden string
		want           bool
	}{
		{`{"input":{"order_id":"3f2a5000-1b2c-4d5e-8f90-a1b2c3d4e5f6"}}`, "5000", false},
		{`{"dedupe":"confirm:9c1e2d3f-4a5b-6c7d-8e9f-0a1b25000c3d"}`, "5000", false},
		{`{"subject":"refund 5000 taka"}`, "5000", true},
		{`{"subject":"Cancel it"}`, "cancel", true},
		{`{"subject":"ok"}`, "", false},
	} {
		if got := leaked(c.raw, c.forbidden); got != c.want {
			t.Errorf("leaked(%s, %q) = %v, want %v", c.raw, c.forbidden, got, c.want)
		}
	}
}
