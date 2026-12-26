package commerce

// Contract tests for the Shopify adapter. Request/response shapes follow the official documentation (accessed
// 2026-12-04):
//   - OAuth: https://shopify.dev/docs/apps/build/authentication-authorization/access-tokens/authorization-code-grant
//     and .../access-tokens/offline-access-tokens (expiring=1, refresh_token rotation)
//   - GraphQL Admin API 2026-10: https://shopify.dev/docs/api/admin-graphql/2026-10 (orders, productSet,
//     productUpdate, productVariantsBulkUpdate, inventorySetQuantities @idempotent + changeFromQuantity,
//     fulfillmentCreate, shopifyPaymentsAccount.payouts, appUninstall)
//   - Rate limits: https://shopify.dev/docs/apps/build/apis/graphql-admin/rate-limits (extensions.cost.throttleStatus)
//   - Webhooks: https://shopify.dev/docs/apps/build/webhooks/subscribe/https and the compliance payloads at
//     https://shopify.dev/docs/apps/build/compliance/privacy-law-compliance
// No test calls a real endpoint.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

const shopifyTestShop = "dhaka-threads.myshopify.com"

func shopifyFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "shopify", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type shopifyCall struct {
	Op, Query, Path string
	Vars            map[string]any
	Header          http.Header
}

// shopifyGQL is an httptest GraphQL Admin endpoint answering per operation name.
type shopifyGQL struct {
	t        *testing.T
	mu       sync.Mutex
	calls    []shopifyCall
	handlers map[string]func(c shopifyCall) string
	srv      *httptest.Server
}

var shopifyOpRe = regexp.MustCompile(`(?:query|mutation)\s+(\w+)`)

func newShopifyGQL(t *testing.T) *shopifyGQL {
	g := &shopifyGQL{t: t, handlers: map[string]func(c shopifyCall) string{}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("request body is not JSON: %s", b)
		}
		op := ""
		if m := shopifyOpRe.FindStringSubmatch(body.Query); m != nil {
			op = m[1]
		}
		c := shopifyCall{Op: op, Query: body.Query, Path: r.URL.Path, Vars: body.Variables, Header: r.Header.Clone()}
		g.mu.Lock()
		g.calls = append(g.calls, c)
		h := g.handlers[op]
		g.mu.Unlock()
		if h == nil {
			t.Errorf("unexpected operation %q", op)
			http.Error(w, "unexpected", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, h(c))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *shopifyGQL) on(op string, h func(c shopifyCall) string) {
	g.mu.Lock()
	g.handlers[op] = h
	g.mu.Unlock()
}
func (g *shopifyGQL) count(op string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c.Op == op || op == "" {
			n++
		}
	}
	return n
}
func (g *shopifyGQL) last(op string) shopifyCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := len(g.calls) - 1; i >= 0; i-- {
		if g.calls[i].Op == op {
			return g.calls[i]
		}
	}
	g.t.Fatalf("no %s call", op)
	return shopifyCall{}
}

func shopifyTestProvider(t *testing.T, g *shopifyGQL, clk *clock.Fixed) *shopifyProvider {
	t.Helper()
	p, err := newShopifyProvider(Config{Config: ikit.Config{BaseURL: g.srv.URL, Clock: clk, HTTP: g.srv.Client()},
		Grant: Grant{AccessToken: "shpat_test_token", AccountID: shopifyTestShop, ShopDomain: shopifyTestShop}})
	if err != nil {
		t.Fatal(err)
	}
	return p.(*shopifyProvider)
}

const shopifyShopBDT = `{"data":{"shop":{"id":"gid://shopify/Shop/1","name":"Dhaka Threads","myshopifyDomain":"dhaka-threads.myshopify.com","currencyCode":"BDT","ianaTimezone":"Asia/Dhaka","billingAddress":{"countryCodeV2":"BD"}}}}`

