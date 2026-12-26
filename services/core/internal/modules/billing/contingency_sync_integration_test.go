package billing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// syncFromStripe runs the ops action billing.sync_from_stripe for a workspace: its outcome and the subscription after it.
func (h *harness) syncFromStripe(tid uuid.UUID) (string, Subscription) {
	h.t.Helper()
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionSyncFromStripe, &tid, `{}`))
	if err != nil {
		h.t.Fatal(err)
	}
	m := out.(map[string]any)
	return m["outcome"].(string), m["subscription"].(Subscription)
}

// withoutWebhooks runs fn with every payment webhook delivery lost.
func (h *harness) withoutWebhooks(fn func()) {
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return nil })
	defer h.env.Deps.Integr.SetPaymentDeliverer(h.deliver)
	fn()
}

// providerStatus is a provider subscription's status in the simulator ("" when it has none of that id).
func providerStatus(sim *payment.Simulator, id string) string {
	for _, ps := range sim.Subscriptions() {
		if ps.ID == id {
			return ps.Status
		}
	}
	return ""
}

// BUG-0572: every webhook of a card checkout is lost and the merchant never opens the return link. The ops sync action
// pulls the remembered checkout session and adopts its subscription (it used to answer nothing_to_sync, since no
// provider subscription id is stored before adoption): a Bangladesh card contingency checkout, then a plan change
// through a new card checkout of the same workspace, and a first card checkout.
func TestSyncFromStripeAdoptsAnUnadoptedContingencyCheckout(t *testing.T) {
	h := newHarness(t)
	syncNow := h.syncFromStripe

	bd := h.env.Tenant
	h.bdBusiness(bd)
	h.setFlag(&bd, FlagBDCardContingency, true)
	trialEnd := *h.view(bd).TrialEnd
	if h.summary(bd).CheckoutPending {
		t.Fatal("checkout pending before any checkout")
	}
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	// the session is remembered for the sync, never as a reusable plan checkout (no URL, no amount)
	if s := h.sub(bd); s.CheckoutSessionID == "" || s.CheckoutURL != "" || s.CheckoutAmountMinor != 0 || s.Rail != countrypack.RailBkash {
		t.Fatalf("contingency checkout %+v", s)
	}
	// BUG-0991: the summary ops reads (GET /ops/v1/tenants/{id}/billing) says a card checkout waits to be adopted, so the
	// tenant panel offers "Sync from Stripe" although the workspace is still on its wallet rail
	if sum := h.summary(bd); !sum.CheckoutPending || sum.Rail != countrypack.RailBkash {
		t.Fatalf("summary of the open contingency checkout %+v", sum)
	}
	// not paid yet: pending, nothing adopted
	if out, s := syncNow(bd); out != resultPending || s.Rail != countrypack.RailBkash || s.ProviderSubscriptionID != "" {
		t.Fatalf("sync before payment: %s %+v", out, s)
	}
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if s := h.sub(bd); s.Rail != countrypack.RailBkash || s.ProviderSubscriptionID != "" {
		t.Fatalf("adopted without a webhook: %+v", s)
	}
	out, s := syncNow(bd)
	if out != "active" || s.Rail != countrypack.RailStripe || s.Collection != contracts.CollectionProviderManaged ||
		s.Contingency != ContingencyBDCard || s.ProviderSubscriptionID == "" || s.PlanCode != "growth" || s.Status != StatusTrialing ||
		s.TrialEnd == nil || !s.TrialEnd.Equal(trialEnd) {
		t.Fatalf("sync after the lost webhooks: %s %+v", out, s)
	}
	if h.auditCount("billing.card_contingency.adopted") != 1 {
		t.Fatal("adoption not audited")
	}
	if sum := h.summary(bd); sum.CheckoutPending || sum.Rail != countrypack.RailStripe { // BUG-0991: adopted, nothing pending
		t.Fatalf("summary after adoption %+v", sum)
	}
	// adopted: the sync now mirrors the subscription itself
	if out, again := syncNow(bd); (out != "unchanged" && out != "mirrored") || again.ProviderSubscriptionID != s.ProviderSubscriptionID ||
		again.Rail != countrypack.RailStripe {
		t.Fatalf("second sync: %s %+v", out, again)
	}

	// a plan change on the card rail is a new checkout replacing the running subscription. Unpaid, the sync mirrors the
	// stored subscription; paid with every webhook lost, the sync adopts the replacement and cancels the old one (it used
	// to mirror the old one only, so the replacement was never adopted and the card was billed for both)
	rec = h.do("POST", "/v1/billing/subscription/change-plan", h.token(bd), map[string]any{"plan_code": "scale"})
	testkit.Status(t, rec, 200)
	if out, s2 := syncNow(bd); out == "active" || s2.ProviderSubscriptionID != s.ProviderSubscriptionID || s2.PlanCode != "growth" {
		t.Fatalf("sync before the plan change is paid: %s %+v", out, s2)
	}
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if s2 := h.sub(bd); s2.ProviderSubscriptionID != s.ProviderSubscriptionID || s2.PlanCode != "growth" {
		t.Fatalf("plan change adopted without a webhook: %+v", s2)
	}
	out, changed := syncNow(bd)
	if out != "active" || changed.ProviderSubscriptionID == s.ProviderSubscriptionID || changed.PlanCode != "scale" ||
		changed.Rail != countrypack.RailStripe || changed.Contingency != ContingencyBDCard {
		t.Fatalf("sync after the plan change's lost webhooks: %s %+v", out, changed)
	}
	if st := providerStatus(h.sim(payment.NameStripe), s.ProviderSubscriptionID); st != payment.SubscriptionCanceled {
		t.Fatalf("the replaced card subscription is still %q", st)
	}
	if out, again := syncNow(bd); out == "active" || again.ProviderSubscriptionID != changed.ProviderSubscriptionID || again.PlanCode != "scale" {
		t.Fatalf("sync after the plan change: %s %+v", out, again)
	}

	// a first card checkout on the Stripe rail is recovered the same way
	au := h.tenant("AU", "AUD")
	rec = h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if h.sub(au).ProviderSubscriptionID != "" {
		t.Fatal("adopted without a webhook")
	}
	if !h.summary(au).CheckoutPending {
		t.Fatal("BUG-0991: the unadopted first card checkout is not pending")
	}
	if out, s := syncNow(au); out != "active" || s.ProviderSubscriptionID == "" || s.PlanCode != "growth" || s.Rail != countrypack.RailStripe {
		t.Fatalf("Stripe-rail sync after the lost webhooks: %s %+v", out, s)
	}
	if h.summary(au).CheckoutPending {
		t.Fatal("BUG-0991: still pending after adoption")
	}
}

