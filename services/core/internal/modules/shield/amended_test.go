package shield

import "testing"

// BUG-1014 (review): an amendment that changes the total re-assesses the order (and re-checks its open advance), whatever
// its changed list says; a channel's total-only reduction and a switch to pickup are relevant by name too.
func TestAmendedRelevant(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	for _, c := range []struct {
		name          string
		changed       []string
		before, after *int64
		want          bool
	}{
		{"no change list (older publisher)", nil, nil, nil, true},
		{"lines", []string{"lines"}, n(100), n(100), true},
		{"channel total-only reduction", []string{"total"}, nil, nil, true},
		{"switch to pickup", []string{"delivery_method"}, nil, nil, true},
		{"recalculated", []string{"recalculated"}, nil, nil, true},
		{"notes only", []string{"notes"}, n(100), n(100), false},
		{"customer only", []string{"customer"}, nil, nil, false},
		{"another change that lowered the total", []string{"customer"}, n(100), n(80), true},
	} {
		if got := amendedRelevant(salesOrderEvent{Changed: c.changed, TotalBeforeMinor: c.before, TotalAfterMinor: c.after}); got != c.want {
			t.Errorf("%s: relevant %v, want %v", c.name, got, c.want)
		}
	}
}
