package commerce

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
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

func wooMaster(app AppCredentials) string { return cmp.Or(app.WebhookSecret, app.ClientSecret) }

// --- authorization ----------------------------------------------------------------------------------------------

type wooAuth struct {
	cfg Config
	now func() time.Time
}

func newWooAuth(cfg Config) (Authorizer, error) {
	return &wooAuth{cfg: cfg, now: liveClock(cfg)}, nil
}

func (a *wooAuth) AuthorizeURL(req AuthRequest) (string, error) {
	shop, err := wooShop(context.Background(), cmp.Or(req.ShopDomain, a.cfg.ShopDomain))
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
	q := url.Values{"app_name": {cmp.Or(strings.TrimSpace(a.cfg.App.ClientID), wooAppName)}, "scope": {"read_write"},
		"user_id": {cmp.Or(req.UserRef, req.State)}, "return_url": {ret.String()}, "callback_url": {req.RedirectURI}}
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
	shop, err := wooShop(ctx, cmp.Or(a.cfg.ShopDomain, cb.ShopDomain))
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
	shop, err := wooShop(context.Background(), cmp.Or(cfg.ShopDomain, cfg.Grant.ShopDomain))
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
		return res, unprocessable("woo_error", "WooCommerce refused the request: "+cmp.Or(e.Message, "HTTP "+strconv.Itoa(res.Status)))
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
