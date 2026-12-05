package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Amazon SP-API contract tests. Response shapes come from Amazon's published models
// (github.com/amzn/selling-partner-api-models: orders_2026-01-01.json, ordersV0.json, listingsItems_2021-08-01.json,
// fbaInventory.json, financesV0.json, sellers.json; read 2026-12-04) and the SP-API docs (website authorization
// workflow, connecting to the SP-API, usage plans and rate limits; read 2026-12-04).

const amzTestApp = "amzn1.sellerapps.app.2eca283f-9f5a-4d13-b16c-474EXAMPLE57"

func amzTestConfig(f *lvFake, g Grant) Config {
	return Config{
		Config: ikit.Config{Name: PlatformAmazon, BaseURL: f.srv.URL + "/{region}", HTTP: f.srv.Client(), Clock: clock.NewFixed(epoch)},
		App: AppCredentials{ClientID: amzTestApp + "|amzn1.application-oa2-client.test", ClientSecret: "lwa-secret",
			Extra: map[string]string{"lwa_token_url": f.srv.URL + "/auth/o2/token"}},
		Grant: g,
	}
}

func amzTestGrant() Grant {
	return Grant{AccessToken: "Atza|test-access", RefreshToken: "Atzr|test-refresh", AccountID: "A3SELLERTEST",
		Extra: map[string]string{"region": "eu", "marketplace_ids": "A1F83G8C2ARO7P", "currency": "GBP", "country": "GB"}}
}

func amzTestProvider(t *testing.T, f *lvFake, mut ...func(*Config)) *amzProvider {
	t.Helper()
	cfg := amzTestConfig(f, amzTestGrant())
	for _, m := range mut {
		m(&cfg)
	}
	p, err := newAmazon(cfg)
	lvMustNoErr(t, err)
	return p.(*amzProvider)
}

