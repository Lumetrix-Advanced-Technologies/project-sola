package billing

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0567: a card renewal the issuer wants authenticated (3-D Secure) — Stripe's invoice.payment_action_required —
// is marked on the invoice and its confirmation page reaches the owner: invoice data, banner, pay, notice, reminders.

func (h *harness) notices(tid uuid.UUID, kind string) []Notification {
	h.t.Helper()
	rec := h.do("GET", "/v1/billing/notifications?all=true", h.token(tid), nil)
	testkit.Status(h.t, rec, 200)
	out := testkit.JSON[struct {
		Data []Notification `json:"data"`
	}](h.t, rec)
	var match []Notification
	for _, n := range out.Data {
		if kind == "" || n.Kind == kind {
			match = append(match, n)
		}
	}
	return match
}

func TestRenewalNeedingAuthenticationThroughTheSimulator(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	owner := h.token(au)
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(au)
	stripeSim := h.sim(payment.NameStripe)
	if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}

	// the next renewal needs the cardholder's confirmation
	if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewActionRequired); err != nil {
		t.Fatal(err)
	}
	failedAt := h.env.Clock.Now()
	if s := h.sub(au); s.Status != StatusPastDue || s.PastDueSince == nil {
		t.Fatalf("after the renewal %+v", s)
	}
	v := h.view(au)
	inv := v.OpenInvoice
	if inv == nil || !inv.ActionRequired || inv.ActionRequiredAt == nil || !strings.Contains(inv.ActionURL, payment.SimPagePath) ||
		inv.Kind != KindProvider || inv.Status != InvoiceOpen || inv.PayURL != "" {
		t.Fatalf("open invoice %+v", inv)
	}
	link := inv.ActionURL
	if b := v.Banner; b.State != BannerPastDue || b.ActionURL != link || b.PayURL != link || !strings.Contains(b.Message, "confirm the card payment") ||
		!strings.Contains(b.Message, inv.Number) {
		t.Fatalf("banner %+v", b)
	}
	// the invoice list and detail carry it too
	rec = h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), owner, nil)
	testkit.Status(t, rec, 200)
	if d := testkit.JSON[Invoice](t, rec); !d.ActionRequired || d.ActionURL != link {
		t.Fatalf("detail %+v", d)
	}
	// paying it from the console goes to the confirmation page, not the card portal
	rec = h.do("POST", "/v1/billing/invoices/"+inv.ID.String()+"/pay", owner, nil)
	if r := testkit.JSON[PayResult](t, rec); rec.Code != 200 || r.NextAction.Type != NextRedirect || r.NextAction.URL != link {
		t.Fatalf("pay %d %+v", rec.Code, r)
	}
	// one notice with the link (not "update your card"), the payment_failed notice says the same, a dunning record
	if n := h.notices(au, "payment_action_required"); len(n) != 1 || !strings.Contains(n[0].Body, link) || n[0].InvoiceID == nil ||
		*n[0].InvoiceID != inv.ID || !strings.Contains(n[0].Body, "not a declined card") {
		t.Fatalf("action notice %+v", n)
	}
	if n := h.notices(au, "payment_failed"); len(n) != 1 || n[0].Title != "Confirm your card payment" || strings.Contains(n[0].Body, "Update your card") {
		t.Fatalf("payment_failed notice %+v", n)
	}
	kinds := map[string]int{}
	for _, d := range h.dunning(au) {
		kinds[d.Kind]++
	}
	if kinds[DunActionRequired] != 1 || kinds[DunPaymentFailed] != 1 {
		t.Fatalf("dunning %v", kinds)
	}

	// the reminders carry the link
	h.env.Clock.Set(failedAt.Add(3*24*time.Hour + time.Minute))
	h.runDunning()
	rem := h.notices(au, "dunning_reminder")
	if len(rem) == 0 {
		t.Fatal("no reminder")
	}
	for _, r := range rem {
		if !strings.Contains(r.Body, link) || strings.Contains(r.Body, "bKash") || !strings.Contains(r.Body, inv.Number) {
			t.Fatalf("reminder %+v", r)
		}
	}

	// the owner confirms on the (TEST) page: invoice.paid mirrors it — paid, link gone, workspace active
	h.complete(payment.NameStripe, link, payment.OutcomeApprove)
	paid, err := h.s.readInvoice(h.ctx, au, inv.ID)
	if err != nil || paid.Status != InvoicePaid || paid.ActionRequiredAt != nil || paid.ActionURL != "" {
		t.Fatalf("after confirmation %+v %v", paid, err)
	}
	if s := h.sub(au); s.Status != StatusActive || s.PastDueSince != nil {
		t.Fatalf("subscription %+v", s)
	}
	if v := h.view(au); v.OpenInvoice != nil || v.Banner.ActionURL != "" {
		t.Fatalf("view after confirmation %+v %+v", v.OpenInvoice, v.Banner)
	}
}

