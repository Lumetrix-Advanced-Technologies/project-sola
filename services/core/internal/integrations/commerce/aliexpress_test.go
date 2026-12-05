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
)

// AliExpress Open Platform contract tests. Shapes come from the official API documentation served by
// openservice.aliexpress.com (API docs for aliexpress.ds.text.search, aliexpress.ds.product.get,
// aliexpress.ds.freight.query, aliexpress.ds.order.create, aliexpress.trade.ds.order.get,
// aliexpress.ds.order.tracking.get, /auth/token/create, /auth/token/refresh; guides docId 633 "HTTP请求示例",
// 634 "签名算法", 712 "订单状态", 801 "App Call Limited", 989 "用户授权详解"; read 2026-12-04).

func TestAliExpressSignatureMatchesTheDocumentedExamples(t *testing.T) {
	// docId 633, example 1: a TOP API (method is a signed parameter); secret "helloworld"
	top := url.Values{"app_key": {"12345678"}, "access_token": {"test"}, "timestamp": {"1517820392000"}, "sign_method": {"sha256"},
		"simplify": {"true"}, "international_logistics_id": {"LP00038357949881"}, "logistics_status": {"INIT"},
		"method": {"aliexpress.logistics.redefining.getonlinelogisticsinfo"}}
	if got := aliSign("helloworld", "", top); got != "D72D433988FC4727F39E123E3396F557C3E53DEC392C1992C77812579DAA7CD2" {
		t.Fatalf("TOP signature %s", got)
	}
	// example 2: a GOP API (the path goes first)
	gop := url.Values{"app_key": {"12345678"}, "timestamp": {"1517820392000"}, "sign_method": {"sha256"}, "simplify": {"true"},
		"code": {"3_500102_JxZ05Ux3cnnSSUm6dCxYg6Q26"}}
	if got := aliSign("helloworld", "/auth/token/create", gop); got != "0B409A354C6FB222EE2C8095002ACDB2D30566151D1A2361AEE7D2627B9BCBEA" {
		t.Fatalf("GOP signature %s", got)
	}
	// sign itself and empty values never take part
	gop.Set("sign", "X")
	gop.Set("empty", "")
	if got := aliSign("helloworld", "/auth/token/create", gop); got != "0B409A354C6FB222EE2C8095002ACDB2D30566151D1A2361AEE7D2627B9BCBEA" {
		t.Fatalf("sign/empty excluded: %s", got)
	}
}

// aliFake routes POST /sync by the method parameter and checks every request's signature.
type aliFake struct {
	*lvFake
	methods map[string]func(w http.ResponseWriter, form url.Values)
}

