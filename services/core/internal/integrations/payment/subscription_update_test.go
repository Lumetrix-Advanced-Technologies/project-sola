package payment

import (
	"context"
	"net/url"
	"strings"
	"testing"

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
