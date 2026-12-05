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
	"encoding/base64"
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

func TestShopifyUpsertListingAndInventory(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	g.on("owletlyShop", func(shopifyCall) string { return shopifyShopBDT })
	g.on("owletlyVariantBySku", func(c shopifyCall) string {
		if c.Vars["query"] != `sku:"TS-M"` {
			t.Errorf("sku lookup %v", c.Vars)
		}
		return `{"data":{"productVariants":{"nodes":[]}}}`
	})
	g.on("owletlyProductSet", func(shopifyCall) string {
		return `{"data":{"productSet":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	g.on("owletlyProduct", func(shopifyCall) string {
		return `{"data":{"shop":{"currencyCode":"BDT"},"product":{"id":"gid://shopify/Product/6001","title":"Cotton tee","descriptionHtml":"Soft","status":"ACTIVE","updatedAt":"2026-12-04T06:00:00Z","onlineStoreUrl":null,
			"media":{"nodes":[]},"variants":{"nodes":[
			{"id":"gid://shopify/ProductVariant/7001","sku":"TS-M","barcode":null,"title":"M","price":"1200.00","compareAtPrice":null,"inventoryQuantity":0,"selectedOptions":[{"name":"Size","value":"M"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8001"}},
			{"id":"gid://shopify/ProductVariant/7003","sku":"TS-L","barcode":null,"title":"L","price":"1200.00","compareAtPrice":"1500.00","inventoryQuantity":0,"selectedOptions":[{"name":"Size","value":"L"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8003"}}]}}}}`
	})
	g.on("owletlyPrimaryLocation", func(shopifyCall) string { return `{"data":{"location":{"id":"gid://shopify/Location/24826418"}}}` })
	g.on("owletlySetQuantities", func(shopifyCall) string {
		return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":{"reason":"Inventory correction"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clk)
	seven, zero := int64(7), int64(0)
	compare := money.BDT(150000)
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-1", Title: "Cotton tee", Description: "Soft <cotton>\nBD made",
		Images: []Image{{URL: "https://cdn.example.com/tee.jpg"}, {URL: "http://insecure.example.com/x.jpg"}},
		Variants: []VariantInput{{Ref: "var-m", SKU: "TS-M", Options: map[string]string{"Size": "M"}, Price: money.BDT(120000), Quantity: &seven},
			{Ref: "var-l", SKU: "TS-L", Options: map[string]string{"Size": "L"}, Price: money.BDT(120000), CompareAt: &compare, Quantity: &zero}}})
	if err != nil {
		t.Fatal(err)
	}
	if l.ExternalID != "gid://shopify/Product/6001" || len(l.Variants) != 2 || l.Variants[1].CompareAt == nil || *l.Variants[1].CompareAt != money.BDT(150000) ||
		l.Variants[0].InventoryItemID != "gid://shopify/InventoryItem/8001" {
		t.Fatalf("listing %+v", l)
	}
	ps := g.last("owletlyProductSet")
	if !strings.Contains(ps.Query, "productSet(synchronous: true") {
		t.Fatalf("productSet query %s", ps.Query)
	}
	in := ps.Vars["input"].(map[string]any)
	js, _ := json.Marshal(in)
	for _, want := range []string{`"title":"Cotton tee"`, `"status":"ACTIVE"`, `"descriptionHtml":"Soft \u0026lt;cotton\u0026gt;\u003cbr\u003eBD made"`,
		`"productOptions":[{"name":"Size","values":[{"name":"M"},{"name":"L"}]}]`, `"optionValues":[{"name":"M","optionName":"Size"}]`,
		`"sku":"TS-M"`, `"price":"1200.00"`, `"compareAtPrice":"1500.00"`, `"inventoryItem":{"tracked":true}`,
		`{"key":"ref","namespace":"owletly","type":"single_line_text_field","value":"prod-1"}`,
		`"files":[{"alt":"","contentType":"IMAGE","originalSource":"https://cdn.example.com/tee.jpg"}]`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("productSet input lacks %s:\n%s", want, js)
		}
	}
	sq := g.last("owletlySetQuantities")
	if !strings.Contains(sq.Query, "@idempotent(key: $idempotencyKey)") {
		t.Fatalf("inventorySetQuantities without @idempotent: %s", sq.Query)
	}
	if k, _ := sq.Vars["idempotencyKey"].(string); !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(k) {
		t.Fatalf("idempotency key %q", k)
	}
	sin := sq.Vars["input"].(map[string]any)
	qs := sin["quantities"].([]any)
	q0 := qs[0].(map[string]any)
	if sin["name"] != "available" || sin["reason"] != "correction" || !strings.HasPrefix(sin["referenceDocumentUri"].(string), "owletly://stock-sync/") ||
		len(qs) != 2 || q0["inventoryItemId"] != "gid://shopify/InventoryItem/8001" || q0["locationId"] != "gid://shopify/Location/24826418" ||
		q0["quantity"] != float64(7) {
		t.Fatalf("set quantities %v", sin)
	}
	if v, present := q0["changeFromQuantity"]; !present || v != nil {
		t.Fatalf("changeFromQuantity must be sent as null (owletly leads stock): %v", q0)
	}

	// a refused item is reported permanent; the rest of the (atomic) batch is sent again
	calls := 0
	g.on("owletlySetQuantities", func(c shopifyCall) string {
		calls++
		if calls == 1 {
			return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":null,"userErrors":[{"field":["input","quantities","1","inventoryItemId"],"message":"The specified inventory item could not be found.","code":"INVALID_INVENTORY_ITEM"}]}}}`
		}
		if n := len(c.Vars["input"].(map[string]any)["quantities"].([]any)); n != 3 {
			t.Errorf("resend carries %d quantities, want 3", n)
		}
		return `{"data":{"inventorySetQuantities":{"inventoryAdjustmentGroup":{"reason":"correction"},"userErrors":[]}}}`
	})
	g.on("owletlyInventoryItems", func(c shopifyCall) string {
		return `{"data":{"nodes":[{"id":"gid://shopify/ProductVariant/7003","inventoryItem":{"id":"gid://shopify/InventoryItem/8003"}},null]}}`
	})
	res, err := p.SetInventory(context.Background(), []InventoryUpdate{
		{ExternalVariantID: "gid://shopify/ProductVariant/7001", InventoryItemID: "gid://shopify/InventoryItem/8001", Available: 4},
		{ExternalVariantID: "gid://shopify/ProductVariant/7999", InventoryItemID: "gid://shopify/InventoryItem/8999", Available: 1},
		{ExternalVariantID: "gid://shopify/ProductVariant/7003", Available: -3},                                           // item id resolved through nodes(); never negative
		{ExternalVariantID: "gid://shopify/ProductVariant/7404", Available: 2},                                            // unknown variant
		{ExternalVariantID: "gid://shopify/ProductVariant/7001", InventoryItemID: "8001", LocationID: "77", Available: 1}, // explicit location
	})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Error != "" || res[1].Error == "" || !res[1].Permanent || res[2].Error != "" || res[2].Available != 0 ||
		!res[3].Permanent || res[4].Error != "" {
		t.Fatalf("results %+v", res)
	}
	last := g.last("owletlySetQuantities").Vars["input"].(map[string]any)["quantities"].([]any)
	if loc := last[2].(map[string]any)["locationId"]; loc != "gid://shopify/Location/77" {
		t.Fatalf("explicit location %v", loc)
	}

	// prices in another currency are refused; a retried create updates the product it already made
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: "X", Price: money.New(100, "USD")}}}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}
	g.on("owletlyVariantBySku", func(c shopifyCall) string {
		return `{"data":{"productVariants":{"nodes":[{"sku":"TS-M","product":{"id":"gid://shopify/Product/6001"}}]}}}`
	})
	g.on("owletlyProductUpdate", func(shopifyCall) string {
		return `{"data":{"productUpdate":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	g.on("owletlyVariantsUpdate", func(shopifyCall) string {
		return `{"data":{"productVariantsBulkUpdate":{"productVariants":[],"userErrors":[]}}}`
	})
	sets := g.count("owletlyProductSet")
	if _, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-1", Title: "Cotton tee v2",
		Variants: []VariantInput{{SKU: "TS-M", Options: map[string]string{"Size": "M"}, Price: money.BDT(110000)}}}); err != nil {
		t.Fatal(err)
	}
	if g.count("owletlyProductSet") != sets {
		t.Fatal("a retried create made a second product")
	}
	vu := g.last("owletlyVariantsUpdate").Vars
	if vu["productId"] != "gid://shopify/Product/6001" || !strings.Contains(mustJSON(vu["variants"]), `"id":"gid://shopify/ProductVariant/7001"`) ||
		!strings.Contains(mustJSON(vu["variants"]), `"price":"1100.00"`) {
		t.Fatalf("variants update %v", vu)
	}
	if g.last("owletlyProductUpdate").Vars["product"].(map[string]any)["title"] != "Cotton tee v2" {
		t.Fatal("product title not updated")
	}

	g.on("owletlyProductStatus", func(c shopifyCall) string {
		return `{"data":{"productUpdate":{"product":{"id":"gid://shopify/Product/6001"},"userErrors":[]}}}`
	})
	if err := p.SetListingStatus(context.Background(), "6001", ListingPaused); err != nil {
		t.Fatal(err)
	}
	if st := g.last("owletlyProductStatus").Vars["product"].(map[string]any); st["status"] != "DRAFT" || st["id"] != "gid://shopify/Product/6001" {
		t.Fatalf("pause %v", st)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestShopifyFulfillmentIsIdempotent(t *testing.T) {
	clk := clock.NewFixed(epoch)
	g := newShopifyGQL(t)
	existing := `[]`
	g.on("owletlyFulfillmentOrders", func(c shopifyCall) string {
		return `{"data":{"order":{"fulfillments":` + existing + `,"fulfillmentOrders":{"nodes":[
			{"id":"gid://shopify/FulfillmentOrder/1","status":"OPEN","lineItems":{"nodes":[
				{"id":"gid://shopify/FulfillmentOrderLineItem/11","remainingQuantity":2,"lineItem":{"id":"gid://shopify/LineItem/9001"}},
				{"id":"gid://shopify/FulfillmentOrderLineItem/12","remainingQuantity":1,"lineItem":{"id":"gid://shopify/LineItem/9004"}}]}},
			{"id":"gid://shopify/FulfillmentOrder/2","status":"CLOSED","lineItems":{"nodes":[]}}]}}}}`
	})
	g.on("owletlyFulfil", func(c shopifyCall) string {
		return `{"data":{"fulfillmentCreate":{"fulfillment":{"id":"gid://shopify/Fulfillment/3009","status":"SUCCESS","displayStatus":"FULFILLED","createdAt":"2026-12-04T06:00:00Z",
			"trackingInfo":[{"company":"Pathao","number":"PTH123","url":"https://merchant.pathao.com/tracking?consignment_id=PTH123"}]},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clk)
	in := FulfillmentInput{ExternalOrderID: "gid://shopify/Order/1001", Carrier: "Pathao", TrackingNumber: "PTH123",
		TrackingURL: "https://merchant.pathao.com/tracking?consignment_id=PTH123", NotifyCustomer: true, Ref: "owletly:o1"}
	f, err := p.CreateFulfillment(context.Background(), in)
	if err != nil || f.ExternalID != "gid://shopify/Fulfillment/3009" || f.TrackingNumber != "PTH123" || f.Status != "shipped" {
		t.Fatalf("fulfillment %+v %v", f, err)
	}
	fv := g.last("owletlyFulfil").Vars["fulfillment"].(map[string]any)
	if mustJSON(fv["lineItemsByFulfillmentOrder"]) != `[{"fulfillmentOrderId":"gid://shopify/FulfillmentOrder/1"}]` || fv["notifyCustomer"] != true ||
		mustJSON(fv["trackingInfo"]) != `{"company":"Pathao","number":"PTH123","url":"https://merchant.pathao.com/tracking?consignment_id=PTH123"}` {
		t.Fatalf("fulfillmentCreate input %v", fv)
	}
	// a subset of lines lists them explicitly
	in.LineIDs, in.TrackingNumber = []string{"9004"}, "PTH124"
	if _, err := p.CreateFulfillment(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(g.last("owletlyFulfil").Vars["fulfillment"].(map[string]any)["lineItemsByFulfillmentOrder"]); got !=
		`[{"fulfillmentOrderId":"gid://shopify/FulfillmentOrder/1","fulfillmentOrderLineItems":[{"id":"gid://shopify/FulfillmentOrderLineItem/12","quantity":1}]}]` {
		t.Fatalf("partial: %s", got)
	}
	// a retry finds the fulfillment with the same tracking number and creates nothing
	existing = `[{"id":"gid://shopify/Fulfillment/3009","status":"SUCCESS","displayStatus":"IN_TRANSIT","createdAt":"2026-12-04T06:00:00Z","trackingInfo":[{"company":"Pathao","number":"PTH123","url":null}]}]`
	n := g.count("owletlyFulfil")
	in.LineIDs, in.TrackingNumber = nil, "PTH123"
	f, err = p.CreateFulfillment(context.Background(), in)
	if err != nil || f.ExternalID != "gid://shopify/Fulfillment/3009" || g.count("owletlyFulfil") != n {
		t.Fatalf("retry %+v %v", f, err)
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

func TestShopifyRevokeUninstalls(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyUninstall", func(shopifyCall) string {
		return `{"data":{"appUninstall":{"app":{"id":"gid://shopify/App/1"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	if err := p.Revoke(context.Background()); err != nil || g.count("owletlyUninstall") != 1 {
		t.Fatalf("revoke %v", err)
	}
}

func shopifyHookReq(t *testing.T, body []byte, topic, secret string, at time.Time) WebhookRequest {
	t.Helper()
	h := http.Header{}
	h.Set("X-Shopify-Topic", topic)
	h.Set("X-Shopify-Hmac-Sha256", SignHMACBase64(secret, body))
	h.Set("X-Shopify-Shop-Domain", shopifyTestShop)
	h.Set("X-Shopify-Webhook-Id", "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043")
	h.Set("X-Shopify-Event-Id", "98880550-7158-44d4-b7cd-2c97c8a091b5")
	h.Set("X-Shopify-API-Version", "2026-10")
	h.Set("X-Shopify-Triggered-At", at.Format(time.RFC3339Nano))
	return WebhookRequest{Body: body, Header: h, Secrets: []string{"", secret}, Now: epoch, Tolerance: 5 * time.Minute}
}

func TestShopifyWebhooksSignatureWindowAndTopics(t *testing.T) {
	v := shopifyWebhooks{}
	body := shopifyFixture(t, "webhook_orders_create.json")
	ev, err := v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch.Add(-time.Minute)))
	if err != nil || ev.Topic != TopicOrderCreated || ev.AccountID != shopifyTestShop || ev.ObjectID != "gid://shopify/Order/820982911946154508" ||
		ev.ID != "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043" || ev.Platform != PlatformShopify || !ev.Verified {
		t.Fatalf("event %+v %v", ev, err)
	}
	// rotation: any of the secrets connect passes may have signed it
	req := shopifyHookReq(t, body, "orders/create", "shpss_new_secret", epoch)
	req.Secrets = []string{"shpss_old_secret", "shpss_new_secret"}
	if _, err := v.VerifyWebhook(req); err != nil {
		t.Fatalf("rotated secret: %v", err)
	}
	// wrong secret, tampered body, missing signature
	req = shopifyHookReq(t, body, "orders/create", "shpss_attacker", epoch)
	req.Secrets = []string{"shpss_app_secret"}
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong secret: %v", err)
	}
	req = shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch)
	req.Body = append([]byte(nil), body...)
	req.Body[10] ^= 1
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered: %v", err)
	}
	req = shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch)
	req.Header.Del("X-Shopify-Hmac-Sha256")
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("unsigned: %v", err)
	}
	// Shopify retries for 4 hours with the original trigger time: accepted; beyond the horizon: replay
	if _, err := v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "s", epoch.Add(-4*time.Hour))); err != nil {
		t.Fatalf("retry within horizon: %v", err)
	}
	if _, err := v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "s", epoch.Add(-5*time.Hour))); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("stale: %v", err)
	}
	// a valid signature for another shop's payload does not route to this shop
	req = shopifyHookReq(t, shopifyFixture(t, "webhook_shop_redact.json"), "shop/redact", "s", epoch)
	req.Header.Set("X-Shopify-Shop-Domain", "other.myshopify.com")
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("shop mismatch: %v", err)
	}

	for _, tc := range []struct{ file, topic, want, obj string }{
		{"webhook_customers_redact.json", "customers/redact", TopicCustomerRedact, "gid://shopify/Customer/191167"},
		{"webhook_customers_data_request.json", "customers/data_request", TopicCustomerDataRequest, "gid://shopify/Customer/191167"},
		{"webhook_shop_redact.json", "shop/redact", TopicShopRedact, ""},
		{"webhook_inventory_levels_update.json", "inventory_levels/update", TopicInventoryUpdated, "gid://shopify/InventoryItem/271878346596884015"},
		{"webhook_orders_create.json", "orders/cancelled", TopicOrderCancelled, "gid://shopify/Order/820982911946154508"},
		{"webhook_shop_redact.json", "app/uninstalled", TopicAppUninstalled, ""},
		{"webhook_orders_create.json", "carts/create", "unhandled.carts/create", ""},
	} {
		ev, err := v.VerifyWebhook(shopifyHookReq(t, shopifyFixture(t, tc.file), tc.topic, "s", epoch))
		if err != nil || ev.Topic != tc.want || ev.ObjectID != tc.obj {
			t.Errorf("%s: %+v %v", tc.topic, ev, err)
		}
	}
	// the documented base64 signature shape: 44 characters
	if s := SignHMACBase64("s", body); len(s) != 44 || base64.StdEncoding.EncodeToString(make([]byte, 32)) == s {
		t.Fatalf("signature %q", s)
	}
}

func TestShopifyListListings(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyProducts", func(c shopifyCall) string {
		if !strings.Contains(c.Query, "sortKey: ID") || c.Vars["query"] != "updated_at:>='2026-12-01T00:00:00Z'" || c.Vars["after"] != "cur-1" {
			t.Errorf("products request %v", c.Vars)
		}
		return `{"data":{"shop":{"currencyCode":"BDT"},"products":{"pageInfo":{"hasNextPage":true,"endCursor":"cur-2"},"nodes":[
			{"id":"gid://shopify/Product/6001","title":"Cotton tee","descriptionHtml":"<p>Soft</p>","status":"UNLISTED","updatedAt":"2026-12-03T10:00:00Z",
			 "onlineStoreUrl":"https://dhaka-threads.com/products/tee","media":{"nodes":[{"image":{"url":"https://cdn.shopify.com/tee.jpg","altText":"tee"}},{}]},
			 "variants":{"nodes":[{"id":"gid://shopify/ProductVariant/7001","sku":"TS-M","barcode":"8901234567890","title":"Default Title","price":"1200.00",
			   "compareAtPrice":"1500.00","inventoryQuantity":4,"selectedOptions":[{"name":"Title","value":"Default Title"}],"inventoryItem":{"id":"gid://shopify/InventoryItem/8001"}}]}}]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pg, err := p.ListListings(context.Background(), ListingQuery{Cursor: "cur-1", Limit: 10, UpdatedSince: &since})
	if err != nil || !pg.HasMore || pg.Next != "cur-2" || len(pg.Items) != 1 {
		t.Fatalf("listings %+v %v", pg, err)
	}
	l := pg.Items[0]
	v := l.Variants[0]
	if l.Status != ListingPaused || len(l.Images) != 1 || l.URL != "https://dhaka-threads.com/products/tee" || v.Price != money.BDT(120000) ||
		v.CompareAt == nil || *v.CompareAt != money.BDT(150000) || v.Options != nil || v.Barcode != "8901234567890" || *v.Available != 4 ||
		v.InventoryItemID != "gid://shopify/InventoryItem/8001" {
		t.Fatalf("listing %+v", l)
	}
}

// The mandatory compliance payloads decode to ids only (orders as GIDs, matching ExternalOrder.ExternalID); the
// customer's email and phone in the payload never leave the adapter.
func TestShopifyPrivacyDecoder(t *testing.T) {
	var d PrivacyDecoder = shopifyWebhooks{}
	r, err := d.DecodePrivacy(TopicCustomerRedact, shopifyFixture(t, "webhook_customers_redact.json"))
	if err != nil || r.Topic != TopicCustomerRedact || r.CustomerExternalID != "gid://shopify/Customer/191167" || len(r.ExternalOrderIDs) != 3 ||
		r.ExternalOrderIDs[0] != "gid://shopify/Order/299938" {
		t.Fatalf("customers/redact %+v %v", r, err)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "@") || strings.Contains(string(b), "555-625-1199") {
		t.Fatalf("contact details leaked: %s", b)
	}
	r, err = d.DecodePrivacy(TopicCustomerDataRequest, shopifyFixture(t, "webhook_customers_data_request.json"))
	if err != nil || r.RequestID != "9999" || len(r.ExternalOrderIDs) != 3 || r.ExternalOrderIDs[2] != "gid://shopify/Order/220458" {
		t.Fatalf("customers/data_request %+v %v", r, err)
	}
	r, err = d.DecodePrivacy(TopicShopRedact, shopifyFixture(t, "webhook_shop_redact.json"))
	if err != nil || r.CustomerExternalID != "" || len(r.ExternalOrderIDs) != 0 {
		t.Fatalf("shop/redact %+v %v", r, err)
	}
	if _, err := d.DecodePrivacy(TopicShopRedact, []byte("not json")); !apperr.HasCode(err, "invalid_body") {
		t.Fatalf("garbage: %v", err)
	}
}

// EnsureWebhooks registers the shop-level subscriptions on the target (webhookSubscriptionCreate with uri,
// GraphQL Admin API 2026-10), deletes owletly's subscriptions on another origin and leaves other apps' alone.
func TestShopifyEnsureWebhooks(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyHooks", func(shopifyCall) string {
		return `{"data":{"webhookSubscriptions":{"nodes":[
			{"id":"gid://shopify/WebhookSubscription/1","topic":"ORDERS_CREATE","uri":"https://app.owletly.com/hooks/connect/shopify"},
			{"id":"gid://shopify/WebhookSubscription/2","topic":"ORDERS_UPDATED","uri":"https://old.owletly.com/hooks/connect/shopify"},
			{"id":"gid://shopify/WebhookSubscription/3","topic":"ORDERS_UPDATED","uri":"https://hooks.example.org/shopify"}]}},
			"extensions":{"cost":{"requestedQueryCost":12,"actualQueryCost":5,"throttleStatus":{"maximumAvailable":2000,"currentlyAvailable":1995,"restoreRate":100}}}}`
	})
	var deleted []string
	g.on("owletlyHookDelete", func(c shopifyCall) string {
		deleted = append(deleted, c.Vars["id"].(string))
		return `{"data":{"webhookSubscriptionDelete":{"deletedWebhookSubscriptionId":"` + c.Vars["id"].(string) + `","userErrors":[]}}}`
	})
	created := map[string]string{}
	g.on("owletlyHookCreate", func(c shopifyCall) string {
		sub := c.Vars["sub"].(map[string]any)
		created[c.Vars["topic"].(string)] = sub["uri"].(string)
		return `{"data":{"webhookSubscriptionCreate":{"webhookSubscription":{"id":"gid://shopify/WebhookSubscription/9","topic":"` +
			c.Vars["topic"].(string) + `","uri":"` + sub["uri"].(string) + `"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	var reg WebhookRegistrar = p
	n, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://app.owletly.com/hooks/connect/shopify"})
	if err != nil || n != 1+len(shopifyHookTopics)-1 {
		t.Fatalf("ensure %d %v", n, err)
	}
	if len(deleted) != 1 || deleted[0] != "gid://shopify/WebhookSubscription/2" {
		t.Fatalf("deleted %v (only owletly's stale subscription)", deleted)
	}
	if _, again := created["ORDERS_CREATE"]; again || len(created) != len(shopifyHookTopics)-1 || created["APP_UNINSTALLED"] != "https://app.owletly.com/hooks/connect/shopify" {
		t.Fatalf("created %v", created)
	}
	if _, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "http://localhost:5173/hooks/connect/shopify"}); !apperr.HasCode(err, "callback_not_https") {
		t.Fatalf("http target: %v", err)
	}
	g.on("owletlyHookCreate", func(shopifyCall) string {
		return `{"data":{"webhookSubscriptionCreate":{"webhookSubscription":null,"userErrors":[{"field":["webhookSubscription","callbackUrl"],"message":"Address for this topic has already been taken"}]}}}`
	})
	if _, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://new.owletly.com/hooks/connect/shopify"}); err == nil {
		t.Fatal("user errors must surface")
	}
	// the profile declares read_locations (setting stock needs a location id)
	if prof, _ := ProfileOf(PlatformShopify); !prof.Capabilities.Has(CapInventoryWrite) || !containsString(prof.Scopes, "read_locations") {
		t.Fatalf("shopify scopes %v", prof.Scopes)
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
