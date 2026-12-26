package payment

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- Flow A: Stripe Billing ------------------------------------------------------------------------------------

func stripeSub(status string, cancelAtEnd bool) map[string]any {
	return map[string]any{"id": "sub_1", "object": "subscription", "customer": "cus_1", "status": status,
		"current_period_start": stripeTestNowUTC, "current_period_end": stripeTestNowUTC + 30*86400, "trial_end": nil,
		"cancel_at_period_end": cancelAtEnd, "canceled_at": nil, "latest_invoice": "in_1",
		"metadata": map[string]string{MetaTenant: tenantA.String(), MetaOwner: OwnerBilling, "owletly_plan": "growth"},
		"items": map[string]any{"data": []any{map[string]any{"price": map[string]any{"id": "price_1", "unit_amount": 4900,
			"currency": "aud", "nickname": "Owletly Growth", "lookup_key": "growth_monthly", "recurring": map[string]any{"interval": "month", "interval_count": 1},
			"metadata": map[string]string{"owletly_plan": "growth"}}}}}}
}

func TestStripeBillingCalls(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil) // the team's platform account: no Stripe-Account

	e.fake.reply(http.MethodPost, "/v1/customers", 200, map[string]any{"id": "cus_1", "object": "customer", "name": "Dhaka Threads",
		"email": "owner@shop.test", "created": stripeTestNowUTC})
	ck := key(t, PurposeCustomer, "tenant-a", 1, "")
	cust, err := p.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: ck, TenantID: tenantA, Reference: "tenant-a", Name: "Dhaka Threads",
		Email: "owner@shop.test", Phone: "+61400000000", InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if err != nil || cust.ID != "cus_1" || cust.Email != "owner@shop.test" {
		t.Fatalf("customer %+v %v", cust, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, ck, "")
	// the seller's legal line goes on every invoice Stripe issues to this customer (beta E15)
	assertForm(t, c, map[string]string{"name": "Dhaka Threads", "email": "owner@shop.test", "phone": "+61400000000",
		"invoice_settings[footer]": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901.",
		"metadata[owletly_tenant]": tenantA.String(), "metadata[owletly_owner]": OwnerBilling, "metadata[owletly_ref]": "tenant-a"})

	// the ABN recorded later in ops: the customer's footer is replaced in place, no idempotency key (the update is
	// idempotent by content) and the reply's footer is read back
	e.fake.reply(http.MethodPost, "/v1/customers/cus_1", 200, map[string]any{"id": "cus_1", "object": "customer", "name": "Dhaka Threads",
		"email": "owner@shop.test", "created": stripeTestNowUTC, "invoice_settings": map[string]any{"footer": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."}})
	upd, err := p.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: "cus_1", InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if err != nil || upd.ID != "cus_1" || upd.InvoiceFooter != "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901." {
		t.Fatalf("update customer %+v %v", upd, err)
	}
	c = e.fake.last()
	if c.Path != "/v1/customers/cus_1" || c.Header.Get("Idempotency-Key") != "" {
		t.Fatalf("update customer call %s idempotency %q", c.Path, c.Header.Get("Idempotency-Key"))
	}
	assertForm(t, c, map[string]string{"invoice_settings[footer]": "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."})
	if _, err := p.UpdateCustomer(ctx, UpdateCustomerRequest{InvoiceFooter: "x"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("update without a customer id: %v", err)
	}

	sess := openSession("cs_sub")
	sess["mode"], sess["customer"], sess["url"] = "subscription", "cus_1", "https://checkout.stripe.com/c/pay/cs_sub"
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, sess)
	sk := key(t, PurposeSubscription, "tenant-a", 1, "")
	chk := SubscriptionCheckoutRequest{IdempotencyKey: sk, TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: "cus_1",
		Price: Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth}, TrialDays: 14,
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"}
	a, err := p.CreateSubscriptionCheckout(ctx, chk)
	if err != nil || a.NextAction.URL != "https://checkout.stripe.com/c/pay/cs_sub" || a.CustomerID != "cus_1" {
		t.Fatalf("subscription checkout %+v %v", a, err)
	}
	c = e.fake.last()
	assertHeaders(t, c, sk, "")
	assertForm(t, c, map[string]string{"mode": "subscription", "customer": "cus_1", "success_url": chk.SuccessURL, "cancel_url": chk.CancelURL,
		"client_reference_id": "sub-1", "line_items[0][quantity]": "1", "line_items[0][price_data][currency]": "aud",
		"line_items[0][price_data][unit_amount]": "4900", "line_items[0][price_data][recurring][interval]": "month",
		"line_items[0][price_data][recurring][interval_count]": "1", "line_items[0][price_data][product_data][name]": "Owletly Growth",
		"line_items[0][price_data][product_data][metadata][owletly_plan]": "growth", "line_items[0][price]": "",
		"subscription_data[trial_period_days]": "14", "subscription_data[metadata][owletly_tenant]": tenantA.String(),
		"subscription_data[metadata][owletly_plan]": "growth", "metadata[owletly_owner]": OwnerBilling, "metadata[owletly_purpose]": PurposeSubscription})
	// a dashboard price id instead of inline price_data
	chk.Price.ProviderPriceID, chk.TrialDays = "price_growth", 0
	if _, err := p.CreateSubscriptionCheckout(ctx, chk); err != nil {
		t.Fatal(err)
	}
	assertForm(t, e.fake.last(), map[string]string{"line_items[0][price]": "price_growth", "line_items[0][price_data][currency]": "",
		"subscription_data[trial_period_days]": ""})
	bad := chk
	bad.CustomerID = ""
	if _, err := p.CreateSubscriptionCheckout(ctx, bad); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("no customer: %v", err)
	}

	e.fake.reply(http.MethodGet, "/v1/subscriptions/sub_1", 200, stripeSub("past_due", false))
	sub, err := p.RetrieveSubscription(ctx, "sub_1")
	if err != nil || sub.Status != SubscriptionPastDue || sub.CustomerID != "cus_1" || sub.LatestInvoiceID != "in_1" || sub.Price == nil ||
		sub.Price.Code != "growth" || sub.Price.Amount != money.New(4900, "AUD") || sub.Price.Interval != IntervalMonth ||
		sub.CurrentPeriodEnd == nil || sub.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	assertHeaders(t, e.fake.last(), "", "")

	e.fake.reply(http.MethodPost, "/v1/subscriptions/sub_1", 200, stripeSub("active", true))
	xk := key(t, PurposeSubscription, "tenant-a", 1, "cancel")
	got, err := p.CancelSubscription(ctx, CancelSubscriptionRequest{ID: "sub_1", AtPeriodEnd: true, IdempotencyKey: xk})
	if err != nil || !got.CancelAtPeriodEnd || got.Status != SubscriptionActive {
		t.Fatalf("cancel at period end %+v %v", got, err)
	}
	assertHeaders(t, e.fake.last(), xk, "")
	assertForm(t, e.fake.last(), map[string]string{"cancel_at_period_end": "true"})
	e.fake.reply(http.MethodDelete, "/v1/subscriptions/sub_1", 200, stripeSub("canceled", false))
	if got, err := p.CancelSubscription(ctx, CancelSubscriptionRequest{ID: "sub_1", IdempotencyKey: xk}); err != nil || got.Status != SubscriptionCanceled {
		t.Fatalf("cancel now %+v %v", got, err)
	}
	if c := e.fake.last(); c.Method != http.MethodDelete || c.Path != "/v1/subscriptions/sub_1" {
		t.Fatalf("cancel now call %s %s", c.Method, c.Path)
	}
	e.fake.reset()
	if _, err := p.RetrieveSubscription(ctx, "in_1"); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatal("non-subscription ids never reach Stripe")
	}

	e.fake.reply(http.MethodPost, "/v1/billing_portal/sessions", 200, map[string]any{"id": "bps_1", "url": "https://billing.stripe.com/p/session/test_1"})
	ps, err := p.CustomerPortal(ctx, PortalRequest{CustomerID: "cus_1", ReturnURL: "https://console.test/billing"})
	if err != nil || ps.URL != "https://billing.stripe.com/p/session/test_1" {
		t.Fatalf("portal %+v %v", ps, err)
	}
	assertForm(t, e.fake.last(), map[string]string{"customer": "cus_1", "return_url": "https://console.test/billing"})
	if _, err := p.CustomerPortal(ctx, PortalRequest{ReturnURL: "https://console.test"}); err == nil {
		t.Fatal("portal without customer")
	}

	for st, want := range map[string]string{"trialing": SubscriptionTrialing, "unpaid": SubscriptionUnpaid, "incomplete_expired": SubscriptionCanceled,
		"incomplete": SubscriptionIncomplete, "paused": SubscriptionIncomplete} {
		if got := subStatus(st); got != want {
			t.Errorf("subStatus(%s) = %s", st, got)
		}
	}
}

// --- Flow B onboarding: Stripe Connect ------------------------------------------------------------------------

func TestStripeConnectCalls(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	// even when a connected account is configured, onboarding calls run on the platform account
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	acc, ok := AsAccounts(p)
	if !ok {
		t.Fatal("Accounts")
	}
	acct := map[string]any{"id": "acct_new", "object": "account", "type": "standard", "country": "AU", "email": "m@shop.test", "default_currency": "aud",
		"charges_enabled": false, "payouts_enabled": false, "details_submitted": false,
		"requirements": map[string]any{"currently_due": []string{"external_account", "business_profile.url"}},
		"controller":   standardController()}
	e.fake.reply(http.MethodPost, "/v1/accounts", 200, acct)
	ak := key(t, PurposeAccount, "tenant-a", 1, "")
	a, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: ak, TenantID: tenantA, Reference: "tenant-a", Country: "au",
		Email: "m@shop.test", BusinessName: "Sydney Threads"})
	if err != nil || a.ID != "acct_new" || a.Ready() || a.DefaultCurrency != "AUD" || len(a.CurrentlyDue) != 2 || !a.MerchantOwned() ||
		a.Type != "standard" || a.Controller == nil || *a.Controller != MerchantOwnedController {
		t.Fatalf("account %+v %v", a, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, ak, "")
	// the merchant's OWN full Stripe account (D-587, BUG-0565): the Standard controller properties, never type=express
	assertForm(t, c, map[string]string{"type": "", "country": "AU", "email": "m@shop.test", "business_profile[name]": "Sydney Threads",
		"controller[losses][payments]": "stripe", "controller[fees][payer]": "account", "controller[requirement_collection]": "stripe",
		"controller[stripe_dashboard][type]":     "full",
		"capabilities[card_payments][requested]": "true", "capabilities[transfers][requested]": "true",
		"metadata[owletly_tenant]": tenantA.String(), "metadata[owletly_purpose]": PurposeAccount})
	for k := range c.Form {
		if strings.Contains(k, "application_fee") || strings.Contains(k, "tos_acceptance") || strings.HasPrefix(k, "type") {
			t.Fatalf("platform-side field %s sent on account creation", k)
		}
	}
	if _, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: ak, Country: "Australia"}); err == nil {
		t.Fatal("country must be alpha-2")
	}

	e.fake.reply(http.MethodPost, "/v1/account_links", 200, map[string]any{"object": "account_link",
		"url": "https://connect.stripe.com/setup/e/acct_new/abc", "expires_at": stripeTestNowUTC + 300})
	link, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: "acct_new", RefreshURL: "https://console.test/payments/refresh",
		ReturnURL: "https://console.test/payments/done"})
	if err != nil || !strings.HasPrefix(link.URL, "https://connect.stripe.com/") || link.ExpiresAt.Unix() != stripeTestNowUTC+300 {
		t.Fatalf("link %+v %v", link, err)
	}
	c = e.fake.last()
	assertHeaders(t, c, "", "")
	assertForm(t, c, map[string]string{"account": "acct_new", "type": "account_onboarding",
		"refresh_url": "https://console.test/payments/refresh", "return_url": "https://console.test/payments/done"})

	acct["charges_enabled"], acct["payouts_enabled"], acct["details_submitted"] = true, true, true
	acct["requirements"] = map[string]any{"currently_due": []string{}}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, acct)
	got, err := acc.RetrieveAccount(ctx, "acct_new")
	if err != nil || !got.Ready() || !got.DetailsSubmitted || !got.PayoutsEnabled {
		t.Fatalf("retrieve %+v %v", got, err)
	}
	assertHeaders(t, e.fake.last(), "", "")
	// a legacy Express account (the platform carries its losses) is never Ready, even with charges enabled; an
	// account connected by OAuth reports only type=standard and controller.type=account — merchant-owned
	express := map[string]any{}
	for k, v := range acct {
		express[k] = v
	}
	express["type"], express["controller"] = "express", map[string]any{"type": "application", "is_controller": true,
		"losses": map[string]any{"payments": "application"}, "fees": map[string]any{"payer": "application_express"},
		"requirement_collection": "stripe", "stripe_dashboard": map[string]any{"type": "express"}}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || got.Ready() || got.MerchantOwned() || !got.ChargesEnabled ||
		got.Controller == nil || got.Controller.LossesPayments != "application" {
		t.Fatalf("express account %+v %v", got, err)
	}
	express["type"], express["controller"] = "standard", map[string]any{"type": "account", "is_controller": false}
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || !got.Ready() || got.Controller != nil {
		t.Fatalf("oauth standard account %+v %v", got, err)
	}
	// nothing reported at all: unknown configuration, refused (fail closed)
	delete(express, "type")
	delete(express, "controller")
	e.fake.reply(http.MethodGet, "/v1/accounts/acct_new", 200, express)
	if got, err := acc.RetrieveAccount(ctx, "acct_new"); err != nil || got.Ready() {
		t.Fatalf("unknown configuration %+v %v", got, err)
	}
	e.fake.reset()
	if _, err := acc.RetrieveAccount(ctx, "cus_1"); !apperr.IsNotFound(err) {
		t.Fatal("bad account id")
	}
	if _, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: "x"}); !apperr.IsNotFound(err) || len(e.fake.all()) != 0 {
		t.Fatal("bad link account id")
	}
}

