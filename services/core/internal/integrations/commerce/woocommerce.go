package commerce

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// WooCommerce live adapter (REST API v3; kb/architecture/integrations/woocommerce.md).
//
//   - Auth: the application key grant /wc-auth/v1/authorize (app_name, scope=read_write, user_id=<state>,
//     return_url, callback_url over HTTPS). The shop POSTs {key_id, user_id, consumer_key, consumer_secret,
//     key_permissions} to the callback; the keys are checked against the shop before they are accepted, and connect
//     seals them (consumer key = access token, consumer secret in Grant.Extra). Keys do not expire.
//     https://woocommerce.github.io/woocommerce-rest-api-docs/#rest-api-keys
//   - Calls: https://<shop>/wp-json/wc/v3/... with HTTP Basic auth (consumer key / secret) over HTTPS only.
//   - SSRF guard: the shop URL is merchant-supplied. It passes ValidateMerchantURL (https, public addresses only)
//     and every request goes through SafeHTTPClient (the dialer re-checks the address it connects to: no private,
//     loopback or link-local targets, also after DNS rebinding or a redirect).
//   - Webhooks: X-WC-Webhook-Signature = base64(HMAC-SHA256(raw body, webhook secret)). owletly creates its webhooks
//     on connect with a per-shop secret derived from owletly's app webhook secret (a shop owner can read their own
//     webhook secrets in wp-admin, so a shared secret would let one shop forge another's webhooks).
//
// WooCommerce does not collect money itself: an order paid online (any gateway except cash on delivery) is marked
// platform_collected because the money reached the merchant outside owletly's courier; cash-on-delivery orders are
// collected by the merchant's courier (D-587).

const (
	wooAPIPath = "/wp-json/wc/v3"
	// wooWebhookHorizon: WooCommerce delivers webhooks from its action queue, which runs on WP-Cron and may lag on a
	// quiet shop; a delivery refused as stale counts towards the shop disabling the webhook.
	wooWebhookHorizon = 24 * time.Hour
	wooBatch          = 100
	wooRefMeta        = "_owletly_ref"
	wooFulfilMeta     = "_owletly_fulfillment"
	wooFulfilRefMeta  = "_owletly_fulfillment_ref"
	// wooNoticeMeta is the order meta Owletly's notice snippet writes at checkout: the shopper notice version shown
	wooNoticeMeta = "_owletly_network_notice_version"
)

// wooAppName is how the shop owner sees Owletly in WooCommerce: the key-grant screen (app_name, unless the app
// credentials name the app) and the webhook names "Owletly <topic>" under Settings → Advanced → Webhooks (D-1081).
// The webhooks created before 2026-12-22 are named "owletly <topic>": ownWebhooks matches the prefix without case.
const wooAppName = "Owletly"

// wooWebhookTopics are the webhooks owletly registers on a shop.
var wooWebhookTopics = []string{"order.created", "order.updated", "order.deleted", "product.updated", "product.deleted"}

// wooNet is the network policy for merchant-supplied shop URLs: strict in production (https, public addresses,
// SafeHTTPClient). Contract tests replace it to reach an httptest server on 127.0.0.1.
var wooNet = struct {
	sync.Mutex
	policy func() URLPolicy
	client func() *http.Client
}{
	policy: func() URLPolicy { return URLPolicy{} },
	client: wooSafeClient,
}

var (
	wooSafeOnce sync.Once
	wooSafe     *http.Client
)

// wooSafeClient is the one SSRF-guarded client every shop connection shares (connection reuse across jobs).
func wooSafeClient() *http.Client {
	wooSafeOnce.Do(func() { wooSafe = SafeHTTPClient(20*time.Second, false) })
	return wooSafe
}

func wooPolicy() URLPolicy {
	wooNet.Lock()
	defer wooNet.Unlock()
	return wooNet.policy()
}

func wooClient() *http.Client {
	wooNet.Lock()
	defer wooNet.Unlock()
	return wooNet.client()
}

func init() {
	Register(PlatformWooCommerce, Adapter{Provider: newWooProvider, Authorizer: newWooAuth, Verifier: wooWebhooks{}})
}

// wooShop validates a merchant shop URL (SSRF guard).
func wooShop(ctx context.Context, raw string) (*url.URL, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return ValidateMerchantURL(ctx, raw, wooPolicy())
}

// wooAccountKey is the stable account id of a shop: lower-case host (with a non-default port) and path, no scheme.
func wooAccountKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if p := u.Port(); p != "" && p != "443" && p != "80" {
		host += ":" + p
	}
	return host + strings.TrimRight(u.EscapedPath(), "/")
}

// wooWebhookSecret derives a shop's webhook secret from owletly's app secret.
func wooWebhookSecret(master, account string) string {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte("owletly:woocommerce:webhook:" + account))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func wooMaster(app AppCredentials) string { return orDefault(app.WebhookSecret, app.ClientSecret) }

// --- authorization ----------------------------------------------------------------------------------------------

type wooAuth struct {
	cfg Config
	now func() time.Time
}

func newWooAuth(cfg Config) (Authorizer, error) {
	return &wooAuth{cfg: cfg, now: liveClock(cfg)}, nil
}

func (a *wooAuth) AuthorizeURL(req AuthRequest) (string, error) {
	shop, err := wooShop(context.Background(), orDefault(req.ShopDomain, a.cfg.ShopDomain))
	if err != nil {
		return "", err
	}
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("woocommerce: state and redirect_uri are required")
	}
	cb, err := url.Parse(req.RedirectURI)
	if err != nil || (cb.Scheme != "https" && !wooPolicy().AllowInsecure) {
		return "", unprocessable("callback_not_https", "WooCommerce sends the keys only to an https callback; set callback_base_url to the public https origin")
	}
	ret := *cb
	rq := ret.Query()
	rq.Set("state", req.State) // WooCommerce appends success= and user_id=; connect finds the state here
	ret.RawQuery = rq.Encode()
	// app_name is the name WooCommerce shows the shop owner on the key-grant screen (D-1081: "Owletly", BUG-1142)
	q := url.Values{"app_name": {orDefault(strings.TrimSpace(a.cfg.App.ClientID), wooAppName)}, "scope": {"read_write"},
		"user_id": {orDefault(req.UserRef, req.State)}, "return_url": {ret.String()}, "callback_url": {req.RedirectURI}}
	return shop.String() + "/wc-auth/v1/authorize?" + q.Encode(), nil
}