func TestAmazonAuthorizeURL(t *testing.T) {
	f := newLVFake(t)
	cfg := amzTestConfig(f, Grant{})
	cfg.App.Extra["version"] = "beta"
	a, err := newAmazonAuth(cfg)
	lvMustNoErr(t, err)
	u, err := a.AuthorizeURL(AuthRequest{State: "st-123", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback", Region: "UK"})
	lvMustNoErr(t, err)
	pu, _ := url.Parse(u)
	if pu.Host != "sellercentral-europe.amazon.com" || pu.Path != "/apps/authorize/consent" {
		t.Fatalf("consent url %s", u)
	}
	q := pu.Query()
	if q.Get("application_id") != amzTestApp || q.Get("state") != "st-123" || q.Get("version") != "beta" ||
		q.Get("redirect_uri") != "https://app.owletly.com/public/v1/connect/oauth/callback" {
		t.Fatalf("consent query %v", q)
	}
	if strings.Contains(u, "lwa-secret") || strings.Contains(u, "oa2-client") {
		t.Fatal("the consent URL must carry the application id only")
	}
	// default marketplace is the US; India has its own Seller Central
	u, _ = a.AuthorizeURL(AuthRequest{State: "s"})
	if !strings.HasPrefix(u, "https://sellercentral.amazon.com/apps/authorize/consent?") {
		t.Fatalf("default %s", u)
	}
	u, _ = a.AuthorizeURL(AuthRequest{State: "s", Region: "in"})
	if !strings.HasPrefix(u, "https://sellercentral.amazon.in/") {
		t.Fatalf("india %s", u)
	}
	if _, err := a.AuthorizeURL(AuthRequest{State: "s", Region: "BD"}); err == nil {
		t.Fatal("Bangladesh is not an Amazon marketplace")
	}
	if _, err := a.AuthorizeURL(AuthRequest{}); err == nil {
		t.Fatal("state is required")
	}
	// the application id may come from Extra; without it the consent URL cannot be built
	b, _ := newAmazonAuth(Config{App: AppCredentials{ClientID: "amzn1.application-oa2-client.only", ClientSecret: "s"}})
	if _, err := b.AuthorizeURL(AuthRequest{State: "s"}); err == nil {
		t.Fatal("missing application id")
	}
	c, _ := newAmazonAuth(Config{App: AppCredentials{ClientID: "client", ClientSecret: "s", Extra: map[string]string{"application_id": "amzn1.sp.solution.x"}}})
	if u, _ := c.AuthorizeURL(AuthRequest{State: "s"}); !strings.Contains(u, "application_id=amzn1.sp.solution.x") {
		t.Fatalf("extra app id %s", u)
	}
}

func TestAmazonExchangeDiscoversRegionAndRefreshes(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", "/auth/o2/token", func(w http.ResponseWriter, r *http.Request, body []byte) {
		form, _ := url.ParseQuery(string(body))
		switch form.Get("grant_type") {
		case "authorization_code":
			if form.Get("code") != "ANDCxqpCLIfjHSRMYfQx" || form.Get("client_id") != "amzn1.application-oa2-client.test" ||
				form.Get("client_secret") != "lwa-secret" || form.Get("redirect_uri") != "https://app.owletly.com/cb" {
				t.Errorf("code exchange form %v", form)
			}
			f.file(200, "amazon", "lwa_token.json")(w, r, body)
		case "refresh_token":
			if form.Get("refresh_token") != "Atzr|IwEBIF-test-refresh-1" {
				t.Errorf("refresh form %v", form)
			}
			f.file(200, "amazon", "lwa_refresh.json")(w, r, body)
		default:
			http.Error(w, `{"error":"unsupported_grant_type"}`, 400)
		}
	})
	// the token belongs to the EU region: North America refuses it
	f.on("GET", "/na/sellers/v1/marketplaceParticipations", f.file(403, "amazon", "error_access_denied.json"))
	f.on("GET", "/eu/sellers/v1/marketplaceParticipations", f.file(200, "amazon", "marketplace_participations.json"))
	a, err := newAmazonAuth(amzTestConfig(f, Grant{}))
	lvMustNoErr(t, err)
	cb := url.Values{"state": {"st"}, "selling_partner_id": {"A3SELLERTEST"}, "spapi_oauth_code": {"ANDCxqpCLIfjHSRMYfQx"}}
	g, err := a.Exchange(context.Background(), Callback{Query: cb, State: "st", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	if g.AccessToken != "Atza|IwEBIA-test-access-1" || g.RefreshToken != "Atzr|IwEBIF-test-refresh-1" || g.AccountID != "A3SELLERTEST" ||
		g.AccountName != "Dhaka Threads UK" || g.ExpiresAt == nil || !g.ExpiresAt.Equal(epoch.Add(time.Hour)) {
		t.Fatalf("grant %+v", g)
	}
	if g.Extra["region"] != "eu" || g.Extra["marketplace_ids"] != "A1F83G8C2ARO7P" || g.Extra["currency"] != "GBP" || g.Extra["country"] != "GB" {
		t.Fatalf("extra %v", g.Extra) // DE is not participating
	}
	call := f.last("GET", "/eu/sellers/v1/marketplaceParticipations")
	if call.Header.Get("x-amz-access-token") != "Atza|IwEBIA-test-access-1" || call.Header.Get("x-amz-date") != "20261204T060000Z" ||
		!strings.HasPrefix(call.Header.Get("User-Agent"), "owletly-connect/") {
		t.Fatalf("SP-API headers %v", call.Header)
	}
	if len(f.all("GET", "/fe/sellers/v1/marketplaceParticipations")) != 0 {
		t.Fatal("discovery stops at the first region that accepts the token")
	}
	// selling_partner_id is required
	if _, err := a.Exchange(context.Background(), Callback{Query: url.Values{"spapi_oauth_code": {"x"}}}); !apperr.HasCode(err, "amazon_seller_missing") {
		t.Fatalf("missing seller: %v", err)
	}
	// refresh keeps the refresh token (LWA does not rotate it), account and region
	ng, err := a.Refresh(context.Background(), g)
	lvMustNoErr(t, err)
	if ng.AccessToken != "Atza|IwEBIA-test-access-2" || ng.RefreshToken != g.RefreshToken || ng.AccountID != "A3SELLERTEST" || ng.Extra["region"] != "eu" {
		t.Fatalf("refreshed %+v", ng)
	}
	// a revoked refresh token is ErrUnauthorized (the owner reconnects)
	f.on("POST", "/auth/o2/token", f.raw(400, `{"error":"invalid_grant","error_description":"The request has an invalid grant parameter : refresh_token"}`))
	if _, err := a.Refresh(context.Background(), g); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked: %v", err)
	}
	// an account with no reachable marketplace cannot connect
	f.on("POST", "/auth/o2/token", f.file(200, "amazon", "lwa_token.json"))
	f.on("GET", "/eu/sellers/v1/marketplaceParticipations", f.file(403, "amazon", "error_access_denied.json"))
	f.on("GET", "/fe/sellers/v1/marketplaceParticipations", f.raw(200, `{"payload":[]}`))
	if _, err := a.Exchange(context.Background(), Callback{Query: cb}); !apperr.HasCode(err, "amazon_no_marketplace") {
		t.Fatalf("no marketplace: %v", err)
	}
}

func TestAmazonListOrdersPagesAndMaps(t *testing.T) {
	f := newLVFake(t)
	path := "/eu/orders/2026-01-01/orders"
	f.on("GET", path, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if r.URL.Query().Get("paginationToken") == "" {
			f.file(200, "amazon", "search_orders_page1.json")(w, r, body)
			return
		}
		f.file(200, "amazon", "search_orders_page2.json")(w, r, body)
	})
	p := amzTestProvider(t, f)
	pg, err := p.ListOrders(context.Background(), OrderQuery{Limit: 50})
	lvMustNoErr(t, err)
	first := f.last("GET", path).Query
	if first.Get("lastUpdatedAfter") != "2026-11-04T06:00:00Z" || first.Get("marketplaceIds") != "A1F83G8C2ARO7P" ||
		first.Get("maxResultsPerPage") != "50" || first.Get("includedData") != "PROCEEDS,FULFILLMENT,PACKAGES,CANCELLATION,RECIPIENT,TAX" {
		t.Fatalf("first page query %v", first) // no BUYER without a PII role
	}
	if !pg.HasMore || len(pg.Items) != 2 {
		t.Fatalf("page 1: %d items more=%v", len(pg.Items), pg.HasMore)
	}
	o := pg.Items[0]
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if o.ExternalID != "202-1234567-1234567" || o.Status != OrderPaid || o.PaymentStatus != PaymentPaid || !o.PlatformCollected ||
		o.FulfilledByChannel || o.Currency != "GBP" || o.Total.Minor != 3697 || o.Shipping.Minor != 399 || o.Tax.Minor != 0 {
		t.Fatalf("order 1 %+v", o)
	}
	l := o.Lines[0]
	if l.ExternalVariantID != "DT-SCARF-RED" || l.ExternalListingID != "B0TESTASIN1" || l.Quantity != 2 || l.UnitPrice.Minor != 1749 || l.Discount.Minor != 200 {
		t.Fatalf("line %+v", l)
	}
	if !o.Customer.Masked || o.Customer.Name != "" || o.ShippingAddress.City != "London" || o.ShippingAddress.PostCode != "E1 6AN" || o.ShippingAddress.Line1 != "" {
		t.Fatalf("PII without a role: %+v %+v", o.Customer, o.ShippingAddress)
	}
	fba := pg.Items[1]
	if err := fba.Validate(); err != nil {
		t.Fatal(err)
	}
	if !fba.FulfilledByChannel || fba.Status != OrderDelivered || fba.Tax.Minor != 400 || fba.Lines[0].UnitPrice.Minor != 667 ||
		fba.Lines[0].Discount.Minor != 1 || len(fba.Fulfillments) != 1 || !fba.Fulfillments[0].ByChannel || fba.Fulfillments[0].Status != "delivered" {
		t.Fatalf("FBA order %+v", fba)
	}
	// page 2 replays the same window with the pagination token
	pg2, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next, Limit: 50})
	lvMustNoErr(t, err)
	second := f.last("GET", path).Query
	if second.Get("paginationToken") != "2YgYW55IGNhcm5hbCBwbGVhc3VyZS4" || second.Get("lastUpdatedAfter") != first.Get("lastUpdatedAfter") {
		t.Fatalf("page 2 query %v", second)
	}
	if pg2.HasMore || len(pg2.Items) != 1 {
		t.Fatalf("page 2 %+v", pg2)
	}
	c := pg2.Items[0]
	if err := c.Validate(); err != nil {
		t.Fatalf("cancelled order must still validate: %v", err)
	}
	if c.Status != OrderCancelled || c.CancelReason != "Buyer requested cancellation" || c.Total.Minor != 0 {
		t.Fatalf("cancelled %+v", c)
	}
	// the next window starts at Amazon's lastUpdatedBefore
	var cur amzOrderCursor
	lvMustNoErr(t, lvDecodeCursor(pg2.Next, &cur))
	if cur.After != "2026-12-04T05:58:00Z" || cur.Token != "" {
		t.Fatalf("next window %+v", cur)
	}
	// an expired pagination token restarts the window instead of failing the sync
	f.on("GET", path, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if r.URL.Query().Get("paginationToken") != "" {
			f.file(400, "amazon", "error_invalid_token.json")(w, r, body)
			return
		}
		f.file(200, "amazon", "search_orders_page2.json")(w, r, body)
	})
	pg3, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next})
	lvMustNoErr(t, err)
	if len(pg3.Items) != 1 {
		t.Fatalf("restart %+v", pg3)
	}
	// a PII role alone is not enough: without the retention connect enforces, BUYER is never asked for
	noRetention := amzTestProvider(t, f, func(c *Config) { c.Grant.Extra["pii_role"] = "true" })
	tooLong := amzTestProvider(t, f, func(c *Config) { c.Grant.Extra["pii_role"] = "true"; c.PIIRetentionDays = 90 })
	if noRetention.pii || tooLong.pii || strings.Contains(noRetention.amzIncluded(), "BUYER") {
		t.Fatal("a PII role without the 30-day retention requested buyer data")
	}
	// with a PII role (and the retention) the buyer is requested and filled
	pii := amzTestProvider(t, f, func(c *Config) { c.Grant.Extra["pii_role"] = "true"; c.PIIRetentionDays = AmazonPIIRetentionDays })
	f.on("GET", "/eu/orders/2026-01-01/orders/202-1234567-1234567", f.file(200, "amazon", "get_order.json"))
	got, err := pii.GetOrder(context.Background(), "202-1234567-1234567")
	lvMustNoErr(t, err)
	if q := f.last("GET", "/eu/orders/2026-01-01/orders/202-1234567-1234567").Query; !strings.HasSuffix(q.Get("includedData"), ",BUYER") {
		t.Fatalf("pii includedData %v", q)
	}
	if got.Customer.Masked || got.Customer.Name != "Ayesha Rahman" || got.ShippingAddress.Line1 != "1 Brick Lane" || !got.ShippingAddress.IsComplete {
		t.Fatalf("pii order %+v", got)
	}
	if _, err := pii.GetOrder(context.Background(), "202-0000000-9999999"); !apperr.IsNotFound(err) {
		t.Fatalf("unknown order: %v", err)
	}
}

