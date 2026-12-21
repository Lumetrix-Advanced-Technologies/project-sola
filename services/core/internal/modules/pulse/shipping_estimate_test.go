package pulse

import "testing"

// BUG-0490: the courier-fee estimate is Bangladesh's zones only; a pickup order and the merchant's own shipping outside
// Bangladesh assume no courier fee (never a taka amount on an AUD order).
func TestShippingEstimateByZone(t *testing.T) {
	cfg := Settings{ShippingCostInsideDhakaMinor: 6000, ShippingCostOutsideDhakaMinor: 11000}
	for zone, want := range map[string]int64{"inside_dhaka": 6000, "outside_dhaka": 11000, "": 11000, "pickup": 0, "shipping": 0} {
		if got := ShippingEstimate(zone, cfg); got != want {
			t.Errorf("ShippingEstimate(%q) = %d, want %d", zone, got, want)
		}
	}
}