type wooKeyPost struct {
	KeyID          flexString `json:"key_id"`
	UserID         flexString `json:"user_id"`
	ConsumerKey    string     `json:"consumer_key"`
	ConsumerSecret string     `json:"consumer_secret"`
	KeyPermissions string     `json:"key_permissions"`
}

// Exchange accepts the keys WooCommerce POSTs to the callback (and refuses the browser return without them).
func (a *wooAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	if cb.CallbackKind != "key_post" || len(cb.Body) == 0 {
		if cb.Query != nil && cb.Query.Get("success") == "0" {
			return Grant{}, apperr.Unprocessable("access_denied", "the shop owner declined the connection")
		}
		return Grant{}, apperr.Unprocessable("keys_not_received", "WooCommerce did not deliver the API keys; connect again")
	}
	var k wooKeyPost
	if err := json.Unmarshal(cb.Body, &k); err != nil {
		return Grant{}, apperr.BadRequest("invalid_body", "the WooCommerce key delivery is not JSON")
	}
	if cb.State != "" && k.UserID.String() != cb.State {
		return Grant{}, apperr.BadRequest("invalid_state", "state mismatch")
	}
	if !strings.HasPrefix(k.ConsumerKey, "ck_") || !strings.HasPrefix(k.ConsumerSecret, "cs_") || len(k.ConsumerKey) > 200 || len(k.ConsumerSecret) > 200 {
		return Grant{}, apperr.BadRequest("invalid_keys", "WooCommerce delivered malformed API keys")
	}
	if k.KeyPermissions != "read_write" {
		return Grant{}, apperr.Unprocessable("insufficient_permissions", "Owletly needs read/write access to the shop")
	}
	shop, err := wooShop(ctx, orDefault(a.cfg.ShopDomain, cb.ShopDomain))
	if err != nil {
		return Grant{}, err
	}
	p := &wooProvider{base: shop.String(), ck: k.ConsumerKey, cs: k.ConsumerSecret, http: wooClient(), now: a.now}
	acct, err := p.Account(ctx) // the keys must work against the shop being connected
	if err != nil {
		return Grant{}, err
	}
	account := wooAccountKey(shop.String())
	g := Grant{AccessToken: k.ConsumerKey, AccountID: account, AccountName: acct.Name, ShopDomain: shop.String(), Scopes: []string{"read_write"},
		Extra: map[string]string{"consumer_secret": k.ConsumerSecret, "key_id": k.KeyID.String()}}
	// webhooks are registered by connect through EnsureWebhooks once the connection exists (and again whenever the
	// public callback origin changes)
	return g, nil
}

// Refresh: WooCommerce keys do not expire.
func (a *wooAuth) Refresh(context.Context, Grant) (Grant, error) { return Grant{}, ErrUnsupported }

// --- provider ---------------------------------------------------------------------------------------------------

type wooProvider struct {
	Unsupported
	base   string // validated shop URL
	ck, cs string
	http   *http.Client
	now    func() time.Time

	master  string // owletly's app webhook secret (per-shop secrets derive from it; "" = poll only)
	account string

	mu       sync.Mutex
	currency string
}

func newWooProvider(cfg Config) (Provider, error) {
	ck, cs := strings.TrimSpace(cfg.Grant.AccessToken), strings.TrimSpace(cfg.Grant.Extra["consumer_secret"])
	if ck == "" || cs == "" {
		return nil, ikit.NotConfigured("commerce.woocommerce", "the connection has no API keys")
	}
	shop, err := wooShop(context.Background(), orDefault(cfg.ShopDomain, cfg.Grant.ShopDomain))
	if err != nil {
		return nil, err
	}
	return &wooProvider{base: shop.String(), ck: ck, cs: cs, http: wooClient(), now: liveClock(cfg), master: wooMaster(cfg.App),
		account: wooAccountKey(shop.String())}, nil
}

func (p *wooProvider) Platform() string { return PlatformWooCommerce }
func (p *wooProvider) Capabilities() Capabilities {
	prof, _ := ProfileOf(PlatformWooCommerce)
	return prof.Capabilities
}