// summary is the subscription summary other modules and ops read (contracts.Billing).
func (h *harness) summary(tid uuid.UUID) contracts.SubscriptionSummary {
	h.t.Helper()
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		h.t.Fatal(err)
	}
	sum, err := b.Subscription(h.ctx, tid)
	if err != nil {
		h.t.Fatal(err)
	}
	return sum
}

// BUG-0572 (review): the sync pulled the latest checkout only while no provider subscription was stored, so a workspace
// still storing an older one never had its paid checkout adopted. On the Stripe rail, with every webhook lost: a plan
// change through a new checkout (its old subscription stayed billed), and a new card plan after a cancelled one (the
// sync mirrored the cancelled one). A checkout whose subscription was adopted and has since been cancelled is never
// reported or adopted again.
func TestSyncFromStripeAdoptsTheLatestCheckoutOverAStoredSubscription(t *testing.T) {
	h := newHarness(t)
	stripeSim := h.sim(payment.NameStripe)
	au := h.tenant("AU", "AUD")
	pay := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		testkit.Status(t, rec, 200)
		h.withoutWebhooks(func() {
			h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
		})
	}
	rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove) // adopted by its webhook
	first := h.sub(au)
	if first.ProviderSubscriptionID == "" || first.CheckoutSessionID == "" || first.PlanCode != "growth" {
		t.Fatalf("first card plan %+v", first)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.ProviderSubscriptionID != first.ProviderSubscriptionID {
		t.Fatalf("sync of an adopted checkout: %s %+v", out, s)
	}

	// a plan change through a new checkout, paid with every webhook lost
	pay(h.do("POST", "/v1/billing/subscription/change-plan", h.token(au), map[string]any{"plan_code": "scale"}))
	if s := h.sub(au); s.ProviderSubscriptionID != first.ProviderSubscriptionID || s.PlanCode != "growth" {
		t.Fatalf("plan change adopted without a webhook: %+v", s)
	}
	out, changed := h.syncFromStripe(au)
	if out != "active" || changed.ProviderSubscriptionID == first.ProviderSubscriptionID || changed.PlanCode != "scale" ||
		changed.AmountMinor != 17_900 {
		t.Fatalf("sync after the plan change's lost webhooks: %s %+v", out, changed)
	}
	if st := providerStatus(stripeSim, first.ProviderSubscriptionID); st != payment.SubscriptionCanceled {
		t.Fatalf("the replaced subscription is still %q", st)
	}

	// cancelled at the period end: the remembered checkout's subscription is the stored, cancelled one
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", h.token(au), nil), 200)
	if _, err := stripeSim.Renew(h.ctx, changed.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	ended := h.sub(au)
	if ended.Status != StatusCancelled || ended.ProviderSubscriptionID != changed.ProviderSubscriptionID || ended.CheckoutSessionID == "" {
		t.Fatalf("after the cancellation %+v", ended)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.Status != StatusCancelled || s.ProviderSubscriptionID != changed.ProviderSubscriptionID {
		t.Fatalf("sync of a cancelled card plan: %s %+v", out, s)
	}

	// a new card plan after the cancelled one, paid with every webhook lost
	pay(h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	if s := h.sub(au); s.Status != StatusCancelled || s.ProviderSubscriptionID != changed.ProviderSubscriptionID {
		t.Fatalf("new card plan adopted without a webhook: %+v", s)
	}
	out, again := h.syncFromStripe(au)
	if out != "active" || again.ProviderSubscriptionID == changed.ProviderSubscriptionID || again.PlanCode != "growth" ||
		again.Status != StatusActive || h.tenantRow(au).Plan != "growth" {
		t.Fatalf("sync after the new plan's lost webhooks: %s %+v", out, again)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.ProviderSubscriptionID != again.ProviderSubscriptionID {
		t.Fatalf("second sync: %s %+v", out, s)
	}
}

// The real Stripe adapter against a fake Stripe: the contingency checkout is a subscription Checkout Session on the
// TEAM's account (no Stripe-Account header), in USD, collecting the billing address, marked as the contingency, with
// the 0 % export tax rate; card data never appears in a request.
func TestCardContingencyStripeRequestShapes(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	fs := newFakeStripe(t)
	bd := h.env.Tenant
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		if name != payment.NameStripe {
			return hub(name, creds)
		}
		f, _ := payment.Lookup(payment.NameStripe)
		return f(ikit.Config{Name: name, Credentials: creds, Clock: h.env.Clock, HTTP: fs.srv.Client()})
	}
	h.setSettings(map[string]any{"stripe": map[string]any{"secret_key": "sk_test_billing", "webhook_secret": whsec, "base_url": fs.srv.URL}})
	h.bdBusiness(bd)
	h.setFlag(&bd, FlagBDCardContingency, true)
	testkit.Status(t, h.cardCheckout(bd, "growth"), 200)
	cust, ok := fs.find("POST", "/v1/customers")
	if !ok || cust.Account != "" || cust.Form.Get("metadata[owletly_contingency]") != ContingencyBDCard || cust.Form.Get("metadata[owletly_country]") != "BD" {
		t.Fatalf("customer %+v", cust)
	}
	cs, ok := fs.find("POST", "/v1/checkout/sessions")
	f := cs.Form
	if !ok || cs.Account != "" || f.Get("mode") != "subscription" || f.Get("line_items[0][price_data][currency]") != "usd" ||
		f.Get("line_items[0][price_data][unit_amount]") != "3900" || f.Get("billing_address_collection") != "required" ||
		f.Get("metadata[owletly_contingency]") != ContingencyBDCard || f.Get("subscription_data[metadata][owletly_contingency]") != ContingencyBDCard ||
		f.Get("subscription_data[metadata][owletly_country]") != "BD" || f.Get("subscription_data[trial_period_days]") != "14" ||
		f.Get("line_items[0][tax_rates][0]") == "" || cs.Auth != "Bearer sk_test_billing" {
		t.Fatalf("checkout session %+v", cs)
	}
	for k := range f {
		if strings.Contains(strings.ToLower(k), "card") {
			t.Fatalf("card data in a Stripe request: %s", k)
		}
	}
	tr, ok := fs.find("POST", "/v1/tax_rates")
	if !ok || tr.Form.Get("percentage") != "0" || tr.Form.Get("country") != "AU" || tr.Form.Get("metadata[owletly_tax_key]") != "AU_GST:GST_EXPORT:0:exclusive" {
		t.Fatalf("export tax rate %+v", tr)
	}
}
