package checkout_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The seller on the shopper's checkout page is the business owner (D-587, founders 2026-12-03): a store that never set
// merchant_name — every workspace fresh from sign-up — is presented under its workspace name, not an anonymous heading;
// the store's own merchant_name wins once set. Regression of the E2E scenario TestBangladeshCardContingency, where a
// fresh Bangladeshi workspace's checkout page named no seller while the payment page named the shop.
func TestCheckoutPageNamesTheBusinessOwnerAsSeller(t *testing.T) {
	h := setupOnline(t, bkashReady())
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, &fakeWorkspace{country: "BD", name: "  Rupa Boutique "})
	h.set(t, map[string]any{"merchant_name": ""})
	page := func() checkout.PublicMerchant {
		t.Helper()
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200).Merchant
	}
	if m := page(); m.Name != "Rupa Boutique" || m.Initials != "RB" {
		t.Fatalf("no merchant_name: the workspace's name is the seller, got %+v", m)
	}
	h.set(t, map[string]any{"merchant_name": "Rupa Online"})
	if m := page(); m.Name != "Rupa Online" || m.Initials != "RO" {
		t.Fatalf("the store's own name wins, got %+v", m)
	}
	// identity cannot name the workspace: the neutral heading as before
	h.set(t, map[string]any{"merchant_name": ""})
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, &fakeWorkspace{country: "BD"})
	if m := page(); m.Name != "" || m.Initials != "" {
		t.Fatalf("no name anywhere: neutral heading, got %+v", m)
	}
}