type wooError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// call sends one REST call (Basic auth; JSON). out may be nil.
func (p *wooProvider) call(ctx context.Context, method, path string, q url.Values, body, out any) (liveResponse, error) {
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return liveResponse{}, apperr.Internal(fmt.Errorf("woocommerce: encode request: %w", err))
		}
		rd = bytes.NewReader(b)
	}
	u := p.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var req *http.Request
	var err error
	if rd != nil {
		req, err = http.NewRequestWithContext(ctx, method, u, rd)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, u, nil)
	}
	if err != nil {
		return liveResponse{}, apperr.Internal(fmt.Errorf("woocommerce: build request"))
	}
	req.SetBasicAuth(p.ck, p.cs)
	req.Header.Set("Accept", "application/json")
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := liveDo(p.http, req, PlatformWooCommerce, p.now())
	if err != nil {
		return liveResponse{}, err
	}
	if res.Status >= 400 {
		var e wooError
		_ = json.Unmarshal(res.Body, &e)
		switch {
		case res.Status == http.StatusUnauthorized || strings.Contains(e.Code, "authentication"):
			return res, ErrUnauthorized
		case res.Status == http.StatusForbidden:
			return res, apperr.Unprocessable("channel_scope_missing", "the WooCommerce keys lack a permission ("+platformMessage(truncate(e.Code, 60))+"); reconnect with read/write access")
		case e.Code == "rest_no_route":
			return res, apperr.Unprocessable("woo_api_unavailable", "the shop's WooCommerce REST API is not reachable (WooCommerce 3.5+ with pretty permalinks is required)")
		case res.Status == http.StatusNotFound || strings.HasSuffix(e.Code, "_invalid_id"):
			return res, ErrNotFound.WithMessage("the WooCommerce object does not exist")
		}
		return res, unprocessable("woo_error", "WooCommerce refused the request: "+orDefault(e.Message, "HTTP "+strconv.Itoa(res.Status)))
	}
	if out != nil {
		if err := json.Unmarshal(res.Body, out); err != nil {
			return res, apperr.Unprocessable("woo_bad_response", "the shop answered something other than WooCommerce JSON (a security plugin or cache in front of the API?)")
		}
	}
	return res, nil
}

func wooPages(h http.Header) int {
	n, _ := strconv.Atoi(strings.TrimSpace(h.Get("X-WP-TotalPages")))
	return n
}

// Account describes the shop (site index + general settings).
func (p *wooProvider) Account(ctx context.Context) (AccountInfo, error) {
	var site struct {
		Name string `json:"name"`
		Home string `json:"home"`
		URL  string `json:"url"`
	}
	if _, err := p.call(ctx, http.MethodGet, "/wp-json/", nil, nil, &site); err != nil && (IsRetryable(err) || apperr.HasCode(err, ErrUnauthorized.Code)) {
		return AccountInfo{}, err // the site index is informational (name); the keys are checked below
	}
	var settings []struct {
		ID    string     `json:"id"`
		Value flexString `json:"value"`
	}
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/settings/general", nil, nil, &settings); err != nil {
		return AccountInfo{}, err
	}
	a := AccountInfo{ExternalID: wooAccountKey(p.base), Name: site.Name, Domain: p.base}
	for _, s := range settings {
		switch s.ID {
		case "woocommerce_currency":
			a.Currency = strings.ToUpper(s.Value.String())
		case "woocommerce_default_country":
			c, _, _ := strings.Cut(s.Value.String(), ":")
			a.Country = strings.ToUpper(c)
		}
	}
	if a.Currency == "" {
		return AccountInfo{}, unprocessable("woo_bad_response", "the shop did not report its currency")
	}
	p.mu.Lock()
	p.currency = a.Currency
	p.mu.Unlock()
	return a, nil
}

func (p *wooProvider) shopCurrency(ctx context.Context) (string, error) {
	p.mu.Lock()
	c := p.currency
	p.mu.Unlock()
	if c != "" {
		return c, nil
	}
	var s struct {
		Value string `json:"value"`
	}
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/settings/general/woocommerce_currency", nil, nil, &s); err != nil {
		return "", err
	}
	p.mu.Lock()
	p.currency = strings.ToUpper(s.Value)
	p.mu.Unlock()
	return strings.ToUpper(s.Value), nil
}

// --- catalog ----------------------------------------------------------------------------------------------------

type wooMeta struct {
	ID    flexString `json:"id,omitempty"`
	Key   string     `json:"key"`
	Value any        `json:"value"`
}

type wooProduct struct {
	ID              flexString `json:"id"`
	Name            string     `json:"name"`
	Type            string     `json:"type"`
	Status          string     `json:"status"`
	Description     string     `json:"description"`
	SKU             string     `json:"sku"`
	Price           string     `json:"price"`
	RegularPrice    string     `json:"regular_price"`
	SalePrice       string     `json:"sale_price"`
	ManageStock     any        `json:"manage_stock"` // bool, or "parent" on variations
	StockQuantity   *int64     `json:"stock_quantity"`
	Permalink       string     `json:"permalink"`
	DateModifiedGMT string     `json:"date_modified_gmt"`
	Images          []struct {
		Src string `json:"src"`
		Alt string `json:"alt"`
	} `json:"images"`
	Attributes []struct {
		Name      string   `json:"name"`
		Option    string   `json:"option"`
		Options   []string `json:"options"`
		Variation bool     `json:"variation"`
		Visible   bool     `json:"visible"`
	} `json:"attributes"`
	MetaData []wooMeta `json:"meta_data"`
}

func wooTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func wooDate(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05") }

func wooListingStatus(s string) string {
	switch s {
	case "publish":
		return ListingActive
	case "private":
		return ListingPaused
	case "trash":
		return ListingArchived
	}
	return ListingDraft // draft, pending, future
}

func wooProductStatus(s string) string {
	switch s {
	case "", ListingActive:
		return "publish"
	case ListingPaused:
		return "private"
	}
	return "draft"
}

// wooVariantID: a simple product is its own variant ("123"); a variation is "<product>:<variation>" (the stock
// push needs the parent).
func wooVariantID(productID, variationID string) string {
	if variationID == "" || variationID == "0" {
		return productID
	}
	return productID + ":" + variationID
}

func (w wooProduct) variant(id, cur string) Variant {
	v := Variant{ExternalID: id, SKU: w.SKU, Title: w.Name, Price: mustMinor(orDefault(w.Price, w.RegularPrice), cur)}
	if reg := mustMinor(w.RegularPrice, cur); w.SalePrice != "" && reg.Minor > v.Price.Minor {
		v.CompareAt = &reg
	}
	if b, ok := w.ManageStock.(bool); ok && b && w.StockQuantity != nil {
		q := *w.StockQuantity
		v.Available = &q
	}
	for _, a := range w.Attributes {
		if a.Option != "" {
			if v.Options == nil {
				v.Options = map[string]string{}
			}
			v.Options[a.Name] = a.Option
		}
	}
	return v
}

func (p *wooProvider) variations(ctx context.Context, productID string) ([]wooProduct, error) {
	var all []wooProduct
	for page := 1; page <= 20; page++ {
		var vs []wooProduct
		res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products/"+url.PathEscape(productID)+"/variations", url.Values{
			"per_page": {"100"}, "page": {strconv.Itoa(page)}}, nil, &vs)
		if err != nil {
			return nil, err
		}
		all = append(all, vs...)
		if page >= wooPages(res.Header) || len(vs) == 0 {
			break
		}
	}
	return all, nil
}

