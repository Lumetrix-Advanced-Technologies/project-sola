package checkout_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/checkout"
)

// D-587: "Powered by owletly" is a merchant setting, on by default, that the merchant can turn off themselves
// (PUT /v1/checkout/settings, checkout.settings.manage). Only merchant-owned keys are writable there; the rest of the
// checkout configuration stays with the operator.
func TestMerchantTurnsPoweredByOff(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := func() checkout.PublicMerchant {
		return mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200).Merchant
	}
	if m := page(); !m.ShowPoweredBy || m.LogoColor != "" {
		t.Fatalf("default merchant header %+v: footer on, no owletly colour", m)
	}

	// roles without checkout.settings.manage cannot change it
	for _, role := range []string{"viewer", "accountant", "warehouse", "marketer"} {
		if rec := h.api(t, role, "PUT", "/settings", map[string]any{"show_powered_by": false}); rec.Code != 403 {
			t.Fatalf("%s: %d %s", role, rec.Code, rec.Body)
		}
	}
	// operator-owned keys stay operator-only, even next to a merchant key; nothing is written
	for _, body := range []map[string]any{
		{"merchant_name": "Someone Else"},
		{"show_powered_by": false, "payment_methods": []any{"cod"}},
		{"public_base_url": "https://evil.example"},
	} {
		if rec := h.api(t, "owner", "PUT", "/settings", body); rec.Code != 403 || code(rec) != "setting_operator_only" {
			t.Fatalf("%v: %d %s", body, rec.Code, rec.Body)
		}
	}
	for _, body := range []map[string]any{{}, {"show_powered_by": "no"}, {"show_powered_by": nil}} {
		if rec := h.api(t, "owner", "PUT", "/settings", body); rec.Code != 400 {
			t.Fatalf("%v: %d %s", body, rec.Code, rec.Body)
		}
	}
	if m := page(); !m.ShowPoweredBy || m.Name != "Dhaka Threads" {
		t.Fatalf("a refused write changed the page: %+v", m)
	}

	// the owner turns it off: the shopper page no longer carries it, other settings are untouched
	out := mustJSON[struct {
		Settings checkout.Settings `json:"settings"`
	}](t, h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}), 200)
	if out.Settings.ShowPoweredBy || out.Settings.MerchantName != "Dhaka Threads" {
		t.Fatalf("settings after write %+v", out.Settings)
	}
	if m := page(); m.ShowPoweredBy || m.Name != "Dhaka Threads" {
		t.Fatalf("footer still on: %+v", m)
	}
	if meta := mustJSON[checkout.Meta](t, h.api(t, "viewer", "GET", "/meta", nil), 200); meta.Settings.ShowPoweredBy {
		t.Fatal("meta still reports the footer on")
	}

	// sales staff run checkout (checkout.*) and may switch it back on; every change is audited
	if s := mustJSON[struct {
		Settings checkout.Settings `json:"settings"`
	}](t, h.api(t, "sales", "PUT", "/settings", map[string]any{"show_powered_by": true}), 200); !s.Settings.ShowPoweredBy {
		t.Fatal("sales could not switch it back on")
	}
	if !page().ShowPoweredBy {
		t.Fatal("footer not back on")
	}
	var n int
	if err := h.env.DB.InPlatformTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log
			WHERE tenant_id = $1 AND action = 'checkout.settings.updated'`, h.tenant).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("audit entries %d, want 2", n)
	}
}
