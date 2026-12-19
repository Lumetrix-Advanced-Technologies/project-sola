package payment

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// UpdateSubscription changes the single item's price in place (BUG-0571, P2-09): it reads the item and its product,
// then posts the new inline price on that product with the proration behaviour; an upgrade refuses to apply unpaid.
func TestStripeUpdateSubscriptionRequestShape(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	e.fake.reply("GET", "/v1/subscriptions/sub_1", 200, map[string]any{"id": "sub_1", "items": map[string]any{"data": []any{
		map[string]any{"id": "si_1", "price": map[string]any{"id": "price_old", "product": "prod_owletly"}}}}})
	e.fake.reply("POST", "/v1/subscriptions/sub_1", 200, map[string]any{"id": "sub_1", "customer": "cus_1", "status": "active",
		"metadata": map[string]any{"owletly_plan": "modules", "owletly_modules": "base,shield,connect"},
		"items": map[string]any{"data": []any{map[string]any{"id": "si_1", "price": map[string]any{"id": "price_new", "unit_amount": 11300,
			"currency": "aud", "recurring": map[string]any{"interval": "month", "interval_count": 1}}}}}})
	key := func(n int) string {
		k, err := IdempotencyKey(uuid.MustParse("01a25018-688e-7821-8fc0-88eee548b666"), PurposeSubscription, "sub_1", n, "modules")
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	ps, err := p.UpdateSubscription(context.Background(), SubscriptionUpdateRequest{ID: "sub_1", IdempotencyKey: key(3),
		Price: Price{Code: "modules", Name: "Owletly modules", Amount: money.New(11300, "AUD"), Interval: "month"}, Proration: ProrationAlwaysInvoice,
		Metadata: map[string]string{"owletly_modules": "base,shield,connect"}, TaxRateIDs: []string{"txr_1"}})
	if err != nil {
		t.Fatal(err)
	}
	c := e.fake.last()
	f := c.Form
	if c.Method != "POST" || f.Get("items[0][id]") != "si_1" || f.Get("items[0][price_data][product]") != "prod_owletly" ||
		f.Get("items[0][price_data][unit_amount]") != "11300" || f.Get("items[0][price_data][currency]") != "aud" ||
		f.Get("items[0][price_data][recurring][interval]") != "month" || f.Get("items[0][tax_rates][0]") != "txr_1" ||
		f.Get("proration_behavior") != "always_invoice" || f.Get("payment_behavior") != "error_if_incomplete" ||
		f.Get("metadata[owletly_modules]") != "base,shield,connect" || f.Get("metadata[owletly_plan]") != "modules" ||
		c.Header.Get("Idempotency-Key") != key(3) {
		t.Fatalf("update form %v", f)
	}
	if ps.Price == nil || ps.Price.Amount.Minor != 11300 || ps.Metadata["owletly_modules"] != "base,shield,connect" {
		t.Fatalf("mirrored %+v", ps)
	}
	// a downgrade never charges now and never sets a payment behaviour
	if _, err := p.UpdateSubscription(context.Background(), SubscriptionUpdateRequest{ID: "sub_1", IdempotencyKey: key(4),
		Price: Price{Code: "modules", Name: "Owletly modules", Amount: money.New(7400, "AUD"), Interval: "month"}, Proration: ProrationNone}); err != nil {
		t.Fatal(err)
	}
	if f := e.fake.last().Form; f.Get("proration_behavior") != "none" || f.Has("payment_behavior") {
		t.Fatalf("downgrade form %v", f)
	}
	// validation before any call
	if _, err := p.UpdateSubscription(context.Background(), SubscriptionUpdateRequest{ID: "sub_1", IdempotencyKey: key(5),
		Price: Price{Name: "x", Amount: money.New(1, "AUD"), Interval: "month"}, Proration: "sometimes"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("bad proration: %v", err)
	}
}

// BUG-0994: the simulator's proration invoice for an upgrade in place is an invoice of the NEW price, like Stripe's
// (whose update sets the price and owletly_plan in the same call, so the invoice's subscription and its
// subscription_details.metadata name the new plan): it was built from the subscription before the change, so billing
// mirrored a move from growth to modules as a growth invoice. It still comes before subscription.updated.
func TestSimulatorProrationInvoiceNamesTheNewPrice(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	cust, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test"})
	if err != nil {
		t.Fatal(err)
	}
	gst, err := s.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "gst", 1, ""), TenantID: tenantA,
		Key: "AU_GST:GST10:1000:exclusive", DisplayName: "GST", RateBps: 1000})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: cust.ID, TaxRateIDs: []string{gst.ID},
		Metadata:   map[string]string{"owletly_plan": "growth"}, // as billing's checkout sets it
		Price:      Price{Code: "growth", Name: "Owletly suite: Growth", Amount: money.New(5900, "AUD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Retrieve(ctx, a.ID)
	sub, err := s.RetrieveSubscription(ctx, got.SubscriptionID)
	if err != nil || sub.Price == nil || sub.Price.Code != "growth" || sub.Metadata["owletly_plan"] != "growth" {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	// halfway through the period, the ladder plan moves to dearer modules at once
	clk.Advance(sub.CurrentPeriodEnd.Sub(*sub.CurrentPeriodStart) / 2)
	events := len(h.got)
	up, err := s.UpdateSubscription(ctx, SubscriptionUpdateRequest{ID: sub.ID, Proration: ProrationAlwaysInvoice, TaxRateIDs: []string{gst.ID},
		IdempotencyKey: key(t, PurposeSubscription, sub.ID, 1, "modules"), Metadata: map[string]string{"owletly_modules": "base,shield,connect"},
		Price: Price{Code: "modules", Name: "Owletly modules: base, shield, connect", Amount: money.New(11300, "AUD"), Interval: IntervalMonth}})
	if err != nil || up.Price == nil || up.Price.Code != "modules" {
		t.Fatalf("update %+v %v", up, err)
	}
	if ts := strings.Join(h.types()[events:], ","); ts != EventInvoicePaid+","+EventSubscriptionUpdated {
		t.Fatalf("events %s", ts)
	}
	inv, upd := h.got[events], h.got[events+1]
	total, rem := sub.CurrentPeriodEnd.Sub(*sub.CurrentPeriodStart), sub.CurrentPeriodEnd.Sub(clk.Now())
	charge := ((11300-5900)*int64(rem/time.Second) + int64(total/time.Second)/2) / int64(total/time.Second)
	gross, tax := simInvoiceTax(money.New(charge, "AUD"), []TaxRate{{ID: gst.ID, RateBps: 1000}})
	if inv.Subscription == nil || inv.Subscription.Price == nil || inv.Subscription.Price.Code != "modules" ||
		inv.Subscription.Price.Amount.Minor != 11300 || inv.Metadata["owletly_plan"] != "modules" ||
		inv.Metadata["owletly_modules"] != "base,shield,connect" || inv.Subscription.Metadata["owletly_plan"] != "modules" {
		t.Fatalf("the proration invoice names the old plan: subscription %+v metadata %v", inv.Subscription, inv.Metadata)
	}
	if inv.InvoiceID == "" || inv.Status != "paid" || inv.Amount == nil || inv.Amount.Minor != gross.Minor || charge <= 0 ||
		inv.InvoiceTax == nil || inv.InvoiceTax.TaxMinor != tax.TaxMinor || inv.PeriodEnd == nil || !inv.PeriodEnd.Equal(*sub.CurrentPeriodEnd) ||
		inv.Reference != "sub-1" || inv.SubscriptionID != sub.ID {
		t.Fatalf("proration invoice %+v (charge %d, gross %d)", inv, charge, gross.Minor)
	}
	if upd.Subscription == nil || upd.Subscription.Price == nil || upd.Subscription.Price.Code != "modules" || upd.Amount.Minor != 11300 {
		t.Fatalf("subscription.updated %+v", upd)
	}
}

// BUG-0440: resuming clears cancel_at_period_end in place (POST cancel_at_period_end=false with the caller's key on the
// team's own account), instead of sending the owner to the customer portal.
func TestStripeResumeSubscriptionRequestShape(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	if _, ok := AsSubscriptionResumer(p); !ok {
		t.Fatal("the Stripe adapter resumes subscriptions")
	}
	e.fake.reply("POST", "/v1/subscriptions/sub_1", 200, map[string]any{"id": "sub_1", "customer": "cus_1", "status": "active",
		"cancel_at_period_end": false, "metadata": map[string]any{"owletly_plan": "growth"}})
	k, err := IdempotencyKey(uuid.MustParse("01a25018-688e-7821-8fc0-88eee548b666"), PurposeSubscription, "sub_1", 7, "resume")
	if err != nil {
		t.Fatal(err)
	}
	ps, err := p.ResumeSubscription(context.Background(), ResumeSubscriptionRequest{ID: "sub_1", IdempotencyKey: k})
	if err != nil || ps.ID != "sub_1" || ps.CancelAtPeriodEnd || ps.Status != SubscriptionActive {
		t.Fatalf("resumed %+v %v", ps, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, k, "")
	if c.Method != "POST" || c.Path != "/v1/subscriptions/sub_1" || len(c.Form) != 1 || c.Form.Get("cancel_at_period_end") != "false" {
		t.Fatalf("resume call %+v", c)
	}
	// validation before any call
	e.fake.reset()
	if _, err := p.ResumeSubscription(context.Background(), ResumeSubscriptionRequest{ID: "sub_1"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := p.ResumeSubscription(context.Background(), ResumeSubscriptionRequest{ID: "simsub_1", IdempotencyKey: k}); !apperr.IsNotFound(err) {
		t.Fatalf("not a Stripe subscription: %v", err)
	}
	if n := len(e.fake.all()); n != 0 {
		t.Fatalf("%d calls for refused requests", n)
	}
}

// Linking an existing account: Stripe's authorise URL (read_write, signed state, our redirect) and the token exchange
// with the platform key; a refused code and a mode mismatch are errors, the deprecated tokens are not returned.
func TestStripeConnectOAuth(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	u, err := p.OAuthAuthorizeURL(OAuthLinkRequest{ClientID: "ca_abc", State: "state-0123456789abcdef", RedirectURI: "https://api.owletly.com/public/v1/payments/stripe/oauth",
		Email: "o@example.test", Country: "au"})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	q := pu.Query()
	if !strings.HasPrefix(u, e.srv.URL+"/oauth/authorize?") || q.Get("scope") != "read_write" || q.Get("client_id") != "ca_abc" ||
		q.Get("stripe_user[country]") != "AU" || q.Get("redirect_uri") != "https://api.owletly.com/public/v1/payments/stripe/oauth" {
		t.Fatalf("authorize %s", u)
	}
	if _, err := p.OAuthAuthorizeURL(OAuthLinkRequest{ClientID: "nope", State: "short", RedirectURI: "javascript:x"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("invalid link request: %v", err)
	}
	e.fake.on("POST", "/oauth/token", func(c stripeCall) (int, any) {
		switch c.Form.Get("code") {
		case "ac_ok":
			return 200, map[string]any{"stripe_user_id": "acct_9", "livemode": false, "scope": "read_write", "access_token": "sk_test_x"}
		case "ac_live":
			return 200, map[string]any{"stripe_user_id": "acct_9", "livemode": true, "scope": "read_write"}
		}
		return 400, map[string]any{"error": "invalid_grant"}
	})
	link, err := p.CompleteOAuth(context.Background(), "ac_ok")
	if err != nil || link.AccountID != "acct_9" || link.Livemode {
		t.Fatalf("link %+v %v", link, err)
	}
	if c := e.fake.last(); c.Form.Get("grant_type") != "authorization_code" || !strings.HasPrefix(c.Header.Get("Authorization"), "Basic ") {
		t.Fatalf("token call %+v", c)
	}
	if _, err := p.CompleteOAuth(context.Background(), "ac_bad"); apperr.From(err).Code != ErrRejected.Code {
		t.Fatalf("invalid grant: %v", err)
	}
	if _, err := p.CompleteOAuth(context.Background(), "ac_live"); err == nil {
		t.Fatal("a live account linked with a test key")
	}
}