func (p *wooProvider) listing(ctx context.Context, w wooProduct, cur string) (Listing, error) {
	l := Listing{ExternalID: w.ID.String(), Title: w.Name, Description: w.Description, Status: wooListingStatus(w.Status),
		URL: w.Permalink, UpdatedAt: wooTime(w.DateModifiedGMT)}
	for _, im := range w.Images {
		l.Images = append(l.Images, Image{URL: im.Src, Alt: im.Alt})
	}
	if w.Type == "variable" {
		vs, err := p.variations(ctx, w.ID.String())
		if err != nil {
			return Listing{}, err
		}
		for _, v := range vs {
			l.Variants = append(l.Variants, v.variant(wooVariantID(w.ID.String(), v.ID.String()), cur))
		}
	} else {
		l.Variants = []Variant{w.variant(w.ID.String(), cur)}
	}
	return l, nil
}

// ListListings pages through products (stable id order) with their variations.
func (p *wooProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Page[Listing]{}, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	page, _ := strconv.Atoi(string(q.Cursor))
	page = max(page, 1)
	qs := url.Values{"per_page": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}, "orderby": {"id"}, "order": {"asc"}}
	if q.UpdatedSince != nil {
		qs.Set("modified_after", wooDate(*q.UpdatedSince))
		qs.Set("dates_are_gmt", "true")
	}
	var ps []wooProduct
	res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", qs, nil, &ps)
	if err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: Cursor(strconv.Itoa(page))}
	for _, w := range ps {
		l, err := p.listing(ctx, w, cur)
		if err != nil {
			return Page[Listing]{}, err
		}
		out.Items = append(out.Items, l)
	}
	if page < wooPages(res.Header) {
		out.HasMore, out.Next = true, Cursor(strconv.Itoa(page+1))
	}
	return out, nil
}

func (p *wooProvider) product(ctx context.Context, id string) (wooProduct, error) {
	var w wooProduct
	_, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products/"+url.PathEscape(id), nil, nil, &w)
	return w, err
}

// wooPrice sets regular / sale price from owletly's price and compare-at.
func wooPrice(m map[string]any, v VariantInput) {
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		m["regular_price"], m["sale_price"] = minorDecimal(*v.CompareAt), minorDecimal(v.Price)
		return
	}
	m["regular_price"], m["sale_price"] = minorDecimal(v.Price), ""
}

func wooStock(m map[string]any, q *int64) {
	if q != nil {
		m["manage_stock"], m["stock_quantity"] = true, max(*q, 0)
	}
}

// wooAttributes computes the variable product's attributes from the variants (merged with the existing ones).
func wooAttributes(vs []VariantInput, existing wooProduct) ([]map[string]any, []string) {
	opts := map[string][]string{}
	var names []string
	add := func(n, v string) {
		if n == "" || v == "" {
			return
		}
		if _, ok := opts[n]; !ok {
			names = append(names, n)
		}
		if !containsString(opts[n], v) {
			opts[n] = append(opts[n], v)
		}
	}
	for _, a := range existing.Attributes {
		for _, o := range a.Options {
			add(a.Name, o)
		}
	}
	for _, v := range vs {
		keys := make([]string, 0, len(v.Options))
		for k := range v.Options {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, v.Options[k])
		}
	}
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "options": opts[n], "variation": true, "visible": true})
	}
	return out, names
}

func wooVariationAttrs(v VariantInput) []map[string]any {
	keys := make([]string, 0, len(v.Options))
	for k := range v.Options {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"name": k, "option": v.Options[k]})
	}
	return out
}

// findProduct finds a product a retried create already made: by SKU (simple) or by title + owletly ref (variable).
func (p *wooProvider) findProduct(ctx context.Context, in ListingInput, simple bool) (string, error) {
	if simple && strings.TrimSpace(in.Variants[0].SKU) != "" {
		var ps []wooProduct
		if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", url.Values{"sku": {strings.TrimSpace(in.Variants[0].SKU)}}, nil, &ps); err != nil {
			return "", err
		}
		for _, w := range ps {
			if w.SKU == strings.TrimSpace(in.Variants[0].SKU) {
				return w.ID.String(), nil
			}
		}
		return "", nil
	}
	if in.Ref == "" {
		return "", nil
	}
	var ps []wooProduct
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/products", url.Values{"search": {strings.TrimSpace(in.Title)}, "per_page": {"20"}}, nil, &ps); err != nil {
		return "", err
	}
	for _, w := range ps {
		for _, m := range w.MetaData {
			if m.Key == wooRefMeta && fmt.Sprint(m.Value) == in.Ref {
				return w.ID.String(), nil
			}
		}
	}
	return "", nil
}

