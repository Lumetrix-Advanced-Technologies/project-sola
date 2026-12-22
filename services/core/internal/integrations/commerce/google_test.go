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

// Google Merchant API contract tests. Shapes come from the Merchant API discovery documents (products_v1,
// inventories_v1, accounts_v1, datasources_v1, revision 20261202) and guides (developers.google.com/merchant/api:
// productInputs.insert, frequent updates, quotas; Google OAuth 2.0 for web server apps; read 2026-12-04).

const gmcProductPath = "/products/v1/accounts/123456"

func gmcTestConfig(f *lvFake, g Grant) Config {
	return Config{Config: ikit.Config{Name: PlatformGoogleMerchant, BaseURL: f.srv.URL, HTTP: f.srv.Client(), Clock: clock.NewFixed(epoch)},
		App: AppCredentials{ClientID: "1234-test.apps.googleusercontent.com", ClientSecret: "google-secret",
			Extra: map[string]string{"token_url": f.srv.URL + "/token", "revoke_url": f.srv.URL + "/revoke"}}, Grant: g}
}

func gmcTestProvider(t *testing.T, f *lvFake, ds string) *gmcProvider {
	t.Helper()
	p, err := newGoogleMerchant(gmcTestConfig(f, Grant{AccessToken: "ya29.a0-test-access", RefreshToken: "1//0g-test-refresh", AccountID: "123456",
		Extra: map[string]string{"content_language": "en", "feed_label": "GB", "data_source": ds}}))
	lvMustNoErr(t, err)
	return p.(*gmcProvider)
}

func TestGoogleOAuthOfflineAndAccount(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", "/token", func(w http.ResponseWriter, r *http.Request, body []byte) {
		form, _ := url.ParseQuery(string(body))
		if form.Get("client_id") != "1234-test.apps.googleusercontent.com" || form.Get("client_secret") != "google-secret" {
			t.Errorf("client auth %v", form)
		}
		if form.Get("grant_type") == "refresh_token" {
			f.file(200, "google_merchant", "token_refreshed.json")(w, r, body)
			return
		}
		f.file(200, "google_merchant", "token.json")(w, r, body)
	})
	f.on("GET", "/accounts/v1/accounts", f.file(200, "google_merchant", "accounts.json"))
	f.on("GET", "/datasources/v1/accounts/123456/dataSources", f.file(200, "google_merchant", "datasources_other.json"))
	f.on("POST", "/datasources/v1/accounts/123456/dataSources", f.file(200, "google_merchant", "datasource_created.json"))
	a, err := newGoogleAuth(gmcTestConfig(f, Grant{}))
	lvMustNoErr(t, err)
	u, err := a.AuthorizeURL(AuthRequest{State: "st", RedirectURI: "https://app.owletly.com/cb", Scopes: []string{"ignored"}})
	lvMustNoErr(t, err)
	pu, _ := url.Parse(u)
	q := pu.Query()
	if pu.Host != "accounts.google.com" || pu.Path != "/o/oauth2/v2/auth" || q.Get("scope") != "https://www.googleapis.com/auth/content" ||
		q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("response_type") != "code" || q.Get("state") != "st" {
		t.Fatalf("consent %s", u)
	}
	g, err := a.Exchange(context.Background(), Callback{Code: "4/0Atest", RedirectURI: "https://app.owletly.com/cb"})
	lvMustNoErr(t, err)
	// the live (non-test) account wins; en-GB → language en, feed label GB; the data source was created
	if g.AccountID != "123456" || g.AccountName != "Dhaka Threads" || g.RefreshToken != "1//0g-test-refresh" || g.Extra["content_language"] != "en" ||
		g.Extra["feed_label"] != "GB" || g.Extra["data_source"] != "accounts/123456/dataSources/10000001" {
		t.Fatalf("grant %+v", g)
	}
	var created map[string]any
	_ = json.Unmarshal(f.last("POST", "/datasources/v1/accounts/123456/dataSources").Body, &created)
	if created["displayName"] != "Owletly" || created["primaryProductDataSource"] == nil { // D-1081: the Merchant Center name
		t.Fatalf("data source body %v", created)
	}
	if f.last("GET", "/accounts/v1/accounts").Header.Get("Authorization") != "Bearer ya29.a0-test-access" {
		t.Fatal("bearer")
	}
	ng, err := a.Refresh(context.Background(), g)
	lvMustNoErr(t, err)
	if ng.AccessToken != "ya29.a0-test-access-2" || ng.RefreshToken != g.RefreshToken || ng.Extra["data_source"] != g.Extra["data_source"] {
		t.Fatalf("refresh %+v", ng)
	}
	// granular consent: the content scope unticked → refused; no refresh token → refused
	f.on("POST", "/token", f.file(200, "google_merchant", "token_scope_denied.json"))
	if _, err := a.Exchange(context.Background(), Callback{Code: "c"}); !apperr.HasCode(err, "google_scope_denied") {
		t.Fatalf("scope: %v", err)
	}
	f.on("POST", "/token", f.file(200, "google_merchant", "token_no_refresh.json"))
	if _, err := a.Exchange(context.Background(), Callback{Code: "c"}); !apperr.HasCode(err, "google_no_offline_access") {
		t.Fatalf("offline: %v", err)
	}
	f.on("POST", "/token", f.file(200, "google_merchant", "token.json"))
	f.on("GET", "/accounts/v1/accounts", f.raw(200, `{"accounts":[]}`))
	if _, err := a.Exchange(context.Background(), Callback{Code: "c"}); !apperr.HasCode(err, "google_no_merchant_account") {
		t.Fatalf("no account: %v", err)
	}
	f.on("POST", "/token", f.raw(400, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	if _, err := a.Refresh(context.Background(), g); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked: %v", err)
	}
	for _, c := range []struct{ in, lang, label string }{{"en-US", "en", "US"}, {"bn-BD", "bn", "BD"}, {"en", "en", "BD"}, {"", "en", "BD"}, {"pt_BR", "pt", "BR"}} {
		if l, lb := gmcLocale(c.in); l != c.lang || lb != c.label {
			t.Errorf("locale %s → %s %s", c.in, l, lb)
		}
	}
}

