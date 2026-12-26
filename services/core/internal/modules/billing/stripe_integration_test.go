package billing

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestStripeRailThroughTheSimulator(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	owner := h.token(au)
	trialEnd := *h.view(au).TrialEnd

	// a trialing workspace buys growth: Stripe-hosted subscription checkout keeping the rest of the Owletly trial
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"})
	res := testkit.StatusJSON[CheckoutResult](t, rec, 200)
	if res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) || res.Invoice != nil {
		t.Fatalf("checkout %+v", res)
	}
	sub := h.sub(au)
	if sub.ProviderCustomerID == "" || sub.CheckoutRef == "" || sub.ProviderSubscriptionID != "" {
		t.Fatalf("before completion %+v", sub)
	}
	ss := h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != 14 || !strings.Contains(ss.RedirectURL, "session_id=") {
		t.Fatalf("session %+v", ss)
	}
	sub = h.sub(au)
	if sub.Status != StatusTrialing || sub.ProviderSubscriptionID == "" || sub.PlanCode != "growth" || sub.TrialEnd == nil ||
		!sub.TrialEnd.Equal(trialEnd) {
		t.Fatalf("after checkout %+v", sub)
	}
	// the return URL pulls the session and its subscription: nothing in the query is trusted
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != "active" {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	// BUG-0462: the view says the card plan exists while the trial runs, and the banner never asks to choose a plan
	if v := h.view(au); v.Status != StatusTrialing || !v.HasProviderSubscription || v.Banner.State != BannerTrial ||
		strings.Contains(v.Banner.Message, "Choose a plan") {
		t.Fatalf("trialing card subscription view %+v", v)
	}

	// the provider renews: invoice.paid is mirrored as a Owletly invoice on the international sequence
	stripeSim := h.sim(payment.NameStripe)
	if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(au); s.Status != StatusActive {
		t.Fatalf("after renewal %+v", s)
	}
	if invs := h.invoices(au); len(invs) != 1 || invs[0].Status != InvoicePaid || !strings.HasPrefix(invs[0].Number, "OWL-INT-") {
		t.Fatalf("invoices %+v", invs)
	}
	// a failed renewal: past_due now, the same grace / suspension clock as the bKash rail
	if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewFailed); err != nil {
		t.Fatal(err)
	}
	failedAt := h.env.Clock.Now()
	if s := h.sub(au); s.Status != StatusPastDue || s.PastDueSince == nil || !s.PastDueSince.Equal(failedAt) {
		t.Fatalf("after failure %+v", s)
	}
	if ev := h.events(au); count(ev, EventPaymentFailed) != 1 || count(ev, EventSubscriptionPastDue) != 1 {
		t.Fatalf("events %v", ev)
	}
	h.env.Clock.Set(failedAt.Add(7 * 24 * time.Hour))
	h.runDunning()
	h.env.Clock.Set(failedAt.Add(14 * 24 * time.Hour))
	h.runDunning()
	if s := h.sub(au); s.Status != StatusSuspended || h.tenantRow(au).Status != tenancy.StatusSuspended {
		t.Fatalf("provider-managed suspension %+v", s)
	}
	// the card is fixed in the portal; the provider's retry succeeds: reactivated
	if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(au); s.Status != StatusActive || h.tenantRow(au).Status != tenancy.StatusActive {
		t.Fatalf("after recovery %+v", s)
	}
	owner = h.token(au)

	// change plan: a new checkout whose trial runs to the end of the paid period; the old subscription is cancelled
	old := h.sub(au)
	rec = h.do("POST", "/v1/billing/subscription/change-plan", owner, map[string]any{"plan_code": "scale"})
	ch := testkit.StatusJSON[CheckoutResult](t, rec, 200)
	ss = h.complete(payment.NameStripe, ch.NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != remainingDays(h.env.Clock.Now(), old.CurrentPeriodEnd) {
		t.Fatalf("replacement trial %d", ss.TrialDays)
	}
	cur := h.sub(au)
	if cur.ProviderSubscriptionID == old.ProviderSubscriptionID || cur.PlanCode != "scale" || cur.AmountMinor != 17_900 {
		t.Fatalf("after change %+v", cur)
	}
	for _, ps := range stripeSim.Subscriptions() {
		if ps.ID == old.ProviderSubscriptionID && ps.Status != payment.SubscriptionCanceled {
			t.Fatalf("replaced subscription still %s", ps.Status)
		}
	}
	// the old subscription's deletion webhook does not touch the current one
	if s := h.sub(au); s.Status == StatusCancelled {
		t.Fatal("replaced subscription's deletion cancelled the workspace")
	}
	// even if cancelling the replaced subscription had failed, a late event for it never flips the workspace back
	stale := payment.Subscription{ID: old.ProviderSubscriptionID, CustomerID: old.ProviderCustomerID, Status: payment.SubscriptionActive,
		Metadata: map[string]string{payment.MetaTenant: au.String(), payment.MetaReference: old.CheckoutRef, "owletly_plan": "growth"}}
	if out, err := h.s.mirror(h.ctx, h.cfg(), au, stale, "provider"); err != nil || out != resultIgnored || h.sub(au).ProviderSubscriptionID != cur.ProviderSubscriptionID {
		t.Fatalf("stale subscription adopted: %s %v", out, err)
	}

	// portal (the TEST page's single-segment route, BUG-0492: it only leads back to the console), cancel at period end
	// (mirrored), resume in place (BUG-0440: no portal), cancel again, then the period ends → cancelled
	rec = h.do("POST", "/v1/billing/portal", owner, nil)
	u := testkit.StatusJSON[map[string]NextAction](t, rec, 200)["next_action"]
	i := strings.Index(u.URL, payment.SimPagePath)
	if i < 0 || strings.ContainsAny(u.URL[i+len(payment.SimPagePath):], "/?") {
		t.Fatalf("portal %+v", u)
	}
	ptok := u.URL[i+len(payment.SimPagePath):]
	if ss, err := stripeSim.Session(ptok); err != nil || ss.Kind != payment.SimKindPortal || ss.RedirectURL != h.cfg().ConsoleBillingURL {
		t.Fatalf("portal page %+v %v", ss, err)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	if !h.sub(au).CancelAtPeriodEnd {
		t.Fatal("cancel_at_period_end not mirrored")
	}
	rec = h.do("POST", "/v1/billing/subscription/resume", owner, nil)
	if r := testkit.StatusJSON[CheckoutResult](t, rec, 200); r.NextAction.Type != NextNone || r.Subscription.CancelAtPeriodEnd {
		t.Fatalf("resume %+v", r)
	}
	if s := h.sub(au); s.CancelAtPeriodEnd || s.Status != StatusTrialing { // the replacement trials to the paid period's end
		t.Fatalf("after resume %+v", s)
	}
	for _, ps := range stripeSim.Subscriptions() {
		if ps.ID == cur.ProviderSubscriptionID && ps.CancelAtPeriodEnd {
			t.Fatal("resume did not reach the provider")
		}
	}
	// a cancellation after a resume takes effect (its idempotency key is not the first cancellation's, which the
	// provider would replay without applying)
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	if !h.sub(au).CancelAtPeriodEnd {
		t.Fatal("second cancellation not applied")
	}
	if _, err := stripeSim.Renew(h.ctx, cur.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	if s := h.sub(au); s.Status != StatusCancelled || s.PlanCode != "free" || h.tenantRow(au).Plan != "free" {
		t.Fatalf("after cancellation %+v", s)
	}
}

// --- the real Stripe adapter against a fake Stripe ------------------------------------------------------------------

type fakeStripe struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	requests []fakeReq
	sub      map[string]any            // the subscription GET /v1/subscriptions/sub_TEST1 returns
	invoices map[string]map[string]any // GET /v1/invoices/<id> (2026-12-03: invoice.payment_action_required pulls)
	ref      string
}

type fakeReq struct {
	Method, Path, Idem, Auth, Version string
	Account                           string // Stripe-Account header (Connect); "" = the team's own account
	Form                              url.Values
}

// useFakeStripe has billing reach Stripe at fs (the live adapter on fs's server, every other provider as the hub has
// it) with the platform's test keys.
func (h *harness) useFakeStripe(fs *fakeStripe) {
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		if name != payment.NameStripe {
			return hub(name, creds)
		}
		f, _ := payment.Adapters.Lookup(payment.NameStripe)
		return f(ikit.Config{Name: name, Credentials: creds, Clock: h.env.Clock, HTTP: fs.srv.Client()})
	}
	h.setSettings(map[string]any{"stripe": map[string]any{"secret_key": "sk_test_billing", "webhook_secret": whsec, "base_url": fs.srv.URL}})
}