func TestAmazonOrderStatusTable(t *testing.T) {
	mk := func(fs string, delivered bool) amzOrder {
		var o amzOrder
		pk := ""
		if delivered {
			pk = `,"packages":[{"packageReferenceId":"1","packageStatus":{"status":"DELIVERED"}}]`
		}
		lvMustNoErr(t, json.Unmarshal([]byte(`{"fulfillment":{"fulfillmentStatus":"`+fs+`"}`+pk+`}`), &o))
		return o
	}
	for _, c := range []struct {
		fs        string
		delivered bool
		st, pay   string
	}{
		{"PENDING", false, OrderPending, PaymentPending}, {"PENDING_AVAILABILITY", false, OrderPending, PaymentPending},
		{"UNSHIPPED", false, OrderPaid, PaymentPaid}, {"PARTIALLY_SHIPPED", false, OrderProcessing, PaymentPaid},
		{"SHIPPED", false, OrderShipped, PaymentPaid}, {"SHIPPED", true, OrderDelivered, PaymentPaid},
		{"CANCELLED", false, OrderCancelled, PaymentPending}, {"UNFULFILLABLE", false, OrderPending, PaymentPending},
	} {
		st, pay := amzOrderStatus(mk(c.fs, c.delivered))
		if st != c.st || pay != c.pay {
			t.Errorf("%s delivered=%v → %s/%s, want %s/%s", c.fs, c.delivered, st, pay, c.st, c.pay)
		}
	}
}