// UpsertListing creates or updates a simple product (one variant without options) or a variable product with its
// variations (variations the merchant added on WooCommerce are never deleted).
func (p *wooProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Listing{}, err
	}
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, cur) {
			return Listing{}, unprocessable("currency_mismatch", "the shop sells in "+cur+", the price is in "+v.Price.Currency)
		}
	}
	simple := len(in.Variants) == 1 && len(in.Variants[0].Options) == 0
	id, _, _ := strings.Cut(strings.TrimSpace(in.ExternalID), ":")
	if id == "" {
		if id, err = p.findProduct(ctx, in, simple); err != nil {
			return Listing{}, err
		}
	}
	body := map[string]any{"name": strings.TrimSpace(in.Title), "status": wooProductStatus(in.Status)}
	if strings.TrimSpace(in.Description) != "" {
		body["description"] = in.Description
	}
	var existing wooProduct
	if id != "" {
		if existing, err = p.product(ctx, id); err != nil {
			return Listing{}, err
		}
		simple = existing.Type != "variable"
	} else {
		body["meta_data"] = []wooMeta{{Key: wooRefMeta, Value: in.Ref}}
		var imgs []map[string]any
		for _, im := range in.Images {
			if strings.HasPrefix(im.URL, "https://") {
				imgs = append(imgs, map[string]any{"src": im.URL, "alt": im.Alt})
			}
		}
		if len(imgs) > 0 {
			body["images"] = imgs
		}
	}
	if simple {
		v := in.Variants[0]
		body["type"] = "simple"
		body["sku"] = strings.TrimSpace(v.SKU)
		wooPrice(body, v)
		wooStock(body, v.Quantity)
	} else {
		body["type"] = "variable"
		attrs, _ := wooAttributes(in.Variants, existing)
		body["attributes"] = attrs
	}
	var saved wooProduct
	if id == "" {
		_, err = p.call(ctx, http.MethodPost, wooAPIPath+"/products", nil, body, &saved)
	} else {
		delete(body, "type")
		_, err = p.call(ctx, http.MethodPut, wooAPIPath+"/products/"+url.PathEscape(id), nil, body, &saved)
	}
	if err != nil {
		return Listing{}, err
	}
	id = saved.ID.String()
	if !simple {
		if err := p.upsertVariations(ctx, id, in.Variants); err != nil {
			return Listing{}, err
		}
	}
	return p.listing(ctx, saved, cur)
}

func (p *wooProvider) upsertVariations(ctx context.Context, productID string, vs []VariantInput) error {
	existing, err := p.variations(ctx, productID)
	if err != nil {
		return err
	}
	var create, update []map[string]any
	for _, v := range vs {
		m := map[string]any{"sku": strings.TrimSpace(v.SKU)}
		wooPrice(m, v)
		wooStock(m, v.Quantity)
		_, vid, _ := strings.Cut(v.ExternalID, ":")
		for _, e := range existing {
			if (vid != "" && e.ID.String() == vid) || (v.SKU != "" && e.SKU == strings.TrimSpace(v.SKU)) {
				m["id"] = e.ID.String()
				break
			}
		}
		if _, ok := m["id"]; ok {
			update = append(update, m)
			continue
		}
		m["attributes"] = wooVariationAttrs(v)
		m["meta_data"] = []wooMeta{{Key: wooRefMeta, Value: v.Ref}}
		create = append(create, m)
	}
	for start := 0; start < max(len(create), len(update)); start += wooBatch {
		req := map[string]any{}
		if start < len(create) {
			req["create"] = create[start:min(start+wooBatch, len(create))]
		}
		if start < len(update) {
			req["update"] = update[start:min(start+wooBatch, len(update))]
		}
		var res wooBatchResult
		if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/products/"+url.PathEscape(productID)+"/variations/batch", nil, req, &res); err != nil {
			return err
		}
		for _, list := range [][]wooBatchItem{res.Create, res.Update} {
			for _, it := range list {
				if it.Error != nil {
					return unprocessable("woo_error", "WooCommerce refused a variation: "+it.Error.Message)
				}
			}
		}
	}
	return nil
}

// SetListingStatus publishes a product or makes it private (paused: not purchasable, kept for the owner).
func (p *wooProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	id, _, _ := strings.Cut(strings.TrimSpace(externalListingID), ":")
	var st string
	switch status {
	case ListingActive:
		st = "publish"
	case ListingPaused:
		st = "private"
	case ListingDraft, ListingArchived:
		st = "draft"
	default:
		return unprocessable("invalid_status", "unknown listing status "+status)
	}
	_, err := p.call(ctx, http.MethodPut, wooAPIPath+"/products/"+url.PathEscape(id), nil, map[string]any{"status": st}, nil)
	return err
}

// --- inventory --------------------------------------------------------------------------------------------------

type wooBatchItem struct {
	ID    flexString `json:"id"`
	Error *wooError  `json:"error"`
}

type wooBatchResult struct {
	Create []wooBatchItem `json:"create"`
	Update []wooBatchItem `json:"update"`
}

// SetInventory sets stock_quantity (manage_stock on) through the batch endpoints: simple products in
// /products/batch, variations per parent in /products/<id>/variations/batch. WooCommerce has one stock location.
func (p *wooProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	results := make([]InventoryResult, len(updates))
	groups := map[string][]int{} // parent ("" = simple products) → indexes
	var parents []string
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if strings.TrimSpace(u.LocationID) != "" {
			results[i].Error, results[i].Permanent = "WooCommerce has a single stock location", true
			continue
		}
		parent, _, isVar := strings.Cut(u.ExternalVariantID, ":")
		if !isVar {
			parent = ""
		}
		if _, ok := groups[parent]; !ok {
			parents = append(parents, parent)
		}
		groups[parent] = append(groups[parent], i)
	}
	for _, parent := range parents {
		idx := groups[parent]
		path := wooAPIPath + "/products/batch"
		if parent != "" {
			path = wooAPIPath + "/products/" + url.PathEscape(parent) + "/variations/batch"
		}
		for start := 0; start < len(idx); start += wooBatch {
			chunk := idx[start:min(start+wooBatch, len(idx))]
			ups := make([]map[string]any, len(chunk))
			for j, i := range chunk {
				id := updates[i].ExternalVariantID
				if parent != "" {
					_, id, _ = strings.Cut(id, ":")
				}
				ups[j] = map[string]any{"id": id, "manage_stock": true, "stock_quantity": results[i].Available}
			}
			var res wooBatchResult
			if _, err := p.call(ctx, http.MethodPost, path, nil, map[string]any{"update": ups}, &res); err != nil {
				if IsRetryable(err) || apperr.HasCode(err, ErrUnauthorized.Code) {
					return nil, err
				}
				for _, i := range chunk {
					results[i].Error, results[i].Permanent = apperr.From(err).Message, apperr.IsNotFound(err)
				}
				continue
			}
			for j, i := range chunk {
				if j >= len(res.Update) {
					results[i].Error = "no result from WooCommerce"
					continue
				}
				if e := res.Update[j].Error; e != nil {
					results[i].Error = platformMessage(e.Message)
					results[i].Permanent = strings.HasSuffix(e.Code, "_invalid_id")
				}
			}
		}
	}
	return results, nil
}

