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
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Meta catalog contract tests. Shapes from Meta's documentation (read 2026-12-04): Facebook Login for Business
// (dialog/oauth with config_id, GET /oauth/access_token, fb_exchange_token), Business owned_product_catalogs,
// Catalog Batch API (items_batch, check_batch_request_status), catalog product fields, product_sets, Business Use
// Case rate limits (X-Business-Use-Case-Usage) and Graph error codes.

const mcTestCatalog = "1230000000000001"

func mcTestConfig(f *lvFake, g Grant, extra map[string]string) Config {
	return Config{Config: ikit.Config{Name: PlatformMetaCatalog, BaseURL: f.srv.URL, HTTP: f.srv.Client(), Clock: clock.NewFixed(epoch)},
		App: AppCredentials{ClientID: "1234567890", ClientSecret: "meta-app-secret", Extra: extra}, Grant: g}
}

func mcTestProvider(t *testing.T, f *lvFake) *mcProvider {
	t.Helper()
	p, err := newMetaCatalog(mcTestConfig(f, Grant{AccessToken: "EAAG-catalog", AccountID: mcTestCatalog, AccountName: "owletly",
		Extra: map[string]string{"business_id": "9000001", "business_name": "Dhaka Threads Ltd."}}, nil))
	lvMustNoErr(t, err)
	return p.(*mcProvider)
}

func TestMetaCatalogRegisteredAndProfile(t *testing.T) {
	a, ok := Lookup(PlatformMetaCatalog)
	if !ok || a.Provider == nil || a.Authorizer == nil || a.Verifier != nil {
		t.Fatalf("adapter %+v", a)
	}
	prof, _ := ProfileOf(PlatformMetaCatalog)
	if prof.APIVersion != "v26.0" || prof.Has(CapOrdersRead) || !prof.Has(CapInventoryWrite) {
		t.Fatalf("profile %+v", prof)
	}
	if _, err := newMetaCatalog(Config{Grant: Grant{AccessToken: "x", AccountID: "not-digits"}}); err == nil {
		t.Fatal("a catalog id must be digits")
	}
	if _, err := newMetaCatalogAuth(Config{}); err == nil {
		t.Fatal("the app credentials are required")
	}
}

