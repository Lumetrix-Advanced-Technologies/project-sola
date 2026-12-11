package shield

import (
	"testing"
	"time"
)

// P3-13 clean-up 2 (D-1098): the old wallet code goes only once nothing is open on it and the newest paid advance is
// past bKash's 60-day refund window.
func TestLegacyWalletRemovalWindow(t *testing.T) {
	now := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	paid := now.Add(-59 * 24 * time.Hour)
	if r := (LegacyWalletRemoval{LastPaidAt: &paid, Paid: 3}).at(now); r.Removable || !r.RemovableAfter.Equal(paid.Add(60*24*time.Hour)) {
		t.Fatalf("inside the window %+v", r)
	}
	old := now.Add(-61 * 24 * time.Hour)
	if r := (LegacyWalletRemoval{LastPaidAt: &old, Paid: 3}).at(now); !r.Removable {
		t.Fatalf("past the window %+v", r)
	}
	if r := (LegacyWalletRemoval{LastPaidAt: &old, Open: 1}).at(now); r.Removable {
		t.Fatalf("an open wallet advance blocks it %+v", r)
	}
	if r := (LegacyWalletRemoval{}).at(now); !r.Removable || r.RemovableAfter != nil {
		t.Fatalf("never used %+v", r)
	}
}