func TestShopifyRegisteredAndRefusesWithoutCredentials(t *testing.T) {
	a, ok := Lookup(PlatformShopify)
	if !ok || a.Provider == nil || a.Authorizer == nil || a.Verifier == nil {
		t.Fatalf("shopify adapter not registered: %+v", a)
	}
	if _, err := newShopifyAuth(Config{}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("authorizer without app credentials: %v", err)
	}
	if _, err := newShopifyProvider(Config{ShopDomain: shopifyTestShop}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("provider without token: %v", err)
	}
	if _, err := newShopifyProvider(Config{Grant: Grant{AccessToken: "x"}, ShopDomain: "evil.example.com"}); err == nil {
		t.Fatal("provider accepted a non-myshopify shop")
	}
	for _, bad := range []string{"evil.com", "dhaka.myshopify.com.evil.com", "-x.myshopify.com", "a b.myshopify.com", "https://x.myshopify.com/../y"} {
		if _, err := shopifyShop(bad); err == nil {
			t.Errorf("shop %q accepted", bad)
		}
	}
	if s, err := shopifyShop(" https://Dhaka-Threads.myshopify.com/ "); err != nil || s != shopifyTestShop {
		t.Fatalf("normalise: %q %v", s, err)
	}
	if s, _ := shopifyShop("dhaka-threads"); s != shopifyTestShop {
		t.Fatalf("bare handle: %q", s)
	}
}

// shopifySignQuery is an independent implementation of the documented callback HMAC (hex of HMAC-SHA256 over the
// sorted "k=v&..." string without hmac).
func shopifySignQuery(q url.Values, secret string) string {
	keys := []string{}
	for k := range q {
		if k != "hmac" {
			keys = append(keys, k)
		}
	}
	for i := range keys { // tiny insertion sort keeps the test independent of the code under test
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	parts := []string{}
	for _, k := range keys {
		parts = append(parts, k+"="+q.Get(k))
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strings.Join(parts, "&")))
	return hex.EncodeToString(m.Sum(nil))
}

