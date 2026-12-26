package commerce

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Whop contract tests. Shapes come from Whop's OpenAPI document (https://api.whop.com/api/v1/openapi.json,
// version 2026-12-04-1) and guides (docs.whop.com/developer/guides/oauth, /webhooks, /permissions; read 2026-12-04).

func whopTestConfig(f *lvFake, g Grant) Config {
	return Config{Config: ikit.Config{Name: PlatformWhop, BaseURL: f.srv.URL, HTTP: f.srv.Client(), Clock: clock.NewFixed(epoch)},
		App: AppCredentials{ClientID: "app_owletlyTest", WebhookSecret: "ws_0123456789abcdef0123456789abcdef"}, Grant: g}
}

func whopTestProvider(t *testing.T, f *lvFake) *whopProvider {
	t.Helper()
	p, err := newWhop(whopTestConfig(f, Grant{AccessToken: "whop-access-1", RefreshToken: "whop-refresh-1", AccountID: "biz_DhakaThreads01",
		Extra: map[string]string{"credential": "oauth"}}))
	lvMustNoErr(t, err)
	return p.(*whopProvider)
}

func TestWhopOAuthPKCEAndRotation(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", "/oauth/token", func(w http.ResponseWriter, r *http.Request, body []byte) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("token request must be JSON: %s", r.Header.Get("Content-Type"))
		}
		var in map[string]string
		_ = json.Unmarshal(body, &in)
		switch in["grant_type"] {
		case "authorization_code":
			if in["code"] != "code-1" || in["code_verifier"] != "verifier-1" || in["client_id"] != "app_owletlyTest" || in["redirect_uri"] != "https://app.owletly.com/cb" {
				t.Errorf("exchange body %v", in)
			}
			if _, ok := in["client_secret"]; ok {
				t.Error("PKCE public client: no client secret")
			}
			f.file(200, "whop", "token.json")(w, r, body)
		case "refresh_token":
			if in["refresh_token"] != "whop-refresh-1" || in["company_id"] != "biz_DhakaThreads01" {
				t.Errorf("refresh body %v", in)
			}
			f.file(200, "whop", "token_refreshed.json")(w, r, body)
		}
	})
	f.on("GET", "/api/v1/accounts", f.file(200, "whop", "accounts.json"))
	a, err := newWhopAuth(whopTestConfig(f, Grant{}))
	lvMustNoErr(t, err)
	verifier, challenge, _ := NewPKCE()
	u, err := a.AuthorizeURL(AuthRequest{State: "st-1", RedirectURI: "https://app.owletly.com/cb", CodeChallenge: challenge,
		Scopes: []string{"read_products", "write_products"}})
	lvMustNoErr(t, err)
	pu, _ := url.Parse(u)
	q := pu.Query()
	if pu.Path != "/oauth/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != "app_owletlyTest" || q.Get("state") != "st-1" ||
		q.Get("code_challenge") != challenge || q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" ||
		!strings.HasPrefix(q.Get("scope"), "openid ") || !strings.Contains(q.Get("scope"), "payment:basic:read") || q.Get("company_id") != "" {
		t.Fatalf("authorize %s", u)
	}
	if _, err := a.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "r"}); err == nil {
		t.Fatal("PKCE challenge is required")
	}
	// connect keeps the case of a Whop business id: the token is scoped to it with company_id (OAuth guide)
	u, _ = a.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "r", CodeChallenge: challenge, ShopDomain: "biz_DhakaThreads01"})
	if pu, _ := url.Parse(u); pu.Query().Get("company_id") != "biz_DhakaThreads01" {
		t.Fatalf("company_id scoping: %s", u)
	}
	if u, _ := a.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "r", CodeChallenge: challenge, ShopDomain: "my shop"}); strings.Contains(u, "company_id") {
		t.Fatalf("not a business id: %s", u)
	}
	_ = verifier
	g, err := a.Exchange(context.Background(), Callback{Code: "code-1", Verifier: "verifier-1", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	if g.AccessToken != "whop-access-1" || g.RefreshToken != "whop-refresh-1" || g.AccountID != "biz_DhakaThreads01" ||
		g.AccountName != "Dhaka Threads Academy" || g.ExpiresAt == nil || !g.ExpiresAt.Equal(epoch.Add(time.Hour)) || g.Extra["company_id"] != "" {
		t.Fatalf("grant %+v", g)
	}
	if h := f.last("GET", "/api/v1/accounts").Header; h.Get("Authorization") != "Bearer whop-access-1" || h.Get("Api-Version-Date") != whopAPIVersionDate {
		t.Fatalf("api headers %v", h)
	}
	if _, err := a.Exchange(context.Background(), Callback{Code: "code-1"}); err == nil {
		t.Fatal("verifier required")
	}
	// the owner named the business (exact, case-sensitive id): picked, and the grant remembers the company scoping;
	// the same id in another case is another business (refused)
	g, err = a.Exchange(context.Background(), Callback{Code: "code-1", Verifier: "verifier-1", RedirectURI: "https://app.owletly.com/cb", ShopDomain: "biz_DhakaThreads01"})
	lvMustNoErr(t, err)
	if g.AccountID != "biz_DhakaThreads01" || g.Extra["company_id"] != "biz_DhakaThreads01" {
		t.Fatalf("business pick %+v", g)
	}
	for _, other := range []string{"biz_someoneelse", "biz_dhakathreads01"} {
		if _, err := a.Exchange(context.Background(), Callback{Code: "code-1", Verifier: "verifier-1", RedirectURI: "https://app.owletly.com/cb", ShopDomain: other}); !apperr.HasCode(err, "whop_business_not_found") {
			t.Fatalf("unknown business %s: %v", other, err)
		}
	}
	// a grant scoped with company_id (API or older connect) repeats it on refresh
	g.Extra["company_id"] = "biz_DhakaThreads01"
	ng, err := a.Refresh(context.Background(), g)
	lvMustNoErr(t, err)
	if ng.AccessToken != "whop-access-2" || ng.RefreshToken != "whop-refresh-2" || ng.AccountID != "biz_DhakaThreads01" || ng.Extra["company_id"] != "biz_DhakaThreads01" {
		t.Fatalf("rotated %+v", ng) // the rotated refresh token replaces the old one
	}
	// expired / reused refresh token → reconnect
	f.on("POST", "/oauth/token", f.raw(400, `{"error":"invalid_grant","error_description":"Authorization code has expired"}`))
	if _, err := a.Refresh(context.Background(), g); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("invalid_grant: %v", err)
	}
	f.on("POST", "/oauth/token", f.raw(429, `{"error":"rate_limit_exceeded"}`, "Retry-After", "12"))
	if _, err := a.Refresh(context.Background(), g); func() bool { d, ok := RetryAfterOf(err); return !ok || d != 12*time.Second }() {
		t.Fatalf("throttled refresh: %v", err)
	}
	// API-key connections never refresh
	if _, err := a.Refresh(context.Background(), Grant{Extra: map[string]string{"credential": "api_key"}}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("api key refresh: %v", err)
	}
	// no business on the account
	f.on("POST", "/oauth/token", f.file(200, "whop", "token.json"))
	f.on("GET", "/api/v1/accounts", f.raw(200, `{"data":[],"page_info":{"has_next_page":false}}`))
	if _, err := a.Exchange(context.Background(), Callback{Code: "c", Verifier: "v"}); !apperr.HasCode(err, "whop_no_business") {
		t.Fatalf("no business: %v", err)
	}
}