func TestAmazonThrottlingAndErrors(t *testing.T) {
	f := newLVFake(t)
	path := "/eu/orders/2026-01-01/orders"
	f.on("GET", path, f.raw(429, string(lvFixture(t, "amazon", "error_quota.json")), "x-amzn-RateLimit-Limit", "0.0056"))
	p := amzTestProvider(t, f)
	_, err := p.ListOrders(context.Background(), OrderQuery{})
	if d, ok := RetryAfterOf(err); !ok || d != 179*time.Second {
		t.Fatalf("throttled: %v (%v)", err, d) // ⌈1/0.0056⌉ s from x-amzn-RateLimit-Limit
	}
	f.on("GET", path, f.raw(429, string(lvFixture(t, "amazon", "error_quota.json"))))
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !IsRetryable(err) {
		t.Fatalf("429 without header: %v", err)
	}
	f.on("GET", path, f.raw(503, `{"errors":[{"code":"ServiceUnavailable","message":"busy"}]}`))
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !IsRetryable(err) {
		t.Fatalf("503: %v", err)
	}
	f.on("GET", path, f.file(403, "amazon", "error_token_expired.json"))
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired token: %v", err)
	}
	f.on("GET", path, f.file(403, "amazon", "error_access_denied.json"))
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !apperr.HasCode(err, "channel_forbidden") {
		t.Fatalf("missing role: %v", err)
	}
	if _, err := p.ListOrders(context.Background(), OrderQuery{Cursor: "%%%"}); !apperr.HasCode(err, "invalid_cursor") {
		t.Fatalf("bad cursor: %v", err)
	}
	// unsupported capabilities and revoke
	if _, err := p.SearchOffers(context.Background(), OfferQuery{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("amazon has no sourcing")
	}
	if err := p.Revoke(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatal("SP-API has no token revocation")
	}
	prof, _ := ProfileOf(PlatformAmazon)
	if p.Platform() != PlatformAmazon || len(p.Capabilities()) != len(prof.Capabilities) {
		t.Fatal("capabilities must be the profile's")
	}
	// missing region or marketplaces → reconnect
	g := amzTestGrant()
	g.Extra = map[string]string{"region": "xx", "marketplace_ids": "A1F83G8C2ARO7P"}
	if _, err := newAmazon(Config{Grant: g}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("bad region: %v", err)
	}
	g.Extra = map[string]string{"region": "eu"}
	if _, err := newAmazon(Config{Grant: g}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("no marketplaces: %v", err)
	}
}

