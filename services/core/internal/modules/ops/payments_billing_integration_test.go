package ops_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeBilling embeds the port and answers per tenant (unknown tenants have no subscription).
type fakeBilling struct {
	contracts.Billing
	mu   sync.Mutex
	subs map[uuid.UUID]contracts.SubscriptionSummary
}

func (f *fakeBilling) Subscription(_ context.Context, tenantID uuid.UUID) (contracts.SubscriptionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.subs[tenantID]; ok {
		return s, nil
	}
	return contracts.SubscriptionSummary{Plan: "growth", Status: contracts.SubscriptionNone}, nil
}

func (f *fakeBilling) Entitlements(_ context.Context, tenantID uuid.UUID) (contracts.Entitlements, error) {
	s, _ := f.Subscription(context.Background(), tenantID)
	return contracts.Entitlements{Plan: s.Plan, Status: s.Status, Modules: []string{"books", "sales"}, Limits: map[string]int64{"seats": 5}}, nil
}

// statsBilling adds the optional platform-wide statistics.
type statsBilling struct{ *fakeBilling }

func (statsBilling) Stats(context.Context) (map[string]int, map[string]int64, error) {
	return map[string]int{"active": 7, "past_due": 1}, map[string]int64{"BDT": 999}, nil
}

func sub(status, cur string, amount int64, interval string) contracts.SubscriptionSummary {
	return contracts.SubscriptionSummary{Plan: "growth", Status: status, Rail: "bkash", Collection: contracts.CollectionOwletlyManaged, Currency: cur,
		Amount: money.New(amount, cur), Interval: interval, LegalIssuer: "Lumetrix · Owletly team"}
}

// GET /ops/v1/tenants/{tid}/billing reads contracts.Billing (503 without it); the overview counts subscriptions and
// MRR per currency through the port (yearly prices / 12, trials and suspended workspaces bring no MRR).
func TestOpsTenantBillingAndOverview(t *testing.T) {
	h := newHarness(t)
	tid := h.Tenant
	rec := h.do(t, "GET", "/ops/v1/tenants/"+tid.String()+"/billing", h.admin, nil, 503)
	if p := asProblem(t, rec); p.Code != "billing_unavailable" {
		t.Fatalf("without billing: %+v", p)
	}
	ov := decode[ops.Overview](t, h.do(t, "GET", "/ops/v1/overview?fresh=true", h.admin, nil, 200))
	if ov.Billing != nil {
		t.Fatalf("overview billing without the module: %+v", ov.Billing)
	}

	b := &fakeBilling{subs: map[uuid.UUID]contracts.SubscriptionSummary{}}
	ports.Replace[contracts.Billing](h.Deps.Ports, b)
	t2, t3, t4 := testkit.NewTenant(t, h.DB), testkit.NewTenant(t, h.DB), testkit.NewTenant(t, h.DB)
	b.subs[tid] = sub(contracts.SubscriptionActive, "BDT", 499000, contracts.BillingMonthly)
	b.subs[t2] = sub(contracts.SubscriptionPastDue, "BDT", 149000, contracts.BillingMonthly)
	b.subs[t3] = sub(contracts.SubscriptionActive, "USD", 46800, contracts.BillingYearly)
	b.subs[t4] = sub(contracts.SubscriptionSuspended, "BDT", 499000, contracts.BillingMonthly)

	got := decode[ops.TenantBilling](t, h.do(t, "GET", "/ops/v1/tenants/"+tid.String()+"/billing", h.admin, nil, 200))
	if got.TenantID != tid || got.Subscription.Status != "active" || got.Subscription.LegalIssuer == "" || !got.InGoodStanding ||
		len(got.Entitlements.Modules) != 2 || got.Entitlements.Limits["seats"] != 5 {
		t.Fatalf("tenant billing = %+v", got)
	}
	if got := decode[ops.TenantBilling](t, h.do(t, "GET", "/ops/v1/tenants/"+t2.String()+"/billing", h.admin, nil, 200)); got.InGoodStanding {
		t.Fatalf("past_due in good standing: %+v", got)
	}
	h.do(t, "GET", "/ops/v1/tenants/"+ids.New().String()+"/billing", h.admin, nil, 404)

	ov = decode[ops.Overview](t, h.do(t, "GET", "/ops/v1/overview?fresh=true", h.admin, nil, 200))
	if ov.Billing == nil || ov.Billing.Source != "per_tenant" || !ov.Billing.Complete {
		t.Fatalf("overview billing = %+v", ov.Billing)
	}
	if s := ov.Billing.Subscriptions; s["active"] != 2 || s["past_due"] != 1 || s["suspended"] != 1 {
		t.Fatalf("subscriptions = %v", s)
	}
	if m := ov.Billing.MRRMinor; m["BDT"] != 499000+149000 || m["USD"] != 3900 || len(m) != 2 {
		t.Fatalf("mrr = %v", m)
	}
	// a billing port with platform statistics is used as is
	ports.Replace[contracts.Billing](h.Deps.Ports, statsBilling{b})
	ov = decode[ops.Overview](t, h.do(t, "GET", "/ops/v1/overview?fresh=true", h.admin, nil, 200))
	if ov.Billing == nil || ov.Billing.Source != "port_stats" || ov.Billing.Subscriptions["active"] != 7 || ov.Billing.MRRMinor["BDT"] != 999 {
		t.Fatalf("overview from stats = %+v", ov.Billing)
	}
}