func TestWhopCatalog(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/api/v1/products", f.file(200, "whop", "products.json"))
	f.on("GET", "/api/v1/variants", f.file(200, "whop", "variants.json"))
	p := whopTestProvider(t, f)
	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 10})
	lvMustNoErr(t, err)
	if q := f.last("GET", "/api/v1/products").Query; q.Get("account_id") != "biz_DhakaThreads01" || q.Get("first") != "10" {
		t.Fatalf("products query %v", q)
	}
	if q := f.last("GET", "/api/v1/variants").Query; strings.Join(q["product_ids"], ",") != "prod_Course01,prod_Club02" {
		t.Fatalf("variants query %v", q) // repeated parameter, one call per page
	}
	if !pg.HasMore || pg.Next != "cursor_products_2" || len(pg.Items) != 2 {
		t.Fatalf("page %+v", pg)
	}
	course, club := pg.Items[0], pg.Items[1]
	if course.Status != ListingActive || course.URL != "https://whop.com/saree-masterclass" || len(course.Variants) != 1 ||
		course.Variants[0].Price.Minor != 2900 || course.Variants[0].Price.Currency != "USD" || course.Variants[0].Available != nil || course.Variants[0].SKU != "SAREE-COURSE" {
		t.Fatalf("course %+v", course)
	}
	if club.Status != ListingPaused || club.Variants[0].Price.Minor != 999 || *club.Variants[0].Available != 100 || club.Variants[0].Options["billing"] != "renewal" {
		t.Fatalf("membership %+v", club)
	}
	// create: product then one-time variant, each with an Idempotency-Key from the owletly ref
	f.on("POST", "/api/v1/products", f.file(201, "whop", "product_created.json"))
	f.on("POST", "/api/v1/variants", f.file(201, "whop", "variant_created.json"))
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "tmpl-9", Title: "Nakshi kantha pattern pack", Description: "Printable patterns",
		Variants: []VariantInput{{Ref: "prod-9", SKU: "KANTHA-PDF", Title: "Pattern pack", Price: money.New(1250, "USD")}}})
	lvMustNoErr(t, err)
	pc := f.last("POST", "/api/v1/products")
	vc := f.last("POST", "/api/v1/variants")
	if pc.Header.Get("Idempotency-Key") != "owletly-product-tmpl-9" || vc.Header.Get("Idempotency-Key") != "owletly-variant-prod-9" {
		t.Fatalf("idempotency keys %q %q", pc.Header.Get("Idempotency-Key"), vc.Header.Get("Idempotency-Key"))
	}
	var pb, vb map[string]any
	_ = json.Unmarshal(pc.Body, &pb)
	_ = json.Unmarshal(vc.Body, &vb)
	if pb["account_id"] != "biz_DhakaThreads01" || pb["visibility"] != "visible" || pb["title"] != "Nakshi kantha pattern pack" {
		t.Fatalf("product body %v", pb)
	}
	if vb["product_id"] != "prod_New03" || vb["billing_type"] != "one_time" || vb["initial_price"] != 12.5 || vb["currency"] != "usd" ||
		vb["unlimited_stock"] != true || vb["sku"] != "KANTHA-PDF" {
		t.Fatalf("variant body %v", vb)
	}
	if !strings.Contains(string(vc.Body), `"initial_price":12.50`) {
		t.Fatalf("price must be the exact decimal: %s", vc.Body)
	}
	if l.ExternalID != "prod_New03" || l.Variants[0].ExternalID != "plan_New03a" || l.URL != "https://whop.com/kantha-patterns" {
		t.Fatalf("listing %+v", l)
	}
	// update: PATCH product and variant (no billing_type: a renewal variant keeps its billing)
	f.on("PATCH", "/api/v1/products/prod_New03", f.file(200, "whop", "product_created.json"))
	f.on("PATCH", "/api/v1/variants/plan_New03a", f.file(200, "whop", "variant_created.json"))
	_, err = p.UpsertListing(context.Background(), ListingInput{ExternalID: "prod_New03", Ref: "tmpl-9", Title: strings.Repeat("x", 120), Status: ListingPaused,
		Variants: []VariantInput{{ExternalID: "plan_New03a", Ref: "prod-9", SKU: "KANTHA-PDF", Price: money.New(1500, "USD")}}})
	lvMustNoErr(t, err)
	pb, vb = map[string]any{}, map[string]any{}
	_ = json.Unmarshal(f.last("PATCH", "/api/v1/products/prod_New03").Body, &pb)
	_ = json.Unmarshal(f.last("PATCH", "/api/v1/variants/plan_New03a").Body, &vb)
	if pb["visibility"] != "hidden" || len(pb["title"].(string)) != 80 || pb["account_id"] != nil || vb["billing_type"] != nil ||
		vb["product_id"] != nil || vb["initial_price"] != 15.0 {
		t.Fatalf("update bodies %v %v", pb, vb)
	}
	// status
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "prod_New03", ListingArchived))
	if !strings.Contains(string(f.last("PATCH", "/api/v1/products/prod_New03").Body), `"visibility":"archived"`) {
		t.Fatal("archive")
	}
	// no inventory capability
	if _, err := p.SetInventory(context.Background(), nil); !errors.Is(err, ErrUnsupported) {
		t.Fatal("whop has no inventory")
	}
	if p.Capabilities().Has(CapInventoryWrite) || p.Capabilities().Has(CapFulfillmentWrite) {
		t.Fatal("capabilities")
	}
}

