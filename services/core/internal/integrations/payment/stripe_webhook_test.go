package payment

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// --- webhooks ---------------------------------------------------------------------------------------------------

func stripeEvent(t *testing.T, id, typ, account string, obj any) []byte {
	t.Helper()
	ev := map[string]any{"id": id, "object": "event", "api_version": StripeAPIVersion, "type": typ, "created": stripeTestNowUTC,
		"livemode": false, "data": map[string]any{"object": obj}}
	if account != "" {
		ev["account"] = account
	}
	b, err := json.Marshal(ev)
	must.NoErr(t, err)
	return b
}

func signed(secret string, at time.Time, body []byte) WebhookInput {
	h := http.Header{}
	h.Set(StripeSignatureHeader, SignTimestamped(secret, at, body))
	return WebhookInput{Body: body, Header: h}
}

func TestStripeWebhookSignature(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredWebhookSecret: testStripeHook + ", " + testStripeHook2})
	now := e.clk.Now()
	body := stripeEvent(t, "evt_1", "payment_intent.succeeded", "", paymentIntent("pi_1", "succeeded", nil))

	ev, err := p.ParseWebhook(signed(testStripeHook, now.Add(-10*time.Second), body))
	if err != nil || !ev.Verified || ev.ID != "evt_1" || ev.Type != EventPaymentSucceeded || ev.Mode != ModeTest {
		t.Fatalf("genuine %+v %v", ev, err)
	}
	// the rotated secret verifies too
	if _, err := p.ParseWebhook(signed(testStripeHook2, now, body)); err != nil {
		t.Fatalf("rotated secret: %v", err)
	}
	// several v1 values in one header (Stripe sends one per active secret): any match verifies
	multi := signed("whsec_unknown", now, body)
	multi.Header.Set(StripeSignatureHeader, multi.Header.Get(StripeSignatureHeader)+","+strings.SplitN(SignTimestamped(testStripeHook, now, body), ",", 2)[1])
	if _, err := p.ParseWebhook(multi); err != nil {
		t.Fatalf("multiple v1: %v", err)
	}

	forgedBody := []byte(strings.Replace(string(body), `"amount":125000`, `"amount":1`, 1))
	garbage := []byte(`{this is not json`)
	cases := map[string]struct {
		in   WebhookInput
		want error
	}{
		"forged body":      {WebhookInput{Body: forgedBody, Header: signed(testStripeHook, now, body).Header}, ErrInvalidSignature},
		"forged signature": {signed("whsec_attacker", now, body), ErrInvalidSignature},
		"unsigned":         {WebhookInput{Body: body, Header: http.Header{}}, ErrInvalidSignature},
		// verify BEFORE parse: an unparseable forged body is a signature failure, not a parse error
		"garbage forged": {WebhookInput{Body: garbage, Header: signed(testStripeHook, now, body).Header}, ErrInvalidSignature},
		"expired":        {signed(testStripeHook, now.Add(-301*time.Second), body), ErrSignatureExpired},
		"future":         {signed(testStripeHook, now.Add(10*time.Minute), body), ErrSignatureExpired},
	}
	for name, c := range cases {
		if _, err := p.ParseWebhook(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// a genuine delivery replayed later than the tolerance is refused; inside the window it verifies again and
	// carries the same event id, which the owner dedupes under a unique constraint
	in := signed(testStripeHook, now, body)
	again, err := p.ParseWebhook(in)
	if err != nil || again.ID != ev.ID {
		t.Fatalf("replay inside the window: %v", err)
	}
	e.clk.Advance(DefaultTolerance + time.Second)
	if _, err := p.ParseWebhook(in); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("replayed late: %v", err)
	}
	// genuine but malformed payloads are 400s after verification
	bad := []byte(`{"id":"","type":"x"}`)
	if _, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), bad)); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("malformed verified event: %v", err)
	}
	// no webhook secret configured: refuse everything
	none := e.provider(t, map[string]string{CredWebhookSecret: " "})
	if _, err := none.ParseWebhook(signed(testStripeHook, e.clk.Now(), body)); apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("no secret: %v", err)
	}
}