// --- settlements ------------------------------------------------------------------------------------------------

func TestStripeSettlements(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	e.fake.reply(http.MethodGet, "/v1/payouts", 200, map[string]any{"object": "list", "has_more": false, "data": []any{
		map[string]any{"id": "po_1", "object": "payout", "amount": 9000, "currency": "aud", "status": "paid",
			"arrival_date": stripeTestNowUTC + 2*86400, "created": stripeTestNowUTC}}})
	page := 0
	e.fake.on(http.MethodGet, "/v1/balance_transactions", func(c stripeCall) (int, any) {
		page++
		if page == 1 {
			if c.Form.Get("starting_after") != "" {
				t.Errorf("first page with starting_after")
			}
			return 200, map[string]any{"object": "list", "has_more": true, "data": []any{
				map[string]any{"id": "txn_c1", "amount": 10000, "fee": 320, "net": 9680, "currency": "aud", "type": "charge", "reporting_category": "charge",
					"source": map[string]any{"id": "ch_1", "object": "charge", "payment_intent": "pi_1"}},
				map[string]any{"id": "txn_r1", "amount": -500, "fee": 0, "net": -500, "currency": "aud", "type": "refund", "reporting_category": "refund",
					"source": map[string]any{"id": "re_1", "object": "refund", "payment_intent": "pi_1"}},
			}}
		}
		if c.Form.Get("starting_after") != "txn_r1" {
			t.Errorf("second page starting_after %q", c.Form.Get("starting_after"))
		}
		return 200, map[string]any{"object": "list", "has_more": false, "data": []any{
			map[string]any{"id": "txn_d1", "amount": -150, "fee": 0, "net": -150, "currency": "aud", "type": "adjustment", "reporting_category": "dispute",
				"source": map[string]any{"id": "du_1", "object": "dispute", "payment_intent": "pi_2"}},
			map[string]any{"id": "txn_f1", "amount": -30, "fee": 0, "net": -30, "currency": "aud", "type": "stripe_fee", "reporting_category": "fee", "source": nil},
			map[string]any{"id": "txn_po", "amount": -9000, "fee": 0, "net": -9000, "currency": "aud", "type": "payout", "source": "po_1"},
		}}
	})
	from, to := e.clk.Now().Add(-7*24*time.Hour), e.clk.Now()
	sts, err := p.ListSettlements(ctx, SettlementQuery{From: from, To: to})
	if err != nil || len(sts) != 1 {
		t.Fatalf("settlements %v %v", sts, err)
	}
	st := sts[0]
	if st.ID != "po_1" || st.Status != "paid" || st.Net != money.New(9000, "AUD") || st.Gross != money.New(9320, "AUD") ||
		st.Fees != money.New(320, "AUD") || len(st.Lines) != 4 || st.ArrivalDate.Unix() != stripeTestNowUTC+2*86400 {
		t.Fatalf("settlement %+v", st)
	}
	wantTypes := []string{LineCharge, LineRefund, LineDispute, LineFee}
	for i, l := range st.Lines {
		if l.Type != wantTypes[i] {
			t.Errorf("line %d type %s, want %s", i, l.Type, wantTypes[i])
		}
	}
	if st.Lines[0].PaymentID != "pi_1" || st.Lines[0].SourceID != "ch_1" || st.Lines[0].Fee.Minor != 320 || st.Lines[2].PaymentID != "pi_2" {
		t.Fatalf("lines %+v", st.Lines)
	}
	calls := e.fake.all()
	if len(calls) != 3 {
		t.Fatalf("calls %d", len(calls))
	}
	assertHeaders(t, calls[0], "", testConnectAcct)
	assertForm(t, calls[0], map[string]string{"limit": "100", "created[gte]": "1795485600", "created[lte]": "1796090400"})
	assertForm(t, calls[1], map[string]string{"payout": "po_1", "limit": "100", "expand[]": "data.source"})
}
