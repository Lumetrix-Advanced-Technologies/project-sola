package commerce

// Contract tests for the WooCommerce adapter. Request/response shapes follow the official documentation (accessed
// 2026-12-04):
//   - REST API v3: https://woocommerce.github.io/woocommerce-rest-api-docs/ (authentication over HTTPS with Basic
//     auth, the /wc-auth/v1/authorize key grant and its callback POST body, orders with modified_after +
//     X-WP-TotalPages pagination, products/variations batch endpoints, order notes, webhooks)
//   - Webhook delivery headers and signature: https://woocommerce.github.io/woocommerce-rest-api-docs/#webhooks
// No test calls a real endpoint.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func wooFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "woocommerce", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type wooReq struct {
	Method, Path string
	Query        url.Values
	Body         []byte
	User, Pass   string
}

// wooShopServer is an httptest WooCommerce shop; route answers (status, body) per request.
type wooShopServer struct {
	mu    sync.Mutex
	reqs  []wooReq
	route func(r wooReq) (int, string, http.Header)
	srv   *httptest.Server
}

func newWooShop(t *testing.T, route func(r wooReq) (int, string, http.Header)) *wooShopServer {
	s := &wooShopServer{route: route}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u, p, _ := r.BasicAuth()
		rq := wooReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: b, User: u, Pass: p}
		s.mu.Lock()
		s.reqs = append(s.reqs, rq)
		rt := s.route
		s.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/wp-json/wc/") && (u != "ck_test_key" || p != "cs_test_secret") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"code":"woocommerce_rest_cannot_view","message":"Sorry, you cannot list resources.","data":{"status":401}}`)
			return
		}
		st, body, h := rt(rq)
		for k, v := range h {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		w.WriteHeader(st)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *wooShopServer) find(method, path string) []wooReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []wooReq
	for _, r := range s.reqs {
		if r.Method == method && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

// wooTestNet lets the adapter reach the httptest shop on 127.0.0.1 over http (production: strict policy).
func wooTestNet(t *testing.T, srv *httptest.Server) {
	t.Helper()
	wooNet.Lock()
	prevP, prevC := wooNet.policy, wooNet.client
	wooNet.policy = func() URLPolicy { return URLPolicy{AllowInsecure: true} }
	wooNet.client = func() *http.Client { return srv.Client() }
	wooNet.Unlock()
	t.Cleanup(func() { wooNet.Lock(); wooNet.policy, wooNet.client = prevP, prevC; wooNet.Unlock() })
}

func wooTestProvider(t *testing.T, s *wooShopServer) *wooProvider {
	t.Helper()
	p, err := newWooProvider(Config{Config: ikit.Config{Clock: clock.NewFixed(epoch)}, ShopDomain: s.srv.URL,
		Grant: Grant{AccessToken: "ck_test_key", Extra: map[string]string{"consumer_secret": "cs_test_secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	return p.(*wooProvider)
}

func wooSettingsRoute(t *testing.T) func(r wooReq) (int, string, http.Header) {
	return func(r wooReq) (int, string, http.Header) {
		switch r.Path {
		case "/wp-json/":
			return 200, `{"name":"Dhaka Panjabi House","description":"","url":"https://shop.example.com","home":"https://shop.example.com"}`, nil
		case "/wp-json/wc/v3/settings/general":
			return 200, string(wooFixture(t, "settings_general.json")), nil
		case "/wp-json/wc/v3/settings/general/woocommerce_currency":
			return 200, `{"id":"woocommerce_currency","label":"Currency","value":"BDT"}`, nil
		}
		return 404, `{"code":"rest_no_route","message":"No route was found matching the URL and request method.","data":{"status":404}}`, nil
	}
}

func TestWooRegisteredAndSSRFGuard(t *testing.T) {
	a, ok := Lookup(PlatformWooCommerce)
	if !ok || a.Provider == nil || a.Authorizer == nil || a.Verifier == nil {
		t.Fatalf("woocommerce adapter not registered: %+v", a)
	}
	grant := Grant{AccessToken: "ck_test_key", Extra: map[string]string{"consumer_secret": "cs_test_secret"}}
	if _, err := newWooProvider(Config{ShopDomain: "https://shop.example.com"}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("no keys: %v", err)
	}
	// production policy: https only, no private / loopback / link-local / internal names
	for _, bad := range []string{"http://shop.example.com", "https://127.0.0.1", "https://localhost", "https://10.0.0.5",
		"https://169.254.169.254", "https://[::1]", "https://shop.internal", "https://user:pw@shop.example.com", "ftp://shop.example.com"} {
		if _, err := newWooProvider(Config{ShopDomain: bad, Grant: grant}); !apperr.HasCode(err, ErrUnsafeURL.Code) {
			t.Errorf("%s: %v", bad, err)
		}
		au, _ := newWooAuth(Config{})
		if _, err := au.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "https://app.owletly.com/cb", ShopDomain: bad}); !apperr.HasCode(err, ErrUnsafeURL.Code) {
			t.Errorf("authorize %s: %v", bad, err)
		}
	}
	// even when an address passes the URL check, the dialer refuses non-public targets (DNS rebinding)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	wooNet.Lock()
	prevP := wooNet.policy
	wooNet.policy = func() URLPolicy { return URLPolicy{AllowInsecure: true} } // the production client stays
	wooNet.Unlock()
	defer func() { wooNet.Lock(); wooNet.policy = prevP; wooNet.Unlock() }()
	p, err := newWooProvider(Config{ShopDomain: srv.URL, Grant: grant})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Account(context.Background()); !IsRetryable(err) || hits != 0 {
		t.Fatalf("dial guard: %v (hits %d)", err, hits)
	}
}

func TestWooKeyGrantFlow(t *testing.T) {
	// the consent URL (strict policy, public shop resolved by a fake resolver)
	wooNet.Lock()
	prevP := wooNet.policy
	wooNet.policy = func() URLPolicy {
		return URLPolicy{Resolver: fakeResolver{"shop.example.com": {netip.MustParseAddr("93.184.216.34")}}}
	}
	wooNet.Unlock()
	au, _ := newWooAuth(Config{App: AppCredentials{ClientID: "owletly"}})
	raw, err := au.AuthorizeURL(AuthRequest{State: "st-9", UserRef: "st-9", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback",
		ShopDomain: "Shop.Example.com/"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	ret, _ := url.Parse(q.Get("return_url"))
	if u.Scheme != "https" || u.Host != "shop.example.com" || u.Path != "/wc-auth/v1/authorize" || q.Get("app_name") != "owletly" ||
		q.Get("scope") != "read_write" || q.Get("user_id") != "st-9" || q.Get("callback_url") != "https://app.owletly.com/public/v1/connect/oauth/callback" ||
		ret.Query().Get("state") != "st-9" || ret.Path != "/public/v1/connect/oauth/callback" {
		t.Fatalf("authorize url %s", raw)
	}
	// without an app id the key-grant screen names the app "Owletly" (D-1081, BUG-1142)
	au, _ = newWooAuth(Config{})
	raw, err = au.AuthorizeURL(AuthRequest{State: "st-9", UserRef: "st-9", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback",
		ShopDomain: "shop.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if u, _ = url.Parse(raw); u.Query().Get("app_name") != "Owletly" {
		t.Fatalf("default app_name %s", raw)
	}
	if _, err := au.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "http://localhost:5173/public/v1/connect/oauth/callback",
		ShopDomain: "https://shop.example.com"}); !apperr.HasCode(err, "callback_not_https") {
		t.Fatalf("http callback: %v", err)
	}
	wooNet.Lock()
	wooNet.policy = prevP
	wooNet.Unlock()

	var webhookPosts []map[string]any
	s := newWooShop(t, nil)
	settings := wooSettingsRoute(t)
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/webhooks" && r.Method == http.MethodGet:
			if r.Query.Get("search") != "owletly" {
				t.Errorf("webhook search %v", r.Query)
			}
			return 200, `[{"id":3,"name":"owletly order.created","status":"active","topic":"order.created","delivery_url":"` + "https://app.owletly.com/hooks/connect/woocommerce?account=" + url.QueryEscape(wooAccountKey(s.srv.URL)) + `"}]`, nil
		case r.Path == "/wp-json/wc/v3/webhooks" && r.Method == http.MethodPost:
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			webhookPosts = append(webhookPosts, b)
			return 201, `{"id":9}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	au, _ = newWooAuth(Config{Config: ikit.Config{Clock: clock.NewFixed(epoch)}, ShopDomain: s.srv.URL,
		App: AppCredentials{ClientID: "owletly", WebhookSecret: "whsec_master"}})
	body := `{"key_id":1,"user_id":"st-9","consumer_key":"ck_test_key","consumer_secret":"cs_test_secret","key_permissions":"read_write"}`
	g, err := au.Exchange(context.Background(), Callback{State: "st-9", CallbackKind: "key_post", Body: []byte(body),
		RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback"})
	if err != nil {
		t.Fatal(err)
	}
	account := wooAccountKey(s.srv.URL)
	if g.AccessToken != "ck_test_key" || g.Extra["consumer_secret"] != "cs_test_secret" || g.Extra["key_id"] != "1" || g.AccountID != account ||
		g.AccountName != "Dhaka Panjabi House" || g.ShopDomain != s.srv.URL || g.ExpiresAt != nil || g.RefreshToken != "" {
		t.Fatalf("grant %+v", g)
	}
	// the keys were checked against the shop (Basic auth); webhooks are NOT created inside Exchange any more (connect
	// calls EnsureWebhooks once the connection exists)
	if r := s.find(http.MethodGet, "/wp-json/wc/v3/settings/general"); len(r) != 1 || r[0].User != "ck_test_key" {
		t.Fatalf("key check %+v", r)
	}
	if len(webhookPosts) != 0 {
		t.Fatalf("Exchange created webhooks: %v", webhookPosts)
	}

	// EnsureWebhooks (WebhookRegistrar): the missing topics are created with the shop's own secret on the target
	p, err := newWooProvider(Config{Grant: g, ShopDomain: s.srv.URL, App: AppCredentials{ClientID: "owletly", WebhookSecret: "whsec_master"},
		Config: ikit.Config{Clock: clock.NewFixed(epoch)}})
	if err != nil {
		t.Fatal(err)
	}
	reg, ok := p.(WebhookRegistrar)
	if !ok {
		t.Fatal("the WooCommerce provider must implement WebhookRegistrar")
	}
	n, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://app.owletly.com/hooks/connect/woocommerce"})
	if err != nil || n != len(wooWebhookTopics)-1 || len(webhookPosts) != len(wooWebhookTopics)-1 { // order.created already exists
		t.Fatalf("ensure webhooks %d %v %v", n, err, webhookPosts)
	}
	for _, w := range webhookPosts {
		if w["secret"] != wooWebhookSecret("whsec_master", account) || w["status"] != "active" || !strings.HasPrefix(w["name"].(string), "Owletly ") ||
			w["delivery_url"] != "https://app.owletly.com/hooks/connect/woocommerce?account="+url.QueryEscape(account) {
			t.Fatalf("webhook %v", w)
		}
	}
	// webhooks are https only
	if _, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "http://localhost:5173/hooks/connect/woocommerce"}); !apperr.HasCode(err, "callback_not_https") {
		t.Fatalf("http target: %v", err)
	}
	// without an app webhook secret the connection is poll-only: nothing is created
	np, _ := newWooProvider(Config{Grant: g, ShopDomain: s.srv.URL})
	if n, err := np.(WebhookRegistrar).EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://app.owletly.com/hooks/connect/woocommerce"}); n != 0 || err != nil {
		t.Fatalf("poll-only %d %v", n, err)
	}
	if wooWebhookSecret("whsec_master", account) == wooWebhookSecret("whsec_master", "other.example.com") {
		t.Fatal("per-shop secrets must differ")
	}

	for _, tc := range []struct {
		cb   Callback
		code string
	}{
		{Callback{State: "st-9", CallbackKind: "redirect", Query: url.Values{"success": {"0"}, "user_id": {"st-9"}}}, "access_denied"},
		{Callback{State: "st-9", CallbackKind: "redirect", Query: url.Values{"success": {"1"}}}, "keys_not_received"},
		{Callback{State: "st-9", CallbackKind: "key_post", Body: []byte(strings.Replace(body, `"st-9"`, `"st-other"`, 1))}, "invalid_state"},
		{Callback{State: "st-9", CallbackKind: "key_post", Body: []byte(strings.Replace(body, "read_write", "read", 1))}, "insufficient_permissions"},
		{Callback{State: "st-9", CallbackKind: "key_post", Body: []byte(strings.Replace(body, "ck_test_key", "nope", 1))}, "invalid_keys"},
		{Callback{State: "st-9", CallbackKind: "key_post", Body: []byte(strings.Replace(body, "cs_test_secret", "cs_wrong", 1))}, ErrUnauthorized.Code},
	} {
		if _, err := au.Exchange(context.Background(), tc.cb); !apperr.HasCode(err, tc.code) {
			t.Errorf("want %s, got %v", tc.code, err)
		}
	}
	if _, err := au.Refresh(context.Background(), g); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("refresh: %v", err)
	}
}

func TestWooOrdersPaginationMappingAndCursor(t *testing.T) {
	settings := wooSettingsRoute(t)
	s := newWooShop(t, func(r wooReq) (int, string, http.Header) {
		if r.Path == "/wp-json/wc/v3/orders" {
			h := http.Header{"X-Wp-Total": {"5"}, "X-Wp-Totalpages": {"2"}}
			if r.Query.Get("page") == "2" {
				return 200, string(wooFixture(t, "orders_page2.json")), h
			}
			return 200, string(wooFixture(t, "orders_page1.json")), h
		}
		if r.Path == "/wp-json/wc/v3/orders/730" {
			var os []json.RawMessage
			_ = json.Unmarshal(wooFixture(t, "orders_page2.json"), &os)
			return 200, string(os[1]), nil
		}
		return settings(r)
	})
	wooTestNet(t, s.srv)
	p := wooTestProvider(t, s)
	pg, err := p.ListOrders(context.Background(), OrderQuery{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	r := s.find(http.MethodGet, "/wp-json/wc/v3/orders")[0]
	if r.Query.Get("modified_after") != epoch.Add(-30*24*time.Hour).Format("2006-01-02T15:04:05") || r.Query.Get("dates_are_gmt") != "true" ||
		r.Query.Get("orderby") != "id" || r.Query.Get("order") != "asc" || r.Query.Get("per_page") != "3" || r.Query.Get("page") != "1" || r.User != "ck_test_key" {
		t.Fatalf("orders request %v", r.Query)
	}
	if !pg.HasMore || len(pg.Items) != 2 { // #726 (completed) is closed history
		t.Fatalf("page 1 %+v", pg)
	}
	cod, bkash := pg.Items[0], pg.Items[1]
	if cod.ExternalID != "727" || cod.Status != OrderPaid || cod.PaymentStatus != PaymentCOD || cod.PlatformCollected || cod.PaymentMethod != "cod" ||
		cod.Lines[0].UnitPrice != money.BDT(50000) || cod.Lines[0].Discount != money.BDT(10000) || cod.Lines[0].ExternalVariantID != "93" ||
		cod.Shipping != money.BDT(8000) /* 60 shipping + 20 COD fee line */ || cod.Total != money.BDT(98000) || cod.Customer.Phone != "01711000002" ||
		cod.ShippingAddress.Line1 != "House 7, Road 3" || cod.ShippingAddress.Phone != "01711000002" || cod.Note != "Please call before delivery" {
		t.Fatalf("cod order %+v", cod)
	}
	if bkash.Status != OrderPaid || bkash.PaymentStatus != PaymentPaid || !bkash.PlatformCollected || bkash.Lines[0].ExternalVariantID != "22:23" ||
		bkash.Lines[0].ExternalListingID != "22" || bkash.Lines[0].UnitPrice != money.BDT(3334) || bkash.Lines[0].Discount != money.BDT(2) ||
		bkash.Customer.ExternalID != "42" || bkash.ShippingAddress.City != "Sylhet" {
		t.Fatalf("bkash order %+v", bkash)
	}
	for _, o := range pg.Items {
		if err := o.Validate(); err != nil {
			t.Fatalf("%s: %v", o.ExternalID, err)
		}
	}
	pg2, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next, Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if r := s.find(http.MethodGet, "/wp-json/wc/v3/orders"); r[1].Query.Get("page") != "2" || r[1].Query.Get("modified_after") != r[0].Query.Get("modified_after") {
		t.Fatalf("page 2 %v", r[1].Query)
	}
	if pg2.HasMore || len(pg2.Items) != 1 || pg2.Items[0].ExternalID != "730" || pg2.Items[0].Status != OrderPending ||
		pg2.Items[0].PaymentStatus != PaymentPending || !pg2.Items[0].PlatformCollected { // bank transfer awaiting payment
		t.Fatalf("page 2 %+v", pg2)
	}
	sc := openScan(pg2.Next, epoch, 0)
	if sc.Initial || !sc.Since.Equal(time.Date(2026, 12, 4, 5, 45, 0, 0, time.UTC)) {
		t.Fatalf("next %+v", sc)
	}
	if wooStatus("wc-shipped") != OrderShipped || wooStatus("delivered") != OrderDelivered || wooStatus("failed") != OrderCancelled ||
		wooStatus("refunded") != OrderRefunded || wooStatus("completed") != OrderShipped || wooStatus("weird") != OrderPending {
		t.Fatal("status table")
	}
	o, err := p.GetOrder(context.Background(), "730")
	if err != nil || o.ExternalID != "730" {
		t.Fatalf("GetOrder %+v %v", o, err)
	}
	if _, err := p.GetOrder(context.Background(), "999"); !apperr.HasCode(err, "woo_api_unavailable") && !apperr.IsNotFound(err) {
		t.Fatalf("missing: %v", err)
	}
}

func TestWooCatalogInventoryAndStatus(t *testing.T) {
	settings := wooSettingsRoute(t)
	var batches = map[string]map[string]any{}
	s := newWooShop(t, nil)
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/products" && r.Method == http.MethodGet:
			if r.Query.Get("sku") != "" {
				return 200, `[]`, nil
			}
			if r.Query.Get("search") != "" {
				return 200, `[]`, nil
			}
			return 200, `[` + string(wooFixture(t, "product_variable.json")) + `]`, http.Header{"X-Wp-Totalpages": {"1"}}
		case r.Path == "/wp-json/wc/v3/products" && r.Method == http.MethodPost:
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			if b["type"] == "variable" {
				return 201, string(wooFixture(t, "product_variable.json")), nil
			}
			return 201, `{"id":93,"name":"Cotton panjabi","type":"simple","status":"publish","sku":"PJ-01","price":"450.00","regular_price":"450.00","manage_stock":true,"stock_quantity":5,"date_modified_gmt":"2026-12-04T06:00:00"}`, nil
		case r.Path == "/wp-json/wc/v3/products/22/variations":
			return 200, string(wooFixture(t, "variations.json")), http.Header{"X-Wp-Totalpages": {"1"}}
		case strings.HasSuffix(r.Path, "/batch"):
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			batches[r.Path] = b
			if r.Path == "/wp-json/wc/v3/products/batch" {
				return 200, `{"update":[{"id":93,"stock_quantity":4},{"id":0,"error":{"code":"woocommerce_rest_product_invalid_id","message":"Invalid ID.","data":{"status":400}}}]}`, nil
			}
			return 200, `{"create":[{"id":25}],"update":[{"id":23},{"id":24}]}`, nil
		case r.Path == "/wp-json/wc/v3/products/93" && r.Method == http.MethodPut:
			return 200, `{"id":93,"status":"private"}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	p := wooTestProvider(t, s)

	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 10})
	if err != nil || len(pg.Items) != 1 || pg.HasMore {
		t.Fatalf("listings %+v %v", pg, err)
	}
	l := pg.Items[0]
	if l.ExternalID != "22" || l.Status != ListingActive || len(l.Variants) != 2 || l.Variants[0].ExternalID != "22:23" ||
		l.Variants[0].Price != money.BDT(3334) || l.Variants[0].CompareAt == nil || *l.Variants[0].CompareAt != money.BDT(4000) ||
		l.Variants[0].Available == nil || *l.Variants[0].Available != 12 || l.Variants[1].Available != nil || l.Variants[0].Options["Size"] != "Small" {
		t.Fatalf("listing %+v", l)
	}

	res, err := p.SetInventory(context.Background(), []InventoryUpdate{
		{ExternalVariantID: "93", Available: 4}, {ExternalVariantID: "94", Available: 1},
		{ExternalVariantID: "22:23", Available: 7}, {ExternalVariantID: "22:24", Available: -2},
		{ExternalVariantID: "95", LocationID: "warehouse-2", Available: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Error != "" || res[1].Error == "" || !res[1].Permanent || res[2].Error != "" || res[3].Error != "" || res[3].Available != 0 || !res[4].Permanent {
		t.Fatalf("results %+v", res)
	}
	if got := mustJSON(batches["/wp-json/wc/v3/products/batch"]); got != `{"update":[{"id":"93","manage_stock":true,"stock_quantity":4},{"id":"94","manage_stock":true,"stock_quantity":1}]}` {
		t.Fatalf("simple batch %s", got)
	}
	if got := mustJSON(batches["/wp-json/wc/v3/products/22/variations/batch"]); got != `{"update":[{"id":"23","manage_stock":true,"stock_quantity":7},{"id":"24","manage_stock":true,"stock_quantity":0}]}` {
		t.Fatalf("variation batch %s", got)
	}

	five := int64(5)
	ls, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-pj", Title: "Cotton panjabi",
		Images: []Image{{URL: "https://cdn.example.com/pj.jpg"}}, Variants: []VariantInput{{Ref: "prod-pj", SKU: "PJ-01", Price: money.BDT(45000), Quantity: &five}}})
	if err != nil || ls.ExternalID != "93" || ls.Variants[0].ExternalID != "93" {
		t.Fatalf("simple upsert %+v %v", ls, err)
	}
	var created map[string]any
	_ = json.Unmarshal(s.find(http.MethodPost, "/wp-json/wc/v3/products")[0].Body, &created)
	if created["type"] != "simple" || created["sku"] != "PJ-01" || created["regular_price"] != "450.00" || created["manage_stock"] != true ||
		created["stock_quantity"] != float64(5) || created["status"] != "publish" || mustJSON(created["meta_data"]) != `[{"key":"_owletly_ref","value":"prod-pj"}]` ||
		mustJSON(created["images"]) != `[{"alt":"","src":"https://cdn.example.com/pj.jpg"}]` {
		t.Fatalf("create body %v", created)
	}
	if s.find(http.MethodGet, "/wp-json/wc/v3/products")[1].Query.Get("sku") != "PJ-01" {
		t.Fatal("a create must look for the SKU first (idempotent retry)")
	}
	tl, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-tea", Title: "Tea sampler", Variants: []VariantInput{
		{Ref: "v-s", SKU: "TEA-S", Options: map[string]string{"Size": "Small"}, Price: money.BDT(3334)},
		{Ref: "v-m", SKU: "TEA-M", Options: map[string]string{"Size": "Medium"}, Price: money.BDT(4500), Quantity: &five}}})
	if err != nil || tl.ExternalID != "22" {
		t.Fatalf("variable upsert %+v %v", tl, err)
	}
	vb := mustJSON(batches["/wp-json/wc/v3/products/22/variations/batch"])
	if !strings.Contains(vb, `"create":[{"attributes":[{"name":"Size","option":"Medium"}],"manage_stock":true,"meta_data":[{"key":"_owletly_ref","value":"v-m"}],"regular_price":"45.00","sale_price":"","sku":"TEA-M","stock_quantity":5}]`) ||
		!strings.Contains(vb, `"update":[{"id":"23","regular_price":"33.34","sale_price":"","sku":"TEA-S"}]`) {
		t.Fatalf("variations batch %s", vb)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: "X", Price: money.New(1, "USD")}}}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}

	if err := p.SetListingStatus(context.Background(), "93", ListingPaused); err != nil {
		t.Fatal(err)
	}
	if b := s.find(http.MethodPut, "/wp-json/wc/v3/products/93"); len(b) != 1 || string(b[0].Body) != `{"status":"private"}` {
		t.Fatalf("pause %+v", b)
	}
}