// --- orders -----------------------------------------------------------------------------------------------------

type wooAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
}

type wooOrder struct {
	ID              flexString `json:"id"`
	Number          string     `json:"number"`
	Status          string     `json:"status"`
	Currency        string     `json:"currency"`
	DateCreatedGMT  string     `json:"date_created_gmt"`
	DateModifiedGMT string     `json:"date_modified_gmt"`
	DatePaidGMT     *string    `json:"date_paid_gmt"`
	ShippingTotal   string     `json:"shipping_total"`
	TotalTax        string     `json:"total_tax"`
	Total           string     `json:"total"`
	CustomerID      flexString `json:"customer_id"`
	CustomerNote    string     `json:"customer_note"`
	PaymentMethod   string     `json:"payment_method"`
	Billing         wooAddress `json:"billing"`
	Shipping        wooAddress `json:"shipping"`
	LineItems       []struct {
		ID          flexString `json:"id"`
		Name        string     `json:"name"`
		ProductID   flexString `json:"product_id"`
		VariationID flexString `json:"variation_id"`
		Quantity    int64      `json:"quantity"`
		SKU         string     `json:"sku"`
		Subtotal    string     `json:"subtotal"`
		Total       string     `json:"total"`
	} `json:"line_items"`
	Refunds  []json.RawMessage `json:"refunds"`
	MetaData []wooMeta         `json:"meta_data"`
}

// wooStatus maps an order status (table in the integration doc §6). Custom statuses from shipping plugins are
// matched by name.
func wooStatus(s string) string {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "wc-")
	switch s {
	case "pending", "on-hold", "checkout-draft":
		return OrderPending
	case "processing":
		return OrderPaid
	case "completed":
		return OrderShipped
	case "cancelled", "failed", "trash":
		return OrderCancelled
	case "refunded":
		return OrderRefunded
	}
	switch {
	case strings.Contains(s, "deliver"):
		return OrderDelivered
	case strings.Contains(s, "return"):
		return OrderReturned
	case strings.Contains(s, "ship") || strings.Contains(s, "dispatch") || strings.Contains(s, "transit"):
		return OrderShipped
	case strings.Contains(s, "pack") || strings.Contains(s, "ready"):
		return OrderProcessing
	}
	return OrderPending
}

func wooMetaString(ms []wooMeta, key string) string {
	for _, m := range ms {
		if m.Key == key {
			switch v := m.Value.(type) {
			case string:
				return v
			default:
				b, _ := json.Marshal(v)
				return string(b)
			}
		}
	}
	return ""
}

func (w wooOrder) order() ExternalOrder {
	cur := strings.ToUpper(w.Currency)
	o := ExternalOrder{ExternalID: w.ID.String(), Number: orDefault(w.Number, w.ID.String()), Currency: cur, Status: wooStatus(w.Status),
		PaymentMethod: strings.ToLower(w.PaymentMethod), Shipping: mustMinor(w.ShippingTotal, cur), Tax: mustMinor(w.TotalTax, cur),
		Total: mustMinor(w.Total, cur), Discount: money.New(0, cur), Note: w.CustomerNote, PlacedAt: wooTime(w.DateCreatedGMT),
		UpdatedAt: wooTime(w.DateModifiedGMT)}
	cod := o.PaymentMethod == "cod"
	o.PlatformCollected = !cod
	paid := w.DatePaidGMT != nil && strings.TrimSpace(*w.DatePaidGMT) != ""
	switch {
	case o.Status == OrderRefunded:
		o.PaymentStatus = PaymentRefunded
	case len(w.Refunds) > 0:
		o.PaymentStatus = PaymentPartRef
	case paid && !cod:
		o.PaymentStatus = PaymentPaid
	case cod:
		o.PaymentStatus = PaymentCOD
	default:
		o.PaymentStatus = PaymentPending
	}
	// refunds are listed with negative totals ("-10.00"); total stays the order's original total
	refunded := int64(0)
	for _, raw := range w.Refunds {
		var r struct {
			Total string `json:"total"`
		}
		if json.Unmarshal(raw, &r) == nil {
			if v := mustMinor(r.Total, cur).Minor; v < 0 {
				refunded -= v
			} else {
				refunded += v
			}
		}
	}
	o.Refunded = money.New(refunded, cur)
	for _, li := range w.LineItems {
		if li.Quantity <= 0 {
			continue
		}
		sub, tot := mustMinor(li.Subtotal, cur), mustMinor(li.Total, cur)
		unit := (sub.Minor + li.Quantity - 1) / li.Quantity // ceil: the residual becomes discount, never negative
		disc := unit*li.Quantity - tot.Minor
		if disc < 0 {
			disc = 0
		}
		o.Lines = append(o.Lines, ExternalLine{ExternalLineID: li.ID.String(), ExternalListingID: li.ProductID.String(),
			ExternalVariantID: wooVariantID(li.ProductID.String(), li.VariationID.String()), SKU: li.SKU, Title: li.Name,
			Quantity: li.Quantity, UnitPrice: money.New(unit, cur), Discount: money.New(disc, cur)})
	}
	balanceOrder(&o) // fee lines (COD / bKash charges) become shipping; unallocated discounts become order discount
	ship := w.Shipping
	if strings.TrimSpace(ship.Address1) == "" {
		ship = w.Billing
	}
	o.ShippingAddress = Address{Name: strings.TrimSpace(ship.FirstName + " " + ship.LastName), Line1: ship.Address1, Line2: ship.Address2,
		City: ship.City, Region: ship.State, PostCode: ship.Postcode, Country: strings.ToUpper(ship.Country), Phone: orDefault(ship.Phone, w.Billing.Phone)}
	o.Customer = Customer{ExternalID: w.CustomerID.String(), Name: strings.TrimSpace(w.Billing.FirstName + " " + w.Billing.LastName),
		Email: w.Billing.Email, Phone: orDefault(w.Billing.Phone, ship.Phone)}
	if o.Customer.ExternalID == "0" {
		o.Customer.ExternalID = "" // guest checkout
	}
	o.NoticeVersion = strings.TrimSpace(wooMetaString(w.MetaData, wooNoticeMeta))
	if raw := wooMetaString(w.MetaData, wooFulfilMeta); raw != "" {
		var f Fulfillment
		if json.Unmarshal([]byte(raw), &f) == nil && f.TrackingNumber != "" {
			o.Fulfillments = append(o.Fulfillments, f)
		}
	}
	return o
}