// payModule is a manifest-only stand-in for the payments module: payment integrations and merchant credentials.
type payModule struct{}

func (payModule) Manifest() module.Manifest {
	secret := map[string]any{"type": "string", "maxLength": 200, "writeOnly": true, "format": "password"}
	return module.Manifest{ID: "payments", Product: "platform", Name: "online payments", Tagline: "test", Color: "#1C1917", Version: "0.1.0",
		Tier: module.TierCore, Integrations: []string{"payment.bkash", "payment.stripe"},
		Settings: module.SettingsSpec{Schema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"credentials": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"bkash": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"app_key": secret, "app_secret": secret}},
			}},
		}}, Defaults: map[string]any{"credentials": map[string]any{}}}}
}
func (payModule) Migrations() fs.FS                        { return nil }
func (payModule) Init(context.Context, *module.Deps) error { return nil }

type fakeProviders struct {
	contracts.Payments
}

func (fakeProviders) ListProviders(context.Context, uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	return []contracts.PaymentProviderStatus{
		{Name: "bkash", Available: true, Enabled: true, Ready: true, Default: true, Mode: contracts.PaymentModeSimulator, Methods: []string{"bkash"}},
		{Name: "stripe", Available: false, Mode: contracts.PaymentModeSimulator, Methods: []string{"card"}, Reason: contracts.PaymentReasonNotInPack},
	}, nil
}