func TestGoogleProductsAndStatus(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", gmcProductPath+"/products", f.file(200, "google_merchant", "products.json"))
	f.on("GET", "/accounts/v1/accounts/123456", f.file(200, "google_merchant", "account.json"))
	p := gmcTestProvider(t, f, "accounts/123456/dataSources/10000001")
	acct, err := p.Account(context.Background())
	lvMustNoErr(t, err)
	if acct.ExternalID != "123456" || acct.Domain != "dhakathreads.example" || acct.Timezone != "Asia/Dhaka" {
		t.Fatalf("account %+v", acct)
	}
	pg, err := p.ListListings(context.Background(), ListingQuery{Limit: 2000})
	lvMustNoErr(t, err)
	if f.last("GET", gmcProductPath+"/products").Query.Get("pageSize") != "1000" {
		t.Fatal("page size is capped at 1000")
	}
	if !pg.HasMore || pg.Next != "page-token-2" || len(pg.Items) != 2 {
		t.Fatalf("page %+v", pg)
	}
	scarf, cushion := pg.Items[0], pg.Items[1]
	if scarf.ExternalID != "en~GB~DT-SCARF-RED,en~GB~DT-SCARF-BLUE" || len(scarf.Variants) != 2 || scarf.Status != ListingActive ||
		len(scarf.Images) != 2 || scarf.URL != "https://shop.owletly.com/dhaka-threads/p/scarf" {
		t.Fatalf("grouped listing %+v", scarf)
	}
	red, blue := scarf.Variants[0], scarf.Variants[1]
	if red.Price.Minor != 1749 || red.Price.Currency != "GBP" || red.Barcode != "5012345678900" || red.Options["color"] != "red" || red.SKU != "DT-SCARF-RED" {
		t.Fatalf("red %+v", red)
	}
	if blue.Price.Minor != 1599 || blue.CompareAt == nil || blue.CompareAt.Minor != 1999 {
		t.Fatalf("sale price %+v", blue)
	}
	if cushion.Status != ListingPaused || cushion.ExternalID != "en~GB~DT-CUSHION" {
		t.Fatalf("disapproved product is paused for the owner: %+v", cushion)
	}
	// the Listing contract carries the disapprovals (connect stores them on the links): disapproved first
	if len(cushion.Issues) != 2 || cushion.Issues[0].Severity != IssueDisapproved || cushion.Issues[0].Attribute != "link" ||
		cushion.Issues[0].Code != "missing_attribute_link" || cushion.Issues[0].ExternalVariantID != "en~GB~DT-CUSHION" ||
		cushion.Issues[1].Severity != IssueDemoted || len(scarf.Issues) != 0 {
		t.Fatalf("listing issues %+v / %+v", cushion.Issues, scarf.Issues)
	}
	// disapprovals reach the owner as issues (disapproved first)
	f.on("GET", gmcProductPath+"/products/"+gmcSegment("en~GB~DT-CUSHION"), f.file(200, "google_merchant", "product_disapproved.json"))
	issues, err := p.ProductIssues(context.Background(), []string{"en~GB~DT-CUSHION", "en~GB~NOT-YET"})
	lvMustNoErr(t, err)
	if len(issues) != 2 || issues[0].Severity != "DISAPPROVED" || issues[0].Attribute != "link" || !issues[0].Fixable ||
		issues[0].Documentation == "" || issues[1].Severity != "DEMOTED" || issues[0].ExternalVariantID != "en~GB~DT-CUSHION" {
		t.Fatalf("issues %+v", issues)
	}
	for _, c := range []struct {
		js   string
		want string
	}{
		{`{"archived":true}`, ListingArchived}, {`{"productAttributes":{"pause":"ALL"}}`, ListingPaused}, {`{}`, ListingDraft},
		{`{"productStatus":{"destinationStatuses":[{"pendingCountries":["BD"]}]}}`, ListingDraft},
		{`{"productStatus":{"destinationStatuses":[{"approvedCountries":["BD"],"disapprovedCountries":["US"]}]}}`, ListingActive},
	} {
		var g gmcProduct
		lvMustNoErr(t, json.Unmarshal([]byte(c.js), &g))
		if got := gmcStatus(g); got != c.want {
			t.Errorf("%s → %s", c.js, got)
		}
	}
}