func TestMetaCatalogLoginSelectsOrCreatesCatalog(t *testing.T) {
	f := newLVFake(t)
	a, err := newMetaCatalogAuth(mcTestConfig(f, Grant{}, map[string]string{"config_id": "555000111"}))
	lvMustNoErr(t, err)
	u, err := a.AuthorizeURL(AuthRequest{State: "st-1", RedirectURI: "https://app.owletly.com/public/v1/connect/oauth/callback", Scopes: []string{"x"}})
	lvMustNoErr(t, err)
	pu, _ := url.Parse(u)
	q := pu.Query()
	if pu.Host != "www.facebook.com" || pu.Path != "/v26.0/dialog/oauth" || q.Get("config_id") != "555000111" || q.Get("response_type") != "code" ||
		q.Get("override_default_response_type") != "true" || q.Get("scope") != "" || q.Get("client_id") != "1234567890" || q.Get("state") != "st-1" {
		t.Fatalf("login URL %s", u)
	}
	// without a configuration id the permissions are requested as scopes
	a2, _ := newMetaCatalogAuth(mcTestConfig(f, Grant{}, nil))
	u2, _ := a2.AuthorizeURL(AuthRequest{State: "st-2", RedirectURI: "https://app.owletly.com/cb"})
	if q2, _ := url.Parse(u2); q2.Query().Get("scope") != "catalog_management,business_management" || q2.Query().Get("config_id") != "" {
		t.Fatalf("scope login URL %s", u2)
	}

	f.on("GET", "/v26.0/oauth/access_token", func(w http.ResponseWriter, r *http.Request, _ []byte) {
		q := r.URL.Query()
		if q.Get("client_secret") != "meta-app-secret" || r.Header.Get("Authorization") != "" {
			t.Errorf("token request %v", q)
		}
		if q.Get("grant_type") == "fb_exchange_token" {
			f.raw(200, `{"access_token":"EAAG-long","token_type":"bearer","expires_in":5183944}`)(w, r, nil)
			return
		}
		if q.Get("code") != "AQD-1" || q.Get("redirect_uri") != "https://app.owletly.com/cb" {
			t.Errorf("code exchange %v", q)
		}
		f.raw(200, `{"access_token":"EAAG-short","token_type":"bearer","expires_in":3600}`)(w, r, nil)
	})
	f.on("GET", "/v26.0/me/businesses", f.raw(200, `{"data":[{"id":"9000001","name":"Dhaka Threads Ltd."}],"paging":{"cursors":{"before":"a","after":"b"}}}`))
	f.on("GET", "/v26.0/me", f.raw(200, `{"id":"10229876543210001"}`)) // the granting user (app-scoped id)
	f.on("GET", "/v26.0/9000001/owned_product_catalogs", f.raw(200, `{"data":[{"id":"1230000000000009","name":"Hotels","vertical":"hotels"},
		{"id":"1230000000000002","name":"Shopify feed","vertical":"commerce"},{"id":"`+mcTestCatalog+`","name":"owletly","vertical":"commerce"}]}`)) // lower-case: a catalog from before D-1081 is still preferred (BUG-1142)
	g, err := a.Exchange(context.Background(), Callback{Code: "AQD-1", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	if g.AccessToken != "EAAG-long" || g.AccountID != mcTestCatalog || g.Extra["business_id"] != "9000001" || g.ExpiresAt == nil ||
		g.ExpiresAt.Sub(epoch) < 59*24*time.Hour || g.RefreshToken != "" || g.UserID != "10229876543210001" {
		t.Fatalf("grant %+v", g)
	}
	if c := f.last("GET", "/v26.0/me"); c.Query.Get("fields") != "id" {
		t.Fatalf("me call %+v", c)
	}
	if c := f.last("GET", "/v26.0/me/businesses"); c.Header.Get("Authorization") != "Bearer EAAG-long" || c.Query.Get("appsecret_proof") != metaapi.Proof("meta-app-secret", "EAAG-long") {
		t.Fatalf("businesses call %+v", c)
	}
	// a business without a commerce catalog gets one named "Owletly" (D-1081: what Commerce Manager shows)
	f.on("GET", "/v26.0/9000001/owned_product_catalogs", f.raw(200, `{"data":[]}`))
	f.on("POST", "/v26.0/9000001/owned_product_catalogs", f.raw(200, `{"id":"1230000000000077"}`))
	g, err = a.Exchange(context.Background(), Callback{Code: "AQD-1", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	var body map[string]any
	_ = json.Unmarshal(f.last("POST", "/v26.0/9000001/owned_product_catalogs").Body, &body)
	if g.AccountID != "1230000000000077" || body["name"] != "Owletly" || body["vertical"] != "commerce" {
		t.Fatalf("created catalog %+v / %v", g, body)
	}
	if _, err := a.Refresh(context.Background(), g); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("refresh: %v", err)
	}
	f.on("GET", "/v26.0/me/businesses", f.raw(200, `{"data":[]}`))
	if _, err := a.Exchange(context.Background(), Callback{Code: "AQD-1", RedirectURI: "https://app.owletly.com/cb"}); !apperr.HasCode(err, "meta_no_business") {
		t.Fatalf("no business: %v", err)
	}
}

func mcHoodie() ListingInput {
	q := int64(7)
	zero := int64(0)
	compare := money.BDT(220000)
	return ListingInput{Ref: "tmpl-hoodie", Title: "Fleece Hoodie", Description: "<p>Warm <b>brushed</b> fleece.</p>",
		Images:      []Image{{URL: "https://cdn.owletly.test/h1.jpg"}, {URL: "https://cdn.owletly.test/h2.jpg"}},
		CheckoutURL: "https://pay.owletly.test/p/dhaka-threads/DT-HOOD-001",
		Variants: []VariantInput{
			{Ref: "v1", SKU: "DT-HOOD-001-M-BLACK", Title: "M / Black", Options: map[string]string{"size": "M", "color": "Black"}, Price: money.BDT(185000),
				CompareAt: &compare, Quantity: &q, Barcode: "8901234567890"},
			{Ref: "v2", SKU: "DT-HOOD-001-L-BLACK", Title: "L / Black", Options: map[string]string{"size": "L", "color": "Black"}, Price: money.BDT(185000),
				Quantity: &zero},
		}}
}

func TestMetaCatalogUpsertListing(t *testing.T) {
	f := newLVFake(t)
	p := mcTestProvider(t, f)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["AczWE8Qh7W"],"validation_status":[]}`))
	f.on("GET", "/v26.0/"+mcTestCatalog+"/check_batch_request_status", f.raw(200, `{"data":[{"status":"finished","errors_total_count":0,"errors":[],"warnings":[],"handle":"AczWE8Qh7W"}]}`))
	l, err := p.UpsertListing(context.Background(), mcHoodie())
	lvMustNoErr(t, err)
	if l.ExternalID != "DT-HOOD-001-M-BLACK,DT-HOOD-001-L-BLACK" || l.Status != ListingActive || len(l.Variants) != 2 || l.URL != mcHoodie().CheckoutURL {
		t.Fatalf("listing %+v", l)
	}
	c := f.last("POST", "/v26.0/"+mcTestCatalog+"/items_batch")
	if c.Header.Get("Authorization") != "Bearer EAAG-catalog" || c.Query.Get("appsecret_proof") == "" {
		t.Fatalf("auth %+v", c.Header)
	}
	var body struct {
		ItemType    string `json:"item_type"`
		AllowUpsert bool   `json:"allow_upsert"`
		Requests    []struct {
			Method string         `json:"method"`
			Data   map[string]any `json:"data"`
		} `json:"requests"`
	}
	lvMustNoErr(t, json.Unmarshal(c.Body, &body))
	if body.ItemType != "PRODUCT_ITEM" || !body.AllowUpsert || len(body.Requests) != 2 || body.Requests[0].Method != "UPDATE" {
		t.Fatalf("batch %+v", body)
	}
	d := body.Requests[0].Data
	want := map[string]any{"id": "DT-HOOD-001-M-BLACK", "title": "Fleece Hoodie - M / Black", "description": "Warm brushed fleece.",
		"availability": "in stock", "condition": "new", "price": "2200.00 BDT", "sale_price": "1850.00 BDT",
		"link": "https://pay.owletly.test/p/dhaka-threads/DT-HOOD-001", "image_link": "https://cdn.owletly.test/h1.jpg",
		"additional_image_link": "https://cdn.owletly.test/h2.jpg", "brand": "Dhaka Threads Ltd.", "item_group_id": "tmpl-hoodie",
		"quantity_to_sell_on_facebook": float64(7), "color": "Black", "size": "M", "gtin": "8901234567890", "status": "active"}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("data[%s] = %v, want %v", k, d[k], v)
		}
	}
	if d2 := body.Requests[1].Data; d2["availability"] != "out of stock" || d2["sale_price"] != nil || d2["price"] != "1850.00 BDT" {
		t.Fatalf("second variant %+v", d2)
	}
	// Meta refuses one item: the listing keeps the other, the refusal is a listing issue
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["H2"],"validation_status":[{"retailer_id":"DT-HOOD-001-L-BLACK",
		"errors":[{"message":"The image is smaller than 500 x 500 pixels."}],"warnings":[]}]}`))
	f.on("GET", "/v26.0/"+mcTestCatalog+"/check_batch_request_status", f.raw(200, `{"data":[{"status":"in_progress","errors_total_count":0,"handle":"H2"}]}`))
	l, err = p.UpsertListing(context.Background(), mcHoodie())
	lvMustNoErr(t, err)
	if l.ExternalID != "DT-HOOD-001-M-BLACK" || l.Status != ListingDraft || len(l.Variants) != 1 {
		t.Fatalf("partial listing %+v", l)
	}
	// processing errors from the status check count too; every item refused is an error with Meta's message
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["H3"],"validation_status":[]}`))
	f.on("GET", "/v26.0/"+mcTestCatalog+"/check_batch_request_status", f.raw(200, `{"data":[{"status":"finished","errors_total_count":2,
		"errors":[{"line":1,"id":"DT-HOOD-001-M-BLACK","message":"Missing brand"},{"line":2,"id":"DT-HOOD-001-L-BLACK","message":"Missing brand"}],"handle":"H3"}]}`))
	if _, err := p.UpsertListing(context.Background(), mcHoodie()); !apperr.HasCode(err, "meta_catalog_rejected") || !strings.Contains(err.Error(), "Missing brand") {
		t.Fatalf("all refused: %v", err)
	}
	st, err := p.BatchStatus(context.Background(), "H3")
	if err != nil || !st.Finished() || st.ErrorsTotal != 2 || len(st.Issues) != 2 || st.Issues[0].Severity != "error" {
		t.Fatalf("batch status %+v %v", st, err)
	}
	if c := f.last("GET", "/v26.0/"+mcTestCatalog+"/check_batch_request_status"); c.Query.Get("handle") != "H3" {
		t.Fatalf("status query %v", c.Query)
	}
	// the offsite checkout link is mandatory (Shops checkout ended 2025-09-04)
	in := mcHoodie()
	in.CheckoutURL = ""
	if _, err := p.UpsertListing(context.Background(), in); err == nil {
		t.Fatal("listing without a checkout link")
	}
	in.CheckoutURL = "http://pay.owletly.test/x"
	if _, err := p.UpsertListing(context.Background(), in); err == nil {
		t.Fatal("http checkout link accepted")
	}
}

func TestMetaCatalogInventoryStatusAndListings(t *testing.T) {
	f := newLVFake(t)
	p := mcTestProvider(t, f)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["H"],"validation_status":[{"retailer_id":"GONE-SKU",
		"errors":[{"message":"Item does not exist in the catalog."}]}]}`))
	res, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "DT-HOOD-001-M-BLACK", Available: 5},
		{ExternalVariantID: "GONE-SKU", Available: 2}, {ExternalVariantID: "", Available: 1}, {ExternalVariantID: "DT-PNJ-001", Available: -3}})
	lvMustNoErr(t, err)
	if res[0].Error != "" || res[1].Error == "" || !res[1].Permanent || !res[2].Permanent || res[3].Available != 0 {
		t.Fatalf("inventory results %+v", res)
	}
	var body struct {
		AllowUpsert bool `json:"allow_upsert"`
		Requests    []struct {
			Data map[string]any `json:"data"`
		} `json:"requests"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/v26.0/"+mcTestCatalog+"/items_batch").Body, &body))
	if body.AllowUpsert || len(body.Requests) != 3 || body.Requests[0].Data["quantity_to_sell_on_facebook"] != float64(5) ||
		body.Requests[2].Data["availability"] != "out of stock" || len(body.Requests[0].Data) != 3 {
		t.Fatalf("inventory batch %+v", body)
	}
	// pause = archived, resume = active (no upsert)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["H"],"validation_status":[]}`))
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "A,B", ListingPaused))
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/v26.0/"+mcTestCatalog+"/items_batch").Body, &body))
	if len(body.Requests) != 2 || body.Requests[1].Data["status"] != "archived" || body.AllowUpsert {
		t.Fatalf("pause batch %+v", body)
	}
	// list items: variants grouped by retailer_product_group_id, formatted prices parsed exactly, paging by cursor
	f.on("GET", "/v26.0/"+mcTestCatalog+"/products", f.raw(200, `{"data":[
		{"id":"7001","retailer_id":"DT-HOOD-001-M-BLACK","retailer_product_group_id":"tmpl-hoodie","name":"Fleece Hoodie - M / Black","availability":"in stock",
		 "price":"BDT2,200.00","sale_price":"BDT1,850.00","currency":"BDT","url":"https://pay.owletly.test/p/x","image_url":"https://cdn/x.jpg","inventory":7,"size":"M","color":"Black"},
		{"id":"7002","retailer_id":"DT-HOOD-001-L-BLACK","retailer_product_group_id":"tmpl-hoodie","name":"Fleece Hoodie - L / Black","availability":"out of stock",
		 "price":"৳1,850.00","currency":"BDT","inventory":0},
		{"id":"7003","retailer_id":"DT-PNJ-001","name":"Eid Panjabi","availability":"in stock","price":"2450.00 BDT","currency":"BDT"}],
		"paging":{"cursors":{"before":"MAZDZD","after":"MjQZD"},"next":"https://graph.facebook.com/v26.0/x?access_token=SECRET&after=MjQZD"}}`))
	page, err := p.ListListings(context.Background(), ListingQuery{Limit: 50})
	lvMustNoErr(t, err)
	if len(page.Items) != 2 || !page.HasMore || page.Next != "MjQZD" {
		t.Fatalf("page %+v", page)
	}
	h := page.Items[0]
	if h.ExternalID != "DT-HOOD-001-M-BLACK,DT-HOOD-001-L-BLACK" || len(h.Variants) != 2 || h.Status != ListingActive ||
		h.Variants[0].Price.Minor != 185000 || h.Variants[0].CompareAt == nil || h.Variants[0].CompareAt.Minor != 220000 ||
		h.Variants[1].Price.Minor != 185000 || *h.Variants[1].Available != 0 {
		t.Fatalf("hoodie %+v", h)
	}
	if page.Items[1].Variants[0].Price != money.BDT(245000) {
		t.Fatalf("panjabi %+v", page.Items[1])
	}
	for _, c := range f.all("GET", "/v26.0/"+mcTestCatalog+"/products") {
		if strings.Contains(c.Query.Encode(), "SECRET") {
			t.Fatal("paging.next (with a token) was followed")
		}
	}
}