// GET /ops/v1/integrations shows each payment provider of a tenant (pack availability, enablement, readiness, mode)
// with the masked presence of the merchant's credentials; the global view has the per-tenant state.
func TestOpsIntegrationsShowPaymentProviders(t *testing.T) {
	env := testkit.New(t, &fakeIdentity{}, ops.New(), payModule{})
	tok, _, err := env.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: ids.New(), PlatformAdmin: true, Name: "ops@owletly.local"})
	if err != nil {
		t.Fatal(err)
	}
	tid := env.Tenant
	if _, err := env.Deps.Settings.Set(context.Background(), &tid, "payments",
		map[string]any{"credentials": map[string]any{"bkash": map[string]any{"app_key": "bk_app_key_SECRET_9876"}}}, "test"); err != nil {
		t.Fatal(err)
	}
	// without the payments port: no provider block
	v := testkit.JSON[ops.IntegrationsView](t, env.Do(t, "GET", "/ops/v1/integrations?tenant_id="+tid.String(), tok, nil))
	if v.PaymentProviders != nil {
		t.Fatalf("providers without payments: %+v", v.PaymentProviders)
	}
	ports.Replace[contracts.Payments](env.Deps.Ports, fakeProviders{})
	rec := env.Do(t, "GET", "/ops/v1/integrations?tenant_id="+tid.String(), tok, nil)
	testkit.Status(t, rec, 200)
	if strings.Contains(rec.Body.String(), "bk_app_key_SECRET_9876") {
		t.Fatal("a credential value leaked into /ops/v1/integrations")
	}
	v = testkit.JSON[ops.IntegrationsView](t, rec)
	if len(v.PaymentProviders) != 2 {
		t.Fatalf("providers = %+v", v.PaymentProviders)
	}
	bk, st := v.PaymentProviders[0], v.PaymentProviders[1]
	if bk.Name != "bkash" || !bk.Available || !bk.Enabled || !bk.Ready || bk.Mode != "simulator" || !bk.CredentialsConfigured || len(bk.Credentials) == 0 {
		t.Fatalf("bkash = %+v", bk)
	}
	for _, c := range bk.Credentials {
		if c.Configured && !strings.Contains(c.Masked, "•") {
			t.Fatalf("credential not masked: %+v", c)
		}
	}
	if st.Name != "stripe" || st.Available || st.Reason != contracts.PaymentReasonNotInPack || st.CredentialsConfigured {
		t.Fatalf("stripe = %+v", st)
	}
	// global view: the per-tenant state
	g := testkit.JSON[ops.IntegrationsView](t, env.Do(t, "GET", "/ops/v1/integrations", tok, nil))
	found := false
	for _, row := range g.Tenants {
		if row.TenantID == tid {
			found = true
			if row.Payments["bkash"] != "ready (simulator)" || row.Payments["stripe"] != contracts.PaymentReasonNotInPack {
				t.Fatalf("tenant payments = %v", row.Payments)
			}
		}
	}
	if !found {
		t.Fatal("tenant missing from the global integrations view")
	}
}

// fakeOverrides adds the optional contracts.PaymentProviderOverrides extension: bKash withheld by an operator.
type fakeOverrides struct{ fakeProviders }

func (fakeOverrides) ListProviders(context.Context, uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	return []contracts.PaymentProviderStatus{{Name: "bkash", Mode: contracts.PaymentModeSimulator, Methods: []string{"bkash"},
		Reason: contracts.PaymentReasonOperatorOverride}}, nil
}

func (fakeOverrides) ProviderOverride(context.Context, uuid.UUID) (contracts.PaymentProviderOverride, error) {
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	return contracts.PaymentProviderOverride{Allowed: []string{"bkash"}, Active: true, Providers: []string{}, Withheld: []string{"bkash"},
		Reason: "bKash account under review", SetBy: "user:op (Ops)", SetAt: &at}, nil
}

// BUG-0481: the ops tenant page shows the operator's override of the tenant's payment providers (with its reason, who
// and when, and what an override may keep), when payments offers the extension; never without it.
func TestOpsIntegrationsShowThePaymentProviderOverride(t *testing.T) {
	env := testkit.New(t, &fakeIdentity{}, ops.New(), payModule{})
	tok, _, err := env.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: ids.New(), PlatformAdmin: true, Name: "ops@owletly.local"})
	if err != nil {
		t.Fatal(err)
	}
	tid := env.Tenant
	ports.Replace[contracts.Payments](env.Deps.Ports, fakeProviders{})
	if v := testkit.JSON[ops.IntegrationsView](t, env.Do(t, "GET", "/ops/v1/integrations?tenant_id="+tid.String(), tok, nil)); v.PaymentProviderOverride != nil {
		t.Fatalf("an override without the extension: %+v", v.PaymentProviderOverride)
	}
	ports.Replace[contracts.Payments](env.Deps.Ports, fakeOverrides{})
	rec := env.Do(t, "GET", "/ops/v1/integrations?tenant_id="+tid.String(), tok, nil)
	testkit.Status(t, rec, 200)
	v := testkit.JSON[ops.IntegrationsView](t, rec)
	ov := v.PaymentProviderOverride
	if ov == nil || !ov.Active || ov.Reason != "bKash account under review" || len(ov.Withheld) != 1 || ov.Withheld[0] != "bkash" ||
		len(ov.Allowed) != 1 || ov.SetAt == nil || ov.SetBy == "" {
		t.Fatalf("override = %+v", ov)
	}
	if len(v.PaymentProviders) != 1 || v.PaymentProviders[0].Reason != contracts.PaymentReasonOperatorOverride {
		t.Fatalf("providers = %+v", v.PaymentProviders)
	}
	// the global matrix names the reason per tenant
	g := testkit.JSON[ops.IntegrationsView](t, env.Do(t, "GET", "/ops/v1/integrations", tok, nil))
	for _, row := range g.Tenants {
		if row.TenantID == tid && row.Payments["bkash"] != contracts.PaymentReasonOperatorOverride {
			t.Fatalf("tenant payments = %v", row.Payments)
		}
	}
	if g.PaymentProviderOverride != nil {
		t.Fatal("the global view carries no tenant's override")
	}
}