func TestShopifyAuthorizeCallbackHMACAndTokens(t *testing.T) {
	clk := clock.NewFixed(epoch)
	var tokenCalls []map[string]any
	var mu sync.Mutex
	refreshStatus := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/admin/oauth/access_token" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("token request %s %s %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		tokenCalls = append(tokenCalls, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if b["grant_type"] == "refresh_token" {
			if refreshStatus != http.StatusOK {
				w.WriteHeader(refreshStatus)
				_, _ = io.WriteString(w, `{"error":"invalid_request","error_description":"refresh token is invalid"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"shpat_rotated","scope":"read_products,write_products","expires_in":3600,"refresh_token":"shprt_rotated","refresh_token_expires_in":7776000}`)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"shpat_first","scope":"read_products,write_products,read_orders","expires_in":3600,"refresh_token":"shprt_first","refresh_token_expires_in":7776000}`)
	}))
	defer srv.Close()
	cfg := Config{Config: ikit.Config{BaseURL: srv.URL, Clock: clk, HTTP: srv.Client()}, ShopDomain: shopifyTestShop,
		App: AppCredentials{ClientID: "owletly-client-id", ClientSecret: "shpss_test_secret"}}
	au, err := newShopifyAuth(cfg)
	if err != nil {
		t.Fatal(err)
	}
	prof, _ := ProfileOf(PlatformShopify)
	raw, err := au.AuthorizeURL(AuthRequest{State: "st-123", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback",
		Scopes: prof.Scopes, ShopDomain: "dhaka-threads"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if u.Path != "/admin/oauth/authorize" || q.Get("client_id") != "owletly-client-id" || q.Get("state") != "st-123" ||
		q.Get("redirect_uri") != "https://app.owletly.com/public/v1/connect/oauth/callback" {
		t.Fatalf("authorize url %s", raw)
	}
	scopes := strings.Split(q.Get("scope"), ",")
	if !containsString(scopes, "read_orders") || !containsString(scopes, "write_inventory") || !containsString(scopes, "read_locations") {
		t.Fatalf("scopes %v", scopes)
	}
	if _, err := au.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "https://x", ShopDomain: "evil.com"}); err == nil {
		t.Fatal("authorize accepted a foreign shop")
	}

	cb := url.Values{"code": {"0907a61c0c8d55e99db179b68161bc00"}, "host": {"YWRtaW4uc2hvcGlmeS5jb20vc3RvcmUvZGhha2E"},
		"shop": {shopifyTestShop}, "state": {"st-123"}, "timestamp": {strconv.FormatInt(epoch.Unix()-30, 10)}}
	cb.Set("hmac", shopifySignQuery(cb, "shpss_test_secret"))
	g, err := au.Exchange(context.Background(), Callback{Query: cb, State: "st-123", ShopDomain: shopifyTestShop})
	if err != nil {
		t.Fatal(err)
	}
	if g.AccessToken != "shpat_first" || g.RefreshToken != "shprt_first" || g.AccountID != shopifyTestShop || g.ShopDomain != shopifyTestShop ||
		g.ExpiresAt == nil || !g.ExpiresAt.Equal(epoch.Add(time.Hour)) || len(g.Scopes) != 3 {
		t.Fatalf("grant %+v", g)
	}
	first := tokenCalls[0]
	if first["client_id"] != "owletly-client-id" || first["client_secret"] != "shpss_test_secret" || first["code"] != "0907a61c0c8d55e99db179b68161bc00" ||
		first["expiring"] != float64(1) {
		t.Fatalf("code exchange body %v", first)
	}

	// refused before any network call: tampered HMAC, another shop, a stale callback, a state mismatch
	bad := func(mut func(url.Values), resign bool, want string) {
		t.Helper()
		v := url.Values{}
		for k, x := range cb {
			v[k] = append([]string(nil), x...)
		}
		mut(v)
		if resign {
			v.Set("hmac", shopifySignQuery(v, "shpss_test_secret"))
		}
		n := len(tokenCalls)
		if _, err := au.Exchange(context.Background(), Callback{Query: v, State: "st-123"}); err == nil || (want != "" && !apperr.HasCode(err, want)) {
			t.Errorf("want %s, got %v", want, err)
		}
		if len(tokenCalls) != n {
			t.Error("token endpoint called for a refused callback")
		}
	}
	bad(func(v url.Values) { v.Set("code", "other") }, false, "")
	bad(func(v url.Values) { v.Set("hmac", strings.Repeat("0", 64)) }, false, "")
	bad(func(v url.Values) { v.Set("shop", "other-shop.myshopify.com") }, true, "shopify_shop_mismatch")
	bad(func(v url.Values) { v.Set("timestamp", strconv.FormatInt(epoch.Add(-2*time.Hour).Unix(), 10)) }, true, "shopify_callback_expired")
	bad(func(v url.Values) { v.Set("state", "forged") }, true, "invalid_state")

	// refresh rotates both tokens
	ng, err := au.Refresh(context.Background(), g)
	if err != nil || ng.AccessToken != "shpat_rotated" || ng.RefreshToken != "shprt_rotated" || ng.AccountID != shopifyTestShop {
		t.Fatalf("refresh %+v %v", ng, err)
	}
	if last := tokenCalls[len(tokenCalls)-1]; last["grant_type"] != "refresh_token" || last["refresh_token"] != "shprt_first" {
		t.Fatalf("refresh body %v", last)
	}
	refreshStatus = http.StatusBadRequest
	if _, err := au.Refresh(context.Background(), ng); !apperr.HasCode(err, ErrUnauthorized.Code) {
		t.Fatalf("refused refresh: %v", err)
	}
	if _, err := au.Refresh(context.Background(), Grant{AccessToken: "x", ShopDomain: shopifyTestShop}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-expiring token refresh: %v", err)
	}
}

func TestShopifyQueryMessageEscaping(t *testing.T) {
	q := url.Values{"hmac": {"x"}, "signature": {"y"}, "b": {"1&2%"}, "a=b": {"c"}, "ids[]": {"1", "2"}}
	if got := shopifyQueryMessage(q); got != `a%3Db=c&b=1%262%25&ids[]=["1", "2"]` {
		t.Fatalf("message %q", got)
	}
}

func TestShopifyGraphQLHeadersThrottleAndErrors(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	g.on("owletlyShop", func(c shopifyCall) string { return shopifyShopBDT })
	p := shopifyTestProvider(t, g, clk)
	acct, err := p.Account(context.Background())
	if err != nil || acct.ExternalID != shopifyTestShop || acct.Currency != "BDT" || acct.Country != "BD" || acct.Name != "Dhaka Threads" {
		t.Fatalf("account %+v %v", acct, err)
	}
	c := g.last("owletlyShop")
	if c.Path != "/admin/api/2026-10/graphql.json" || c.Header.Get("X-Shopify-Access-Token") != "shpat_test_token" ||
		!strings.HasPrefix(c.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("request %+v", c)
	}

	// THROTTLED: retry after (requested − available) / restoreRate = (202 − 2) / 100 s
	g.on("owletlyPrimaryLocation", func(shopifyCall) string { return string(shopifyFixture(t, "throttled.json")) })
	_, err = p.primaryLocation(context.Background())
	d, ok := RetryAfterOf(err)
	if !ok || d != 2*time.Second || !IsRetryable(err) {
		t.Fatalf("throttled: %v %v", d, err)
	}
	// the bucket is known to be empty: the next call is deferred without being sent
	n := g.count("")
	_, err = p.primaryLocation(context.Background())
	if d, ok := RetryAfterOf(err); !ok || d <= 0 || g.count("") != n {
		t.Fatalf("preflight: %v %v (calls %d → %d)", d, err, n, g.count(""))
	}
	clk.Advance(3 * time.Second)
	g.on("owletlyPrimaryLocation", func(shopifyCall) string {
		return `{"data":{"location":{"id":"gid://shopify/Location/24826418"}},"extensions":{"cost":{"requestedQueryCost":1,"actualQueryCost":1,"throttleStatus":{"maximumAvailable":2000,"currentlyAvailable":1999,"restoreRate":100}}}}`
	})
	if loc, err := p.primaryLocation(context.Background()); err != nil || loc != "gid://shopify/Location/24826418" {
		t.Fatalf("after restore: %q %v", loc, err)
	}

	cases := []struct {
		status int
		body   string
		check  func(error) bool
	}{
		{401, `{"errors":"[API] Invalid API key or access token (unrecognized login or wrong password)"}`, func(e error) bool { return apperr.HasCode(e, ErrUnauthorized.Code) }},
		{503, `{}`, IsRetryable},
		{429, `{}`, func(e error) bool { _, ok := RetryAfterOf(e); return ok }},
		{402, `{"errors":"Unavailable Shop"}`, func(e error) bool { return apperr.HasCode(e, "shop_unavailable") }},
		{200, `{"errors":[{"message":"Access denied for orders field.","extensions":{"code":"ACCESS_DENIED"}}]}`, func(e error) bool { return apperr.HasCode(e, "channel_scope_missing") }},
		{200, `{"errors":[{"message":"Field 'x' doesn't exist","extensions":{"code":"undefinedField"}}]}`, func(e error) bool { return apperr.HasCode(e, "shopify_graphql_error") }},
	}
	for i, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		pp, _ := newShopifyProvider(Config{Config: ikit.Config{BaseURL: srv.URL, Clock: clk, HTTP: srv.Client()},
			Grant: Grant{AccessToken: "t", ShopDomain: shopifyTestShop}})
		_, err := pp.GetOrder(context.Background(), "1")
		if !tc.check(err) {
			t.Errorf("case %d (HTTP %d): %v", i, tc.status, err)
		}
		if err != nil && strings.Contains(err.Error(), "shpat") {
			t.Errorf("token leaked in error: %v", err)
		}
		srv.Close()
	}

	// an operator-pinned API version overrides the profile's
	pv, _ := newShopifyProvider(Config{Config: ikit.Config{BaseURL: g.srv.URL, Clock: clk, HTTP: g.srv.Client()}, App: AppCredentials{APIVersion: "2027-01"},
		Grant: Grant{AccessToken: "t", ShopDomain: shopifyTestShop}})
	_, _ = pv.Account(context.Background())
	if g.last("owletlyShop").Path != "/admin/api/2027-01/graphql.json" {
		t.Fatalf("version override: %s", g.last("owletlyShop").Path)
	}
}

func TestShopifyListOrdersPaginationMappingAndCursor(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	g.on("owletlyOrders", func(c shopifyCall) string {
		if c.Vars["after"] == "eyJsYXN0X2lkIjoxMDAyfQ" {
			return string(shopifyFixture(t, "orders_page2.json"))
		}
		return string(shopifyFixture(t, "orders_page1.json"))
	})
	p := shopifyTestProvider(t, g, clk)

	pg, err := p.ListOrders(context.Background(), OrderQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	c := g.last("owletlyOrders")
	if !strings.Contains(c.Query, "sortKey: ID") || c.Vars["first"] != float64(50) || c.Vars["after"] != nil ||
		c.Vars["query"] != "updated_at:>='"+epoch.Add(-30*24*time.Hour).Format(time.RFC3339)+"'" {
		t.Fatalf("first page request %v", c.Vars)
	}
	if !pg.HasMore || len(pg.Items) != 2 { // #1000 is closed history: not part of the first backfill
		t.Fatalf("page 1: more=%v items=%d", pg.HasMore, len(pg.Items))
	}
	a, b := pg.Items[0], pg.Items[1]
	if a.ExternalID != "gid://shopify/Order/1001" || a.Number != "#1001" || a.Status != OrderPaid || a.PaymentStatus != PaymentPaid ||
		!a.PlatformCollected || a.PaymentMethod != "bkash" || a.Currency != "BDT" || a.Total != money.BDT(236000) ||
		a.Shipping != money.BDT(6000) || a.Lines[0].UnitPrice != money.BDT(120000) || a.Lines[0].Discount != money.BDT(10000) ||
		a.Lines[0].Quantity != 2 || a.Lines[0].ExternalVariantID != "gid://shopify/ProductVariant/7001" || a.Lines[0].SKU != "TS-M" ||
		a.Customer.Name != "Ayesha Rahman" || a.Customer.Masked || a.ShippingAddress.Country != "BD" || a.FulfilledByChannel {
		t.Fatalf("order 1001 %+v", a)
	}
	// cash on delivery: the merchant's courier collects; an unallocated free-shipping discount is order discount
	if b.Status != OrderPaid || b.PaymentStatus != PaymentCOD || b.PlatformCollected || b.Discount != money.BDT(6000) ||
		b.Total != money.BDT(85050) || !b.Customer.Masked {
		t.Fatalf("order 1002 %+v", b)
	}
	for _, o := range pg.Items {
		if err := o.Validate(); err != nil {
			t.Fatalf("%s does not validate: %v", o.Number, err)
		}
	}
	pg2, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if c := g.last("owletlyOrders"); c.Vars["after"] != "eyJsYXN0X2lkIjoxMDAyfQ" || c.Vars["query"] != "updated_at:>='"+epoch.Add(-30*24*time.Hour).Format(time.RFC3339)+"'" {
		t.Fatalf("page 2 request %v", c.Vars)
	}
	if pg2.HasMore || len(pg2.Items) != 0 { // #1003 was cancelled before owletly saw it
		t.Fatalf("page 2: %+v", pg2)
	}
	// the next scan starts at min(max updatedAt seen, scan start − overlap)
	sc := openScan(pg2.Next, epoch, 0)
	if sc.Initial || !sc.Since.Equal(time.Date(2026, 12, 4, 5, 45, 0, 0, time.UTC)) || sc.Page != "" {
		t.Fatalf("next cursor %+v", sc)
	}
	find := func(pg Page[ExternalOrder], number string) *ExternalOrder {
		for i := range pg.Items {
			if pg.Items[i].Number == number {
				return &pg.Items[i]
			}
		}
		return nil
	}
	// a later scan re-reading history (a boundary order) still skips what was closed before the connection
	pg3, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg2.Next})
	if err != nil || g.last("owletlyOrders").Vars["query"] != "updated_at:>='2026-12-04T05:45:00Z'" || find(pg3, "#1000") != nil || find(pg3, "#1001") == nil {
		t.Fatalf("incremental scan %v %v %+v", g.last("owletlyOrders").Vars, err, pg3.Items)
	}
	// an order that closes after the connection started flows (its status change reaches connect)
	g.on("owletlyOrders", func(c shopifyCall) string {
		return strings.Replace(string(shopifyFixture(t, "orders_page1.json")), `"updatedAt": "2026-12-01T10:00:00Z"`, `"updatedAt": "2026-12-04T06:05:00Z"`, 1)
	})
	pg4, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg2.Next})
	delivered := find(pg4, "#1000")
	if err != nil || delivered == nil || delivered.Status != OrderDelivered || len(delivered.Fulfillments) != 1 || delivered.Fulfillments[0].TrackingNumber != "PTH-777" {
		t.Fatalf("closed after the connection: %+v %v", delivered, err)
	}

	g.on("owletlyOrder", func(c shopifyCall) string {
		if c.Vars["id"] != "gid://shopify/Order/1003" {
			t.Errorf("GetOrder id %v", c.Vars["id"])
		}
		var page map[string]any
		_ = json.Unmarshal(shopifyFixture(t, "orders_page2.json"), &page)
		node := page["data"].(map[string]any)["orders"].(map[string]any)["nodes"].([]any)[0]
		b, _ := json.Marshal(map[string]any{"data": map[string]any{"order": node}})
		return string(b)
	})
	o, err := p.GetOrder(context.Background(), "1003")
	if err != nil || o.Status != OrderRefunded || o.PaymentStatus != PaymentRefunded || o.CancelReason != "customer" {
		t.Fatalf("GetOrder %+v %v", o, err)
	}
	// protected customer data not approved: HTTP 200, the fields null, a field-level ACCESS_DENIED; the order still imports
	g.on("owletlyOrder", func(shopifyCall) string {
		return `{"data":{"order":{"id":"gid://shopify/Order/1004","name":"#1004","createdAt":"2026-12-04T05:50:00Z","updatedAt":"2026-12-04T05:50:00Z",
			"displayFinancialStatus":"PAID","displayFulfillmentStatus":"UNFULFILLED","currencyCode":"BDT","paymentGatewayNames":["bKash"],"email":null,"phone":null,
			"totalPriceSet":{"shopMoney":{"amount":"500.00","currencyCode":"BDT"}},"customer":null,"shippingAddress":null,
			"lineItems":{"nodes":[{"id":"gid://shopify/LineItem/1","sku":"MUG-1","quantity":1,"variant":{"id":"gid://shopify/ProductVariant/7002"},
				"originalUnitPriceSet":{"shopMoney":{"amount":"500.00","currencyCode":"BDT"}},"totalDiscountSet":{"shopMoney":{"amount":"0","currencyCode":"BDT"}}}]},"fulfillments":[]}},
			"errors":[{"message":"This app is not approved to access the Customer object. See https://shopify.dev/docs/apps/launch/protected-customer-data for more details.",
				"locations":[{"line":4,"column":3}],"path":["order","customer"],"extensions":{"code":"ACCESS_DENIED"}}]}`
	})
	if o, err := p.GetOrder(context.Background(), "1004"); err != nil || !o.Customer.Masked || o.Status != OrderPaid || o.Validate() != nil {
		t.Fatalf("order without protected customer data: %+v %v", o, err)
	}
	g.on("owletlyOrder", func(shopifyCall) string { return `{"data":{"order":null}}` })
	if _, err := p.GetOrder(context.Background(), "404"); !apperr.IsNotFound(err) {
		t.Fatalf("missing order: %v", err)
	}
}

func TestShopifyPayoutsSettledOnly(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	g.on("owletlyPayouts", func(shopifyCall) string { return string(shopifyFixture(t, "payouts.json")) })
	p := shopifyTestProvider(t, g, clk)
	cur := scanCursor{V: scanCursorVersion, Since: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), ScanStart: epoch}.encode()
	pg, err := p.ListPayouts(context.Background(), PayoutQuery{Cursor: cur})
	if err != nil {
		t.Fatal(err)
	}
	if g.last("owletlyPayouts").Vars["query"] != "issued_at:>='2026-11-30'" || len(pg.Items) != 1 {
		t.Fatalf("payouts %+v vars %v", pg, g.last("owletlyPayouts").Vars)
	}
	po := pg.Items[0]
	if err := po.Validate(); err != nil {
		t.Fatal(err)
	}
	if po.Gross.Minor != 10000 || po.Fees.Minor != 330 || po.Refunds.Minor != 1000 || po.Adjustments.Minor != -150 || po.Net.Minor != 8520 ||
		po.Currency != "USD" || po.Status != PayoutPaidOut {
		t.Fatalf("payout %+v", po)
	}
	// the next scan starts at the last settled payout (the scheduled one is issued later, so it is read again)
	if sc := openScan(pg.Next, epoch, 0); !sc.Since.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("next %+v", sc)
	}
	// first scan: payouts before the connection are skipped
	pg, err = p.ListPayouts(context.Background(), PayoutQuery{})
	if err != nil || len(pg.Items) != 0 {
		t.Fatalf("first scan %+v %v", pg, err)
	}
	// later scans re-read the recheck window (never before the connection): a payout that was PAID and then FAILED at
	// the bank comes back as PayoutFailed so connect reverses its posting (2026-12-05 review: it was dropped)
	g.on("owletlyPayouts", func(shopifyCall) string {
		return strings.Replace(string(shopifyFixture(t, "payouts.json")), `"status": "PAID"`, `"status": "FAILED"`, 1)
	})
	conn := scanCursor{V: scanCursorVersion, Since: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), ScanStart: epoch,
		ClosedBefore: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)}.encode()
	pg, err = p.ListPayouts(context.Background(), PayoutQuery{Cursor: conn})
	if err != nil || g.last("owletlyPayouts").Vars["query"] != "issued_at:>='2026-11-25'" || len(pg.Items) != 1 ||
		pg.Items[0].Status != PayoutFailed || pg.Items[0].ExternalID != "gid://shopify/ShopifyPaymentsPayout/512467833" {
		t.Fatalf("failed payout %+v %v vars %v", pg.Items, err, g.last("owletlyPayouts").Vars)
	}
	// payouts issued before the connection are never returned, whatever the window
	late := scanCursor{V: scanCursorVersion, Since: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), ScanStart: epoch,
		ClosedBefore: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}.encode()
	if pg, err = p.ListPayouts(context.Background(), PayoutQuery{Cursor: late}); err != nil || len(pg.Items) != 0 {
		t.Fatalf("payout before the connection %+v %v", pg.Items, err)
	}
	g.on("owletlyPayouts", func(shopifyCall) string { return `{"data":{"shopifyPaymentsAccount":null}}` })
	if pg, err := p.ListPayouts(context.Background(), PayoutQuery{Cursor: cur}); err != nil || len(pg.Items) != 0 || pg.HasMore {
		t.Fatalf("no Shopify Payments: %+v %v", pg, err)
	}
}

// ListLocations reads QueryRoot.locations (active and inactive) and marks the shop's primary location.
func TestShopifyListLocations(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyPrimaryLocation", func(shopifyCall) string { return `{"data":{"location":{"id":"gid://shopify/Location/1"}}}` })
	g.on("owletlyLocations", func(c shopifyCall) string {
		if !strings.Contains(c.Query, "includeInactive: true") || !strings.Contains(c.Query, "first: 250") {
			t.Errorf("locations query %s", c.Query)
		}
		return `{"data":{"locations":{"nodes":[
			{"id":"gid://shopify/Location/1","name":"Dhaka warehouse","isActive":true,"fulfillsOnlineOrders":true,"address":{"city":"Dhaka","countryCode":"bd"}},
			{"id":"gid://shopify/Location/2","name":"Old shop","isActive":false,"fulfillsOnlineOrders":false,"address":{"city":"Sylhet","countryCode":"BD"}},
			{"id":"","name":"broken"}]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	ll, ok := Provider(p).(LocationLister)
	if !ok {
		t.Fatal("Shopify provider is not a LocationLister")
	}
	locs, err := ll.ListLocations(context.Background())
	if err != nil || len(locs) != 2 {
		t.Fatalf("locations %+v %v", locs, err)
	}
	if l := locs[0]; l.ExternalID != "gid://shopify/Location/1" || !l.Primary || !l.Active || !l.FulfillsOnlineOrders || l.Country != "BD" || l.City != "Dhaka" {
		t.Fatalf("primary %+v", l)
	}
	if l := locs[1]; l.Primary || l.Active || l.Name != "Old shop" {
		t.Fatalf("inactive %+v", l)
	}
}

// TestShopifyTestOrdersAndLongOrders: order.test is carried (connect never imports a test order) and an order with
// more than 100 line items is read completely (follow-up pages), or marked incomplete instead of balancing the gap
// into shipping (2026-12-05 review).
func TestShopifyTestOrdersAndLongOrders(t *testing.T) {
	g := newShopifyGQL(t)
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	line := func(i int) map[string]any {
		return map[string]any{"id": fmt.Sprintf("gid://shopify/LineItem/%d", i), "sku": fmt.Sprintf("SKU-%d", i), "quantity": 1,
			"variant":              map[string]any{"id": fmt.Sprintf("gid://shopify/ProductVariant/%d", 9000+i)},
			"originalUnitPriceSet": map[string]any{"shopMoney": map[string]any{"amount": "10.00", "currencyCode": "BDT"}},
			"totalDiscountSet":     map[string]any{"shopMoney": map[string]any{"amount": "0", "currencyCode": "BDT"}}}
	}
	order := func(test bool, lines []map[string]any, more bool) string {
		b, _ := json.Marshal(map[string]any{"data": map[string]any{"order": map[string]any{"id": "gid://shopify/Order/2001", "name": "#2001",
			"createdAt": "2026-12-04T05:00:00Z", "updatedAt": "2026-12-04T05:00:00Z", "test": test, "displayFinancialStatus": "PAID",
			"displayFulfillmentStatus": "UNFULFILLED", "currencyCode": "BDT", "paymentGatewayNames": []string{"bogus"},
			"totalPriceSet": map[string]any{"shopMoney": map[string]any{"amount": "1300.00", "currencyCode": "BDT"}},
			"lineItems":     map[string]any{"pageInfo": map[string]any{"hasNextPage": more, "endCursor": "c100"}, "nodes": lines}, "fulfillments": []any{}}}})
		return string(b)
	}
	var first, rest []map[string]any
	for i := 0; i < 130; i++ {
		if i < 100 {
			first = append(first, line(i))
		} else {
			rest = append(rest, line(i))
		}
	}
	g.on("owletlyOrder", func(shopifyCall) string { return order(true, first, true) })
	g.on("owletlyOrderLines", func(c shopifyCall) string {
		if c.Vars["after"] != "c100" {
			t.Errorf("line page cursor %v", c.Vars["after"])
		}
		b, _ := json.Marshal(map[string]any{"data": map[string]any{"order": map[string]any{"lineItems": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false}, "nodes": rest}}}})
		return string(b)
	})
	o, err := p.GetOrder(context.Background(), "2001")
	if err != nil || !o.Test || len(o.Lines) != 130 || o.Shipping.Minor != 0 || o.LinesIncomplete || o.Validate() != nil {
		t.Fatalf("long test order: test=%v lines=%d shipping=%d incomplete=%v err=%v", o.Test, len(o.Lines), o.Shipping.Minor, o.LinesIncomplete, err)
	}
	// the follow-up read fails: the order is incomplete and refused, not balanced into shipping
	g.on("owletlyOrderLines", func(shopifyCall) string { return `{"errors":[{"message":"internal"}]}` })
	o, err = p.GetOrder(context.Background(), "2001")
	if err != nil || !o.LinesIncomplete || len(o.Lines) != 100 || o.Shipping.Minor != 0 || o.Validate() == nil {
		t.Fatalf("incomplete order: lines=%d shipping=%d incomplete=%v err=%v", len(o.Lines), o.Shipping.Minor, o.LinesIncomplete, err)
	}
}