func TestGoogleUpsertPauseAndInventory(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/datasources/v1/accounts/123456/dataSources", f.file(200, "google_merchant", "datasources_owletly.json"))
	f.on("POST", gmcProductPath+"/productInputs:insert", f.file(200, "google_merchant", "product_input.json"))
	p := gmcTestProvider(t, f, "") // no data source in the grant: found on first use
	qty := int64(0)
	compare := money.New(1999, "GBP")
	l, err := p.UpsertListing(context.Background(), ListingInput{Ref: "tmpl-1", Title: "Jamdani cotton scarf", Description: "<p>Handwoven</p>",
		CheckoutURL: "https://shop.owletly.com/dhaka-threads/p/scarf",
		Images:      []Image{{URL: "https://cdn.example/1.jpg"}, {URL: "https://cdn.example/2.jpg"}},
		Variants: []VariantInput{
			{Ref: "v1", SKU: "DT-SCARF-RED", Barcode: "5012345678900", Title: "Red", Options: map[string]string{"color": "red"}, Price: money.New(1749, "GBP")},
			{Ref: "v2", SKU: "DT-SCARF-BLUE", Title: "Blue", Options: map[string]string{"color": "blue"}, Price: money.New(1599, "GBP"), CompareAt: &compare, Quantity: &qty},
		}})
	lvMustNoErr(t, err)
	calls := f.all("POST", gmcProductPath+"/productInputs:insert")
	if len(calls) != 2 || calls[0].Query.Get("dataSource") != "accounts/123456/dataSources/10000001" {
		t.Fatalf("inserts %d %v", len(calls), calls[0].Query)
	}
	var red, blue struct {
		OfferID           string        `json:"offerId"`
		ContentLanguage   string        `json:"contentLanguage"`
		FeedLabel         string        `json:"feedLabel"`
		ProductAttributes gmcAttributes `json:"productAttributes"`
	}
	lvMustNoErr(t, json.Unmarshal(calls[0].Body, &red))
	lvMustNoErr(t, json.Unmarshal(calls[1].Body, &blue))
	ra, ba := red.ProductAttributes, blue.ProductAttributes
	if red.OfferID != "DT-SCARF-RED" || red.ContentLanguage != "en" || red.FeedLabel != "GB" || ra.Price.AmountMicros != "17490000" || ra.Price.CurrencyCode != "GBP" ||
		ra.Availability != "IN_STOCK" || ra.ItemGroupID != "tmpl-1" || ra.Title != "Jamdani cotton scarf - Red" || ra.Description != "Handwoven" ||
		ra.Link != "https://shop.owletly.com/dhaka-threads/p/scarf" || ra.ImageLink != "https://cdn.example/1.jpg" || len(ra.AdditionalImageLinks) != 1 ||
		ra.GTINs[0] != "5012345678900" || ra.IdentifierExists != nil || ra.Color != "red" {
		t.Fatalf("red input %+v", red)
	}
	if ba.Availability != "OUT_OF_STOCK" || ba.Price.AmountMicros != "19990000" || ba.SalePrice == nil || ba.SalePrice.AmountMicros != "15990000" ||
		ba.IdentifierExists == nil || *ba.IdentifierExists {
		t.Fatalf("blue input %+v", ba)
	}
	if l.ExternalID != "en~GB~DT-SCARF-RED,en~GB~DT-SCARF-RED" || l.Variants[0].SKU != "DT-SCARF-RED" || l.Variants[1].SKU != "DT-SCARF-BLUE" || l.Status != ListingDraft {
		t.Fatalf("listing %+v", l) // the fixture answers the same name twice; ids come from Google's answer
	}
	if len(f.all("POST", "/datasources/v1/accounts/123456/dataSources")) != 0 {
		t.Fatal("the existing owletly data source is reused") // the fixture's lower-case name from before D-1081 (BUG-1142)
	}
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: strings.Repeat("s", 51), Price: money.New(1, "GBP")}}}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("offer id too long: %v", err)
	}
	// pause / resume: patch with updateMask=productAttributes.pause on the base64url product input id
	seg := gmcSegment("en~GB~DT-SCARF-RED")
	f.on("PATCH", gmcProductPath+"/productInputs/"+seg, f.file(200, "google_merchant", "product_input.json"))
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "en~GB~DT-SCARF-RED", ListingPaused))
	c := f.last("PATCH", gmcProductPath+"/productInputs/"+seg)
	if c.Query.Get("updateMask") != "productAttributes.pause" || c.Query.Get("dataSource") == "" ||
		!strings.Contains(string(c.Body), `"pause":"ALL"`) || !strings.Contains(string(c.Body), `"name":"accounts/123456/productInputs/en~GB~DT-SCARF-RED"`) {
		t.Fatalf("pause %v %s", c.Query, c.Body)
	}
	lvMustNoErr(t, p.SetListingStatus(context.Background(), "en~GB~DT-SCARF-RED", ListingActive))
	if strings.Contains(string(f.last("PATCH", gmcProductPath+"/productInputs/"+seg).Body), "pause") {
		t.Fatal("resume sends the mask without a value (removes pause)")
	}
	// inventory: online availability by patch; a store's local inventory by insert
	local := "/inventories/v1/accounts/123456/products/" + seg + "/localInventories:insert"
	f.on("POST", local, f.raw(200, `{"name":"accounts/123456/products/en~GB~DT-SCARF-RED/localInventories/DHAKA-1","storeCode":"DHAKA-1"}`))
	res, err := p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "en~GB~DT-SCARF-RED", Available: 0},
		{ExternalVariantID: "en~GB~DT-SCARF-RED", LocationID: "DHAKA-1", Available: 2}, {ExternalVariantID: "", Available: 1}})
	lvMustNoErr(t, err)
	if res[0].Error != "" || res[1].Error != "" || !res[2].Permanent {
		t.Fatalf("inventory %+v", res)
	}
	if c := f.last("PATCH", gmcProductPath+"/productInputs/"+seg); c.Query.Get("updateMask") != "productAttributes.availability" || !strings.Contains(string(c.Body), `"availability":"OUT_OF_STOCK"`) {
		t.Fatalf("availability patch %v %s", c.Query, c.Body)
	}
	if !strings.Contains(string(f.last("POST", local).Body), `"localInventoryAttributes":{"availability":"LIMITED_AVAILABILITY","quantity":"2"},"storeCode":"DHAKA-1"`) {
		t.Fatalf("local inventory %s", f.last("POST", local).Body)
	}
	// quota: RESOURCE_EXHAUSTED → retry in a minute (the batch stops; links stay dirty)
	f.on("PATCH", gmcProductPath+"/productInputs/"+seg, f.file(429, "google_merchant", "error_quota.json"))
	_, err = p.SetInventory(context.Background(), []InventoryUpdate{{ExternalVariantID: "en~GB~DT-SCARF-RED", Available: 3}})
	if d, ok := RetryAfterOf(err); !ok || d != time.Minute {
		t.Fatalf("quota: %v", err)
	}
	f.on("POST", gmcProductPath+"/productInputs:insert", f.file(403, "google_merchant", "error_permission.json"))
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: "A", Price: money.New(1, "GBP")}}}); !apperr.HasCode(err, "channel_forbidden") {
		t.Fatalf("permission: %v", err)
	}
	f.on("POST", gmcProductPath+"/productInputs:insert", f.file(401, "google_merchant", "error_unauthenticated.json"))
	if _, err := p.UpsertListing(context.Background(), ListingInput{Title: "x", Variants: []VariantInput{{SKU: "A", Price: money.New(1, "GBP")}}}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: %v", err)
	}
	// money: micros both ways, JPY has no minor digits
	if m := gmcMicros(money.New(1200, "JPY")); m.AmountMicros != "1200000000" {
		t.Fatalf("jpy %v", m)
	}
	if a := (gmcPrice{AmountMicros: "15990000", CurrencyCode: "usd"}).amount(); a.Minor != 1599 || a.Currency != "USD" {
		t.Fatalf("micros → minor %v", a)
	}
	// no orders, payouts or sourcing on Google
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("google has no orders")
	}
}