// billingPayModule declares the payment integrations with the Owletly team's platform credentials (like billing).
type billingPayModule struct{}

func (billingPayModule) Manifest() module.Manifest {
	secret := map[string]any{"type": "string", "maxLength": 200, "writeOnly": true, "format": "password"}
	return module.Manifest{ID: "billing", Product: "platform", Name: "billing", Tagline: "test", Color: "#1C1917", Version: "0.1.0",
		Tier: module.TierPlatform, Integrations: []string{"payment.bkash", "payment.stripe"},
		Settings: module.SettingsSpec{Schema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"credentials": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"bkash": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"app_key": secret, "app_secret": secret, "username": secret}},
			}},
			"stripe": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"webhook_secret": secret}},
		}}, Defaults: map[string]any{"credentials": map[string]any{}, "stripe": map[string]any{}}}}
}
func (billingPayModule) Migrations() fs.FS                        { return nil }
func (billingPayModule) Init(context.Context, *module.Deps) error { return nil }

// E2E (TestPaymentsOps): a merchant's payment providers in /ops/v1/integrations listed billing's platform
// credentials too (the team's bKash merchant account) — every bKash path twice, and "configured" as soon as the
// TEAM's account was set even though the merchant had stored nothing. Only the payments module's credentials count.
func TestOpsPaymentProvidersShowOnlyTheMerchantsCredentials(t *testing.T) {
	env := testkit.New(t, &fakeIdentity{}, ops.New(), payModule{}, billingPayModule{})
	ports.Replace[contracts.Payments](env.Deps.Ports, fakeProviders{})
	tok, _, err := env.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: ids.New(), PlatformAdmin: true, Name: "ops@owletly.local"})
	if err != nil {
		t.Fatal(err)
	}
	// the team's platform bKash account (billing, global layer) is configured; the merchant stored nothing
	if _, err := env.Deps.Settings.Set(context.Background(), nil, "billing",
		map[string]any{"credentials": map[string]any{"bkash": map[string]any{"app_key": "team_app_key_SECRET_1234"}}}, "test"); err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "GET", "/ops/v1/integrations?tenant_id="+env.Tenant.String(), tok, nil)
	testkit.Status(t, rec, 200)
	if strings.Contains(rec.Body.String(), "team_app_key_SECRET_1234") {
		t.Fatal("a credential value leaked into /ops/v1/integrations")
	}
	v := testkit.JSON[ops.IntegrationsView](t, rec)
	bk := v.PaymentProviders[0]
	if bk.Name != "bkash" || bk.CredentialsConfigured {
		t.Fatalf("the merchant's bKash shows the team's platform account as configured: %+v", bk)
	}
	seen := map[string]bool{}
	for _, c := range bk.Credentials {
		if seen[c.Path] || c.Path == "credentials.bkash.username" {
			t.Fatalf("billing's credential (or a duplicate) in the merchant's provider view: %+v", bk.Credentials)
		}
		seen[c.Path] = true
	}
	if !seen["credentials.bkash.app_key"] || !seen["credentials.bkash.app_secret"] {
		t.Fatalf("the merchant's own credential paths are missing: %+v", bk.Credentials)
	}
	for _, c := range v.PaymentProviders[1].Credentials {
		if c.Path == "stripe.webhook_secret" {
			t.Fatalf("billing's Stripe secret in the merchant's provider view: %+v", v.PaymentProviders[1].Credentials)
		}
	}
	// billing's platform credentials are still shown under billing's own integrations
	found := false
	for _, mi := range v.Modules {
		if mi.ModuleID != "billing" {
			continue
		}
		for _, p := range mi.Providers {
			if p.Name == "bkash" && p.Configured {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("billing's configured platform bKash is not listed under billing: %+v", v.Modules)
	}
}

// invoicesBilling adds billing's optional invoice list (contracts.BillingInvoices).
type invoicesBilling struct {
	*fakeBilling
	err    error
	limits []int
}

func (f *invoicesBilling) RecentInvoices(_ context.Context, tenantID uuid.UUID, limit int) ([]contracts.InvoiceSummary, bool, error) {
	f.limits = append(f.limits, limit)
	if f.err != nil {
		return nil, false, f.err
	}
	paid := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	return []contracts.InvoiceSummary{
		{ID: ids.New(), Number: "OWL-BD-2026-000042", Kind: "renewal", Plan: "growth", Rail: "bkash", Status: "open", Currency: "BDT",
			AmountMinor: 499000, AmountDueMinor: 499000, Account: "bkash", PeriodStart: paid.AddDate(0, 1, 0), PeriodEnd: paid.AddDate(0, 2, 0)},
		{ID: ids.New(), Number: "OWL-BD-2026-000007", Kind: "subscribe", Plan: "growth", Rail: "bkash", Status: "paid", Currency: "BDT",
			AmountMinor: 499000, AmountDueMinor: 499000, Account: "nagad", PaidAt: &paid, PeriodStart: paid, PeriodEnd: paid.AddDate(0, 1, 0)},
	}, true, nil
}

// BUG-0453: GET /ops/v1/tenants/{tid}/billing lists the workspace's latest invoices from billing (with the ids
// mark_invoice_paid and void_invoice take), not only what ~7 days of invoice events show. Without billing's extension,
// or when it fails, invoices is null and the rest of the view still answers.
func TestOpsTenantBillingListsInvoices(t *testing.T) {
	h := newHarness(t)
	path := "/ops/v1/tenants/" + h.Tenant.String() + "/billing"
	b := &fakeBilling{subs: map[uuid.UUID]contracts.SubscriptionSummary{h.Tenant: sub(contracts.SubscriptionPastDue, "BDT", 499000, contracts.BillingMonthly)}}

	ports.Replace[contracts.Billing](h.Deps.Ports, b)
	raw := decode[map[string]any](t, h.do(t, "GET", path, h.admin, nil, 200))
	if v, ok := raw["invoices"]; !ok || v != nil {
		t.Fatalf("without the extension invoices must be null: %v", raw)
	}

	ib := &invoicesBilling{fakeBilling: b}
	ports.Replace[contracts.Billing](h.Deps.Ports, ib)
	got := decode[ops.TenantBilling](t, h.do(t, "GET", path, h.admin, nil, 200))
	if len(got.Invoices) != 2 || got.Invoices[0].Number != "OWL-BD-2026-000042" || got.Invoices[0].Status != "open" ||
		got.Invoices[1].PaidAt == nil || got.Invoices[1].Account != "nagad" || !got.InvoicesMore || got.Subscription.Status != "past_due" {
		t.Fatalf("tenant billing = %+v", got)
	}
	if len(ib.limits) != 1 || ib.limits[0] != 25 {
		t.Fatalf("limits asked %v", ib.limits)
	}

	ib.err = errors.New("billing database down")
	got = decode[ops.TenantBilling](t, h.do(t, "GET", path, h.admin, nil, 200))
	if got.Invoices != nil || got.InvoicesMore || got.Subscription.Status != "past_due" {
		t.Fatalf("with a failing invoice read = %+v", got)
	}
}