func TestAmazonConfirmShipment(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/eu/orders/2026-01-01/orders/202-1234567-1234567", f.file(200, "amazon", "get_order.json"))
	f.on("POST", "/eu/orders/v0/orders/202-1234567-1234567/shipmentConfirmation", f.raw(204, ""))
	p := amzTestProvider(t, f)
	ful, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "202-1234567-1234567", Carrier: "Royal Mail",
		TrackingNumber: "RM123456789GB", Ref: "ship-1"})
	lvMustNoErr(t, err)
	var body struct {
		MarketplaceID string `json:"marketplaceId"`
		PackageDetail struct {
			PackageReferenceID string `json:"packageReferenceId"`
			CarrierCode        string `json:"carrierCode"`
			CarrierName        string `json:"carrierName"`
			TrackingNumber     string `json:"trackingNumber"`
			ShipDate           string `json:"shipDate"`
			OrderItems         []struct {
				OrderItemID string `json:"orderItemId"`
				Quantity    int64  `json:"quantity"`
			} `json:"orderItems"`
		} `json:"packageDetail"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/eu/orders/v0/orders/202-1234567-1234567/shipmentConfirmation").Body, &body))
	pd := body.PackageDetail
	if body.MarketplaceID != "A1F83G8C2ARO7P" || pd.PackageReferenceID != "1" || pd.CarrierCode != "Royal Mail" || pd.CarrierName != "" ||
		pd.TrackingNumber != "RM123456789GB" || pd.ShipDate != "2026-12-04T06:00:00Z" || len(pd.OrderItems) != 1 ||
		pd.OrderItems[0].OrderItemID != "12345678901234" || pd.OrderItems[0].Quantity != 2 {
		t.Fatalf("confirmShipment body %+v", body)
	}
	if ful.Status != "shipped" || ful.TrackingNumber != "RM123456789GB" {
		t.Fatalf("fulfillment %+v", ful)
	}
	// a local courier is sent as Other with its name
	_, err = p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "202-1234567-1234567", Carrier: "Pathao", TrackingNumber: "PTH-1"})
	lvMustNoErr(t, err)
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/eu/orders/v0/orders/202-1234567-1234567/shipmentConfirmation").Body, &body))
	if body.PackageDetail.CarrierCode != "Other" || body.PackageDetail.CarrierName != "Pathao" {
		t.Fatalf("other carrier %+v", body.PackageDetail)
	}
	if _, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "202-1234567-1234567"}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("tracking required: %v", err)
	}
	// FBA orders are Amazon's to ship; a retry with an existing tracking number does not post again
	f.on("GET", "/eu/orders/2026-01-01/orders/202-7654321-7654321", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		var page struct {
			Orders []json.RawMessage `json:"orders"`
		}
		_ = json.Unmarshal(lvFixture(t, "amazon", "search_orders_page1.json"), &page)
		_, _ = w.Write([]byte(`{"order":` + string(page.Orders[1]) + `}`))
	})
	if _, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "202-7654321-7654321", TrackingNumber: "X"}); !apperr.HasCode(err, "channel_fulfils") {
		t.Fatalf("FBA: %v", err)
	}
}

func TestAmazonListingsAndInventory(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/eu/listings/2021-08-01/items/A3SELLERTEST", f.file(200, "amazon", "search_listings.json"))
	p := amzTestProvider(t, f)
	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 50})
	lvMustNoErr(t, err)
	q := f.last("GET", "/eu/listings/2021-08-01/items/A3SELLERTEST").Query
	if q.Get("pageSize") != "20" || q.Get("marketplaceIds") != "A1F83G8C2ARO7P" || q.Get("includedData") != "summaries,offers,fulfillmentAvailability" {
		t.Fatalf("search query %v", q)
	}
	if !pg.HasMore || len(pg.Items) != 2 || pg.Next != "xsdflkj324lkjsdlkj3423klkjsdfkljlk2j34klj2l3k4jlksdjl234" {
		t.Fatalf("page %+v", pg)
	}
	l := pg.Items[0]
	if l.ExternalID != "DT-SCARF-RED" || l.Status != ListingActive || l.Title != "Jamdani cotton scarf" || l.URL != "https://www.amazon.co.uk/dp/B0TESTASIN1" ||
		l.Variants[0].Price.Minor != 1749 || l.Variants[0].Price.Currency != "GBP" || *l.Variants[0].Available != 12 || l.Variants[0].InventoryItemID != "X00TEST001" {
		t.Fatalf("listing %+v", l)
	}
	if pg.Items[1].Status != ListingPaused || pg.Items[1].Variants[0].Available != nil || !pg.Items[1].Variants[0].ChannelHeld || l.Variants[0].ChannelHeld {
		t.Fatalf("FBA-only listing %+v", pg.Items[1]) // Amazon holds the FBA stock: connect marks the link and never pushes to it
	}
	// create: an offer on an existing product matched by GTIN
	sku := "/eu/listings/2021-08-01/items/A3SELLERTEST/DT-SCARF-BLUE"
	items := "/eu/listings/2021-08-01/items/A3SELLERTEST/"
	f.on("GET", sku, f.raw(200, `{"sku":"DT-SCARF-BLUE","fulfillmentAvailability":[{"fulfillmentChannelCode":"DEFAULT","quantity":5}]}`))
	f.on("GET", items+"DT-SCARF-RED", f.raw(200, `{"sku":"DT-SCARF-RED","fulfillmentAvailability":[{"fulfillmentChannelCode":"DEFAULT","quantity":12}]}`))
	f.on("GET", items+"DT-CUSHION", f.raw(200, `{"sku":"DT-CUSHION","fulfillmentAvailability":[{"fulfillmentChannelCode":"AMAZON_EU","quantity":40}]}`))
	f.on("PUT", sku, f.file(200, "amazon", "listing_accepted.json"))
	qty := int64(5)
	in := ListingInput{Ref: "prod-1", Title: "Jamdani scarf blue", Variants: []VariantInput{{Ref: "v1", SKU: "DT-SCARF-BLUE", Barcode: "5012345678900",
		Price: money.New(1899, "GBP"), Quantity: &qty}}}
	got, err := p.UpsertListing(context.Background(), in)
	lvMustNoErr(t, err)
	var put struct {
		ProductType  string                     `json:"productType"`
		Requirements string                     `json:"requirements"`
		Attributes   map[string]json.RawMessage `json:"attributes"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("PUT", sku).Body, &put))
	if put.ProductType != "PRODUCT" || put.Requirements != "LISTING_OFFER_ONLY" ||
		!strings.Contains(string(put.Attributes["externally_assigned_product_identifier"]), `"type":"ean","value":"5012345678900"`) ||
		!strings.Contains(string(put.Attributes["purchasable_offer"]), `"value_with_tax":18.99`) ||
		!strings.Contains(string(put.Attributes["fulfillment_availability"]), `"quantity":5`) ||
		!strings.Contains(string(put.Attributes["condition_type"]), "new_new") {
		t.Fatalf("PUT body %s", f.last("PUT", sku).Body)
	}
	if got.ExternalID != "DT-SCARF-BLUE" || got.Variants[0].ExternalID != "DT-SCARF-BLUE" {
		t.Fatalf("created %+v", got)
	}
	// update: a PATCH with the price (and quantity)
	f.on("PATCH", sku, f.file(200, "amazon", "listing_accepted.json"))
	in.Variants[0].ExternalID, in.Variants[0].Price, in.Variants[0].Quantity = "DT-SCARF-BLUE", money.New(1999, "GBP"), nil
	_, err = p.UpsertListing(context.Background(), in)
	lvMustNoErr(t, err)
	var patch struct {
		ProductType string `json:"productType"`
		Patches     []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"patches"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("PATCH", sku).Body, &patch))
	if len(patch.Patches) != 1 || patch.Patches[0].Op != "replace" || patch.Patches[0].Path != "/attributes/purchasable_offer" ||
		!strings.Contains(string(patch.Patches[0].Value), "19.99") {
		t.Fatalf("PATCH body %s", f.last("PATCH", sku).Body)
	}
	// Amazon's INVALID submission is the owner's to fix
	f.on("PUT", sku, f.file(200, "amazon", "listing_invalid.json"))
	in.Variants[0].ExternalID = ""
	if _, err := p.UpsertListing(context.Background(), in); !apperr.HasCode(err, "listing_invalid") || !strings.Contains(err.Error(), "externally_assigned_product_identifier") {
		t.Fatalf("invalid: %v", err)
	}
	// no barcode, no ASIN: Amazon cannot match the product
	in.Variants[0].Barcode = ""
	if _, err := p.UpsertListing(context.Background(), in); !apperr.HasCode(err, "amazon_needs_asin") {
		t.Fatalf("no gtin: %v", err)
	}
	in.Variants[0].Options = map[string]string{"asin": "B0TESTASIN9"}
	f.on("PUT", sku, f.file(200, "amazon", "listing_accepted.json"))
	_, err = p.UpsertListing(context.Background(), in)
	lvMustNoErr(t, err)
	if !strings.Contains(string(f.last("PUT", sku).Body), `"merchant_suggested_asin":[{"marketplace_id":"A1F83G8C2ARO7P","value":"B0TESTASIN9"}]`) {
		t.Fatalf("asin body %s", f.last("PUT", sku).Body)
	}
	in.Variants[0].Price = money.BDT(100)
	if _, err := p.UpsertListing(context.Background(), in); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}
	// inventory: one PATCH per SKU; INVALID is permanent; 429 stops the batch
	f.on("PATCH", "/eu/listings/2021-08-01/items/A3SELLERTEST/GONE", f.file(200, "amazon", "listing_invalid.json"))
	res, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "DT-SCARF-BLUE", Available: 7}, {ExternalVariantID: "GONE", Available: 1},
		{ExternalVariantID: "", Available: 1}})
	lvMustNoErr(t, err)
	if res[0].Error != "" || res[0].Available != 7 || res[1].Error == "" || !res[1].Permanent || !res[2].Permanent {
		t.Fatalf("inventory results %+v", res)
	}
	if !strings.Contains(string(f.last("PATCH", sku).Body), `"path":"/attributes/fulfillment_availability","value":[{"fulfillment_channel_code":"DEFAULT","quantity":7}]`) {
		t.Fatalf("inventory patch %s", f.last("PATCH", sku).Body)
	}
	f.on("PATCH", sku, f.raw(429, `{"errors":[{"code":"QuotaExceeded","message":"x"}]}`, "x-amzn-RateLimit-Limit", "5"))
	if _, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "DT-SCARF-BLUE", Available: 1}}); !IsRetryable(err) {
		t.Fatalf("throttled push: %v", err)
	}
	// an FBA SKU is never written: a DEFAULT quantity would turn Amazon's offer into a merchant-fulfilled one
	f.on("PATCH", items+"DT-CUSHION", f.file(200, "amazon", "listing_accepted.json"))
	res, err = p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "DT-CUSHION", Available: 3}})
	lvMustNoErr(t, err)
	if res[0].Error != "" || !res[0].ChannelHeld || len(f.all("PATCH", items+"DT-CUSHION")) != 0 {
		t.Fatalf("FBA SKU must not be pushed (and is reported channel-held): %+v", res)
	}
	q3 := int64(3)
	_, err = p.UpsertListing(context.Background(), ListingInput{Title: "Cushion", Variants: []VariantInput{{ExternalID: "DT-CUSHION", SKU: "DT-CUSHION",
		Price: money.New(700, "GBP"), Quantity: &q3}}})
	lvMustNoErr(t, err)
	if b := string(f.last("PATCH", items+"DT-CUSHION").Body); strings.Contains(b, "fulfillment_availability") || !strings.Contains(b, "purchasable_offer") {
		t.Fatalf("FBA price update without quantity: %s", b)
	}
	// pause = quantity 0 on every SKU of the listing; activate is the next push
	f.on("PATCH", sku, f.file(200, "amazon", "listing_accepted.json"))
	f.on("PATCH", "/eu/listings/2021-08-01/items/A3SELLERTEST/DT-SCARF-RED", f.file(200, "amazon", "listing_accepted.json"))
	n := len(f.all("PATCH", items+"DT-CUSHION"))
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "DT-SCARF-BLUE,DT-SCARF-RED,DT-CUSHION", ListingPaused))
	if len(f.all("PATCH", items+"DT-CUSHION")) != n {
		t.Fatal("pause leaves FBA SKUs to Amazon")
	}
	if !strings.Contains(string(f.last("PATCH", "/eu/listings/2021-08-01/items/A3SELLERTEST/DT-SCARF-RED").Body), `"quantity":0`) {
		t.Fatal("pause sets quantity 0")
	}
	before := len(f.paths())
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "DT-SCARF-BLUE", ListingActive))
	if len(f.paths()) != before {
		t.Fatal("activate does not call Amazon")
	}
}