func TestMetaCatalogProductSetsErrorsAndRevoke(t *testing.T) {
	f := newLVFake(t)
	p := mcTestProvider(t, f)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/product_sets", f.raw(200, `{"id":"5550000001"}`))
	ps, err := p.UpsertProductSet(context.Background(), "", "Winter collection", []string{"B", "A", "A", " "})
	lvMustNoErr(t, err)
	var body map[string]any
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/v26.0/"+mcTestCatalog+"/product_sets").Body, &body))
	if ps.ID != "5550000001" || len(ps.RetailerIDs) != 2 || body["name"] != "Winter collection" ||
		body["filter"] != `{"retailer_id":{"is_any":["A","B"]}}` {
		t.Fatalf("product set %+v / %v", ps, body)
	}
	f.on("POST", "/v26.0/5550000001", f.raw(200, `{"success":true}`))
	if ps, err = p.UpsertProductSet(context.Background(), "5550000001", "Winter collection", []string{"C"}); err != nil || ps.ID != "5550000001" {
		t.Fatalf("update set %+v %v", ps, err)
	}
	if _, err := p.UpsertProductSet(context.Background(), "../x", "n", []string{"C"}); err == nil {
		t.Fatal("bad set id accepted")
	}
	// Business Use Case throttling: the wait comes from estimated_time_to_regain_access (minutes)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(400, `{"error":{"message":"(#80014) There have been too many calls for the batch uploads to this catalog account.","type":"OAuthException","code":80014,"fbtrace_id":"T"}}`,
		"X-Business-Use-Case-Usage", `{"9000001":[{"type":"catalog_batch","call_count":100,"total_cputime":40,"total_time":40,"estimated_time_to_regain_access":3}]}`))
	_, err = p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "A", Available: 1}})
	if d, ok := RetryAfterOf(err); !ok || d != 3*time.Minute {
		t.Fatalf("throttle %v (%v)", err, d)
	}
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(400, `{"error":{"message":"Error validating access token: Session has expired","type":"OAuthException","code":190,"error_subcode":463}}`))
	if _, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "A", Available: 1}}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired token: %v", err)
	}
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(500, `{"error":{"message":"An unexpected error has occurred.","code":2}}`))
	if _, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "A", Available: 1}}); !IsRetryable(err) || strings.Contains(err.Error(), "EAAG") {
		t.Fatalf("outage: %v", err)
	}
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(403, `{"error":{"message":"(#10) Requires catalog_management permission","code":10}}`))
	if _, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "A", Available: 1}}); !apperr.HasCode(err, "channel_forbidden") {
		t.Fatalf("permission: %v", err)
	}
	// account and revoke (only catalog_management: the same person's Page / WhatsApp connections keep working)
	f.on("GET", "/v26.0/"+mcTestCatalog, f.raw(200, `{"id":"`+mcTestCatalog+`","name":"owletly","business":{"id":"9000001","name":"Dhaka Threads Ltd."}}`))
	info, err := p.Account(context.Background())
	if err != nil || info.ExternalID != mcTestCatalog || info.Name != "Dhaka Threads Ltd. · owletly" {
		t.Fatalf("account %+v %v", info, err)
	}
	f.on("DELETE", "/v26.0/me/permissions/catalog_management", f.raw(200, `{"success":true}`))
	lvMustNoErr(t, p.Revoke(context.Background()))
	f.on("DELETE", "/v26.0/me/permissions/catalog_management", f.raw(400, `{"error":{"message":"Cannot revoke a system user's permissions","code":100}}`))
	if err := p.Revoke(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("system user revoke: %v", err)
	}
	if mcParsePrice("$12.00", "USD") != money.New(1200, "USD") || mcParsePrice("1,850.50 BDT", "") != money.BDT(185050) {
		t.Fatal("price parsing")
	}
}