// ListOrders scans orders modified at or after the cursor (stable id order; dates in GMT). The first scan reads 30
// days; orders closed before the connection's first scan are history and never imported (skipHistory).
func (p *wooProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	page, _ := strconv.Atoi(sc.Page)
	page = max(page, 1)
	var ws []wooOrder
	res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders", url.Values{"modified_after": {wooDate(sc.Since)}, "dates_are_gmt": {"true"},
		"orderby": {"id"}, "order": {"asc"}, "per_page": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}, nil, &ws)
	if err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{}
	for _, w := range ws {
		sc.see(wooTime(w.DateModifiedGMT))
		o := w.order()
		if sc.skipHistory(o) {
			continue
		}
		out.Items = append(out.Items, o)
	}
	if page < wooPages(res.Header) && len(ws) > 0 {
		out.HasMore, out.Next = true, sc.more(strconv.Itoa(page+1))
	} else {
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// GetOrder pulls one order (webhooks are hints).
func (p *wooProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	var w wooOrder
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders/"+url.PathEscape(strings.TrimSpace(externalOrderID)), nil, nil, &w); err != nil {
		return ExternalOrder{}, err
	}
	return w.order(), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment records the shipment on the order: a note with carrier and tracking (visible to the buyer when
// NotifyCustomer), owletly's fulfillment meta, and the status "completed" (WooCommerce core's "fulfilled"; it sends
// the shop's completed-order email). A retry with the same Ref returns the recorded fulfillment.
func (p *wooProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	id := strings.TrimSpace(in.ExternalOrderID)
	var w wooOrder
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders/"+url.PathEscape(id), nil, nil, &w); err != nil {
		return Fulfillment{}, err
	}
	if in.Ref != "" && wooMetaString(w.MetaData, wooFulfilRefMeta) == in.Ref {
		if fs := w.order().Fulfillments; len(fs) > 0 {
			return fs[0], nil
		}
	}
	f := Fulfillment{ExternalID: orDefault(in.Ref, "wc-"+id+"-"+in.TrackingNumber), ExternalOrderID: id, Status: "shipped",
		Carrier: strings.TrimSpace(in.Carrier), TrackingNumber: strings.TrimSpace(in.TrackingNumber), CreatedAt: p.now()}
	if strings.HasPrefix(in.TrackingURL, "https://") {
		f.TrackingURL = in.TrackingURL
	}
	note := "Shipped"
	if f.Carrier != "" {
		note += " with " + f.Carrier
	}
	if f.TrackingNumber != "" {
		note += ". Tracking number: " + f.TrackingNumber
	}
	if f.TrackingURL != "" {
		note += " (" + f.TrackingURL + ")"
	}
	if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/orders/"+url.PathEscape(id)+"/notes", nil,
		map[string]any{"note": note + ".", "customer_note": in.NotifyCustomer}, nil); err != nil {
		return Fulfillment{}, err
	}
	meta, _ := json.Marshal(f)
	body := map[string]any{"meta_data": []wooMeta{{Key: wooFulfilMeta, Value: string(meta)}, {Key: wooFulfilRefMeta, Value: in.Ref}}}
	switch wooStatus(w.Status) {
	case OrderPending, OrderPaid, OrderProcessing:
		body["status"] = "completed"
	}
	if _, err := p.call(ctx, http.MethodPut, wooAPIPath+"/orders/"+url.PathEscape(id), nil, body, nil); err != nil {
		return Fulfillment{}, err
	}
	return f, nil
}

// --- webhooks management ----------------------------------------------------------------------------------------