func TestWhopPaymentsAsOrders(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/api/v1/payments", func(w http.ResponseWriter, r *http.Request, body []byte) {
		q := r.URL.Query()
		switch {
		case q.Get("refunded_after") != "":
			f.file(200, "whop", "payments_refunded.json")(w, r, body)
		case q.Get("membership_id") != "":
			f.file(200, "whop", "payments_refunded.json")(w, r, body)
		case q.Get("after") == "cursor_pay_2":
			f.file(200, "whop", "payments_empty.json")(w, r, body)
		default:
			f.file(200, "whop", "payments.json")(w, r, body)
		}
	})
	p := whopTestProvider(t, f)
	pg, err := p.ListOrders(context.Background(), OrderQuery{})
	lvMustNoErr(t, err)
	q := f.last("GET", "/api/v1/payments").Query
	if q.Get("created_after") != "2026-11-04T06:00:00Z" || q.Get("statuses") != "paid" || q.Get("order") != "created_at" || q.Get("direction") != "asc" ||
		q.Get("account_id") != "biz_DhakaThreads01" {
		t.Fatalf("payments query %v", q)
	}
	if !pg.HasMore || len(pg.Items) != 2 {
		t.Fatalf("page 1 %+v", pg)
	}
	d, ph := pg.Items[0], pg.Items[1]
	for _, o := range pg.Items {
		if err := o.Validate(); err != nil {
			t.Fatalf("%s: %v", o.ExternalID, err)
		}
	}
	if d.Status != OrderDelivered || d.PaymentStatus != PaymentPaid || !d.FulfilledByChannel || !d.PlatformCollected || d.Total.Minor != 2700 ||
		d.Lines[0].UnitPrice.Minor != 2900 || d.Lines[0].Discount.Minor != 200 || d.Lines[0].ExternalVariantID != "plan_Course01a" ||
		d.Customer.Name != "Rina Akter" || d.Customer.Email != "rina@example.com" || d.PaymentMethod != "whop:card" || d.Currency != "USD" {
		t.Fatalf("digital %+v", d)
	}
	if ph.Status != OrderPaid || ph.FulfilledByChannel || ph.Tax.Minor != 300 || ph.Lines[0].Quantity != 3 || ph.Lines[0].UnitPrice.Minor != 1000 ||
		ph.ShippingAddress.City != "Austin" || ph.Customer.Name != "tomk" {
		t.Fatalf("physical %+v", ph)
	}
	// Whop keeps its fee at payment: total − amount_after_fees is the order's channel fee (booked per order by connect);
	// a payment without amount_after_fees reports none; an exclusive tax is added on top of the lines
	if d.ChannelFee.Minor != 111 || d.ChannelFee.Currency != "USD" || ph.ChannelFee.Minor != 0 || ph.TaxInclusive() || !d.TaxInclusive() {
		t.Fatalf("channel fees %v / %v, tax inclusive %v / %v", d.ChannelFee, ph.ChannelFee, d.TaxInclusive(), ph.TaxInclusive())
	}
	// page 2 (empty) ends the created pass and switches to refunds
	pg2, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next})
	lvMustNoErr(t, err)
	if !pg2.HasMore || len(pg2.Items) != 0 {
		t.Fatalf("page 2 %+v", pg2)
	}
	var c whopOrderCursor
	lvMustNoErr(t, lvDecodeCursor(pg2.Next, &c))
	if c.Phase != "r" || c.Created != "2026-12-02T10:00:00Z" {
		t.Fatalf("after created pass %+v", c)
	}
	pg3, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg2.Next})
	lvMustNoErr(t, err)
	if q := f.last("GET", "/api/v1/payments").Query; q.Get("refunded_after") != "2026-11-04T06:00:00Z" || q.Get("statuses") != "" {
		t.Fatalf("refund pass query %v", q)
	}
	if pg3.HasMore || len(pg3.Items) != 1 || pg3.Items[0].Status != OrderRefunded || pg3.Items[0].PaymentStatus != PaymentRefunded {
		t.Fatalf("refund pass %+v", pg3)
	}
	must.NoErr(t, pg3.Items[0].Validate())
	lvMustNoErr(t, lvDecodeCursor(pg3.Next, &c))
	if c.Phase != "c" || c.Refunded != "2026-12-03T12:00:00Z" {
		t.Fatalf("after refund pass %+v", c)
	}
	// watermarks never pass now − 1 h
	if got := whopWatermark(epoch.Add(-48*time.Hour), epoch.Add(-time.Minute), epoch); got != "2026-12-04T05:00:00Z" {
		t.Fatalf("lag %s", got)
	}
	// GetOrder: payment, membership (latest payment), refund (its payment); another business's payment is hidden
	f.on("GET", "/api/v1/payments/pay_Digital01", func(w http.ResponseWriter, r *http.Request, body []byte) {
		var page struct {
			Data []json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(lvFixture(t, "whop", "payments.json"), &page)
		_, _ = w.Write(page.Data[0])
	})
	f.on("GET", "/api/v1/refunds/rf_Refund01", f.file(200, "whop", "refund.json"))
	o, err := p.GetOrder(context.Background(), "rf_Refund01")
	lvMustNoErr(t, err)
	if o.ExternalID != "pay_Digital01" {
		t.Fatalf("refund → payment %+v", o)
	}
	o, err = p.GetOrder(context.Background(), "mem_Buyer01")
	lvMustNoErr(t, err)
	if o.ExternalID != "pay_Digital01" || f.last("GET", "/api/v1/payments").Query.Get("membership_id") != "mem_Buyer01" {
		t.Fatalf("membership → payment %+v", o)
	}
	f.on("GET", "/api/v1/payments/pay_Other", f.raw(200, `{"id":"pay_Other","account_id":"biz_SomeoneElse","status":"paid"}`))
	if _, err := p.GetOrder(context.Background(), "pay_Other"); !apperr.IsNotFound(err) {
		t.Fatalf("foreign payment: %v", err)
	}
	// throttling and auth
	f.on("GET", "/api/v1/payments/pay_X", f.raw(429, `{"error":{"type":"rate_limit","message":"slow down"}}`, "Retry-After", "30"))
	if _, err := p.GetOrder(context.Background(), "pay_X"); func() bool { d, ok := RetryAfterOf(err); return !ok || d != 30*time.Second }() {
		t.Fatalf("429: %v", err)
	}
	f.on("GET", "/api/v1/payments/pay_Y", f.raw(401, `{"error":{"type":"unauthorized","message":"invalid token"}}`))
	if _, err := p.GetOrder(context.Background(), "pay_Y"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
	for _, c := range []struct {
		status, sub string
		physical    bool
		st, pay     string
	}{
		{"paid", "succeeded", false, OrderDelivered, PaymentPaid}, {"paid", "succeeded", true, OrderPaid, PaymentPaid},
		{"paid", "partially_refunded", false, OrderDelivered, PaymentPartRef}, {"paid", "refunded", false, OrderRefunded, PaymentRefunded},
		{"paid", "dispute_lost", false, OrderRefunded, PaymentRefunded}, {"open", "", false, OrderPending, PaymentPending},
		{"pending", "pending", false, OrderPending, PaymentPending}, {"void", "canceled", false, OrderCancelled, PaymentPending},
		{"uncollectible", "uncollectible", false, OrderCancelled, PaymentPending},
	} {
		st, pay := whopOrderStatus(whopPayment{Status: c.status, Substatus: c.sub}, c.physical)
		if st != c.st || pay != c.pay {
			t.Errorf("%s/%s physical=%v → %s/%s", c.status, c.sub, c.physical, st, pay)
		}
	}
}

func TestWhopPayouts(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/api/v1/payouts", f.file(200, "whop", "payouts.json"))
	p := whopTestProvider(t, f)
	pg, err := p.ListPayouts(context.Background(), PayoutQuery{})
	lvMustNoErr(t, err)
	if q := f.last("GET", "/api/v1/payouts").Query; q.Get("account_id") != "biz_DhakaThreads01" || q.Get("created_after") != "2026-09-05T06:00:00Z" {
		t.Fatalf("payouts query %v", q)
	}
	// completed and final-but-not-paid withdrawals are returned (the failed one as PayoutFailed), pending ones held
	if len(pg.Items) != 2 || pg.Items[1].ExternalID != "wdrl_Failed01" || pg.Items[1].Status != PayoutFailed {
		t.Fatalf("completed and failed withdrawals: %+v", pg.Items)
	}
	po := pg.Items[0]
	must.NoErr(t, po.Validate())
	if po.ExternalID != "wdrl_Done02" || po.Gross.Minor != 10000 || po.Fees.Minor != 150 || po.Net.Minor != 9850 || po.Adjustments.Minor != 0 ||
		po.Status != PayoutPaidOut || po.Currency != "USD" {
		t.Fatalf("payout %+v", po)
	}
	var c whopPayoutCursor
	lvMustNoErr(t, lvDecodeCursor(pg.Next, &c))
	if c.After != "2026-12-02T23:59:59Z" {
		t.Fatalf("the pending withdrawal stays in the window: %+v", c)
	}
	// a later scan re-reads the recheck window: a completed withdrawal Whop reverses afterwards comes back as failed
	// (2026-12-05 review: the window had moved past it and the reversal never reached books)
	f.on("GET", "/api/v1/payouts", f.raw(200, `{"data":[{"id":"wdrl_Done02","amount":"100.00","fee_amount":"1.00","markup_fee":"0.50",
		"net_amount":"98.50","fee_paid_by":"self","currency":"usd","status":"reversed","created_at":"2026-11-20T00:00:00Z"}],
		"page_info":{"end_cursor":null,"has_next_page":false}}`))
	pg2, err := p.ListPayouts(context.Background(), PayoutQuery{Cursor: pg.Next})
	lvMustNoErr(t, err)
	if q := f.last("GET", "/api/v1/payouts").Query; q.Get("created_after") != "2026-11-20T06:00:00Z" {
		t.Fatalf("recheck window %v", q)
	}
	if len(pg2.Items) != 1 || pg2.Items[0].ExternalID != "wdrl_Done02" || pg2.Items[0].Status != PayoutFailed {
		t.Fatalf("reversed withdrawal %+v", pg2.Items)
	}
	// a platform-paid fee leaves the gross as the net
	po2, err := whopPayout{ID: "w", Amount: "20.00", FeeAmount: "1.00", NetAmount: "20.00", FeePaidBy: "platform", Currency: "usd", Status: "completed"}.payout()
	lvMustNoErr(t, err)
	if po2.Fees.Minor != 0 || po2.Net.Minor != 2000 || po2.Validate() != nil {
		t.Fatalf("platform fee %+v", po2)
	}
}

func TestWhopRevoke(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", "/oauth/revoke", f.raw(200, `{}`))
	p := whopTestProvider(t, f)
	lvMustNoErr(t, p.Revoke(context.Background()))
	var b map[string]string
	_ = json.Unmarshal(f.last("POST", "/oauth/revoke").Body, &b)
	if b["token"] != "whop-refresh-1" || b["client_id"] != "app_owletlyTest" {
		t.Fatalf("revoke body %v", b)
	}
	key, _ := newWhop(whopTestConfig(f, Grant{AccessToken: "apik_x", AccountID: "biz_DhakaThreads01", Extra: map[string]string{"credential": "api_key"}}))
	if err := key.Revoke(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatal("an API key is revoked in the Whop dashboard")
	}
	if _, err := newWhop(whopTestConfig(f, Grant{AccessToken: "x", AccountID: "user_1"})); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatal("the account must be a business")
	}
}

