package shield_test

import (
	"strings"
	"testing"
)

// The seller on the advance-fee page is the business owner (D-587, founders 2026-12-03): with no merchant_name the page
// and its seller disclosure (DCOG 2021 3.1.12) name the workspace — never an anonymous "this shop" while identity knows
// who sells; the shop's own merchant_name wins once set. Regression of the E2E scenario TestBangladeshCardContingency,
// where a fresh Bangladeshi workspace's advance page showed merchant "" and "Seller: this shop".
func TestAdvancePageNamesTheBusinessOwnerAsSeller(t *testing.T) {
	h := newPayHarness(t) // its workspace (identity's fake) is named "Dhaka Threads"; shield's merchant_name is unset
	_, token := h.advanceOrder(t, "+8801711000801", 150000, 12000)
	seller := func() (string, string) {
		t.Helper()
		pv := h.publicView(t, token)
		for _, d := range pv.Disclosures {
			if d.Key == "seller" {
				return pv.Merchant, d.EN + " | " + d.BN
			}
		}
		t.Fatalf("no seller disclosure: %+v", pv.Disclosures)
		return "", ""
	}
	if m, d := seller(); m != "Dhaka Threads" || !strings.Contains(d, "Seller: Dhaka Threads.") || !strings.Contains(d, "বিক্রেতা: Dhaka Threads।") ||
		strings.Contains(d, "this shop") {
		t.Fatalf("no merchant_name: merchant %q, disclosure %q", m, d)
	}
	h.setSettings(t, h.env.Tenant, map[string]any{"merchant_name": "DT Outlet"})
	if m, d := seller(); m != "DT Outlet" || !strings.Contains(d, "Seller: DT Outlet.") {
		t.Fatalf("the shop's own name wins: merchant %q, disclosure %q", m, d)
	}
}
