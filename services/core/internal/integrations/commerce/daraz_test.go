package commerce

// Contract tests for the Daraz adapter. Request/response shapes follow the Daraz Open Platform documentation
// (open.daraz.com, accessed 2026-12-04 through its documentation API):
//   - Signature algorithm (docId=502), calling parameters (docId=501), HTTP request sample with the worked signature
//     4190D323… (docId=503), seller authorization (docId=490), Daraz Webhook onboarding with the worked
//     signature f3d2ca94… (docId=653)
//   - APIs: /auth/token/create, /auth/token/refresh, /seller/get, /orders/get, /orders/items/get, /order/get,
//     /order/items/get, /order/rts, /order/fulfill/pack, /order/package/rts, /products/get, /product/item/get,
//     /product/update, /product/price_quantity/update, /product/deactivate, /finance/payout/status/get
// The JSON fixtures in testdata/daraz are the documented response samples with Bangladeshi values. No test calls a
// real endpoint.

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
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

const (
	darazTestKey    = "501234"
	darazTestSecret = "daraz-test-app-secret"
	darazTestToken  = "50000601c30atpedfgu3LVvik87Ixlsvle3mSoB7701ceb156fPunYZ43GBg"
)

func darazFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "daraz", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// darazTestSign is an independent implementation of the documented signature (docId=502).
func darazTestSign(api string, params url.Values, secret string) string {
	keys := []string{}
	for k := range params {
		if k != "sign" && params.Get(k) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	s := api
	for _, k := range keys {
		s += k + params.Get(k)
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(s))
	return strings.ToUpper(hex.EncodeToString(m.Sum(nil)))
}

type darazCall struct {
	Method, API string
	Params      url.Values // query + form
	Form        url.Values
}

type darazServer struct {
	t     *testing.T
	mu    sync.Mutex
	calls []darazCall
	route func(c darazCall) string
	srv   *httptest.Server
}

// newDarazServer verifies the signature and system parameters of every request before routing it.
func newDarazServer(t *testing.T, route func(c darazCall) string) *darazServer {
	d := &darazServer{t: t, route: route}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		all := url.Values{}
		for k, v := range r.URL.Query() {
			all[k] = v
		}
		for k, v := range r.PostForm {
			all[k] = v
		}
		api := strings.TrimPrefix(r.URL.Path, "/rest")
		c := darazCall{Method: r.Method, API: api, Params: all, Form: r.PostForm}
		d.mu.Lock()
		d.calls = append(d.calls, c)
		rt := d.route
		d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if all.Get("sign") != darazTestSign(api, all, darazTestSecret) || all.Get("app_key") != darazTestKey ||
			all.Get("sign_method") != "sha256" || all.Get("timestamp") != strconv.FormatInt(epoch.UnixMilli(), 10) {
			t.Errorf("%s: bad signature or system parameters %v", api, all)
			_, _ = io.WriteString(w, `{"type":"ISV","code":"IncompleteSignature","message":"The request signature does not conform to dazop standards","request_id":"x"}`)
			return
		}
		if !strings.HasPrefix(api, "/auth/") && all.Get("access_token") != darazTestToken {
			t.Errorf("%s: access token %q", api, all.Get("access_token"))
		}
		if r.Method == http.MethodPost && (r.URL.Query().Get("sign") == "" || r.URL.Query().Get("payload") != "") {
			t.Errorf("%s: POST keeps system parameters in the query and business parameters in the body", api)
		}
		_, _ = io.WriteString(w, rt(c))
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *darazServer) setRoute(r func(c darazCall) string) { d.mu.Lock(); d.route = r; d.mu.Unlock() }

func (d *darazServer) find(api string) []darazCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []darazCall
	for _, c := range d.calls {
		if c.API == api {
			out = append(out, c)
		}
	}
	return out
}

func darazTestConfig(d *darazServer) Config {
	return Config{Config: ikit.Config{BaseURL: d.srv.URL, Clock: clock.NewFixed(epoch), HTTP: d.srv.Client()},
		App: AppCredentials{ClientID: darazTestKey, ClientSecret: darazTestSecret}}
}

func darazTestProvider(t *testing.T, d *darazServer) *darazProvider {
	t.Helper()
	cfg := darazTestConfig(d)
	cfg.Grant = Grant{AccessToken: darazTestToken, AccountID: "bd:1001", Extra: map[string]string{"country": "BD", "seller_id": "1001"}}
	p, err := newDarazProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p.(*darazProvider)
}

func TestDarazSignatureKnownAnswers(t *testing.T) {
	// docId=503: GetOrder with app secret "helloworld"
	got := darazSign("/order/get", map[string]string{"app_key": "123456", "access_token": "test", "timestamp": "1517820392000",
		"sign_method": "sha256", "order_id": "1234", "sign": "ignored", "empty": ""}, "helloworld")
	if got != "4190D32361CFB9581350222F345CB77F3B19F0E31D162316848A2C1FFD5FAB4A" {
		t.Fatalf("request signature %s", got)
	}
	// docId=653: webhook Authorization for AppKey 123456, AppSecret 3412gyo124goi3124
	body := `{"seller_id":"1234567", "message_type":0, "data":{...}..}`
	if h := hex.EncodeToString(darazWebhookSig("123456", "3412gyo124goi3124", []byte(body))); h != "f3d2ca947f16a50b577c036adecd18bec126ea19cadedd59816e255d3b6104ab" {
		t.Fatalf("webhook signature %s", h)
	}
}