func TestGoogleRevoke(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", "/revoke", f.raw(200, `{}`))
	p := gmcTestProvider(t, f, "ds")
	lvMustNoErr(t, p.Revoke(context.Background()))
	if form, _ := url.ParseQuery(string(f.last("POST", "/revoke").Body)); form.Get("token") != "1//0g-test-refresh" {
		t.Fatalf("revoke %v", form)
	}
	f.on("POST", "/revoke", f.raw(400, `{"error":"invalid_token"}`))
	lvMustNoErr(t, p.Revoke(context.Background())) // already revoked
}

// The connection's platform settings (feed label, content language, target country) win over what was recorded at
// connect time; ListingInput.Category is Google's product category and Attributes may set brand and condition.
func TestGoogleSettingsAndCategory(t *testing.T) {
	f := newLVFake(t)
	f.on("POST", gmcProductPath+"/productInputs:insert", f.file(200, "google_merchant", "product_input.json"))
	cfg := gmcTestConfig(f, Grant{AccessToken: "ya29.a0-test-access", AccountID: "123456",
		Extra: map[string]string{"content_language": "en", "feed_label": "GB", "data_source": "accounts/123456/dataSources/10000001"}})
	cfg.Settings = map[string]string{"feed_label": "BD", "content_language": "bn"}
	p, err := newGoogleMerchant(cfg)
	lvMustNoErr(t, err)
	_, err = p.UpsertListing(context.Background(), ListingInput{Ref: "t", Title: "Clay cups", CheckoutURL: "https://pay.owletly.com/c/x",
		Category: "Home & Garden > Kitchen & Dining", Attributes: map[string]string{"brand": "Dhaka Clay", "condition": "refurbished"},
		Variants: []VariantInput{{Ref: "v", SKU: "CUP-4", Price: money.New(78000, "BDT")}}})
	lvMustNoErr(t, err)
	var in struct {
		ContentLanguage   string        `json:"contentLanguage"`
		FeedLabel         string        `json:"feedLabel"`
		ProductAttributes gmcAttributes `json:"productAttributes"`
	}
	lvMustNoErr(t, json.Unmarshal(f.last("POST", gmcProductPath+"/productInputs:insert").Body, &in))
	a := in.ProductAttributes
	if in.ContentLanguage != "bn" || in.FeedLabel != "BD" || a.GoogleCategory != "Home & Garden > Kitchen & Dining" || a.Brand != "Dhaka Clay" ||
		a.Condition != "REFURBISHED" || a.Link != "https://pay.owletly.com/c/x" {
		t.Fatalf("input %+v", in)
	}
	// only the target country set: it becomes the feed label
	cfg.Settings = map[string]string{"country": "us"}
	p2, _ := newGoogleMerchant(cfg)
	if g := p2.(*gmcProvider); g.label != "US" || g.lang != "en" {
		t.Fatalf("country as feed label: %s %s", g.label, g.lang)
	}
}

