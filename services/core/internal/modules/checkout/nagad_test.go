package checkout_test

import (
	"context"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
)

func nagadReady() contracts.PaymentProviderStatus {
	return contracts.PaymentProviderStatus{Name: "nagad", Available: true, Enabled: true, Ready: true,
		Mode: contracts.PaymentModeSimulator, Methods: []string{"nagad"}, RefundMode: contracts.PaymentRefundModeManual}
}

// Founders, 2026-12-07: "Nagad only for our subscriptions". A Bangladeshi checkout offers cash on delivery (default)
// and bKash, never Nagad — whatever a provider list, the store's payment_methods or the legacy advance choices say —
// and a shopper cannot submit it. Nagad was a first-class checkout method from 2026-12-02 to 2026-12-07.
func TestNagadIsNeverOfferedToShoppers(t *testing.T) {
	h := setupOnline(t, bkashReady(), nagadReady())
	p := h.page(t)
	if got := strings.Join(methods(p), ","); got != "cod,online:bkash" || p.Default != "cod" {
		t.Fatalf("BD options = %s (default %s)", got, p.Default)
	}
	if _, ok := optionOf(p, "online:nagad"); ok {
		t.Fatal("online:nagad offered")
	}
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("nagad")); rec.Code != 400 || !strings.Contains(rec.Body.String(), "payment_method") {
		t.Fatalf("online:nagad submitted = %d %s", rec.Code, rec.Body)
	}
	// bKash killed: cash on delivery alone, even with Nagad ready at payments
	bk := bkashReady()
	bk.Enabled, bk.Reason = false, contracts.PaymentReasonKilled
	h.pay.setProviders(bk, nagadReady())
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("bkash killed = %s", got)
	}
	// the legacy "pay in advance" choices never include Nagad, and the store cannot choose it any more
	h.pay.setProviders(bk)
	h.set(t, map[string]any{"legacy_wallet_methods": true, "payment_methods": []any{"cod", "bkash"}})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,bkash" {
		t.Fatalf("legacy wallets = %s", got)
	}
	if _, err := h.env.Deps.Settings.Set(context.Background(), &h.tenant, checkout.ModuleID,
		map[string]any{"payment_methods": []any{"cod", "nagad"}}, "test"); err == nil {
		t.Fatal("payment_methods with nagad accepted")
	}
	for _, m := range checkout.AllPaymentMethods {
		if m == checkout.PayNagad {
			t.Fatal("nagad is still a payment method")
		}
	}
	if checkout.IsAdvanceMethod(checkout.PayNagad) {
		t.Fatal("nagad is still an advance method")
	}
}

func optionOf(p *checkout.PublicPayment, method string) (checkout.PaymentOption, bool) {
	for _, o := range p.Options {
		if o.Method == method {
			return o, true
		}
	}
	return checkout.PaymentOption{}, false
}
