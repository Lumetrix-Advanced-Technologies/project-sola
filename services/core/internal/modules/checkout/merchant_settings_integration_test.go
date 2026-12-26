package checkout_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeBilling answers contracts.Billing.Subscription with one summary (B-08 tests).
type fakeBilling struct{ sub contracts.SubscriptionSummary }

func (f *fakeBilling) Subscription(context.Context, uuid.UUID) (contracts.SubscriptionSummary, error) {
	return f.sub, nil
}
func (f *fakeBilling) Entitlements(context.Context, uuid.UUID) (contracts.Entitlements, error) {
	return contracts.Entitlements{}, nil
}
func (f *fakeBilling) Revenue(context.Context, contracts.RevenueQuery) (contracts.RevenueReport, error) {
	return contracts.RevenueReport{}, nil
}
func (f *fakeBilling) TaxSummary(context.Context, contracts.TaxSummaryQuery) (contracts.TaxSummary, error) {
	return contracts.TaxSummary{}, nil
}

var paidGrowth = contracts.SubscriptionSummary{Plan: "growth", Status: contracts.SubscriptionActive, Amount: money.New(499_000, "BDT")}

// D-587: "Powered by Owletly" is a merchant setting, on by default, that the merchant can turn off themselves
// (PUT /v1/checkout/settings, checkout.settings.manage) — on a paid plan (B-08, founders 2026-12-07; see
// TestPoweredByNeedsAPaidPlan). Only merchant-owned keys are writable there; the rest of the checkout configuration
// stays with the operator.
func TestMerchantTurnsPoweredByOff(t *testing.T) {
	h := setup(t)
	ports.Replace[contracts.Billing](h.env.Deps.Ports, &fakeBilling{sub: paidGrowth})
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := func() checkout.PublicMerchant {
		return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200).Merchant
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
	out := testkit.StatusJSON[struct {
		Settings checkout.Settings `json:"settings"`
	}](t, h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}), 200)
	if out.Settings.ShowPoweredBy || out.Settings.MerchantName != "Dhaka Threads" {
		t.Fatalf("settings after write %+v", out.Settings)
	}
	if m := page(); m.ShowPoweredBy || m.Name != "Dhaka Threads" {
		t.Fatalf("footer still on: %+v", m)
	}
	if meta := testkit.StatusJSON[checkout.Meta](t, h.api(t, "viewer", "GET", "/meta", nil), 200); meta.Settings.ShowPoweredBy {
		t.Fatal("meta still reports the footer on")
	}

	// sales staff run checkout (checkout.*) and may switch it back on; every change is audited
	if s := testkit.StatusJSON[struct {
		Settings checkout.Settings `json:"settings"`
	}](t, h.api(t, "sales", "PUT", "/settings", map[string]any{"show_powered_by": true}), 200); !s.Settings.ShowPoweredBy {
		t.Fatal("sales could not switch it back on")
	}
	if !page().ShowPoweredBy {
		t.Fatal("footer not back on")
	}
	var n int
	must.NoErr(t, h.env.DB.InPlatformTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log
			WHERE tenant_id = $1 AND action = 'checkout.settings.updated'`, h.tenant).Scan(&n)
	}))
	if n != 2 {
		t.Fatalf("audit entries %d, want 2", n)
	}
}

// B-08 (founders, 2026-12-07: "Only paid plans can turn it off", and otherwise it is always shown): a trial, the free
// plan or the operator-managed alpha plan cannot hide "Powered by Owletly", and a workspace that hid it on a paid
// plan shows it again once the plan is no longer paid.
func TestPoweredByNeedsAPaidPlan(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := func() checkout.PublicMerchant {
		return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200).Merchant
	}
	// no billing module at all: not paid
	if rec := h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}); rec.Code != 403 || code(rec) != "paid_plan_required" {
		t.Fatalf("without billing: %d %s", rec.Code, rec.Body)
	}
	b := &fakeBilling{}
	ports.Replace[contracts.Billing](h.env.Deps.Ports, b)
	for _, sub := range []contracts.SubscriptionSummary{
		{Plan: "growth", Status: contracts.SubscriptionTrialing, Amount: money.New(499_000, "BDT")},
		{Plan: "free", Status: contracts.SubscriptionActive, Amount: money.New(0, "BDT")},
		{Plan: "alpha", Status: contracts.SubscriptionActive, Amount: money.New(0, "BDT")},
		{Plan: "growth", Status: contracts.SubscriptionSuspended, Amount: money.New(499_000, "BDT")},
	} {
		b.sub = sub
		if rec := h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}); rec.Code != 403 || code(rec) != "paid_plan_required" {
			t.Fatalf("%s/%s: %d %s", sub.Plan, sub.Status, rec.Code, rec.Body)
		}
	}
	// switching it ON is always allowed
	if rec := h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": true}); rec.Code != 200 {
		t.Fatalf("turning it on: %d %s", rec.Code, rec.Body)
	}
	// paid: the owner hides it
	b.sub = paidGrowth
	if rec := h.api(t, "owner", "PUT", "/settings", map[string]any{"show_powered_by": false}); rec.Code != 200 {
		t.Fatalf("paid plan: %d %s", rec.Code, rec.Body)
	}
	if page().ShowPoweredBy {
		t.Fatal("footer shown on a paid plan that hid it")
	}
	// the plan lapses (back to free): the footer returns although the stored choice is still off
	b.sub = contracts.SubscriptionSummary{Plan: "free", Status: contracts.SubscriptionActive, Amount: money.New(0, "BDT")}
	if !page().ShowPoweredBy {
		t.Fatal("footer hidden on the free plan")
	}
}