func TestWooFulfillmentAndRevoke(t *testing.T) {
	settings := wooSettingsRoute(t)
	meta := `[]`
	deleted := 0
	s := newWooShop(t, nil)
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/orders/727" && r.Method == http.MethodGet:
			return 200, `{"id":727,"number":"727","status":"processing","currency":"BDT","total":"0.00","line_items":[],"meta_data":` + meta + `}`, nil
		case r.Path == "/wp-json/wc/v3/orders/727/notes":
			return 201, `{"id":281,"note":"x","customer_note":true}`, nil
		case r.Path == "/wp-json/wc/v3/orders/727" && r.Method == http.MethodPut:
			return 200, `{"id":727,"status":"completed"}`, nil
		case r.Path == "/wp-json/wc/v3/webhooks":
			return 200, `[{"id":3,"name":"owletly order.created","status":"active","topic":"order.created","delivery_url":"https://x"},{"id":4,"name":"Zapier","topic":"order.created"}]`, nil
		case strings.HasPrefix(r.Path, "/wp-json/wc/v3/webhooks/") && r.Method == http.MethodDelete:
			if r.Path != "/wp-json/wc/v3/webhooks/3" || r.Query.Get("force") != "true" {
				t.Errorf("deleted %s %v", r.Path, r.Query)
			}
			deleted++
			return 200, `{}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	p := wooTestProvider(t, s)
	in := FulfillmentInput{ExternalOrderID: "727", Carrier: "Steadfast", TrackingNumber: "SF123", TrackingURL: "https://steadfast.com.bd/t/SF123",
		NotifyCustomer: true, Ref: "owletly:o-727"}
	f, err := p.CreateFulfillment(context.Background(), in)
	if err != nil || f.TrackingNumber != "SF123" || f.Carrier != "Steadfast" || f.ExternalOrderID != "727" {
		t.Fatalf("fulfil %+v %v", f, err)
	}
	var note, put map[string]any
	_ = json.Unmarshal(s.find(http.MethodPost, "/wp-json/wc/v3/orders/727/notes")[0].Body, &note)
	_ = json.Unmarshal(s.find(http.MethodPut, "/wp-json/wc/v3/orders/727")[0].Body, &put)
	if note["customer_note"] != true || !strings.Contains(note["note"].(string), "Steadfast") || !strings.Contains(note["note"].(string), "SF123") {
		t.Fatalf("note %v", note)
	}
	if put["status"] != "completed" || !strings.Contains(mustJSON(put["meta_data"]), `"key":"_owletly_fulfillment_ref","value":"owletly:o-727"`) {
		t.Fatalf("order update %v", put)
	}
	// a retry finds the recorded fulfillment and writes nothing
	fj, _ := json.Marshal(f)
	meta = `[{"id":1,"key":"_owletly_fulfillment","value":` + mustJSON(string(fj)) + `},{"id":2,"key":"_owletly_fulfillment_ref","value":"owletly:o-727"}]`
	notes := len(s.find(http.MethodPost, "/wp-json/wc/v3/orders/727/notes"))
	f2, err := p.CreateFulfillment(context.Background(), in)
	if err != nil || f2.TrackingNumber != "SF123" || len(s.find(http.MethodPost, "/wp-json/wc/v3/orders/727/notes")) != notes {
		t.Fatalf("retry %+v %v", f2, err)
	}
	if err := p.Revoke(context.Background()); !errors.Is(err, ErrUnsupported) || deleted != 1 {
		t.Fatalf("revoke %v deleted %d", err, deleted)
	}
}

func TestWooHTTPErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		hdr    http.Header
		check  func(error) bool
	}{
		{429, `{}`, http.Header{"Retry-After": {"7"}}, func(e error) bool { d, ok := RetryAfterOf(e); return ok && d == 7*time.Second }},
		{500, `{}`, nil, IsRetryable},
		{403, `{"code":"woocommerce_rest_cannot_create","message":"Sorry, you are not allowed to create resources."}`, nil, func(e error) bool { return apperr.HasCode(e, "channel_scope_missing") }},
		{404, `{"code":"rest_no_route","message":"No route"}`, nil, func(e error) bool { return apperr.HasCode(e, "woo_api_unavailable") }},
		{404, `{"code":"woocommerce_rest_shop_order_invalid_id","message":"Invalid ID."}`, nil, apperr.IsNotFound},
		{400, `{"code":"rest_invalid_param","message":"Invalid parameter(s): status"}`, nil, func(e error) bool { return apperr.HasCode(e, "woo_error") }},
		{200, `<html>Just a moment...</html>`, nil, func(e error) bool { return apperr.HasCode(e, "woo_bad_response") }},
	} {
		s := newWooShop(t, func(r wooReq) (int, string, http.Header) { return tc.status, tc.body, tc.hdr })
		wooTestNet(t, s.srv)
		p := wooTestProvider(t, s)
		if _, err := p.GetOrder(context.Background(), "1"); !tc.check(err) {
			t.Errorf("HTTP %d %s: %v", tc.status, tc.body, err)
		}
	}
	s := newWooShop(t, func(r wooReq) (int, string, http.Header) { return 200, `{}`, nil })
	wooTestNet(t, s.srv)
	p, _ := newWooProvider(Config{ShopDomain: s.srv.URL, Grant: Grant{AccessToken: "ck_revoked", Extra: map[string]string{"consumer_secret": "cs_x"}}})
	if _, err := p.GetOrder(context.Background(), "1"); !apperr.HasCode(err, ErrUnauthorized.Code) {
		t.Fatalf("revoked keys: %v", err)
	}
}

func wooHookReq(body []byte, master, account, topic string) WebhookRequest {
	h := http.Header{}
	h.Set("X-WC-Webhook-Source", "https://"+account+"/")
	h.Set("X-WC-Webhook-Topic", topic)
	h.Set("X-WC-Webhook-Resource", strings.Split(topic, ".")[0])
	h.Set("X-WC-Webhook-Event", strings.Split(topic, ".")[1])
	h.Set("X-WC-Webhook-ID", "9")
	h.Set("X-WC-Webhook-Delivery-ID", "4fe0bdc5f3e1b0b1d3d1b4e6b6f2d3a1")
	h.Set("X-WC-Webhook-Signature", SignHMACBase64(wooWebhookSecret(master, account), body))
	return WebhookRequest{Body: body, Header: h, Query: url.Values{"account": {account}}, Secrets: []string{"whsec_master", ""},
		Now: epoch, Tolerance: 5 * time.Minute}
}

func TestWooWebhooksPerShopSecret(t *testing.T) {
	v := wooWebhooks{}
	var orders []json.RawMessage
	_ = json.Unmarshal(wooFixture(t, "orders_page1.json"), &orders)
	body := []byte(orders[0]) // order 727, modified 05:00 (an hour before now)
	ev, err := v.VerifyWebhook(wooHookReq(body, "whsec_master", "shop.example.com", "order.updated"))
	if err != nil || ev.Topic != TopicOrderUpdated || ev.AccountID != "shop.example.com" || ev.ObjectID != "727" || ev.Platform != PlatformWooCommerce ||
		ev.ID != "wc:9:4fe0bdc5f3e1b0b1d3d1b4e6b6f2d3a1" || !ev.OccurredAt.Equal(time.Date(2026, 12, 4, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("event %+v %v", ev, err)
	}
	// without ?account= the source header names the shop
	req := wooHookReq(body, "whsec_master", "shop.example.com", "order.created")
	req.Query = nil
	if ev, err := v.VerifyWebhook(req); err != nil || ev.Topic != TopicOrderCreated || ev.AccountID != "shop.example.com" {
		t.Fatalf("source routing %+v %v", ev, err)
	}
	// another shop's owner knows only their own secret: they cannot sign for this shop
	forged := wooHookReq(body, "whsec_master", "evil.example.com", "order.updated")
	forged.Query = url.Values{"account": {"shop.example.com"}}
	forged.Header.Set("X-WC-Webhook-Source", "https://shop.example.com/")
	if _, err := v.VerifyWebhook(forged); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("cross-shop forgery: %v", err)
	}
	if _, err := v.VerifyWebhook(wooHookReq(body, "whsec_other_master", "shop.example.com", "order.updated")); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong master: %v", err)
	}
	req = wooHookReq(body, "whsec_master", "shop.example.com", "order.updated")
	req.Body = []byte(strings.Replace(string(body), `"980.00"`, `"1.00"`, 1))
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered: %v", err)
	}
	// WooCommerce's ping (form body, unsigned) is refused
	ping := wooHookReq([]byte("webhook_id=9"), "whsec_master", "shop.example.com", "order.updated")
	ping.Header.Del("X-WC-Webhook-Signature")
	if _, err := v.VerifyWebhook(ping); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("ping: %v", err)
	}
	// a delivery older than the queue horizon is a replay
	stale := []byte(`{"id":727,"date_modified_gmt":"2026-12-02T05:00:00"}`)
	if _, err := v.VerifyWebhook(wooHookReq(stale, "whsec_master", "shop.example.com", "order.updated")); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("stale: %v", err)
	}
	for topic, want := range map[string]string{"product.updated": TopicListingUpdated, "product.deleted": TopicListingDeleted,
		"order.deleted": TopicOrderUpdated, "coupon.created": "unhandled.coupon.created"} {
		ev, err := v.VerifyWebhook(wooHookReq([]byte(`{"id":93}`), "whsec_master", "shop.example.com", topic))
		if err != nil || ev.Topic != want || ev.ObjectID != "93" {
			t.Errorf("%s: %+v %v", topic, ev, err)
		}
	}
	if wooAccountKey("https://Shop.Example.com:8443/store/") != "shop.example.com:8443/store" || wooAccountKey("shop.example.com") != "shop.example.com" {
		t.Fatal("account key")
	}
}

// When the public callback origin changes, EnsureWebhooks moves owletly's webhooks: the old ones are deleted and
// the topics are created on the new URL (other plugins' webhooks are never touched).
func TestWooEnsureWebhooksMovesStaleURL(t *testing.T) {
	var deleted []string
	var created []map[string]any
	s := newWooShop(t, nil)
	settings := wooSettingsRoute(t)
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/webhooks" && r.Method == http.MethodGet:
			// WooCommerce's search also matches other plugins' webhooks named "... owletly ..."; id 3 carries the
			// lower-case name of a webhook created before D-1081 and is still owletly's (BUG-1142)
			return 200, `[{"id":3,"name":"owletly order.created","status":"active","topic":"order.created","delivery_url":"https://old.owletly.com/hooks/connect/woocommerce?account=x"},
				{"id":4,"name":"Zapier owletly bridge","status":"active","topic":"order.created","delivery_url":"https://hooks.zapier.com/1"}]`, nil
		case strings.HasPrefix(r.Path, "/wp-json/wc/v3/webhooks/") && r.Method == http.MethodDelete:
			if r.Query.Get("force") != "true" {
				t.Errorf("delete without force: %v", r.Query)
			}
			deleted = append(deleted, strings.TrimPrefix(r.Path, "/wp-json/wc/v3/webhooks/"))
			return 200, `{"id":3}`, nil
		case r.Path == "/wp-json/wc/v3/webhooks" && r.Method == http.MethodPost:
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			created = append(created, b)
			return 201, `{"id":11}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	p, err := newWooProvider(Config{ShopDomain: s.srv.URL, App: AppCredentials{WebhookSecret: "whsec_master"},
		Grant: Grant{AccessToken: "ck_test_key", Extra: map[string]string{"consumer_secret": "cs_test_secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	n, err := p.(WebhookRegistrar).EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://new.owletly.com/hooks/connect/woocommerce"})
	if err != nil || n != 1+len(wooWebhookTopics) {
		t.Fatalf("ensure %d %v", n, err)
	}
	if len(deleted) != 1 || deleted[0] != "3" {
		t.Fatalf("deleted %v (only owletly's stale webhook)", deleted)
	}
	account := wooAccountKey(s.srv.URL)
	for _, c := range created {
		if c["delivery_url"] != "https://new.owletly.com/hooks/connect/woocommerce?account="+url.QueryEscape(account) || !strings.HasPrefix(c["name"].(string), "Owletly ") {
			t.Fatalf("created %v", c)
		}
	}
}

// BUG-1142 / D-1081: webhooks are created as "Owletly <topic>"; the "owletly <topic>" ones from before are still
// owletly's, another plugin's webhook that mentions the name is not.
func TestWooOwnWebhookName(t *testing.T) {
	for name, want := range map[string]bool{"Owletly order.created": true, "owletly order.created": true, "OWLETLY product.updated": true,
		"Zapier owletly bridge": false, "owletly": false, "Owletlyx order.created": false, "": false} {
		if got := wooOwnWebhookName(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

// The shopper notice Owletly's WooCommerce snippet showed at checkout is on the order (meta
// _owletly_network_notice_version, D-1686) and reaches the order as ExternalOrder.NoticeVersion; an order without it
// (an older snippet, none) has no notice.
func TestWooOrderCarriesTheShopperNotice(t *testing.T) {
	for _, c := range []struct {
		meta, want string
	}{
		{`[{"id":1,"key":"_owletly_network_notice_version","value":" 2026-12-07 "}]`, "2026-12-07"},
		{`[{"id":1,"key":"_owletly_ref","value":"owletly:o-1"}]`, ""},
		{`[]`, ""},
	} {
		var w wooOrder
		raw := `{"id":801,"number":"801","status":"processing","currency":"BDT","payment_method":"cod","total":"500.00",
			"shipping_total":"0.00","total_tax":"0.00","line_items":[{"id":1,"name":"Kantha","product_id":5,"quantity":1,"subtotal":"500.00","total":"500.00"}],
			"meta_data":` + c.meta + `}`
		if err := json.Unmarshal([]byte(raw), &w); err != nil {
			t.Fatal(err)
		}
		if got := w.order().NoticeVersion; got != c.want {
			t.Errorf("meta %s: notice %q, want %q", c.meta, got, c.want)
		}
	}
}
