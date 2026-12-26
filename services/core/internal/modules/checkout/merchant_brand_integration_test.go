package checkout_test

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0625: try-on and game pages take their seller header from checkout's Links port (contracts.MerchantBrand), and
// it is exactly the header checkout's own page shows: the store's name and colour, and "Powered by owletly" on unless
// a paid plan turned it off (B-08), back on once that plan lapses.
func TestLinksPortGivesTheShopperPageMerchant(t *testing.T) {
	h := setup(t)
	mb, ok := h.links.(contracts.MerchantBrand)
	if !ok {
		t.Fatal("checkout's Links port does not offer contracts.MerchantBrand")
	}
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := func() checkout.PublicMerchant {
		t.Helper()
		return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200).Merchant
	}
	brand := func() contracts.PublicMerchant {
		t.Helper()
		m, err := mb.PublicMerchant(context.Background(), h.tenant)
		must.NoErr(t, err)
		return m
	}

	want := contracts.PublicMerchant{Name: "Dhaka Threads", Initials: "DT", ShowPoweredBy: true}
	if m := brand(); m != want || m != page() {
		t.Fatalf("default header %+v, page %+v, want %+v", m, page(), want)
	}
	h.set(t, map[string]any{"logo_color": "#F26B0F"})
	if m := brand(); m.LogoColor != "#F26B0F" || m != page() {
		t.Fatalf("shop colour: header %+v, page %+v", m, page())
	}

	// a paid plan hides the footer: on every shopper page
	b := &fakeBilling{sub: paidGrowth}
	ports.Replace[contracts.Billing](h.env.Deps.Ports, b)
	if rec := h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}); rec.Code != 200 {
		t.Fatalf("paid plan: %d %s", rec.Code, rec.Body)
	}
	if m := brand(); m.ShowPoweredBy || m != page() {
		t.Fatalf("hidden on a paid plan: header %+v, page %+v", m, page())
	}
	// the plan lapses: the footer is back everywhere
	b.sub = contracts.SubscriptionSummary{Plan: "free", Status: contracts.SubscriptionActive, Amount: money.New(0, "BDT")}
	if m := brand(); !m.ShowPoweredBy {
		t.Fatalf("hidden on the free plan: %+v", m)
	}
}