func newFakeStripe(t *testing.T) *fakeStripe {
	f := &fakeStripe{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeStripe) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	if r.Method == http.MethodGet {
		form = r.URL.Query()
	}
	f.mu.Lock()
	f.requests = append(f.requests, fakeReq{Method: r.Method, Path: r.URL.Path, Idem: r.Header.Get("Idempotency-Key"),
		Auth: r.Header.Get("Authorization"), Version: r.Header.Get("Stripe-Version"), Account: r.Header.Get("Stripe-Account"), Form: form})
	f.mu.Unlock()
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/customers":
		reply(map[string]any{"id": "cus_TEST1", "object": "customer", "name": form.Get("name"), "email": form.Get("email"), "created": 1764547200})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/checkout/sessions":
		f.mu.Lock()
		f.ref = form.Get("client_reference_id")
		f.mu.Unlock()
		reply(map[string]any{"id": "cs_test_1", "object": "checkout.session", "url": "https://checkout.stripe.test/c/pay/cs_test_1",
			"status": "open", "mode": "subscription", "customer": "cus_TEST1", "client_reference_id": form.Get("client_reference_id"),
			"currency": "aud", "created": 1764547200, "expires_at": 1764633600})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/checkout/sessions/cs_test_1":
		reply(map[string]any{"id": "cs_test_1", "object": "checkout.session", "status": "complete", "payment_status": "paid",
			"mode": "subscription", "customer": "cus_TEST1", "subscription": "sub_TEST1", "client_reference_id": f.ref, "currency": "aud"})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/sub_TEST1":
		f.mu.Lock()
		s := f.sub
		f.mu.Unlock()
		reply(s)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/subscriptions/sub_TEST1":
		f.mu.Lock()
		f.sub["cancel_at_period_end"] = form.Get("cancel_at_period_end") == "true"
		s := f.sub
		f.mu.Unlock()
		reply(s)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/tax_rates":
		reply(map[string]any{"id": "txr_TEST_GST10", "object": "tax_rate", "active": true, "display_name": form.Get("display_name"),
			"inclusive": form.Get("inclusive") == "true", "percentage": 10.0})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/invoices/"):
		f.mu.Lock()
		inv, ok := f.invoices[strings.TrimPrefix(r.URL.Path, "/v1/invoices/")]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(404)
			reply(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing", "message": "no such invoice"}})
			return
		}
		reply(inv)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/billing_portal/sessions":
		reply(map[string]any{"id": "bps_1", "url": "https://billing.stripe.test/p/session/bps_1"})
	default:
		w.WriteHeader(404)
		reply(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing", "message": "no such " + r.URL.Path}})
	}
}

