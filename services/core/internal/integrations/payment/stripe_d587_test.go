package payment

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Founders' rule D-587 (2026-12-03): Owletly never takes, holds or routes a buyer's payment and takes no cut of it. On
// Stripe Connect that means the merchant's own full Stripe account (Standard controller properties) and direct
// charges WITHOUT an application fee. BUG-0567: renewals that need 3-D Secure carry Stripe's hosted invoice page.

// standardController is how Stripe renders the controller of an account created with the Standard values.
func standardController() map[string]any {
	return map[string]any{"type": "application", "is_controller": true, "losses": map[string]any{"payments": "stripe"},
		"fees": map[string]any{"payer": "account"}, "requirement_collection": "stripe", "stripe_dashboard": map[string]any{"type": "full"}}
}

// The request type cannot even express a platform fee: no field of PaymentRequest names one.
func TestPaymentRequestHasNoApplicationFee(t *testing.T) {
	rt := reflect.TypeOf(PaymentRequest{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if n := strings.ToLower(f.Name + " " + f.Tag.Get("json")); strings.Contains(n, "fee") {
			t.Fatalf("PaymentRequest.%s (%s) would let Owletly take a cut of a buyer's payment (D-587)", f.Name, f.Tag)
		}
	}
}

// Every Flow B call on a connected account — checkout, pull, capture, refund, expire — goes to the merchant's own
// account (Stripe-Account) and none carries an application fee.
func TestStripeConnectNeverSendsAnApplicationFee(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, openSession("cs_test_f1"))
	for i, mut := range []func(*PaymentRequest){
		func(*PaymentRequest) {},
		func(r *PaymentRequest) { r.CaptureMethod = CaptureManual },
		func(r *PaymentRequest) {
			r.Amount = money.New(3500, "USD")
			r.LineItems = []LineItem{{Name: "Tee", Quantity: 2, UnitAmount: money.New(1000, "USD")}, {Name: "Cap", Quantity: 1, UnitAmount: money.New(1500, "USD")}}
		},
	} {
		req := stripePayReq(t, "order-fee-"+string(rune('a'+i)))
		mut(&req)
		_, err := p.CreatePayment(ctx, req)
		must.NoErr(t, err)
	}
	pi := paymentIntent("pi_f1", "requires_capture", nil)
	e.fake.reply(http.MethodGet, "/v1/payment_intents/pi_f1", 200, pi)
	e.fake.reply(http.MethodPost, "/v1/payment_intents/pi_f1/capture", 200, paymentIntent("pi_f1", "succeeded", nil))
	_, _ = p.Capture(ctx, CaptureRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, "order-fee-b", 1, "capture"), ID: "pi_f1"})
	calls := e.fake.all()
	if len(calls) < 3 {
		t.Fatalf("calls %d", len(calls))
	}
	for _, c := range calls {
		if c.Header.Get("Stripe-Account") != testConnectAcct {
			t.Errorf("%s %s: not a direct charge on the merchant's account (Stripe-Account %q)", c.Method, c.Path, c.Header.Get("Stripe-Account"))
		}
		for k := range c.Form {
			if strings.Contains(k, "application_fee") || strings.Contains(k, "transfer_data") || strings.Contains(k, "on_behalf_of") {
				t.Errorf("%s %s: %s sent — Owletly takes no cut and routes no money (D-587)", c.Method, c.Path, k)
			}
		}
	}
}