func TestWhopWebhookVerification(t *testing.T) {
	secret := "ws_0123456789abcdef0123456789abcdef"
	body := lvFixture(t, "whop", "webhook_payment_succeeded.json")
	ts := epoch.Add(-30 * time.Second).Unix()
	hdr := func(id string, ts int64, sig string) http.Header {
		return http.Header{"Webhook-Id": {id}, "Webhook-Timestamp": {strconv.FormatInt(ts, 10)}, "Webhook-Signature": {sig}}
	}
	sig := whopSign(secret, "msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, body)
	v := whopWebhooks{}
	ev, err := v.VerifyWebhook(WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, sig), Secrets: []string{"", "old-secret", secret}, Now: epoch})
	lvMustNoErr(t, err)
	if ev.ID != "msg_bQPHmO2eBnHYtWWuxAN9K3Xd" || ev.Topic != TopicOrderCreated || ev.ObjectID != "pay_Digital01" || ev.AccountID != "biz_DhakaThreads01" ||
		ev.Platform != PlatformWhop || !ev.Verified {
		t.Fatalf("event %+v", ev)
	}
	// several signatures (rotation): any v1 match verifies
	if _, err := v.VerifyWebhook(WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, "v1,AAAA "+sig), Secrets: []string{secret}, Now: epoch}); err != nil {
		t.Fatalf("multi-signature: %v", err)
	}
	bad := []struct {
		name string
		req  WebhookRequest
		want error
	}{
		{"tampered body", WebhookRequest{Body: append([]byte(" "), body...), Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, sig), Secrets: []string{secret}, Now: epoch}, ErrInvalidSignature},
		{"other id", WebhookRequest{Body: body, Header: hdr("msg_other", ts, sig), Secrets: []string{secret}, Now: epoch}, ErrInvalidSignature},
		{"wrong secret", WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, sig), Secrets: []string{"ws_wrong"}, Now: epoch}, ErrInvalidSignature},
		{"no headers", WebhookRequest{Body: body, Header: http.Header{}, Secrets: []string{secret}, Now: epoch}, ErrInvalidSignature},
		{"v2 scheme", WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, strings.Replace(sig, "v1,", "v2,", 1)), Secrets: []string{secret}, Now: epoch}, ErrInvalidSignature},
		{"replayed", WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, sig), Secrets: []string{secret}, Now: epoch.Add(10 * time.Minute)}, ErrSignatureExpired},
		{"future", WebhookRequest{Body: body, Header: hdr("msg_bQPHmO2eBnHYtWWuxAN9K3Xd", ts, sig), Secrets: []string{secret}, Now: epoch.Add(-10 * time.Minute)}, ErrSignatureExpired},
	}
	for _, c := range bad {
		if _, err := v.VerifyWebhook(c.req); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// refund events (legacy pins name company_id) point at their payment
	rb := lvFixture(t, "whop", "webhook_refund_created.json")
	rts := epoch.Add(-20 * time.Second).Unix()
	ev, err = v.VerifyWebhook(WebhookRequest{Body: rb, Header: hdr("msg_refund01", rts, whopSign(secret, "msg_refund01", rts, rb)), Secrets: []string{secret}, Now: epoch})
	lvMustNoErr(t, err)
	if ev.Topic != TopicOrderUpdated || ev.ObjectID != "pay_Digital01" || ev.AccountID != "biz_DhakaThreads01" {
		t.Fatalf("refund event %+v", ev)
	}
	// a Standard Webhooks whsec_ secret is base64 key material
	std := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	s2 := whopSign(std, "msg_x", ts, body)
	if _, err := v.VerifyWebhook(WebhookRequest{Body: body, Header: hdr("msg_x", ts, s2), Secrets: []string{std}, Now: epoch}); err != nil {
		t.Fatalf("whsec: %v", err)
	}
	// unknown event types are stored but not acted on
	ub := []byte(`{"id":"msg_u","type":"chat.message.created","account_id":"biz_DhakaThreads01","data":{"id":"msg_1"}}`)
	ev, err = v.VerifyWebhook(WebhookRequest{Body: ub, Header: hdr("msg_u", ts, whopSign(secret, "msg_u", ts, ub)), Secrets: []string{secret}, Now: epoch})
	lvMustNoErr(t, err)
	if ev.Topic != "whop.chat.message.created" {
		t.Fatalf("unknown topic %q", ev.Topic)
	}
}

// whopSign returns the webhook-signature value of a delivery.
func whopSign(secret, id string, ts int64, body []byte) string {
	m := hmac.New(sha256.New, whopKey(secret))
	m.Write([]byte(id + "." + strconv.FormatInt(ts, 10) + "."))
	m.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}