// The real Stripe adapter against the fake: the event is verified, the invoice is pulled (its link, not the event's,
// is used), replays are duplicates, and a link the pull no longer confirms is never shown.
func TestStripeActionRequiredIsPulledBeforeTheLinkIsShown(t *testing.T) {
	h := newHarness(t)
	fs := newFakeStripe(t)
	au := h.tenant("AU", "AUD")
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		if name != payment.NameStripe {
			return hub(name, creds)
		}
		f, _ := payment.Lookup(payment.NameStripe)
		return f(ikit.Config{Name: name, Credentials: creds, Clock: h.env.Clock, HTTP: fs.srv.Client()})
	}
	h.setSettings(map[string]any{"stripe": map[string]any{"secret_key": "sk_test_billing", "webhook_secret": whsec, "base_url": fs.srv.URL}})
	now := h.env.Clock.Now()
	periodEnd := now.AddDate(0, 1, 0)
	meta := map[string]any{"owletly_tenant": au.String(), "owletly_owner": "billing", "owletly_purpose": "subscription", "owletly_plan": "growth"}
	fs.sub = map[string]any{"id": "sub_TEST1", "object": "subscription", "customer": "cus_TEST1", "status": "active",
		"current_period_start": now.Unix(), "current_period_end": periodEnd.Unix(), "cancel_at_period_end": false,
		"metadata": meta, "items": map[string]any{"data": []any{map[string]any{"price": map[string]any{"id": "price_1",
			"unit_amount": 5900, "currency": "aud", "recurring": map[string]any{"interval": "month", "interval_count": 1}}}}}}
	owner := h.token(au)
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"}), 200)
	ev := stripeEvent("evt_sub_created", "customer.subscription.created", now, fs.sub, nil)
	testkit.Status(t, h.postStripe(ev, payment.SignTimestamped(whsec, now, ev)), 200)

	const hosted = "https://invoice.stripe.com/i/acct_lumetrix/test_YWN0aW9u"
	invObj := map[string]any{"id": "in_ACT1", "object": "invoice", "customer": "cus_TEST1", "subscription": "sub_TEST1",
		"status": "open", "amount_due": 5900, "amount_paid": 0, "currency": "aud", "billing_reason": "subscription_cycle",
		"hosted_invoice_url": "https://evil.example/phish", // the event's copy is never used: the pulled invoice is
		"payment_intent":     "pi_ACT1", "subscription_details": map[string]any{"metadata": meta},
		"lines": map[string]any{"data": []any{map[string]any{"period": map[string]any{"start": now.Unix(), "end": periodEnd.Unix()}}}}}
	pulled := map[string]any{}
	for k, v := range invObj {
		pulled[k] = v
	}
	pulled["hosted_invoice_url"] = hosted
	pulled["payment_intent"] = map[string]any{"id": "pi_ACT1", "object": "payment_intent", "status": "requires_action"}
	fs.mu.Lock()
	fs.invoices = map[string]map[string]any{"in_ACT1": pulled}
	fs.mu.Unlock()

	body := stripeEvent("evt_inv_action", "invoice.payment_action_required", now, invObj, nil)
	// unsigned / forged bodies change nothing
	if rec := h.postStripe(body, payment.SignTimestamped("whsec_attacker", now, body)); rec.Code != 401 {
		t.Fatalf("forged %d", rec.Code)
	}
	if len(h.invoices(au)) != 0 {
		t.Fatal("a forged event mirrored an invoice")
	}
	rec := h.postStripe(body, payment.SignTimestamped(whsec, now, body))
	if out := testkit.JSON[map[string]any](t, rec)["outcome"]; rec.Code != 200 || out != DunActionRequired {
		t.Fatalf("action required %d %v", rec.Code, out)
	}
	if r, ok := fs.find("GET", "/v1/invoices/in_ACT1"); !ok || r.Form.Get("expand[]") != "payment_intent" || r.Account != "" || r.Auth != "Bearer sk_test_billing" {
		t.Fatalf("invoice pull %+v %v", r, ok)
	}
	invs := h.invoices(au)
	if len(invs) != 1 || invs[0].ProviderInvoiceID != "in_ACT1" || invs[0].Kind != KindProvider || invs[0].ActionURL != hosted ||
		invs[0].ActionRequiredAt == nil || invs[0].Status != InvoiceOpen {
		t.Fatalf("mirrored %+v", invs)
	}
	if n := h.notices(au, "payment_action_required"); len(n) != 1 || !strings.Contains(n[0].Body, hosted) || strings.Contains(n[0].Body, "evil") {
		t.Fatalf("notice %+v", n)
	}
	if h.auditCount("billing.invoice.action_required") != 1 {
		t.Fatal("not audited")
	}
	// a replay is a duplicate
	rec = h.postStripe(body, payment.SignTimestamped(whsec, now, body))
	if out := testkit.JSON[map[string]any](t, rec)["outcome"]; out != outcomeDuplicate {
		t.Fatalf("replay %v", out)
	}
	// payment_failed arrives too: dunning starts, its notice tells the owner to confirm (with the link)
	failed := stripeEvent("evt_inv_failed", "invoice.payment_failed", now, invObj, nil)
	testkit.Status(t, h.postStripe(failed, payment.SignTimestamped(whsec, now, failed)), 200)
	if s := h.sub(au); s.Status != StatusPastDue {
		t.Fatalf("after failure %+v", s)
	}
	if n := h.notices(au, "payment_failed"); len(n) != 1 || !strings.Contains(n[0].Body, hosted) {
		t.Fatalf("payment_failed notice %+v", n)
	}
	rec = h.do("POST", "/v1/billing/invoices/"+invs[0].ID.String()+"/pay", owner, nil)
	if r := testkit.JSON[PayResult](t, rec); r.NextAction.URL != hosted || !r.Invoice.ActionRequired {
		t.Fatalf("pay %+v", r)
	}

	// the owner already confirmed when the next request arrives: the pull says so, nothing is shown again
	pulled["payment_intent"] = map[string]any{"id": "pi_ACT1", "object": "payment_intent", "status": "processing"}
	again := stripeEvent("evt_inv_action_2", "invoice.payment_action_required", now, invObj, nil)
	rec = h.postStripe(again, payment.SignTimestamped(whsec, now, again))
	if out := testkit.JSON[map[string]any](t, rec)["outcome"]; out != "not_waiting" {
		t.Fatalf("confirmed meanwhile %v", out)
	}
	// paid: the link disappears with the debt
	invObj["status"], invObj["amount_paid"] = "paid", 5900
	paid := stripeEvent("evt_inv_paid", "invoice.paid", now, invObj, nil)
	testkit.Status(t, h.postStripe(paid, payment.SignTimestamped(whsec, now, paid)), 200)
	if inv, _ := h.s.readInvoice(h.ctx, au, invs[0].ID); inv.Status != InvoicePaid || inv.ActionURL != "" || inv.ActionRequiredAt != nil {
		t.Fatalf("paid %+v", inv)
	}
	// another customer's invoice (per the pull) is never trusted
	other := map[string]any{}
	for k, v := range invObj {
		other[k] = v
	}
	other["id"], other["status"] = "in_OTHER", "open"
	op := map[string]any{}
	for k, v := range other {
		op[k] = v
	}
	op["customer"], op["hosted_invoice_url"] = "cus_SOMEONE_ELSE", hosted
	op["payment_intent"] = map[string]any{"id": "pi_X", "status": "requires_action"}
	fs.mu.Lock()
	fs.invoices["in_OTHER"] = op
	fs.mu.Unlock()
	ob := stripeEvent("evt_inv_other", "invoice.payment_action_required", now, other, nil)
	rec = h.postStripe(ob, payment.SignTimestamped(whsec, now, ob))
	if out := testkit.JSON[map[string]any](t, rec)["outcome"]; rec.Code != 200 || out != resultIgnored || len(h.invoices(au)) != 1 {
		t.Fatalf("other customer %d %v", rec.Code, out)
	}
}