// A variant's own landing link (VariantInput.CheckoutURL, 2026-12-04) is that offer's link.
func TestGoogleVariantLandingLink(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/datasources/v1/accounts/123456/dataSources", f.file(200, "google_merchant", "datasources_owletly.json"))
	f.on("POST", gmcProductPath+"/productInputs:insert", f.file(200, "google_merchant", "product_input.json"))
	p := gmcTestProvider(t, f, "")
	_, err := p.UpsertListing(context.Background(), ListingInput{Ref: "tmpl-1", Title: "Scarf", CheckoutURL: "https://api.owletly.test/public/v1/connect/l/abc",
		Variants: []VariantInput{
			{Ref: "v1", SKU: "S-RED", Title: "Red", Price: money.New(1749, "GBP"), CheckoutURL: "https://api.owletly.test/public/v1/connect/l/abc?v=v1"},
			{Ref: "v2", SKU: "S-BLUE", Title: "Blue", Price: money.New(1749, "GBP")},
		}})
	lvMustNoErr(t, err)
	calls := f.all("POST", gmcProductPath+"/productInputs:insert")
	var a, b struct {
		ProductAttributes gmcAttributes `json:"productAttributes"`
	}
	lvMustNoErr(t, json.Unmarshal(calls[0].Body, &a))
	lvMustNoErr(t, json.Unmarshal(calls[1].Body, &b))
	if a.ProductAttributes.Link != "https://api.owletly.test/public/v1/connect/l/abc?v=v1" || b.ProductAttributes.Link != "https://api.owletly.test/public/v1/connect/l/abc" {
		t.Fatalf("links %q / %q", a.ProductAttributes.Link, b.ProductAttributes.Link)
	}
}