func (f *fakeStripe) find(method, path string) (fakeReq, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r.Method == method && r.Path == path {
			return r, true
		}
	}
	return fakeReq{}, false
}

func (f *fakeStripe) all(method, path string) []fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeReq
	for _, r := range f.requests {
		if r.Method == method && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeStripe) setSub(mut func(map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mut(f.sub)
}

const whsec = "whsec_test_billing_endpoint"

// stripeEvent renders a Stripe event envelope around object.
func stripeEvent(id, typ string, created time.Time, object any, extra map[string]any) []byte {
	ev := map[string]any{"id": id, "object": "event", "type": typ, "created": created.Unix(), "livemode": false,
		"api_version": payment.StripeAPIVersion, "data": map[string]any{"object": object}}
	for k, v := range extra {
		ev[k] = v
	}
	b, _ := json.Marshal(ev)
	return b
}

func (h *harness) postStripe(body []byte, sig string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/hooks/billing/stripe", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if sig != "" {
		req.Header.Set(payment.StripeSignatureHeader, sig)
	}
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

func TestStripeAdapterMirrorsVerifiedFixtureEvents(t *testing.T) {
	h := newHarness(t)
	fs := newFakeStripe(t)
	au := h.tenant("AU", "AUD")
	h.useFakeStripe(fs)
	now := h.env.Clock.Now()
	periodEnd := now.AddDate(0, 1, 0)
	meta := func() map[string]any {
		return map[string]any{"owletly_tenant": au.String(), "owletly_owner": "billing", "owletly_purpose": "subscription", "owletly_plan": "growth"}
	}
	fs.sub = map[string]any{"id": "sub_TEST1", "object": "subscription", "customer": "cus_TEST1", "status": "active",
		"current_period_start": now.Unix(), "current_period_end": periodEnd.Unix(), "cancel_at_period_end": false,
		"metadata": meta(), "items": map[string]any{"data": []any{map[string]any{"price": map[string]any{"id": "price_1",
			"unit_amount": 5900, "currency": "aud", "recurring": map[string]any{"interval": "month", "interval_count": 1}}}}}}

	owner := h.token(au)
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"})
	res := testkit.StatusJSON[CheckoutResult](t, rec, 200)
	if res.NextAction.URL != "https://checkout.stripe.test/c/pay/cs_test_1" || res.Subscription.ProviderMode != payment.ModeTest {
		t.Fatalf("checkout %+v", res)
	}
	cust, ok := fs.find("POST", "/v1/customers")
	if !ok || cust.Auth != "Bearer sk_test_billing" || cust.Idem != fmt.Sprintf("owletly:%s:customer:%s:1", au, au) ||
		cust.Version != payment.StripeAPIVersion || cust.Form.Get("email") != "owner-au@example.test" {
		t.Fatalf("customer request %+v", cust)
	}
	cs, ok := fs.find("POST", "/v1/checkout/sessions")
	f := cs.Form
	if !ok || f.Get("mode") != "subscription" || f.Get("customer") != "cus_TEST1" || f.Get("line_items[0][price_data][currency]") != "aud" ||
		f.Get("line_items[0][price_data][unit_amount]") != "5900" || f.Get("line_items[0][price_data][recurring][interval]") != "month" ||
		f.Get("subscription_data[trial_period_days]") != "14" || f.Get("metadata[owletly_tenant]") != au.String() ||
		f.Get("subscription_data[metadata][owletly_plan]") != "growth" || !strings.Contains(f.Get("success_url"), "{CHECKOUT_SESSION_ID}") ||
		!strings.HasPrefix(cs.Idem, "owletly:"+au.String()+":subscription:chk_") {
		t.Fatalf("checkout session request %+v", cs)
	}
	for k := range f {
		if strings.Contains(strings.ToLower(k), "card") {
			t.Fatalf("card data in a Stripe request: %s", k)
		}
	}
	// GST: an AU workspace of the Lumetrix (AU) issuer → GST10, AUD prices declared GST-inclusive: one Stripe tax
	// rate (created once, then reused from billing.provider_tax_rates) on the subscription line
	tr, ok := fs.find("POST", "/v1/tax_rates")
	if !ok || tr.Form.Get("display_name") != "GST" || tr.Form.Get("percentage") != "10" || tr.Form.Get("inclusive") != "true" ||
		tr.Form.Get("country") != "AU" || tr.Form.Get("tax_type") != "gst" || tr.Form.Get("metadata[owletly_tax_key]") != "AU_GST:GST10:1000:inclusive" ||
		tr.Auth != "Bearer sk_test_billing" || !strings.HasPrefix(tr.Idem, "owletly:"+au.String()+":tax_rate:AU-GST.GST10.1000.inclusive:1") {
		t.Fatalf("tax rate request %+v", tr)
	}
	if f.Get("line_items[0][tax_rates][0]") != "txr_TEST_GST10" || f.Get("line_items[0][price_data][unit_amount]") != "5900" {
		t.Fatalf("checkout tax rates %v", f)
	}
	var cached string
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT provider_id FROM billing.provider_tax_rates WHERE provider='stripe' AND mode='test' AND key='AU_GST:GST10:1000:inclusive'`).Scan(&cached)
	})
	if cached != "txr_TEST_GST10" {
		t.Fatalf("provider tax rate not cached: %q", cached)
	}
	// a second checkout reuses the cached rate (no second POST /v1/tax_rates)
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"}), 200)
	n := 0
	for _, r := range fs.requests {
		if r.Path == "/v1/tax_rates" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("tax rate created %d times", n)
	}

	// verified subscription event → pulled and mirrored
	ev1 := stripeEvent("evt_sub_created", "customer.subscription.created", now, fs.sub, nil)
	rec = h.postStripe(ev1, payment.SignTimestamped(whsec, now, ev1))
	testkit.Status(t, rec, 200)
	sub := h.sub(au)
	if sub.Status != StatusActive || sub.ProviderSubscriptionID != "sub_TEST1" || sub.PlanCode != "growth" || sub.AmountMinor != 5900 ||
		!sub.CurrentPeriodEnd.Equal(periodEnd.Truncate(time.Second)) || h.tenantRow(au).Plan != "growth" {
		t.Fatalf("mirrored %+v", sub)
	}
	// replay of the same event: acknowledged as a duplicate
	rec = h.postStripe(ev1, payment.SignTimestamped(whsec, now, ev1))
	if out := testkit.JSON[map[string]any](t, rec)["outcome"]; rec.Code != 200 || out != outcomeDuplicate {
		t.Fatalf("replay %d %v", rec.Code, out)
	}
	// forged, tampered, unsigned and expired bodies are refused and change nothing
	fs.setSub(func(s map[string]any) { s["status"] = "canceled" })
	forged := stripeEvent("evt_forged", "customer.subscription.deleted", now, fs.sub, nil)
	for name, c := range map[string]struct {
		body []byte
		sig  string
	}{
		"wrong secret": {forged, payment.SignTimestamped("whsec_attacker", now, forged)},
		"tampered":     {[]byte(strings.Replace(string(forged), "evt_forged", "evt_forgex", 1)), payment.SignTimestamped(whsec, now, forged)},
		"unsigned":     {forged, ""},
		"expired":      {forged, payment.SignTimestamped(whsec, now.Add(-10*time.Minute), forged)},
	} {
		if rec := h.postStripe(c.body, c.sig); rec.Code != 401 {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if s := h.sub(au); s.Status != StatusActive {
		t.Fatalf("a refused webhook changed state: %+v", s)
	}
	fs.setSub(func(s map[string]any) { s["status"] = "active" })

	// a failed invoice: past_due, a payment_failed record and event, the invoice mirrored as OWL-INT open
	invObj := map[string]any{"id": "in_TEST1", "object": "invoice", "customer": "cus_TEST1", "subscription": "sub_TEST1",
		"status": "open", "amount_due": 5900, "amount_paid": 0, "currency": "aud", "billing_reason": "subscription_cycle",
		"total": 5900, "total_excluding_tax": 5364, "tax": 536,
		"total_tax_amounts":    []any{map[string]any{"amount": 536, "inclusive": true, "tax_rate": "txr_TEST_GST10", "taxable_amount": 5364}},
		"subscription_details": map[string]any{"metadata": meta()},
		"lines":                map[string]any{"data": []any{map[string]any{"period": map[string]any{"start": now.Unix(), "end": periodEnd.Unix()}}}}}
	failed := stripeEvent("evt_inv_failed", "invoice.payment_failed", now, invObj, nil)
	testkit.Status(t, h.postStripe(failed, payment.SignTimestamped(whsec, now, failed)), 200)
	if s := h.sub(au); s.Status != StatusPastDue || s.PastDueSince == nil {
		t.Fatalf("after failure %+v", s)
	}
	invs := h.invoices(au)
	if len(invs) != 1 || invs[0].ProviderInvoiceID != "in_TEST1" || invs[0].Status != InvoiceOpen || invs[0].Kind != KindProvider ||
		!strings.HasPrefix(invs[0].Number, "OWL-INT-") || invs[0].AmountMinor != 5900 || invs[0].Currency != "AUD" {
		t.Fatalf("mirrored invoice %+v", invs)
	}
	// the tax Stripe charged is mirrored from the verified invoice event (no mismatch: 59.00 incl. 10 % = 5.36)
	if it := invs[0]; it.TaxStatus != TaxProvider || it.TaxMinor != 536 || it.NetMinor != 5364 || it.Tax.Regime != "AU_GST" ||
		it.Tax.Code != "GST10" || it.Tax.Title != "Tax invoice" || len(it.Tax.ProviderTaxRateIDs) != 1 ||
		it.Tax.ProviderTaxRateIDs[0] != "txr_TEST_GST10" || slices.ContainsFunc(it.Tax.Warnings, func(w string) bool { return strings.Contains(w, "provider charged") }) {
		t.Fatalf("mirrored tax %+v %+v", it.TaxStatus, it.Tax)
	}
	// the open provider invoice is paid through Stripe's portal, not a Owletly pay link
	if invs[0].PayURL != "" {
		t.Fatal("provider invoices have no Owletly pay link")
	}
	rec = h.do("POST", "/v1/billing/invoices/"+invs[0].ID.String()+"/pay", owner, nil)
	if r := testkit.JSON[PayResult](t, rec); rec.Code != 200 || r.NextAction.URL != "https://billing.stripe.test/p/session/bps_1" {
		t.Fatalf("pay provider invoice %d %+v", rec.Code, r)
	}
	// paid: dunning ends
	invObj["status"], invObj["amount_paid"] = "paid", 5900
	paid := stripeEvent("evt_inv_paid", "invoice.paid", now, invObj, nil)
	testkit.Status(t, h.postStripe(paid, payment.SignTimestamped(whsec, now, paid)), 200)
	if s := h.sub(au); s.Status != StatusActive || s.PastDueSince != nil {
		t.Fatalf("after payment %+v", s)
	}
	if inv, _ := h.s.readInvoice(h.ctx, au, invs[0].ID); inv.Status != InvoicePaid {
		t.Fatalf("invoice %+v", inv)
	}

	// events of another customer, of a connected account (Flow B) or of another owner are not billing's
	other := map[string]any{}
	for k, v := range fs.sub {
		other[k] = v
	}
	other["customer"], other["id"], other["status"] = "cus_SOMEONE_ELSE", "sub_OTHER", "canceled"
	for name, body := range map[string][]byte{
		"other customer":    stripeEvent("evt_other_customer", "customer.subscription.deleted", now, other, nil),
		"connected account": stripeEvent("evt_connect", "customer.subscription.deleted", now, fs.sub, map[string]any{"account": "acct_merchant"}),
	} {
		rec := h.postStripe(body, payment.SignTimestamped(whsec, now, body))
		if rec.Code != 200 || h.sub(au).Status != StatusActive {
			t.Fatalf("%s: %d %s, status %s", name, rec.Code, rec.Body, h.sub(au).Status)
		}
	}

	// cancel at period end goes to Stripe (POST cancel_at_period_end=true, keyed by the row version) and is mirrored
	v := h.sub(au).Version
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	if r, ok := fs.find("POST", "/v1/subscriptions/sub_TEST1"); !ok || r.Form.Get("cancel_at_period_end") != "true" ||
		r.Idem != fmt.Sprintf("owletly:%s:subscription:sub_TEST1:%d:cancel", au, v) {
		t.Fatalf("cancel request %+v", r)
	}
	if !h.sub(au).CancelAtPeriodEnd {
		t.Fatal("cancel not mirrored")
	}
	// BUG-0440: resume clears it at Stripe in place (no portal), and a second cancellation carries a key of its own
	// (Stripe would replay the first one's stored response for 24 h without cancelling)
	rec = h.do("POST", "/v1/billing/subscription/resume", owner, nil)
	if r := testkit.StatusJSON[CheckoutResult](t, rec, 200); r.NextAction.Type != NextNone || h.sub(au).CancelAtPeriodEnd {
		t.Fatalf("resume %+v", r)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	posts := fs.all("POST", "/v1/subscriptions/sub_TEST1")
	if len(posts) != 3 || posts[1].Form.Get("cancel_at_period_end") != "false" || len(posts[1].Form) != 1 ||
		!strings.HasSuffix(posts[1].Idem, ":resume") || posts[1].Version != payment.StripeAPIVersion ||
		posts[2].Form.Get("cancel_at_period_end") != "true" || posts[2].Idem == posts[0].Idem || !strings.HasSuffix(posts[2].Idem, ":cancel") {
		t.Fatalf("cancel, resume, cancel requests %+v", posts)
	}
	if !h.sub(au).CancelAtPeriodEnd {
		t.Fatal("second cancel not mirrored")
	}
	// the subscription ends: deleted → cancelled on the free plan
	fs.setSub(func(s map[string]any) { s["status"] = "canceled" })
	del := stripeEvent("evt_sub_deleted", "customer.subscription.deleted", now, fs.sub, nil)
	testkit.Status(t, h.postStripe(del, payment.SignTimestamped(whsec, now, del)), 200)
	if s := h.sub(au); s.Status != StatusCancelled || s.PlanCode != "free" || s.AmountMinor != 0 {
		t.Fatalf("after deletion %+v", s)
	}
	ev := h.events(au)
	if count(ev, EventSubscriptionCancelled) != 1 || count(ev, EventPaymentFailed) != 1 || count(ev, EventInvoicePaid) != 1 {
		t.Fatalf("events %v", ev)
	}
	// the ops sync action pulls the same state again: no change
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionSyncFromStripe, &au, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["outcome"] != "unchanged" && m["outcome"] != "mirrored" {
		t.Fatalf("sync %+v", m)
	}
	// verified events were recorded once each (refused ones never)
	var ids []string
	_ = h.env.DB.InTenantReadTx(h.ctx, au, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT event_id FROM billing.webhook_events ORDER BY event_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			ids = append(ids, s)
		}
		return nil
	})
	if strings.Join(ids, ",") != "evt_inv_failed,evt_inv_paid,evt_other_customer,evt_sub_created,evt_sub_deleted" {
		t.Fatalf("webhook_events %v", ids)
	}
	_ = uuid.Nil
	_ = contracts.CollectionProviderManaged
}

// BUG-0440: provider idempotency keys carry the subscription row version, which must stay a valid key attempt
// (1..9999) however long the row lives.
func TestKeyVersionWraps(t *testing.T) {
	for v, want := range map[int]int{0: 1, 1: 1, 2: 2, 9999: 9999, 10000: 1, 10001: 2, 25000: 25000 - 2*9999} {
		if got := keyVersion(v); got != want {
			t.Fatalf("keyVersion(%d) = %d, want %d", v, got, want)
		}
		if _, err := payment.IdempotencyKey(uuid.New(), payment.PurposeSubscription, "sub_1", keyVersion(v), "cancel"); err != nil {
			t.Fatalf("version %d: %v", v, err)
		}
	}
}