func TestAmazonFBAInventory(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/eu/fba/inventory/v1/summaries", f.file(200, "amazon", "fba_summaries.json"))
	p := amzTestProvider(t, f)
	levels, err := p.GetInventory(context.Background(), []string{"DT-CUSHION"})
	lvMustNoErr(t, err)
	q := f.last("GET", "/eu/fba/inventory/v1/summaries").Query
	if q.Get("details") != "true" || q.Get("granularityType") != "Marketplace" || q.Get("granularityId") != "A1F83G8C2ARO7P" || q.Get("sellerSkus") != "DT-CUSHION" {
		t.Fatalf("fba query %v", q)
	}
	if len(levels) != 1 || levels[0].ExternalVariantID != "DT-CUSHION" || levels[0].Available != 37 || levels[0].LocationID != "FBA:A1F83G8C2ARO7P" {
		t.Fatalf("levels %+v", levels)
	}
	// more than 50 SKUs are split into calls of 50
	skus := make([]string, 120)
	for i := range skus {
		skus[i] = "S" + strings.Repeat("x", i%3)
	}
	_, err = p.GetInventory(context.Background(), skus)
	lvMustNoErr(t, err)
	if n := len(f.all("GET", "/eu/fba/inventory/v1/summaries")); n != 1+3 {
		t.Fatalf("calls %d", n)
	}
}