type wooWebhook struct {
	ID          flexString `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Topic       string     `json:"topic"`
	DeliveryURL string     `json:"delivery_url"`
}

// wooOwnWebhookName reports whether a webhook is one owletly created: "Owletly <topic>", or "owletly <topic>" from
// before D-1081 (never another plugin's webhook that merely mentions the name).
func wooOwnWebhookName(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), strings.ToLower(wooAppName)+" ")
}

func (p *wooProvider) ownWebhooks(ctx context.Context) ([]wooWebhook, error) {
	var hs []wooWebhook
	// WooCommerce's search is a case-insensitive LIKE on the name; the prefix check keeps only owletly's own
	// webhooks (another plugin's "Zapier owletly bridge" is never touched), old lower-case names included.
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/webhooks", url.Values{"per_page": {"100"}, "search": {"owletly"}}, nil, &hs); err != nil {
		return nil, err
	}
	out := hs[:0]
	for _, h := range hs {
		if wooOwnWebhookName(h.Name) {
			out = append(out, h)
		}
	}
	return out, nil
}

// EnsureWebhooks implements WebhookRegistrar: owletly's webhooks (one per topic) deliver to
// <target>?account=<shop> signed with the shop's own secret; owletly webhooks pointing anywhere else (an old public
// origin) are deleted. Without an app webhook secret the connection is poll-only (nothing is created).
func (p *wooProvider) EnsureWebhooks(ctx context.Context, t WebhookTarget) (int, error) {
	if p.master == "" {
		return 0, nil
	}
	target := strings.TrimSpace(t.HooksURL)
	if !strings.HasPrefix(target, "https://") {
		return 0, apperr.Unprocessable("callback_not_https", "WooCommerce delivers webhooks to an https URL only (connect setting callback_base_url)")
	}
	return p.ensureWebhooks(ctx, target+"?account="+url.QueryEscape(p.account), wooWebhookSecret(p.master, p.account))
}

// ensureWebhooks creates owletly's webhooks (once per topic and delivery URL) and removes owletly's webhooks with
// another delivery URL.
func (p *wooProvider) ensureWebhooks(ctx context.Context, deliveryURL, secret string) (int, error) {
	have, err := p.ownWebhooks(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, h := range have {
		if h.DeliveryURL != deliveryURL {
			if _, err := p.call(ctx, http.MethodDelete, wooAPIPath+"/webhooks/"+url.PathEscape(h.ID.String()), url.Values{"force": {"true"}}, nil, nil); err != nil &&
				!apperr.IsNotFound(err) {
				return changed, err
			}
			changed++
		}
	}
	for _, topic := range wooWebhookTopics {
		found := false
		for _, h := range have {
			if h.Topic == topic && h.DeliveryURL == deliveryURL && h.Status == "active" {
				found = true
			}
		}
		if found {
			continue
		}
		if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/webhooks", nil, map[string]any{"name": wooAppName + " " + topic, "topic": topic,
			"delivery_url": deliveryURL, "secret": secret, "status": "active"}, nil); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// Revoke deletes owletly's webhooks. WooCommerce has no API to revoke the key itself: ErrUnsupported tells
// connect so (the owner deletes the key under WooCommerce → Settings → Advanced → REST API).
func (p *wooProvider) Revoke(ctx context.Context) error {
	if hs, err := p.ownWebhooks(ctx); err == nil {
		for _, h := range hs {
			_, _ = p.call(ctx, http.MethodDelete, wooAPIPath+"/webhooks/"+url.PathEscape(h.ID.String()), url.Values{"force": {"true"}}, nil, nil)
		}
	}
	return ErrUnsupported
}

// --- webhook verification ---------------------------------------------------------------------------------------

type wooWebhooks struct{}

var wooTopics = map[string]string{
	"order.created":    TopicOrderCreated,
	"order.updated":    TopicOrderUpdated,
	"order.restored":   TopicOrderUpdated,
	"order.deleted":    TopicOrderUpdated, // pulled again: a trashed order reads as cancelled, a deleted one as gone
	"product.created":  TopicListingUpdated,
	"product.updated":  TopicListingUpdated,
	"product.restored": TopicListingUpdated,
	"product.deleted":  TopicListingDeleted,
}

// VerifyWebhook checks X-WC-Webhook-Signature against the shop's derived secret(s) in constant time BEFORE parsing
// the body, then the signed modification date against the delivery horizon. The shop is named by the ?account= of
// owletly's delivery URL (set when the webhook was created), or by X-WC-Webhook-Source.
func (wooWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	account := ""
	if req.Query != nil {
		account = strings.TrimSpace(req.Query.Get("account"))
	}
	if account == "" {
		account = wooAccountKey(req.Header.Get("X-WC-Webhook-Source"))
	}
	if account == "" || len(account) > 300 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var secrets []string
	for _, m := range req.Secrets {
		if m != "" {
			secrets = append(secrets, wooWebhookSecret(m, account))
		}
	}
	if !VerifyHMACBase64(req.Body, req.Header.Get("X-WC-Webhook-Signature"), secrets...) {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var b struct {
		ID              flexString `json:"id"`
		DateModifiedGMT string     `json:"date_modified_gmt"`
		DateCreatedGMT  string     `json:"date_created_gmt"`
	}
	if err := json.Unmarshal(req.Body, &b); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the WooCommerce webhook body is not JSON")
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	occurred := now
	if t := wooTime(orDefault(b.DateModifiedGMT, b.DateCreatedGMT)); !t.IsZero() {
		if !WithinWindow(t, now, max(req.Tolerance, wooWebhookHorizon)) {
			return WebhookEvent{}, ErrSignatureExpired
		}
		occurred = t
	}
	raw := strings.TrimSpace(req.Header.Get("X-WC-Webhook-Topic"))
	topic, ok := wooTopics[raw]
	if !ok {
		topic = "unhandled." + truncate(raw, 60)
	}
	id := strings.TrimSpace(req.Header.Get("X-WC-Webhook-Delivery-ID"))
	if id == "" {
		sum := sha256.Sum256(req.Body)
		id = base64.RawURLEncoding.EncodeToString(sum[:12])
	}
	return WebhookEvent{ID: truncate("wc:"+strings.TrimSpace(req.Header.Get("X-WC-Webhook-ID"))+":"+id, 200), Platform: PlatformWooCommerce,
		Topic: topic, AccountID: account, ObjectID: b.ID.String(), OccurredAt: occurred, Verified: true}, nil
}
