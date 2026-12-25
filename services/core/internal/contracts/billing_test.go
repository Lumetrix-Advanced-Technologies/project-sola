package contracts

import (
	"slices"
	"testing"
)

// ADR-0028 (D-1675): Lumetrix is Owletly's sole owner; every settlement account belongs to the one holder lumetrix, and
// patihash is no holder at all (its rows were migrated by billing 0076).
func TestSettlementAccountsBelongToLumetrix(t *testing.T) {
	for _, a := range []string{AccountBkash, AccountNagad, AccountStripe} {
		if HolderOfAccount(a) != HolderLumetrix {
			t.Fatalf("holder of %s = %q, want %q", a, HolderOfAccount(a), HolderLumetrix)
		}
	}
	if HolderOfAccount("paypal") != "" || HolderOfAccount("") != "" || HolderOfAccount("lumetrix") != "" {
		t.Fatal("an unknown account (or a holder id) has no holder")
	}
	if !slices.Equal(Holders, []string{HolderLumetrix}) {
		t.Fatalf("Holders = %v, want the one holder", Holders)
	}
}