func TestStripeRetrieveInvoice(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	r, ok := AsInvoiceRetriever(p)
	if !ok {
		t.Fatal("InvoiceRetriever")
	}
	inv := map[string]any{"id": "in_A1", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "open",
		"amount_due": 2900, "currency": "usd", "hosted_invoice_url": "https://invoice.stripe.com/i/acct_x/test_A1",
		"payment_intent":       map[string]any{"id": "pi_A1", "object": "payment_intent", "status": "requires_action"},
		"subscription_details": map[string]any{"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling}}}
	e.fake.reply(http.MethodGet, "/v1/invoices/in_A1", 200, inv)
	got, err := r.RetrieveInvoice(ctx, "in_A1")
	if err != nil || got.ID != "in_A1" || got.Status != "open" || !got.ActionRequired || got.HostedURL != "https://invoice.stripe.com/i/acct_x/test_A1" ||
		got.CustomerID != "cus_1" || got.SubscriptionID != "sub_1" || got.AmountDue == nil || *got.AmountDue != money.New(2900, "USD") ||
		got.Metadata[MetaOwner] != OwnerBilling {
		t.Fatalf("invoice %+v %v", got, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, "", "") // the team's own account (Flow A): no Stripe-Account
	if c.Form.Get("expand[]") != "payment_intent" {
		t.Fatalf("expand %v", c.Form)
	}
	// once confirmed (or paid) it no longer waits for the customer
	inv["payment_intent"] = map[string]any{"id": "pi_A1", "object": "payment_intent", "status": "processing"}
	if got, _ := r.RetrieveInvoice(ctx, "in_A1"); got.ActionRequired {
		t.Fatal("processing is not action required")
	}
	inv["status"], inv["payment_intent"] = "paid", map[string]any{"id": "pi_A1", "status": "requires_action"}
	if got, _ := r.RetrieveInvoice(ctx, "in_A1"); got.ActionRequired || got.Status != "paid" {
		t.Fatalf("paid %+v", got)
	}
	e.fake.reset()
	if _, err := r.RetrieveInvoice(ctx, "cs_1"); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatalf("bad id: %v", err)
	}
}

// The simulator mirrors both: Standard-equivalent accounts, and renewals that wait for 3-D Secure on a TEST page
// until the customer confirms them.
func TestSimulatorStandardAccountsAndActionRequiredRenewals(t *testing.T) {
	ctx := context.Background()
	sim, h, _ := newSim(t, NameStripe)
	acc, _ := AsAccounts(sim)
	a, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, tenantA.String(), 1, ""), TenantID: tenantA, Country: "AU"})
	if err != nil || a.Type != "standard" || !a.MerchantOwned() || a.Controller == nil || *a.Controller != MerchantOwnedController {
		t.Fatalf("simulated account %+v %v", a, err)
	}

	cust, err := sim.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test"})
	must.NoErr(t, err)
	chk, err := sim.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: cust.ID,
		Price:      Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(2900, "USD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"})
	must.NoErr(t, err)
	if _, err := sim.Complete(ctx, tokenOf(t, chk), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	got, _ := sim.Retrieve(ctx, chk.ID)
	subID := got.SubscriptionID

	n := len(h.types())
	out, err := sim.Renew(ctx, subID, RenewActionRequired)
	if err != nil || out.Status != SubscriptionPastDue || out.LatestInvoiceID == "" {
		t.Fatalf("renew %+v %v", out, err)
	}
	if ts := strings.Join(h.types()[n:], ","); ts != "invoice.payment_action_required,invoice.payment_failed,subscription.updated" {
		t.Fatalf("events %s", ts)
	}
	ar, failed := h.got[n], h.got[n+1]
	if !strings.Contains(ar.HostedURL, SimPagePath) || ar.InvoiceID != out.LatestInvoiceID || ar.FailureCode != "authentication_required" ||
		failed.HostedURL != ar.HostedURL || h.owner[n] != OwnerBilling {
		t.Fatalf("action required event %+v / %+v", ar, failed)
	}
	inv, err := sim.RetrieveInvoice(ctx, out.LatestInvoiceID)
	if err != nil || !inv.ActionRequired || inv.Status != "open" || inv.HostedURL != ar.HostedURL || inv.AmountDue == nil || inv.AmountDue.Minor != 2900 {
		t.Fatalf("retrieve %+v %v", inv, err)
	}
	tok := ar.HostedURL[strings.Index(ar.HostedURL, SimPagePath)+len(SimPagePath):]
	v, err := sim.Session(tok)
	if err != nil || v.Kind != SimKindInvoice || v.Status != StatusRequiresAction || v.Amount.Minor != 2900 || !v.Test {
		t.Fatalf("page %+v %v", v, err)
	}
	// cancel on the TEST page changes nothing; approve pays the invoice and runs the subscription on
	n = len(h.types())
	if v, _ := sim.Complete(ctx, tok, OutcomeCancel); v.Status != StatusRequiresAction || len(h.types()) != n {
		t.Fatalf("cancel %+v", v)
	}
	if v, err := sim.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != "paid" {
		t.Fatalf("approve %+v %v", v, err)
	}
	if ts := strings.Join(h.types()[n:], ","); ts != "invoice.paid,subscription.updated" || h.got[n].InvoiceID != out.LatestInvoiceID ||
		h.got[n+1].Status != SubscriptionActive || h.got[n].Amount == nil || h.got[n].Amount.Minor != 2900 {
		t.Fatalf("confirmed events %s %+v", ts, h.got[n:])
	}
	if inv, _ := sim.RetrieveInvoice(ctx, out.LatestInvoiceID); inv.ActionRequired || inv.Status != "paid" {
		t.Fatalf("after confirm %+v", inv)
	}
	// confirming again: unchanged, no events
	n = len(h.types())
	if _, err := sim.ConfirmInvoice(ctx, out.LatestInvoiceID); err != nil || len(h.types()) != n {
		t.Fatalf("second confirm %v", err)
	}
	if _, err := sim.ConfirmInvoice(ctx, "simin_missing"); !apperr.IsNotFound(err) {
		t.Fatalf("missing invoice %v", err)
	}
	if _, err := sim.Renew(ctx, subID, "sideways"); err == nil {
		t.Fatal("unknown outcome")
	}
}
