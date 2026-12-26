package billing

import (
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Beta E15: the seller's legal line goes to Stripe as the customer's invoice footer when the customer is created, and
// again when the issuer setting changes afterwards (the ABN recorded in ops, the full legal name): the sweep finds every
// provider customer whose line differs from the current one and updates it, once; a checkout refreshes it on the spot.
func TestLegalFooterFollowsTheIssuerSetting(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	h.setSettings(map[string]any{"issuer": map[string]any{"legal_name": "Lumetrix", "abn": "", "address_lines": []any{}, "email": ""}})

	// the customer is created with the line as recorded today: the legal name alone, no ABN
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}), 200)
	sim := h.sim(payment.NameStripe)
	sub := h.sub(au)
	if cs := sim.Customers(); len(cs) != 1 || cs[0].ID != sub.ProviderCustomerID || cs[0].InvoiceFooter != "Owletly is a business name of Lumetrix." {
		t.Fatalf("customer at creation: %+v (subscription %+v)", cs, sub)
	}
	if sub.ProviderInvoiceFooter != "Owletly is a business name of Lumetrix." {
		t.Fatalf("line recorded on the subscription: %q", sub.ProviderInvoiceFooter)
	}

	// nothing to do while the setting is unchanged
	if rep := h.runDunning(); rep.Actions["legal_footer"] != 0 {
		t.Fatalf("the sweep touched an up-to-date customer: %+v", rep)
	}

	// an operator records the ABN and the registered name: the next sweep sends the new line to the existing customer
	h.setSettings(map[string]any{"issuer": map[string]any{"legal_name": "Lumetrix Pty Ltd", "abn": "12345678901", "address_lines": []any{}, "email": ""}})
	want := "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."
	if rep := h.runDunning(); rep.Actions["legal_footer"] != 1 {
		t.Fatalf("the sweep did not refresh the customer: %+v", rep)
	}
	if cs := sim.Customers(); len(cs) != 1 || cs[0].InvoiceFooter != want {
		t.Fatalf("customer after the ABN was recorded: %+v", cs)
	}
	if got := h.sub(au).ProviderInvoiceFooter; got != want {
		t.Fatalf("line recorded after the refresh: %q", got)
	}
	// once: the second sweep finds the line up to date
	if rep := h.runDunning(); rep.Actions["legal_footer"] != 0 {
		t.Fatalf("the sweep refreshed an up-to-date customer again: %+v", rep)
	}

	// a checkout refreshes the line on the spot (ensureCustomer), before the sweep gets to it
	h.setSettings(map[string]any{"issuer": map[string]any{"legal_name": "Lumetrix Pty Ltd", "abn": "98765432109", "address_lines": []any{}, "email": ""}})
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "scale"}), 200)
	if cs := sim.Customers(); len(cs) != 1 || cs[0].InvoiceFooter != "Owletly is a business name of Lumetrix Pty Ltd, ABN 98 765 432 109." {
		t.Fatalf("customer after a checkout with a changed setting: %+v", cs)
	}
	if rep := h.runDunning(); rep.Actions["legal_footer"] != 0 {
		t.Fatalf("the sweep found work after the checkout refreshed the line: %+v", rep)
	}

	// (no legal name at all cannot be set: validate requires the international profile's name, holderEntity's last
	// fallback; the "" branch of legalFooter is TestLegalFooterLine's "nothing recorded" case)
}