func newAliFake(t *testing.T) *aliFake {
	f := &aliFake{lvFake: newLVFake(t), methods: map[string]func(http.ResponseWriter, url.Values){}}
	verify := func(path string, form url.Values) {
		if form.Get("sign") != aliSign("ali-secret", path, form) || form.Get("sign_method") != "sha256" || form.Get("app_key") != "34567890" ||
			form.Get("simplify") != "true" || form.Get("timestamp") != "1796364000000" {
			t.Errorf("bad signed request %s %v", path, form)
		}
	}
	f.on("POST", "/sync", func(w http.ResponseWriter, r *http.Request, body []byte) {
		form, _ := url.ParseQuery(string(body))
		verify("", form)
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded;charset=utf-8" {
			t.Errorf("content type %s", r.Header.Get("Content-Type"))
		}
		h := f.methods[form.Get("method")]
		if h == nil {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"error_response":{"type":"ISV","code":"22","msg":"Invalid method","sub_code":"isv.invalid-method"}}`))
			return
		}
		h(w, form)
	})
	for _, p := range []string{"/auth/token/create", "/auth/token/refresh"} {
		path := p
		f.on("POST", "/rest"+path, func(w http.ResponseWriter, r *http.Request, body []byte) {
			form, _ := url.ParseQuery(string(body))
			verify(path, form)
			if form.Get("access_token") != "" {
				t.Error("token APIs are called without an access token")
			}
			if h := f.methods[path]; h != nil {
				h(w, form)
			}
		})
	}
	return f
}

func (f *aliFake) method(name string, h func(w http.ResponseWriter, form url.Values)) {
	f.methods[name] = h
}

func (f *aliFake) fileFor(name string) func(http.ResponseWriter, url.Values) {
	b := lvFixture(f.t, "aliexpress", name)
	return func(w http.ResponseWriter, _ url.Values) { _, _ = w.Write(b) }
}

func (f *aliFake) lastForm(method string) url.Values {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		c := f.calls[i]
		form, _ := url.ParseQuery(string(c.Body))
		if form.Get("method") == method || c.Path == "/rest"+method {
			return form
		}
	}
	f.t.Fatalf("no %s call", method)
	return nil
}

func aliTestConfig(f *aliFake, g Grant) Config {
	return Config{Config: ikit.Config{Name: PlatformAliExpress, BaseURL: f.srv.URL, HTTP: f.srv.Client(), Clock: clock.NewFixed(epoch)},
		App: AppCredentials{ClientID: "34567890", ClientSecret: "ali-secret"}, Grant: g}
}

func aliTestProvider(t *testing.T, f *aliFake) *aliProvider {
	t.Helper()
	p, err := newAliExpress(aliTestConfig(f, Grant{AccessToken: "50000000528VP2cq", AccountID: "200042362", AccountName: "dhakathreads"}))
	lvMustNoErr(t, err)
	return p.(*aliProvider)
}

func TestAliExpressAuthorization(t *testing.T) {
	f := newAliFake(t)
	f.method("/auth/token/create", f.fileFor("token_create.json"))
	f.method("/auth/token/refresh", f.fileFor("token_refresh.json"))
	a, err := newAliExpressAuth(aliTestConfig(f, Grant{}))
	lvMustNoErr(t, err)
	u, err := a.AuthorizeURL(AuthRequest{State: "st-9", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	pu, _ := url.Parse(u)
	q := pu.Query()
	if pu.Path != "/oauth/authorize" || q.Get("response_type") != "code" || q.Get("force_auth") != "true" || q.Get("client_id") != "34567890" ||
		q.Get("redirect_uri") != "https://app.owletly.com/cb" || q.Get("state") != "st-9" || strings.Contains(u, "ali-secret") {
		t.Fatalf("consent %s", u)
	}
	g, err := a.Exchange(context.Background(), Callback{Code: "3_500102_JxZ05Ux3cnnSSUm6dCxYg6Q26"})
	lvMustNoErr(t, err)
	if f.lastForm("/auth/token/create").Get("code") != "3_500102_JxZ05Ux3cnnSSUm6dCxYg6Q26" {
		t.Fatal("code not sent")
	}
	if g.AccessToken == "" || g.RefreshToken == "" || g.AccountID != "200042362" || g.AccountName != "dhakathreads" ||
		g.ExpiresAt == nil || !g.ExpiresAt.Equal(epoch.Add(24*time.Hour)) || g.Extra["refresh_expires_at"] != "2026-12-06T06:00:00Z" {
		t.Fatalf("grant %+v", g)
	}
	if strings.Contains(g.AccountName, "@") {
		t.Fatal("the login e-mail is not kept")
	}
	ng, err := a.Refresh(context.Background(), g)
	lvMustNoErr(t, err)
	if ng.AccessToken != "50000000999NEWtoken" || ng.RefreshToken != "50001001999NEWrefresh" || ng.AccountID != "200042362" {
		t.Fatalf("refresh %+v", ng)
	}
	// past refresh_expires_in the owner must authorise again (no call)
	g.Extra["refresh_expires_at"] = epoch.Add(-time.Minute).Format(time.RFC3339)
	if _, err := a.Refresh(context.Background(), g); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired refresh: %v", err)
	}
	f.method("/auth/token/create", f.fileFor("error_illegal_token.json"))
	if _, err := a.Exchange(context.Background(), Callback{Code: "x"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("illegal: %v", err)
	}
	if _, err := a.Exchange(context.Background(), Callback{}); !apperr.HasCode(err, "oauth_code_missing") {
		t.Fatalf("no code: %v", err)
	}
	if _, err := a.AuthorizeURL(AuthRequest{State: "s"}); err == nil {
		t.Fatal("redirect required")
	}
}

func TestAliExpressSearchAndOffer(t *testing.T) {
	f := newAliFake(t)
	f.method("aliexpress.ds.text.search", f.fileFor("text_search.json"))
	f.method("aliexpress.ds.product.get", f.fileFor("product_get.json"))
	f.method("aliexpress.ds.freight.query", f.fileFor("freight.json"))
	p := aliTestProvider(t, f)
	pg, err := p.SearchOffers(context.Background(), OfferQuery{Text: "tote bag"})
	lvMustNoErr(t, err)
	form := f.lastForm("aliexpress.ds.text.search")
	if form.Get("keyWord") != "tote bag" || form.Get("countryCode") != "BD" || form.Get("currency") != "USD" || form.Get("local") != "en_US" ||
		form.Get("pageIndex") != "1" || form.Get("pageSize") != "20" || form.Get("access_token") != "50000000528VP2cq" {
		t.Fatalf("search form %v", form)
	}
	if !pg.HasMore || pg.Next != "2" || len(pg.Items) != 2 {
		t.Fatalf("search page %+v", pg)
	}
	o := pg.Items[0]
	if o.ExternalID != "1005001234567890" || o.Price.Minor != 412 || o.Price.Currency != "USD" || o.Images[0].URL != "https://ae01.alicdn.com/kf/S1234tote.jpg" {
		t.Fatalf("offer %+v", o)
	}
	if pg.Items[1].Price.Minor != 250 {
		t.Fatalf("sale price fallback %+v", pg.Items[1])
	}
	if _, err := p.SearchOffers(context.Background(), OfferQuery{Text: "  "}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("empty search: %v", err)
	}
	off, err := p.GetOffer(context.Background(), "1005001234567890")
	lvMustNoErr(t, err)
	if form := f.lastForm("aliexpress.ds.product.get"); form.Get("product_id") != "1005001234567890" || form.Get("ship_to_country") != "BD" || form.Get("target_currency") != "USD" {
		t.Fatalf("product form %v", form)
	}
	var fq map[string]any
	_ = json.Unmarshal([]byte(f.lastForm("aliexpress.ds.freight.query").Get("queryDeliveryReq")), &fq)
	if fq["productId"] != "1005001234567890" || fq["selectedSkuId"] != "12000012345678901" || fq["shipToCountry"] != "BD" || fq["quantity"] != 1.0 {
		t.Fatalf("freight request %v", fq)
	}
	// supplier cost = the cheapest SKU; shipping = the cheapest delivery option (1.99, 35 days)
	if off.Title != "Cotton tote bag with print" || off.Description != "Strong cotton tote" || off.Supplier != "Green Bags Factory Store" ||
		off.ShipsFrom != "CN" || off.Price.Minor != 412 || off.ShippingCost.Minor != 199 || off.DeliveryDays != 35 || len(off.Images) != 2 || len(off.Variants) != 2 {
		t.Fatalf("offer %+v", off)
	}
	beige, black := off.Variants[0], off.Variants[1]
	if beige.ExternalID != "14:200003699#Beige" || beige.InventoryItemID != "12000012345678901" || beige.Options["Color"] != "Beige" ||
		*beige.Available != 523 || beige.Barcode != "6901234567892" || black.Price.Minor != 460 || *black.Available != 0 || black.Options["Color"] != "black" {
		t.Fatalf("variants %+v %+v", beige, black)
	}
	// freight failing for a non-retryable reason does not fail the import
	f.method("aliexpress.ds.freight.query", f.fileFor("error_param.json"))
	off, err = p.GetOffer(context.Background(), "1005001234567890")
	lvMustNoErr(t, err)
	if off.ShippingCost.Minor != 0 || off.DeliveryDays != 7 {
		t.Fatalf("no freight %+v", off)
	}
	if _, err := p.GetOffer(context.Background(), "not-a-number"); !apperr.IsNotFound(err) {
		t.Fatal("ids are numeric")
	}
	// throttling (error 7) and an invalid token
	f.method("aliexpress.ds.product.get", f.fileFor("error_call_limited.json"))
	if _, err := p.GetOffer(context.Background(), "1005001234567890"); func() bool { d, ok := RetryAfterOf(err); return !ok || d != 6*time.Second }() {
		t.Fatalf("call limited: %v", err)
	}
	f.method("aliexpress.ds.product.get", f.fileFor("error_illegal_token.json"))
	if _, err := p.GetOffer(context.Background(), "1005001234567890"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("token: %v", err)
	}
	f.method("aliexpress.ds.product.get", f.fileFor("error_param.json"))
	if _, err := p.GetOffer(context.Background(), "1005001234567890"); !apperr.HasCode(err, "channel_rejected") || IsRetryable(err) {
		t.Fatalf("caller error must not be retried: %v", err)
	}
	f.method("aliexpress.ds.product.get", func(w http.ResponseWriter, _ url.Values) {
		_, _ = w.Write([]byte(`{"error_response":{"type":"ISP","code":"15","msg":"Remote service error","sub_code":"isp.service-unavailable"}}`))
	})
	if _, err := p.GetOffer(context.Background(), "1005001234567890"); !IsRetryable(err) {
		t.Fatalf("platform error is retried: %v", err)
	}
}

func TestAliExpressDropshipOrderAndTracking(t *testing.T) {
	f := newAliFake(t)
	f.method("aliexpress.ds.order.create", f.fileFor("order_create.json"))
	f.method("aliexpress.trade.ds.order.get", f.fileFor("order_get.json"))
	f.method("aliexpress.ds.order.tracking.get", f.fileFor("tracking.json"))
	p := aliTestProvider(t, f)
	in := SourcingOrderInput{OfferID: "1005001234567890", VariantID: "14:200003699#Beige", Quantity: 2, Ref: "so-7f3a", Note: "no invoice",
		ShippingAddress: Address{Name: "Rina Akter", Line1: "House 12, Road 5", Area: "Dhanmondi", City: "Dhaka", District: "Dhaka",
			PostCode: "1205", Country: "bd", Phone: "+8801711000000"}}
	so, err := p.PlaceSourcingOrder(context.Background(), in)
	lvMustNoErr(t, err)
	if so.ExternalID != "3045678901234567" || so.Status != "placed" {
		t.Fatalf("order %+v", so)
	}
	form := f.lastForm("aliexpress.ds.order.create")
	var req struct {
		OutOrderID string         `json:"out_order_id"`
		Address    map[string]any `json:"logistics_address"`
		Items      []struct {
			ProductID json.Number `json:"product_id"`
			Count     int64       `json:"product_count"`
			SKUAttr   string      `json:"sku_attr"`
			Memo      string      `json:"order_memo"`
		} `json:"product_items"`
	}
	lvMustNoErr(t, json.Unmarshal([]byte(form.Get("param_place_order_request4_open_api_d_t_o")), &req))
	ad := req.Address
	if req.OutOrderID != "so-7f3a" || len(req.Items) != 1 || req.Items[0].ProductID != "1005001234567890" || req.Items[0].Count != 2 ||
		req.Items[0].SKUAttr != "14:200003699#Beige" || req.Items[0].Memo != "no invoice" {
		t.Fatalf("order request %+v", req)
	}
	if ad["country"] != "BD" || ad["city"] != "Dhaka" || ad["province"] != "Dhaka" || ad["address"] != "House 12, Road 5" || ad["address2"] != "Dhanmondi" ||
		ad["zip"] != "1205" || ad["full_name"] != "Rina Akter" || ad["phone_country"] != "+880" || ad["mobile_no"] != "1711000000" {
		t.Fatalf("address %v", ad)
	}
	if !strings.Contains(form.Get("ds_extend_request"), `"pay_currency":"USD"`) || strings.Contains(form.Get("ds_extend_request"), "try_to_pay") {
		t.Fatalf("owletly never pays automatically: %s", form.Get("ds_extend_request"))
	}
	// validation before any call
	bad := in
	bad.ShippingAddress.City, bad.Quantity, bad.OfferID = "", 0, "abc"
	if _, err := p.PlaceSourcingOrder(context.Background(), bad); !apperr.HasCode(err, "validation_failed") || len(apperr.From(err).Fields) != 3 {
		t.Fatalf("validation: %v", err)
	}
	f.method("aliexpress.ds.order.create", f.fileFor("order_create_refused.json"))
	if _, err := p.PlaceSourcingOrder(context.Background(), in); !apperr.HasCode(err, "aliexpress_order_refused") || !strings.Contains(err.Error(), "address") {
		t.Fatalf("refused: %v", err)
	}
	f.method("aliexpress.ds.order.create", f.fileFor("order_create_duplicate.json"))
	if _, err := p.PlaceSourcingOrder(context.Background(), in); !apperr.HasCode(err, "aliexpress_duplicate_order") {
		t.Fatalf("duplicate: %v", err)
	}
	// status + tracking
	got, err := p.GetSourcingOrder(context.Background(), "3045678901234567")
	lvMustNoErr(t, err)
	if !strings.Contains(f.lastForm("aliexpress.trade.ds.order.get").Get("single_order_query"), `"order_id":3045678901234567`) {
		t.Fatalf("order query %v", f.lastForm("aliexpress.trade.ds.order.get"))
	}
	if got.Status != "shipped" || got.Total.Minor != 761 || got.TrackingNumber != "RB123456789CN" || got.Carrier != "Cainiao" {
		t.Fatalf("sourcing order %+v", got)
	}
	// tracking API down (caller error): the order's own logistics number is used
	f.method("aliexpress.ds.order.tracking.get", f.fileFor("error_param.json"))
	got, err = p.GetSourcingOrder(context.Background(), "3045678901234567")
	lvMustNoErr(t, err)
	if got.TrackingNumber != "LP00123456789" || got.Carrier != "CAINIAO_STANDARD" {
		t.Fatalf("fallback tracking %+v", got)
	}
	if _, err := p.GetSourcingOrder(context.Background(), "x"); !apperr.IsNotFound(err) {
		t.Fatal("numeric ids")
	}
	for _, c := range []struct {
		status         string
		shipped, ended bool
		want           string
	}{
		{"PLACE_ORDER_SUCCESS", false, false, "placed"}, {"PAYMENT_PROCESSING", false, false, "paid"}, {"WAIT_SELLER_SEND_GOODS", false, false, "paid"},
		{"RISK_CONTROL", false, false, "paid"}, {"SELLER_PART_SEND_GOODS", true, false, "shipped"}, {"WAIT_BUYER_ACCEPT_GOODS", true, false, "shipped"},
		{"FUND_PROCESSING", true, false, "shipped"}, {"IN_ISSUE", true, false, "shipped"}, {"IN_FROZEN", false, false, "paid"},
		{"IN_CANCEL", false, false, "cancelled"}, {"FINISH", true, false, "delivered"}, {"FINISH", false, true, "cancelled"}, {"ARCHIVE", true, false, "delivered"},
	} {
		if got := aliOrderStatus(c.status, c.shipped, c.ended); got != c.want {
			t.Errorf("%s shipped=%v ended=%v → %s", c.status, c.shipped, c.ended, got)
		}
	}
	// sourcing only
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("no orders on AliExpress sourcing")
	}
	if err := p.Revoke(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatal("no revoke API")
	}
	acct, _ := p.Account(context.Background())
	if acct.ExternalID != "200042362" || acct.Country != "BD" || acct.Currency != "USD" {
		t.Fatalf("account %+v", acct)
	}
	// a provider without the app secret refuses
	if _, err := newAliExpress(Config{Grant: Grant{AccessToken: "t"}}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatal("app credentials required")
	}
}