func TestStripeWebhookEventMapping(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	meta := map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerPayments, MetaReference: "order-1"}
	paidSession := openSession("cs_1")
	paidSession["status"], paidSession["payment_status"], paidSession["payment_intent"], paidSession["url"] = "complete", "paid", "pi_1", nil
	failedPI := paymentIntent("pi_1", "requires_payment_method", nil)
	failedPI["last_payment_error"] = map[string]any{"code": "card_declined", "decline_code": "do_not_honor"}
	failedPI["metadata"] = meta
	succeededPI := paymentIntent("pi_1", "succeeded", nil)
	succeededPI["amount_received"], succeededPI["latest_charge"], succeededPI["metadata"] = 125000, "ch_1", meta
	refunded := charge("ch_1", "pi_1", 125000, 5000, map[string]any{"metadata": meta, "balance_transaction": "txn_1"})
	dispute := map[string]any{"id": "du_1", "object": "dispute", "amount": 125000, "currency": "usd", "charge": "ch_1", "payment_intent": "pi_1",
		"status": "needs_response", "reason": "fraudulent", "metadata": map[string]string{}}
	closed := map[string]any{}
	for k, v := range dispute {
		closed[k] = v
	}
	closed["status"] = "lost"
	invoice := map[string]any{"id": "in_1", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "paid",
		"amount_paid": 4900, "amount_due": 4900, "currency": "aud", "billing_reason": "subscription_cycle", "metadata": map[string]string{},
		"subscription_details": map[string]any{"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling}},
		"lines":                map[string]any{"data": []any{map[string]any{"period": map[string]any{"start": stripeTestNowUTC, "end": stripeTestNowUTC + 30*86400}}}}}
	failedInv := map[string]any{}
	for k, v := range invoice {
		failedInv[k] = v
	}
	failedInv["status"], failedInv["amount_paid"] = "open", 0
	actionInv := map[string]any{}
	for k, v := range failedInv {
		actionInv[k] = v
	}
	actionInv["payment_intent"], actionInv["hosted_invoice_url"] = "pi_inv_1", "https://invoice.stripe.com/i/acct_platform/test_in_1"
	acct := map[string]any{"id": testConnectAcct, "object": "account", "charges_enabled": true, "details_submitted": true, "payouts_enabled": true,
		"country": "AU", "default_currency": "aud", "type": "standard", "controller": standardController()}
	payout := map[string]any{"id": "po_1", "object": "payout", "amount": 9000, "currency": "aud", "status": "paid", "metadata": map[string]string{}}

	type want struct {
		typ, status, attempt, payment, charge, sub, invoice, account, owner, ref string
		amount                                                                   int64
		failure                                                                  string
	}
	cases := []struct {
		typ     string
		account string
		obj     any
		w       want
	}{
		{"checkout.session.completed", testConnectAcct, paidSession, want{typ: EventCheckoutCompleted, status: StatusCaptured, attempt: "cs_1", payment: "pi_1",
			account: testConnectAcct, owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"checkout.session.expired", "", openSession("cs_2"), want{typ: EventPaymentExpired, status: StatusExpired, attempt: "cs_2", owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"checkout.session.async_payment_failed", "", openSession("cs_3"), want{typ: EventPaymentFailed, status: StatusFailed, attempt: "cs_3", owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"payment_intent.succeeded", testConnectAcct, succeededPI, want{typ: EventPaymentSucceeded, status: StatusCaptured, payment: "pi_1", charge: "ch_1",
			account: testConnectAcct, owner: OwnerPayments, ref: "order-1", amount: 125000}},
		{"payment_intent.payment_failed", "", failedPI, want{typ: EventPaymentFailed, status: StatusFailed, payment: "pi_1", owner: OwnerPayments, ref: "order-1",
			amount: 125000, failure: "do_not_honor"}},
		{"charge.refunded", "", refunded, want{typ: EventPaymentRefunded, status: StatusPartiallyRefunded, payment: "pi_1", charge: "ch_1", owner: OwnerPayments,
			ref: "order-1", amount: 5000}},
		{"charge.dispute.created", testConnectAcct, dispute, want{typ: EventDisputeOpened, status: "needs_response", payment: "pi_1", charge: "ch_1",
			account: testConnectAcct, amount: 125000}},
		{"charge.dispute.closed", "", closed, want{typ: EventDisputeClosed, status: "lost", payment: "pi_1", charge: "ch_1", amount: 125000}},
		{"account.updated", testConnectAcct, acct, want{typ: EventAccountUpdated, status: "enabled", account: testConnectAcct}},
		{"invoice.paid", "", invoice, want{typ: EventInvoicePaid, status: "paid", sub: "sub_1", invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"invoice.payment_failed", "", failedInv, want{typ: EventInvoicePaymentFailed, status: "open", sub: "sub_1", invoice: "in_1", owner: OwnerBilling,
			amount: 4900, failure: "payment_failed"}},
		{"invoice.payment_action_required", "", actionInv, want{typ: EventInvoiceActionRequired, status: "open", sub: "sub_1", invoice: "in_1",
			payment: "pi_inv_1", owner: OwnerBilling, amount: 4900, failure: "authentication_required"}},
		{"customer.subscription.created", "", stripeSub("trialing", false), want{typ: EventSubscriptionCreated, status: SubscriptionTrialing, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"customer.subscription.updated", "", stripeSub("past_due", false), want{typ: EventSubscriptionUpdated, status: SubscriptionPastDue, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"customer.subscription.deleted", "", stripeSub("canceled", false), want{typ: EventSubscriptionDeleted, status: SubscriptionCanceled, sub: "sub_1",
			invoice: "in_1", owner: OwnerBilling, amount: 4900}},
		{"payout.paid", testConnectAcct, payout, want{typ: EventPayoutPaid, status: "paid", account: testConnectAcct, amount: 9000}},
		{"customer.created", "", map[string]any{"id": "cus_9", "object": "customer"}, want{typ: EventIgnored}},
	}
	for i, c := range cases {
		id := "evt_" + strings.ReplaceAll(c.typ, ".", "_")
		ev, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, id, c.typ, c.account, c.obj)))
		if err != nil {
			t.Errorf("%s: %v", c.typ, err)
			continue
		}
		var amt int64
		if ev.Amount != nil {
			amt = ev.Amount.Minor
		}
		got := want{typ: ev.Type, status: ev.Status, attempt: ev.AttemptID, payment: ev.PaymentID, charge: ev.ChargeID, sub: ev.SubscriptionID,
			invoice: ev.InvoiceID, account: ev.Account, owner: ev.Owner, ref: ev.Reference, amount: amt, failure: ev.FailureCode}
		if got != c.w {
			t.Errorf("case %d %s:\n got  %+v\n want %+v", i, c.typ, got, c.w)
		}
		if ev.ID != id || ev.ProviderType != c.typ || !ev.Verified || ev.Provider != NameStripe {
			t.Errorf("%s: envelope %+v", c.typ, ev)
		}
		if c.w.owner != "" && ev.TenantID != tenantA {
			t.Errorf("%s: tenant hint %s", c.typ, ev.TenantID)
		}
	}
	// typed extras
	ev, _ := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_inv", "invoice.paid", "", invoice)))
	if ev.PeriodEnd == nil || ev.PeriodEnd.Unix() != stripeTestNowUTC+30*86400 || ev.Amount.Currency != "AUD" {
		t.Fatalf("invoice period %+v", ev)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_act", "invoice.payment_action_required", "", actionInv)))
	if ev.HostedURL != "https://invoice.stripe.com/i/acct_platform/test_in_1" || ev.PeriodEnd == nil {
		t.Fatalf("action required %+v", ev)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_sub", "customer.subscription.updated", "", stripeSub("active", true))))
	if ev.Subscription == nil || !ev.Subscription.CancelAtPeriodEnd || ev.Subscription.Price.Code != "growth" {
		t.Fatalf("subscription payload %+v", ev.Subscription)
	}
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_acct", "account.updated", testConnectAcct, acct)))
	if ev.AccountState == nil || !ev.AccountState.Ready() {
		t.Fatalf("account state %+v", ev.AccountState)
	}
	full := charge("ch_1", "pi_1", 125000, 125000, map[string]any{"balance_transaction": "txn_1"})
	ev, _ = p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_full", "charge.refunded", "", full)))
	if ev.Status != StatusRefunded || ev.Amount.Minor != 125000 {
		t.Fatalf("full refund %+v", ev)
	}
	// a type with a malformed object is a 400 after verification
	if _, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_bad", "payment_intent.succeeded", "", "not-an-object"))); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("malformed object: %v", err)
	}
}

// BUG-0474: an invoice names the plans of the prices it charges (owletly_plan metadata, else lookup key), the
// subscription's own period lines first; a credit for unused time is on the price switched away from and names none.
func TestStripeInvoicePriceCodes(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	growth := map[string]any{"id": "price_growth", "unit_amount": 4900, "currency": "aud", "lookup_key": "growth"}
	scale := map[string]any{"id": "price_scale", "unit_amount": 9900, "currency": "aud", "lookup_key": "scale_monthly",
		"metadata": map[string]string{"owletly_plan": "scale"}}
	addon := map[string]any{"id": "price_addon", "unit_amount": 500, "currency": "aud", "lookup_key": "addon_pack"}
	inline := map[string]any{"id": "price_inline", "unit_amount": 4900, "currency": "aud"} // price_data: no code
	line := func(typ string, proration bool, amount int, price any) any {
		return map[string]any{"type": typ, "proration": proration, "amount": amount, "price": price,
			"period": map[string]any{"start": stripeTestNowUTC, "end": stripeTestNowUTC + 30*86400}}
	}
	cases := []struct {
		name  string
		lines []any
		want  []string
	}{
		{"renewal", []any{line("subscription", false, 9900, scale)}, []string{"scale"}},
		{"switched at once: credit on the old price, charge on the new", []any{line("invoiceitem", true, -2450, growth),
			line("invoiceitem", true, 4950, scale)}, []string{"scale"}},
		{"renewal with pending prorations and an add-on", []any{line("invoiceitem", true, -2450, growth), line("invoiceitem", false, 500, addon),
			line("invoiceitem", true, 4950, scale), line("subscription", false, 9900, scale)}, []string{"scale", "addon_pack"}},
		{"trial: a zero line still names its price", []any{line("subscription", false, 0, growth)}, []string{"growth"}},
		{"inline price and a line without a price", []any{line("subscription", false, 4900, inline), line("invoiceitem", false, 100, nil)}, nil},
	}
	for _, c := range cases {
		inv := map[string]any{"id": "in_1", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "paid",
			"amount_paid": 4900, "currency": "aud", "lines": map[string]any{"data": c.lines},
			"subscription_details": map[string]any{"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling, "owletly_plan": "growth"}}}
		ev, err := p.ParseWebhook(signed(testStripeHook, e.clk.Now(), stripeEvent(t, "evt_inv", "invoice.paid", "", inv)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !slices.Equal(ev.PriceCodes, c.want) || ev.Metadata["owletly_plan"] != "growth" {
			t.Errorf("%s: price codes %v, want %v (metadata %v)", c.name, ev.PriceCodes, c.want, ev.Metadata)
		}
	}
}
