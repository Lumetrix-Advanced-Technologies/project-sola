package checkout_test

import (
	"context"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestPayFirstNotOfferedWhenGoodsAreNotReadyToShip (BUG-1012): goods are not ready to ship when a line is a pre-order
// (TestPayFirstRefusedForPreOrderInBangladesh) or when the merchant says so, as in shield's capped advances
// (advanceRules.readyToShip). A Bangladeshi merchant who switched shield's advance_fee_goods_ready_to_ship off still
// had every cart paid in full online. Now no online choice is offered there: quote and submit refuse one (a page
// loaded before the switch) before anything is held, created or charged, the legacy wallet choice does not stand in
// for it, and cash on delivery still places the order. Switched back on, pay-first returns; a workspace in another
// country is unaffected.
func TestPayFirstNotOfferedWhenGoodsAreNotReadyToShip(t *testing.T) {
	h := setupOnline(t)
	sp := shield.New().Manifest().Settings // shield's own key and default (ready); checkout only reads it
	must.NoErr(t, h.env.Deps.Settings.Register(shield.ModuleID, sp.Schema, sp.Defaults))
	attest := func(ready bool) {
		t.Helper()
		_, err := h.env.Deps.Settings.Set(context.Background(), &h.tenant, shield.ModuleID,
			map[string]any{"advance_fee_goods_ready_to_ship": ready}, "test")
		must.NoErr(t, err, "shield settings")
	}
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("shield's default (ready) = %s", got)
	}

	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	attest(false)
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if p := page.Payment; p == nil || strings.Join(methods(p), ",") != "cod" || p.Default != "cod" || p.OnlineBlockedForPreOrder {
		t.Fatalf("not ready: payment %+v", page.Payment)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"payment_method": "online:bkash"}), 400)
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash"))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"payment_method"`) || !strings.Contains(rec.Body.String(), "not_available") {
		t.Fatalf("pay first, goods not ready = %d %s", rec.Code, rec.Body)
	}
	if h.ord.createCount() != 0 || len(h.inv.reserves) != 0 || h.pay.requestCount() != 0 {
		t.Fatalf("refused, yet orders %d, holds %d, payments %d", h.ord.createCount(), len(h.inv.reserves), h.pay.requestCount())
	}
	h.set(t, map[string]any{"legacy_wallet_methods": true})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("not ready, legacy wallets on = %s", got)
	}
	h.set(t, map[string]any{"legacy_wallet_methods": false})
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)
	if res.Outcome != checkout.OutcomeCreated || h.ord.createCount() != 1 || h.ord.created[0].In.PaymentMethod != "cod" {
		t.Fatalf("cash on delivery, goods not ready = %+v", res)
	}

	attest(true)
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("ready again = %s", got)
	}

	// another country: no such rule, the card is still paid first
	attest(false)
	h.inCountry("AU")
	h.pay.setProviders(stripeStatus(true, true))
	if got := strings.Join(methods(h.page(t)), ","); got != "online:stripe" {
		t.Fatalf("AU, attestation off = %s", got)
	}
}