func TestDarazRegisteredAndRefusesWithoutCredentials(t *testing.T) {
	a, ok := Lookup(PlatformDaraz)
	if !ok || a.Provider == nil || a.Authorizer == nil || a.Verifier == nil {
		t.Fatalf("daraz adapter not registered: %+v", a)
	}
	if _, err := newDarazAuth(Config{}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("auth without app: %v", err)
	}
	if _, err := newDarazProvider(Config{App: AppCredentials{ClientID: "1", ClientSecret: "s"}}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("provider without token: %v", err)
	}
	if _, err := newDarazProvider(Config{Grant: Grant{AccessToken: "t"}}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("provider without app: %v", err)
	}
}

func TestDarazAuthorizeTokenAndRefresh(t *testing.T) {
	au, err := newDarazAuth(Config{App: AppCredentials{ClientID: darazTestKey, ClientSecret: darazTestSecret}})
	if err != nil {
		t.Fatal(err)
	}
	for region, host := range map[string]string{"": "api.daraz.com.bd", "bd": "api.daraz.com.bd", "PK": "api.daraz.pk", "LK": "api.daraz.lk", "NP": "api.daraz.com.np"} {
		raw, err := au.AuthorizeURL(AuthRequest{State: "st-d", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback", Region: region})
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(raw)
		q := u.Query()
		want := strings.ToLower(cmp.Or(region, "bd"))
		if u.Scheme != "https" || u.Host != host || u.Path != "/oauth/authorize" || q.Get("response_type") != "code" || q.Get("force_auth") != "true" ||
			q.Get("client_id") != darazTestKey || q.Get("state") != "st-d" || q.Get("country") != want ||
			q.Get("redirect_uri") != "https://app.owletly.com/public/v1/connect/oauth/callback" {
			t.Fatalf("%s: %s", region, raw)
		}
	}
	if _, err := au.AuthorizeURL(AuthRequest{State: "s", RedirectURI: "https://x", Region: "MM"}); err == nil {
		t.Fatal("unsupported venture accepted")
	}

	tokenResp := darazFixture(t, "token_create.json")
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/auth/token/create":
			if c.Method != http.MethodPost || c.Form.Get("code") != "0_TryzT8Vd9T1pwS7VWZ2qlMOS5" || c.Params.Get("access_token") != "" {
				t.Errorf("token create %+v", c)
			}
			return tokenResp
		case "/auth/token/refresh":
			if c.Form.Get("refresh_token") != "500016000300bwa2WteaQyfwBMnPxurcA0mXGhQdTt18356663CfcDTYpWoi" {
				t.Errorf("refresh %+v", c)
			}
			return `{"access_token":"new-access","refresh_token":"new-refresh","country":"bd","account_id":"7063844","code":"0","refresh_expires_in":"2000000",
				"country_user_info":[{"country":"bd","user_id":"1001","seller_id":"1001","short_code":"BD1ABCD"}],"expires_in":"604800","request_id":"r"}`
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	au, _ = newDarazAuth(darazTestConfig(d))
	g, err := au.Exchange(context.Background(), Callback{Code: "0_TryzT8Vd9T1pwS7VWZ2qlMOS5", State: "st-d", Query: url.Values{"code": {"0_TryzT8Vd9T1pwS7VWZ2qlMOS5"}, "state": {"st-d"}}})
	if err != nil {
		t.Fatal(err)
	}
	if g.AccessToken != darazTestToken || g.RefreshToken == "" || g.AccountID != "bd:1001" || g.AccountName != "BD1ABCD" || g.Extra["country"] != "BD" ||
		g.ExpiresAt == nil || !g.ExpiresAt.Equal(epoch.Add(604800*time.Second)) {
		t.Fatalf("grant %+v", g)
	}
	if _, err := au.Exchange(context.Background(), Callback{Code: "c", State: "st-d", Query: url.Values{"state": {"forged"}}}); !apperr.HasCode(err, "invalid_state") {
		t.Fatalf("state: %v", err)
	}
	ng, err := au.Refresh(context.Background(), g)
	if err != nil || ng.AccessToken != "new-access" || ng.RefreshToken != "new-refresh" || ng.AccountID != "bd:1001" || ng.Extra["country"] != "BD" {
		t.Fatalf("refresh %+v %v", ng, err)
	}
	// a token that cannot be refreshed (refresh_expires_in = 0) carries no refresh token
	tokenResp = strings.Replace(tokenResp, `"refresh_expires_in": "2592000"`, `"refresh_expires_in": "0"`, 1)
	if g, err := au.Exchange(context.Background(), Callback{Code: "0_TryzT8Vd9T1pwS7VWZ2qlMOS5"}); err != nil || g.RefreshToken != "" {
		t.Fatalf("non-refreshable %+v %v", g, err)
	}
	tokenResp = `{"type":"ISV","code":"InvalidCode","message":"Invalid authorization code","request_id":"r"}`
	if _, err := au.Exchange(context.Background(), Callback{Code: "0_TryzT8Vd9T1pwS7VWZ2qlMOS5"}); !apperr.HasCode(err, ErrUnauthorized.Code) {
		t.Fatalf("refused code: %v", err)
	}
	tokenResp = strings.Replace(darazFixture(t, "token_create.json"), `"country": "BD"`, `"country": "MM"`, 1)
	if _, err := au.Exchange(context.Background(), Callback{Code: "0_TryzT8Vd9T1pwS7VWZ2qlMOS5"}); !apperr.HasCode(err, "daraz_venture_unsupported") {
		t.Fatalf("venture: %v", err)
	}
	if _, err := au.Refresh(context.Background(), Grant{AccessToken: "x"}); !apperr.HasCode(err, ErrUnauthorized.Code) {
		t.Fatalf("no refresh token: %v", err)
	}
}

func TestDarazOrdersPaginationMappingAndCursor(t *testing.T) {
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/seller/get":
			return darazFixture(t, "seller_get.json")
		case "/orders/get":
			if c.Params.Get("offset") == "2" {
				return darazFixture(t, "orders_get_page2.json")
			}
			return darazFixture(t, "orders_get_page1.json")
		case "/orders/items/get":
			return darazFixture(t, "orders_items_get.json")
		case "/order/get":
			var env map[string]any
			_ = json.Unmarshal([]byte(darazFixture(t, "orders_get_page1.json")), &env)
			b, _ := json.Marshal(map[string]any{"code": "0", "data": env["data"].(map[string]any)["orders"].([]any)[0]})
			return string(b)
		case "/order/items/get":
			var env map[string]any
			_ = json.Unmarshal([]byte(darazFixture(t, "orders_items_get.json")), &env)
			b, _ := json.Marshal(map[string]any{"code": "0", "data": env["data"].([]any)[0].(map[string]any)["order_items"]})
			return string(b)
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	acct, err := p.Account(context.Background())
	if err != nil || acct.ExternalID != "bd:1001" || acct.Name != "Dhaka Threads" || acct.Currency != "BDT" || acct.Country != "BD" || acct.Timezone != "Asia/Dhaka" {
		t.Fatalf("account %+v %v", acct, err)
	}
	pg, err := p.ListOrders(context.Background(), OrderQuery{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	q := d.find("/orders/get")[0].Params
	if q.Get("update_after") != epoch.Add(-30*24*time.Hour).Format("2006-01-02T15:04:05")+"+00:00" || q.Get("sort_by") != "created_at" ||
		q.Get("sort_direction") != "ASC" || q.Get("offset") != "0" || q.Get("limit") != "2" {
		t.Fatalf("orders request %v", q)
	}
	if ids := d.find("/orders/items/get")[0].Params.Get("order_ids"); ids != "[211234567890123,211234567890124]" {
		t.Fatalf("order_ids %q", ids)
	}
	if !pg.HasMore || len(pg.Items) != 1 { // the delivered order is closed history
		t.Fatalf("page 1 %+v", pg)
	}
	o := pg.Items[0]
	if o.ExternalID != "211234567890123" || o.Status != OrderPaid || o.PaymentStatus != PaymentCOD || !o.PlatformCollected || !o.FulfilledByChannel ||
		o.PaymentMethod != "daraz_cod" || o.Currency != "BDT" || len(o.Lines) != 1 || o.Lines[0].Quantity != 2 ||
		o.Lines[0].ExternalVariantID != "5001:1001" || o.Lines[0].ExternalLineID != "411234567890001,411234567890002" ||
		o.Lines[0].UnitPrice != money.BDT(120000) || o.Lines[0].Discount != money.BDT(10000) || o.Shipping != money.BDT(6000) ||
		o.Total != money.BDT(236000) || !o.Customer.Masked || o.Customer.Phone != "" || o.Customer.Name != "Rafiq Islam" ||
		o.ShippingAddress.Area != "Banani" || o.ShippingAddress.Country != "BD" || o.Note != "red colour please" {
		t.Fatalf("order %+v", o)
	}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	pg2, err := p.ListOrders(context.Background(), OrderQuery{Cursor: pg.Next, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if q2 := d.find("/orders/get")[1].Params; q2.Get("offset") != "2" || q2.Get("update_after") != q.Get("update_after") {
		t.Fatalf("page 2 %v", q2)
	}
	if pg2.HasMore || len(pg2.Items) != 0 { // cancelled before owletly saw it
		t.Fatalf("page 2 %+v", pg2)
	}
	if sc := openScan(pg2.Next, epoch, 0); sc.Initial || !sc.Since.Equal(time.Date(2026, 12, 4, 5, 40, 0, 0, time.UTC)) {
		t.Fatalf("next %+v", sc)
	}
	g, err := p.GetOrder(context.Background(), "211234567890123")
	if err != nil || g.ExternalID != "211234567890123" || g.Lines[0].Quantity != 2 {
		t.Fatalf("GetOrder %+v %v", g, err)
	}
	if c := d.find("/order/get"); len(c) != 1 || c[0].Params.Get("order_id") != "211234567890123" || c[0].Method != http.MethodGet {
		t.Fatalf("GetOrder request %+v", c)
	}
	// amounts masked by DataMoat are refused, never imported as zero
	d.setRoute(func(c darazCall) string {
		switch c.API {
		case "/order/get":
			return `{"code":"0","data":{"order_id":"9","order_number":"9","price":"1***","shipping_fee":"6*","payment_method":"COD","statuses":["pending"],"address_shipping":{}}}`
		case "/order/items/get":
			return `{"code":"0","data":[{"order_item_id":"1","order_id":"9","sku_id":"1001","product_id":"5001","status":"pending","item_price":"1***"}]}`
		}
		return `{}`
	})
	if _, err := p.GetOrder(context.Background(), "9"); !apperr.HasCode(err, "daraz_data_masked") {
		t.Fatalf("masked order: %v", err)
	}
	for in, want := range map[string]string{"unpaid": OrderPending, "pending": OrderPaid, "packed": OrderProcessing, "ready_to_ship": OrderProcessing,
		"shipped": OrderShipped, "delivered": OrderDelivered, "canceled": OrderCancelled, "returned": OrderReturned, "failed": OrderReturned,
		"shipped_back_success": OrderReturned, "lost_by_3pl": OrderShipped, "something_new": OrderPending} {
		if got := darazItemStatus(in); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
	if darazOrderStatus([]darazItem{{Status: "delivered"}, {Status: "returned"}}) != OrderDelivered ||
		darazOrderStatus([]darazItem{{Status: "returned"}, {Status: "canceled"}}) != OrderReturned ||
		darazOrderStatus([]darazItem{{Status: "shipped"}, {Status: "pending"}}) != OrderPaid {
		t.Fatal("aggregation")
	}
}

func TestDarazErrorsAndRateLimits(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		check  func(error) bool
	}{
		{200, `{"type":"ISV","code":"ApiCallLimit","message":"The request has exceeded the limit, will be released after 3 seconds","request_id":"r"}`,
			func(e error) bool { d, ok := RetryAfterOf(e); return ok && d == 3*time.Second }},
		{200, `{"type":"ISV","code":"901","message":"E901: The request is too frequent, or the requested functionality is temporarily disabled.","request_id":"r"}`,
			func(e error) bool { d, ok := RetryAfterOf(e); return ok && d == 5*time.Second }},
		{200, `{"type":"ISV","code":"IllegalAccessToken","message":"The specified access token is invalid or expired","request_id":"r"}`,
			func(e error) bool { return apperr.HasCode(e, ErrUnauthorized.Code) }},
		{200, `{"type":"ISV","code":"16","message":"E016: \"1\" Invalid Order ID","request_id":"r"}`, apperr.IsNotFound},
		{200, `{"type":"ISP","code":"15","message":"Remote service error","request_id":"r"}`, IsRetryable},
		{502, `bad gateway`, IsRetryable},
		{429, ``, func(e error) bool { _, ok := RetryAfterOf(e); return ok }},
		{200, `{"type":"ISV","code":"73","message":"E073: All order items must have status Pending or Ready To Ship.","request_id":"r"}`,
			func(e error) bool { return apperr.HasCode(e, "daraz_error") }},
		{200, `<html>maintenance</html>`, func(e error) bool { return apperr.HasCode(e, "daraz_bad_response") }},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		p, _ := newDarazProvider(Config{Config: ikit.Config{BaseURL: srv.URL, Clock: clock.NewFixed(epoch), HTTP: srv.Client()},
			App: AppCredentials{ClientID: darazTestKey, ClientSecret: darazTestSecret}, Grant: Grant{AccessToken: darazTestToken, AccountID: "bd:1001"}})
		_, err := p.GetOrder(context.Background(), "1")
		if !tc.check(err) {
			t.Errorf("HTTP %d %s: %v", tc.status, tc.body, err)
		}
		if err != nil && (strings.Contains(err.Error(), darazTestToken) || strings.Contains(err.Error(), darazTestSecret)) {
			t.Errorf("credential leaked: %v", err)
		}
		srv.Close()
	}
}

func TestDarazCatalogInventoryAndStatus(t *testing.T) {
	var pqPayloads []string
	failSku := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/products/get":
			return `{"code":"0","data":{"total_products":"3","products":[` + mustJSON(json.RawMessage(darazProductJSON(t))) + `]}}`
		case "/product/item/get":
			if c.Params.Get("seller_sku") == "NEW-1" {
				return `{"type":"ISV","code":"207","message":"E207: SKU not exist","request_id":"r"}`
			}
			return darazFixture(t, "product_item_get.json")
		case "/product/update", "/product/deactivate":
			return `{"code":"0","data":{},"request_id":"r"}`
		case "/product/price_quantity/update":
			pqPayloads = append(pqPayloads, c.Form.Get("payload"))
			if failSku != "" && strings.Contains(c.Form.Get("payload"), failSku) {
				return `{"type":"ISV","code":"501","message":"E501: Update product failed","request_id":"r","detail":[{"field":"SkuId","message":"SKU not found","sku_id":"` + failSku + `"}]}`
			}
			return `{"code":"0","data":{},"request_id":"r"}`
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 1})
	if err != nil || !pg.HasMore || pg.Next != "1" || len(pg.Items) != 1 {
		t.Fatalf("listings %+v %v", pg, err)
	}
	l := pg.Items[0]
	if l.ExternalID != "5001" || l.Status != ListingActive || len(l.Images) != 2 || len(l.Variants) != 2 || l.Variants[0].ExternalID != "5001:1001" ||
		l.Variants[0].Price != money.BDT(120000) || l.Variants[1].Price != money.BDT(110000) || l.Variants[1].CompareAt == nil ||
		*l.Variants[1].CompareAt != money.BDT(130000) || *l.Variants[0].Available != 4 || l.Variants[0].Options["size"] != "M" {
		t.Fatalf("listing %+v", l)
	}
	if q := d.find("/products/get")[0].Params; q.Get("filter") != "all" || q.Get("limit") != "1" || q.Get("offset") != "0" {
		t.Fatalf("products request %v", q)
	}

	ups := make([]InventoryUpdate, 0, 25)
	for i := 0; i < 24; i++ {
		ups = append(ups, InventoryUpdate{ExternalVariantID: "5001:" + strconv.Itoa(2000+i), Available: int64(i)})
	}
	ups = append(ups, InventoryUpdate{ExternalVariantID: "5001:1001", LocationID: "dhaka-wh", Available: -1})
	res, err := p.SetInventory(context.Background(), ups)
	if err != nil || len(res) != 25 || len(pqPayloads) != 2 {
		t.Fatalf("inventory %v %v (%d calls)", res, err, len(pqPayloads))
	}
	if !strings.Contains(pqPayloads[0], "<Sku><ItemId>5001</ItemId><SkuId>2000</SkuId><Quantity>0</Quantity></Sku>") ||
		strings.Count(pqPayloads[0], "<Sku>") != 20 || strings.Count(pqPayloads[1], "<Sku>") != 5 ||
		!strings.Contains(pqPayloads[1], "<MultiWarehouseInventories><MultiWarehouseInventory><WarehouseCode>dhaka-wh</WarehouseCode><Quantity>0</Quantity></MultiWarehouseInventory></MultiWarehouseInventories>") {
		t.Fatalf("payloads %v", pqPayloads)
	}
	failSku = "2003"
	res, err = p.SetInventory(context.Background(), ups[:5])
	if err != nil || res[3].Error == "" || !res[3].Permanent || res[0].Error == "" || res[0].Permanent {
		t.Fatalf("partial failure %+v %v", res, err)
	}
	failSku = ""

	seven := int64(7)
	compare := money.BDT(130000)
	got, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-pj", Title: "Cotton panjabi & co", Description: "Eid <b>collection</b>",
		Variants: []VariantInput{{SKU: "PJ-01", Price: money.BDT(125000), Quantity: &seven}, {SKU: "PJ-01-L", Price: money.BDT(110000), CompareAt: &compare}}})
	if err != nil || got.ExternalID != "5001" {
		t.Fatalf("upsert %+v %v", got, err)
	}
	up := d.find("/product/update")[0].Form.Get("payload")
	if !strings.Contains(up, "<ItemId>5001</ItemId>") || !strings.Contains(up, "<name>Cotton panjabi &amp; co</name>") ||
		!strings.Contains(up, "<description>Eid &lt;b&gt;collection&lt;/b&gt;</description>") ||
		!strings.Contains(up, "<Sku><SkuId>1001</SkuId><SellerSku>PJ-01</SellerSku><price>1250.00</price></Sku>") ||
		!strings.Contains(up, "<Sku><SkuId>1004</SkuId><SellerSku>PJ-01-L</SellerSku><price>1300.00</price><special_price>1100.00</special_price></Sku>") ||
		strings.Contains(up, "PrimaryCategory") {
		t.Fatalf("update payload %s", up)
	}
	if last := pqPayloads[len(pqPayloads)-1]; !strings.Contains(last, "<ItemId>5001</ItemId><SkuId>1001</SkuId><Quantity>7</Quantity>") {
		t.Fatalf("initial quantity %s", last)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "New", Variants: []VariantInput{{SKU: "NEW-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_category_required") {
		t.Fatalf("create: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{ExternalID: "5001", Title: "x", Variants: []VariantInput{{SKU: "PJ-09", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_variation_missing") {
		t.Fatalf("new variation: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{ExternalID: "5001", Title: "x", Variants: []VariantInput{{SKU: "PJ-01", Price: money.New(100, "PKR")}}}); !apperr.HasCode(err, "currency_mismatch") {
		t.Fatalf("currency: %v", err)
	}

	if err := p.SetListingStatus(context.Background(), "5001", ListingPaused); err != nil {
		t.Fatal(err)
	}
	if b := d.find("/product/deactivate")[0].Form.Get("apiRequestBody"); b != "<Request><Product><ItemId>5001</ItemId></Product></Request>" {
		t.Fatalf("deactivate %s", b)
	}
	if err := p.SetListingStatus(context.Background(), "5001", ListingActive); err != nil {
		t.Fatal(err)
	}
	ups2 := d.find("/product/update")
	if b := ups2[len(ups2)-1].Form.Get("payload"); !strings.Contains(b, "<SkuId>1004</SkuId><SellerSku>PJ-01-L</SellerSku><Status>active</Status>") {
		t.Fatalf("activate %s", b)
	}
}

func darazProductJSON(t *testing.T) string {
	var env map[string]any
	_ = json.Unmarshal([]byte(darazFixture(t, "product_item_get.json")), &env)
	prod := env["data"].(map[string]any)
	var imgs []string
	_ = json.Unmarshal([]byte(prod["images"].(string)), &imgs)
	prod["images"] = imgs // GetProducts returns a real array (GetProductItem a JSON string)
	return mustJSON(prod)
}

func TestDarazFulfillment(t *testing.T) {
	itemStatus := "pending"
	tracking := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/order/items/get":
			var env map[string]any
			_ = json.Unmarshal([]byte(darazFixture(t, "orders_items_get.json")), &env)
			items := env["data"].([]any)[0].(map[string]any)["order_items"].([]any)
			for _, it := range items[:2] {
				it.(map[string]any)["status"] = itemStatus
				it.(map[string]any)["tracking_code"] = tracking
			}
			return mustJSON(map[string]any{"code": "0", "data": items})
		case "/order/rts":
			return `{"code":"0","data":{"order_items":[{"order_item_id":"411234567890001","purchase_order_id":"1","purchase_order_number":"A"}]},"request_id":"r"}`
		case "/order/fulfill/pack":
			return darazFixture(t, "fulfill_pack.json")
		case "/order/package/rts":
			return darazFixture(t, "package_rts.json")
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	// the seller's own courier: ready to ship with its tracking number
	f, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123", Carrier: "Pathao", TrackingNumber: "PTH-1"})
	if err != nil || f.TrackingNumber != "PTH-1" || f.ByChannel {
		t.Fatalf("own courier %+v %v", f, err)
	}
	rts := d.find("/order/rts")[0].Form
	if rts.Get("delivery_type") != "dropship" || rts.Get("order_item_ids") != "[411234567890001,411234567890002]" || rts.Get("shipment_provider") != "Pathao" ||
		rts.Get("tracking_number") != "PTH-1" {
		t.Fatalf("rts %v", rts)
	}
	// Daraz logistics: pack (TFS, Daraz allocates the carrier) then ready-to-ship the package
	f, err = p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123"})
	if err != nil || f.ExternalID != "FP0225117" || f.TrackingNumber != "DEX-BD-7788" || f.Carrier != "Daraz Express" || !f.ByChannel {
		t.Fatalf("daraz logistics %+v %v", f, err)
	}
	var pack map[string]any
	_ = json.Unmarshal([]byte(d.find("/order/fulfill/pack")[0].Form.Get("packReq")), &pack)
	if mustJSON(pack) != `{"delivery_type":"dropship","pack_order_list":[{"order_id":"211234567890123","order_item_list":["411234567890001","411234567890002"]}],"shipping_allocate_type":"TFS"}` {
		t.Fatalf("packReq %v", pack)
	}
	if b := d.find("/order/package/rts")[0].Form.Get("readyToShipReq"); b != `{"packages":[{"package_id":"FP0225117"}]}` {
		t.Fatalf("readyToShipReq %s", b)
	}
	// a retry finds the items ready to ship and sends nothing
	itemStatus, tracking = "ready_to_ship", "DEX-BD-7788"
	packs := len(d.find("/order/fulfill/pack"))
	f, err = p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123"})
	if err != nil || f.TrackingNumber != "DEX-BD-7788" || len(d.find("/order/fulfill/pack")) != packs {
		t.Fatalf("retry %+v %v", f, err)
	}
	if _, err := p.CreateFulfillment(context.Background(), FulfillmentInput{ExternalOrderID: "211234567890123", TrackingNumber: "X-1"}); !apperr.HasCode(err, "nothing_to_fulfil") {
		t.Fatalf("nothing left: %v", err)
	}
}

func TestDarazPayoutsSettledOnly(t *testing.T) {
	d := newDarazServer(t, func(c darazCall) string { return darazFixture(t, "payout_status_get.json") })
	p := darazTestProvider(t, d)
	cur := scanCursor{V: scanCursorVersion, Since: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), ScanStart: epoch}.encode()
	pg, err := p.ListPayouts(context.Background(), PayoutQuery{Cursor: cur})
	if err != nil || len(pg.Items) != 1 {
		t.Fatalf("payouts %+v %v", pg, err)
	}
	if q := d.find("/finance/payout/status/get")[0].Params; q.Get("created_after") != "2026-11-30" {
		t.Fatalf("request %v", q)
	}
	po := pg.Items[0]
	if err := po.Validate(); err != nil {
		t.Fatal(err)
	}
	if po.ExternalID != "BD1ABCD-2026-48001" || po.Currency != "BDT" || po.Gross.Minor != 1030000 || po.Fees.Minor != 120000 || po.Shipping.Minor != 30000 ||
		po.Refunds.Minor != 50000 || po.Net.Minor != 830000 || po.Adjustments.Minor != 0 || po.Status != PayoutPaidOut ||
		po.PeriodEnd == nil || !po.PeriodEnd.Equal(time.Date(2026, 12, 1, 18, 9, 18, 0, time.UTC)) {
		t.Fatalf("payout %+v", po)
	}
	// the unpaid statement holds nothing back here (it is newer than the paid one); the next scan starts at the paid one
	if sc := openScan(pg.Next, epoch, 0); !sc.Since.Equal(time.Date(2026, 12, 1, 18, 9, 18, 0, time.UTC)) {
		t.Fatalf("next %+v", sc)
	}
	// first scan: statements before the connection are not posted
	if pg, err := p.ListPayouts(context.Background(), PayoutQuery{}); err != nil || len(pg.Items) != 0 {
		t.Fatalf("first scan %+v %v", pg, err)
	}
}

func darazHookReq(body []byte, key, secret string) WebhookRequest {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", hex.EncodeToString(darazWebhookSig(key, secret, body)))
	return WebhookRequest{Body: body, Header: h, ClientID: key, Secrets: []string{secret}, Now: epoch, Tolerance: 5 * time.Minute}
}

func TestDarazWebhooks(t *testing.T) {
	v := darazWebhooks{}
	body := []byte(`{"seller_id":"1001","message_type":0,"data":{"trade_order_id":"211234567890123","buyer_id":"1001916603","fulfillment_package_id":"FP018711048499663","status":"DELIVERED","status_update_time":` +
		strconv.FormatInt(epoch.Add(-2*time.Minute).Unix(), 10) + `},"timestamp":` + strconv.FormatInt(epoch.Add(-time.Minute).Unix(), 10) + `,"site":"daraz_bd"}`)
	ev, err := v.VerifyWebhook(darazHookReq(body, "778899", darazTestSecret))
	if err != nil || ev.Topic != TopicOrderUpdated || ev.ObjectID != "211234567890123" || ev.AccountID != "bd:1001" || ev.Platform != PlatformDaraz ||
		!ev.OccurredAt.Equal(epoch.Add(-time.Minute)) || !strings.HasPrefix(ev.ID, "daraz:") {
		t.Fatalf("event %+v %v", ev, err)
	}
	again, _ := v.VerifyWebhook(darazHookReq(body, "778899", darazTestSecret))
	if again.ID != ev.ID {
		t.Fatal("a retried push must keep its id (the inbox drops duplicates)")
	}
	// the app key is the request's client id (owletly's app key); rotation: any of the secrets may have signed it
	req := darazHookReq(body, "445566", darazTestSecret)
	req.Secrets = []string{"", "older-secret", darazTestSecret}
	if _, err := v.VerifyWebhook(req); err != nil {
		t.Fatalf("app key from the client id: %v", err)
	}
	for name, r := range map[string]WebhookRequest{
		"wrong secret": func() WebhookRequest {
			r := darazHookReq(body, "778899", "other-secret")
			r.Secrets = []string{darazTestSecret}
			return r
		}(),
		"another app's key": func() WebhookRequest {
			r := darazHookReq(body, "000111", darazTestSecret)
			r.ClientID = "778899"
			return r
		}(),
		"no client id": func() WebhookRequest {
			r := darazHookReq(body, "778899", darazTestSecret)
			r.ClientID = ""
			return r
		}(),
		"key passed as a secret (the removed workaround)": func() WebhookRequest {
			r := darazHookReq(body, "778899", darazTestSecret)
			r.ClientID, r.Secrets = "", []string{"778899", darazTestSecret}
			return r
		}(),
		"tampered": func() WebhookRequest {
			r := darazHookReq(body, "778899", darazTestSecret)
			r.Body = append([]byte("{ "), body[1:]...)
			return r
		}(),
		"no header": func() WebhookRequest {
			r := darazHookReq(body, "778899", darazTestSecret)
			r.Header.Del("Authorization")
			return r
		}(),
		"garbage header": func() WebhookRequest {
			r := darazHookReq(body, "778899", darazTestSecret)
			r.Header.Set("Authorization", "XYZ")
			return r
		}(),
	} {
		if _, err := v.VerifyWebhook(r); !errors.Is(err, ErrInvalidSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Daraz retries every 30 minutes for 6 hours: a 6-hour-old push is accepted, a 7-hour-old one is a replay
	at := func(d time.Duration) []byte {
		return []byte(`{"seller_id":"1001","message_type":0,"data":{"trade_order_id":"1"},"timestamp":` + strconv.FormatInt(epoch.Add(-d).Unix(), 10) + `,"site":"daraz_bd"}`)
	}
	if _, err := v.VerifyWebhook(darazHookReq(at(6*time.Hour), "778899", darazTestSecret)); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := v.VerifyWebhook(darazHookReq(at(7*time.Hour), "778899", darazTestSecret)); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("stale: %v", err)
	}
	other := []byte(`{"seller_id":"77","message_type":3,"data":{"item_id":"5001"},"timestamp":` + strconv.FormatInt(epoch.Unix(), 10) + `,"site":"daraz_pk"}`)
	if ev, err := v.VerifyWebhook(darazHookReq(other, "778899", darazTestSecret)); err != nil || ev.Topic != TopicListingUpdated || ev.AccountID != "pk:77" || ev.ObjectID != "5001" {
		t.Fatalf("product message %+v %v", ev, err)
	}
	mm := []byte(`{"seller_id":"77","message_type":0,"data":{"trade_order_id":"1"},"timestamp":` + strconv.FormatInt(epoch.Unix(), 10) + `,"site":"shop_mm"}`)
	if _, err := v.VerifyWebhook(darazHookReq(mm, "778899", darazTestSecret)); !apperr.HasCode(err, "invalid_body") {
		t.Fatalf("unknown venture: %v", err)
	}
}

// The connection's platform setting "country" picks the venture over what the grant recorded.
func TestDarazCountrySetting(t *testing.T) {
	app := AppCredentials{ClientID: "778899", ClientSecret: darazTestSecret}
	p, err := newDarazProvider(Config{App: app, Grant: Grant{AccessToken: "t", AccountID: "bd:1001", Extra: map[string]string{"country": "bd"}},
		Settings: map[string]string{"country": "PK"}})
	if err != nil {
		t.Fatal(err)
	}
	if dp := p.(*darazProvider); !strings.EqualFold(dp.region, "pk") {
		t.Fatalf("region %s", dp.region)
	}
	p, _ = newDarazProvider(Config{App: app, Grant: Grant{AccessToken: "t", AccountID: "lk:1001"}})
	if dp := p.(*darazProvider); !strings.EqualFold(dp.region, "lk") {
		t.Fatalf("region from the account %s", dp.region)
	}
}

// A product that is not on Daraz yet is created when the listing names its Daraz category: images are migrated to
// Daraz first (/image/migrate), then /product/create carries PrimaryCategory, Images, the category attributes and
// the SKU attributes (Lazada-family CreateProduct XML payload).
func TestDarazCreateProductWithCategory(t *testing.T) {
	var migrated []string
	created := ""
	d := newDarazServer(t, func(c darazCall) string {
		switch c.API {
		case "/product/item/get":
			if c.Params.Get("item_id") == "7007" && created != "" {
				return `{"code":"0","data":{"item_id":7007,"primary_category":10002019,"attributes":{"name":"Clay cup set","brand":"Dhaka Clay"},` +
					`"skus":[{"SkuId":9901,"SellerSku":"CUP-4","quantity":5,"price":780.0,"Status":"active","Images":["https://static-01.daraz.com.bd/p/a.jpg"]}],` +
					`"status":"Active","images":["https://static-01.daraz.com.bd/p/a.jpg"]},"request_id":"r"}`
			}
			return `{"code":"0","data":{},"request_id":"r"}` // not on Daraz yet
		case "/image/migrate":
			p := c.Form.Get("payload")
			migrated = append(migrated, p)
			return `{"code":"0","data":{"image":{"hash_code":"h1","url":"https://static-01.daraz.com.bd/p/a.jpg"}},"request_id":"r"}`
		case "/product/create":
			created = c.Form.Get("payload")
			return `{"code":"0","data":{"item_id":7007,"sku_list":[{"shop_sku":"7007_BD-9901","seller_sku":"CUP-4","sku_id":9901}]},"request_id":"r"}`
		}
		t.Errorf("unexpected %s", c.API)
		return `{}`
	})
	p := darazTestProvider(t, d)
	five := int64(5)
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "prod-cup", Title: "Clay cup set", Description: "Four <cups>",
		Category: "10002019", Attributes: map[string]string{"brand": "Dhaka Clay", "warranty_type": "No Warranty", "Bad Key!": "dropped"},
		Images: []Image{{URL: "https://cdn.owletly.test/cup.jpg"}, {URL: "http://insecure.example/x.jpg"}},
		Variants: []VariantInput{{SKU: "CUP-4", Price: money.BDT(78000), Quantity: &five,
			Attributes: map[string]string{"package_weight": "1.2", "package_length": "20", "package_width": "20", "package_height": "12"}}}})
	if err != nil || l.ExternalID != "7007" || len(l.Variants) != 1 {
		t.Fatalf("created %+v %v", l, err)
	}
	if len(migrated) != 1 || !strings.Contains(migrated[0], "<Url>https://cdn.owletly.test/cup.jpg</Url>") {
		t.Fatalf("migrated %v (https images only)", migrated)
	}
	for _, want := range []string{"<PrimaryCategory>10002019</PrimaryCategory>", "<Image>https://static-01.daraz.com.bd/p/a.jpg</Image>",
		"<name>Clay cup set</name>", "<description>Four &lt;cups&gt;</description>", "<brand>Dhaka Clay</brand>", "<warranty_type>No Warranty</warranty_type>",
		"<Sku><SellerSku>CUP-4</SellerSku><quantity>5</quantity><price>780.00</price><package_height>12</package_height><package_length>20</package_length>" +
			"<package_weight>1.2</package_weight><package_width>20</package_width></Sku>"} {
		if !strings.Contains(created, want) {
			t.Fatalf("create payload lacks %s: %s", want, created)
		}
	}
	if strings.Contains(created, "Bad Key") || strings.Count(created, "<brand>") != 1 {
		t.Fatalf("attributes not sanitised: %s", created)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Category: "electronics", Images: []Image{{URL: "https://a/b.jpg"}},
		Variants: []VariantInput{{SKU: "X-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_category_invalid") {
		t.Fatalf("non-numeric category: %v", err)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Category: "123", Variants: []VariantInput{{SKU: "X-1", Price: money.BDT(100)}}}); !apperr.HasCode(err, "daraz_image_required") {
		t.Fatalf("no image: %v", err)
	}
}

// TestDarazCancelledCallDoesNotLeakToken: a cancelled call returns the context error, never the transport's
// *url.Error whose text holds the request URL and with it access_token=… (2026-12-05 review).
func TestDarazCancelledCallDoesNotLeakToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	p, err := newDarazProvider(Config{Config: ikit.Config{BaseURL: srv.URL, HTTP: srv.Client()},
		App: AppCredentials{ClientID: darazTestKey, ClientSecret: darazTestSecret}, Grant: Grant{AccessToken: darazTestToken, AccountID: "bd:1001"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, mk := range []func() (context.Context, context.CancelFunc){
		func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(50*time.Millisecond, cancel)
			return ctx, cancel
		},
		func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 50*time.Millisecond)
		},
	} {
		ctx, cancel := mk()
		_, err = p.ListOrders(ctx, OrderQuery{Limit: 50})
		cancel()
		if err == nil {
			t.Fatal("cancelled call succeeded")
		}
		if strings.Contains(err.Error(), darazTestToken) || strings.Contains(err.Error(), "access_token") || strings.Contains(err.Error(), "sign=") {
			t.Fatalf("error leaks the signed request: %v", err)
		}
	}
}