// A variant's own landing link (VariantInput.CheckoutURL, 2026-12-04) wins over the listing's, so a buyer who picked
// a size lands on that size; a non-https one is ignored.
func TestMetaCatalogVariantLandingLink(t *testing.T) {
	f := newLVFake(t)
	p := mcTestProvider(t, f)
	f.on("POST", "/v26.0/"+mcTestCatalog+"/items_batch", f.raw(200, `{"handles":["H1"],"validation_status":[]}`))
	f.on("GET", "/v26.0/"+mcTestCatalog+"/check_batch_request_status", f.raw(200, `{"data":[{"status":"finished","errors_total_count":0,"handle":"H1"}]}`))
	in := mcHoodie()
	in.Variants[0].CheckoutURL = "https://api.owletly.test/public/v1/connect/l/abc?v=v1"
	in.Variants[1].CheckoutURL = "http://insecure.test/x"
	_, err := p.UpsertListing(context.Background(), in)
	lvMustNoErr(t, err)
	var body struct {
		Requests []struct {
			Data map[string]any `json:"data"`
		} `json:"requests"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("POST", "/v26.0/"+mcTestCatalog+"/items_batch").Body, &body))
	if body.Requests[0].Data["link"] != "https://api.owletly.test/public/v1/connect/l/abc?v=v1" || body.Requests[1].Data["link"] != in.CheckoutURL {
		t.Fatalf("links %v / %v", body.Requests[0].Data["link"], body.Requests[1].Data["link"])
	}
}