func TestAmazonPayoutsFromSettlementGroups(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/eu/finances/v0/financialEventGroups", f.file(200, "amazon", "financial_event_groups.json"))
	f.on("GET", "/eu/finances/v0/financialEventGroups/GRP-CLOSED-1/financialEvents", f.file(200, "amazon", "financial_events.json"))
	p := amzTestProvider(t, f)
	pg, err := p.ListPayouts(context.Background(), PayoutQuery{})
	lvMustNoErr(t, err)
	if q := f.last("GET", "/eu/finances/v0/financialEventGroups").Query; q.Get("FinancialEventGroupStartedAfter") != "2026-09-05T06:00:00Z" {
		t.Fatalf("payout window %v", q)
	}
	if len(pg.Items) != 1 || pg.HasMore {
		t.Fatalf("only the closed group is a payout: %+v", pg)
	}
	po := pg.Items[0]
	if err := po.Validate(); err != nil {
		t.Fatal(err)
	}
	// gross 34.98 + 3.99; fees 5.25 commission − 0.80 refunded commission (+ 0.0042 rounds to 0); shipping 0.60;
	// refunds 6.67; net 25.25 → adjustments −2.00 (the promotion)
	if po.ExternalID != "GRP-CLOSED-1" || po.Status != PayoutPaidOut || po.Currency != "GBP" || po.Gross.Minor != 3897 || po.Fees.Minor != 445 ||
		po.Shipping.Minor != 60 || po.Refunds.Minor != 667 || po.Net.Minor != 2525 || po.Adjustments.Minor != -200 || po.PaidAt == nil {
		t.Fatalf("payout %+v", po)
	}
	types := map[string]int64{}
	for _, l := range po.Lines {
		types[l.Type] += l.Amount.Minor
	}
	if types[PayoutSale] != 3897 || types[PayoutFee] != -445 || types[PayoutShipping] != -60 || types[PayoutRefund] != -667 || types[PayoutAdjustment] != -200 {
		t.Fatalf("lines %v", types)
	}
	// the open group pins the next window to its start
	var c amzPayoutCursor
	lvMustNoErr(t, lvDecodeCursor(pg.Next, &c))
	if c.After != "2026-11-29T00:00:00Z" {
		t.Fatalf("next payout window %+v", c)
	}
	for _, s := range []struct{ in, want string }{{"Succeeded", PayoutPaidOut}, {"Processing", PayoutInTransit}, {"Failed", PayoutFailed}, {"", PayoutScheduled}} {
		if got := amzPayoutStatus(s.in); got != s.want {
			t.Errorf("%s → %s", s.in, got)
		}
	}
}
