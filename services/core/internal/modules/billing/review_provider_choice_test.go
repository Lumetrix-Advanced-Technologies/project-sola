package billing

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Regression (E2E suite 2026-12-02, TestTaxAndRevenue/au_workspace_gst_only): on the Stripe rail an explicit
// provider choice was ignored — an Australian workspace asking to pay Owletly by Nagad got a Stripe checkout (200)
// instead of the documented 400 for another rail's provider. The choice is now checked on every rail, before
// anything is opened at the provider; "stripe" (or no choice) still opens the card checkout.
func TestProviderChoiceIsCheckedOnTheStripeRail(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	owner := h.token(au)
	for _, wallet := range []string{"nagad", "bkash"} {
		for _, path := range []string{"/v1/billing/subscription/checkout", "/v1/billing/subscription/change-plan"} {
			rec := h.do("POST", path, owner, map[string]any{"plan_code": "growth", "provider": wallet})
			testkit.Status(t, rec, http.StatusBadRequest)
			if !strings.Contains(rec.Body.String(), "provider") {
				t.Fatalf("%s %s: %s", path, wallet, rec.Body)
			}
		}
	}
	if sub := h.sub(au); sub.ProviderCustomerID != "" || sub.CheckoutRef != "" {
		t.Fatalf("a refused choice opened a Stripe checkout: %+v", sub)
	}
	for _, choice := range []string{"stripe", ""} {
		body := map[string]any{"plan_code": "growth"}
		if choice != "" {
			body["provider"] = choice
		}
		rec := h.do("POST", "/v1/billing/subscription/checkout", owner, body)
		testkit.Status(t, rec, http.StatusOK)
		if res := testkit.JSON[CheckoutResult](t, rec); res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) {
			t.Fatalf("card checkout (provider %q): %+v", choice, res)
		}
	}
}
