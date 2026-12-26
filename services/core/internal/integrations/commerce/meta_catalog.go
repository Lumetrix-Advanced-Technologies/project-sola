package commerce

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Meta catalog live adapter (platform meta_catalog; ADR-0025 §3-§4; doc kb/architecture/integrations/meta.md).
// Official documentation read 2026-12-04; Graph API pinned to the profile's version (v26.0):
//
//   - Connect: Facebook Login for Business, manual flow https://www.facebook.com/{v}/dialog/oauth with the
//     configuration id (config_id + response_type=code + override_default_response_type=true; without a configured
//     config_id the scopes catalog_management,business_management are requested), code exchanged with
//     GET /oauth/access_token; a user token is made long-lived (fb_exchange_token, about 60 days; no refresh token:
//     the owner reconnects), a business integration system user token never expires.
//     https://developers.facebook.com/docs/facebook-login/facebook-login-for-business
//   - Catalog select / create: GET /me/businesses, GET /{business-id}/owned_product_catalogs, POST the same edge
//     {name} when the business has none. A catalog named "Owletly" (any casing: the ones created before D-1081 are
//     "owletly") wins, else the business's first catalog.
//     https://developers.facebook.com/docs/marketing-api/reference/business/owned_product_catalogs/
//   - Items: Catalog Batch API POST /{catalog-id}/items_batch {item_type: PRODUCT_ITEM, requests: [{method,
//     data}]}; status GET /{catalog-id}/check_batch_request_status?handle= (errors per retailer id).
//     https://developers.facebook.com/docs/marketing-api/catalog-batch/reference
//   - Fields: id (= owletly SKU, the retailer id), title, description, availability (in stock / out of stock),
//     condition, price "1850.00 BDT", sale_price, link, image_link, additional_image_link, brand, item_group_id
//     (variants), quantity_to_sell_on_facebook, color, size, gtin, status (active / archived).
//     https://developers.facebook.com/docs/commerce-platform/catalog/fields
//   - Product sets: POST /{catalog-id}/product_sets {name, filter: {"retailer_id": {"is_any": [...]}}}.
//     https://developers.facebook.com/docs/marketing-api/reference/product-catalog/product_sets/
//
// Checkout on Facebook and Instagram Shops ended on 2025-09-04: buyers check out on the seller's own pages, so every
// item's link is the product's owletly checkout link (ListingInput.CheckoutURL). No orders, payouts or webhooks.
// Rate limits: Business Use Case limits (X-Business-Use-Case-Usage, estimated_time_to_regain_access in minutes;
// Graph error codes 4, 17, 32, 613, 80000-80014) → *RateLimitError.

func init() {
	Register(PlatformMetaCatalog, Adapter{Provider: newMetaCatalog, Authorizer: newMetaCatalogAuth})
}

const (
	mcDialogBase = "https://www.facebook.com"
	mcGraphBase  = "https://graph.facebook.com"
	// mcCatalogName is the catalog Owletly creates (and prefers) in the seller's business: display text in Commerce
	// Manager, so "Owletly" (D-1081, BUG-1142); selectCatalog matches it case-insensitively, so the "owletly" catalogs
	// created before 2026-12-22 are still found and never duplicated.
	mcCatalogName = "Owletly"
	// mcBatchSize keeps each items_batch call well under Meta's 5,000 (recommended < 3,000).
	mcBatchSize = 1000
	// mcThrottleWait is the wait when Meta throttles without telling how long.
	mcThrottleWait = 60 * time.Second
)

// MetaCatalogScopes are the permissions the catalog connection needs (App Review: Advanced Access).
var MetaCatalogScopes = []string{"catalog_management", "business_management"}

func mcVersion(cfg Config) string {
	if v := strings.TrimSpace(cfg.App.APIVersion); v != "" {
		return v
	}
	p, _ := ProfileOf(PlatformMetaCatalog)
	return p.APIVersion
}

func mcGraph(cfg Config) string {
	if cfg.BaseURL != "" {
		return strings.TrimRight(cfg.BaseURL, "/")
	}
	return mcGraphBase
}

// --- transport ---------------------------------------------------------------------------------------------------

type mcClient struct {
	http   lvHTTP
	graph  string
	ver    string
	token  string
	secret string // app secret: appsecret_proof on every call with a token
}

type mcGraphError struct {
	Error struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		UserMsg      string `json:"error_user_msg"`
		FBTraceID    string `json:"fbtrace_id"`
	} `json:"error"`
}

// mcThrottle reads the Business Use Case usage header: the largest estimated_time_to_regain_access (minutes).
func mcThrottle(h http.Header) time.Duration {
	raw := h.Get("X-Business-Use-Case-Usage")
	if raw == "" {
		return 0
	}
	var usage map[string][]struct {
		Regain any `json:"estimated_time_to_regain_access"`
	}
	if json.Unmarshal([]byte(raw), &usage) != nil {
		return 0
	}
	var worst int64
	for _, list := range usage {
		for _, u := range list {
			var n int64
			switch v := u.Regain.(type) {
			case float64:
				n = int64(v)
			case string:
				n, _ = strconv.ParseInt(v, 10, 64)
			}
			worst = max(worst, n)
		}
	}
	return min(time.Duration(worst)*time.Minute, MaxRetryAfter)
}

// mcError maps a Graph error to the commerce error contract.
func mcError(r lvResponse, now time.Time) error {
	var ge mcGraphError
	_ = json.Unmarshal(r.Body, &ge)
	e := ge.Error
	switch {
	case r.Status == http.StatusTooManyRequests, e.Code == 4, e.Code == 17, e.Code == 32, e.Code == 613, e.Code >= 80000 && e.Code <= 80014:
		d := mcThrottle(r.Header)
		if d <= 0 {
			d = ParseRetryAfter(r.Header.Get("Retry-After"), now)
		}
		if d <= 0 {
			d = mcThrottleWait
		}
		return &RateLimitError{Platform: PlatformMetaCatalog, RetryAfter: d}
	case e.Code == 190 || e.Code == 102 || e.Code == 463 || e.Code == 467 || r.Status == http.StatusUnauthorized:
		return ErrUnauthorized
	case e.Code == 1 || e.Code == 2 || r.Status >= 500:
		return ikit.Unavailable(PlatformMetaCatalog, errors.New("HTTP "+strconv.Itoa(r.Status)))
	case e.Code == 10 || e.Code == 3 || e.Code == 294 || (e.Code >= 200 && e.Code <= 299) || r.Status == http.StatusForbidden:
		return apperr.Unprocessable("channel_forbidden", "Meta refused the operation (a missing permission: catalog_management)"+lvSuffix(e.Message))
	case e.Code == 100 && e.ErrorSubcode == 33, r.Status == http.StatusNotFound:
		return ErrNotFound
	}
	msg := e.UserMsg
	if msg == "" {
		msg = e.Message
	}
	return apperr.Unprocessable("channel_rejected", "Meta rejected the request"+lvSuffix(msg))
}

func (c mcClient) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	if q == nil {
		q = url.Values{}
	}
	h := http.Header{}
	if c.token != "" {
		h.Set("Authorization", "Bearer "+c.token)
		if c.secret != "" {
			q.Set("appsecret_proof", proofOf(c.secret, c.token))
		}
	}
	u := c.graph + "/" + c.ver + "/" + strings.TrimLeft(path, "/")
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req := lvRequest{Method: method, URL: u, Header: h}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		req.Body, req.ContentType = b, "application/json"
	}
	r, err := c.http.do(ctx, req)
	if err != nil {
		return err
	}
	if r.Status < 200 || r.Status > 299 {
		return mcError(r, c.http.now())
	}
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return lvDecode(PlatformMetaCatalog, r.Body, out)
}

// --- authorization -----------------------------------------------------------------------------------------------

type mcAuth struct {
	cfg   Config
	http  lvHTTP
	oauth OAuth2
}

func newMetaCatalogAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, lvNotConfigured(PlatformMetaCatalog, "Owletly's Meta app id and secret are not set (OWLETLY_META_APP_ID and OWLETLY_META_APP_SECRET in the server environment, D-1676)")
	}
	ver := mcVersion(cfg)
	extra := map[string]string{}
	if id := strings.TrimSpace(cfg.App.Extra["config_id"]); id != "" {
		extra["config_id"], extra["override_default_response_type"] = id, "true"
	}
	dialog := mcDialogBase
	if v := strings.TrimSpace(cfg.App.Extra["dialog_base"]); v != "" {
		dialog = strings.TrimRight(v, "/")
	}
	h := newLVHTTP(PlatformMetaCatalog, cfg.Config)
	return &mcAuth{cfg: cfg, http: h, oauth: OAuth2{AuthURL: dialog + "/" + ver + "/dialog/oauth", ClientID: cfg.App.ClientID,
		ClientSecret: cfg.App.ClientSecret, Scopes: MetaCatalogScopes, ScopeSep: ",", ExtraAuth: extra, HTTP: h.client, Now: h.now}}, nil
}

// AuthorizeURL is the Facebook Login for Business dialog (config_id when configured; scopes otherwise).
func (a *mcAuth) AuthorizeURL(req AuthRequest) (string, error) {
	if _, ok := a.oauth.ExtraAuth["config_id"]; ok {
		req.Scopes = nil
		o := a.oauth
		o.Scopes = nil
		return o.AuthorizeURL(req)
	}
	req.Scopes = MetaCatalogScopes
	return a.oauth.AuthorizeURL(req)
}

type mcTokenResp struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   any    `json:"expires_in"`
}

func (a *mcAuth) client(token string) mcClient {
	return mcClient{http: a.http, graph: mcGraph(a.cfg), ver: mcVersion(a.cfg), token: token, secret: a.cfg.App.ClientSecret}
}

func (a *mcAuth) token(ctx context.Context, q url.Values) (Grant, error) {
	q.Set("client_id", a.cfg.App.ClientID)
	q.Set("client_secret", a.cfg.App.ClientSecret)
	var tr mcTokenResp
	if err := a.client("").call(ctx, http.MethodGet, "oauth/access_token", q, nil, &tr); err != nil {
		if apperr.HasCode(err, "channel_rejected") {
			return Grant{}, ErrUnauthorized.WithMessage("Meta refused the login code (expired or already used); connect again")
		}
		return Grant{}, err
	}
	if tr.AccessToken == "" {
		return Grant{}, apperr.Unprocessable("oauth_bad_response", "Meta returned no access token")
	}
	if n, ok := tr.ExpiresIn.(json.Number); ok { // lvDecode keeps numbers as json.Number
		tr.ExpiresIn = n.String()
	}
	return TokenResponse{AccessToken: tr.AccessToken, TokenType: tr.TokenType, ExpiresIn: tr.ExpiresIn}.Grant(a.http.now(), ","), nil
}

// Exchange trades the code, makes a short-lived user token long-lived, then selects (or creates) the catalog.
func (a *mcAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	if strings.TrimSpace(cb.Code) == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "Meta did not return an authorization code")
	}
	g, err := a.token(ctx, url.Values{"code": {cb.Code}, "redirect_uri": {cb.RedirectURI}})
	if err != nil {
		return Grant{}, err
	}
	if g.ExpiresAt != nil && g.ExpiresAt.Sub(a.http.now()) < 24*time.Hour { // short-lived user token
		if lg, err := a.token(ctx, url.Values{"grant_type": {"fb_exchange_token"}, "fb_exchange_token": {g.AccessToken}}); err == nil {
			g = lg
		} else {
			return Grant{}, err
		}
	}
	c := a.client(g.AccessToken)
	// the app-scoped id of the Facebook user who granted it (best effort): connect keeps closer's HMAC of it so that
	// person's data deletion request flags this catalog connection for review (never the id itself)
	var me struct {
		ID string `json:"id"`
	}
	if err := c.call(ctx, http.MethodGet, "me", url.Values{"fields": {"id"}}, nil, &me); err == nil && metaIDRe.MatchString(strings.TrimSpace(me.ID)) {
		g.UserID = strings.TrimSpace(me.ID)
	}
	var biz struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "me/businesses", url.Values{"fields": {"id,name"}, "limit": {"25"}}, nil, &biz); err != nil {
		return Grant{}, err
	}
	if len(biz.Data) == 0 {
		return Grant{}, apperr.Unprocessable("meta_no_business", "the Facebook account manages no business portfolio; create one at business.facebook.com and connect again")
	}
	b := biz.Data[0]
	cat, err := c.selectCatalog(ctx, b.ID, b.Name)
	if err != nil {
		return Grant{}, err
	}
	g.AccountID, g.AccountName = cat.ID, lvClean(cat.Name, 200)
	g.Extra = map[string]string{"business_id": b.ID, "business_name": lvClean(b.Name, 100)}
	return g, nil
}

// Refresh is unsupported: Meta issues no refresh token (a system user token never expires; a user reconnects).
func (a *mcAuth) Refresh(context.Context, Grant) (Grant, error) { return Grant{}, ErrUnsupported }

type mcCatalog struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Vertical string `json:"vertical"`
}

// selectCatalog prefers a commerce catalog named "Owletly" (any casing), then the first commerce catalog, else creates one.
func (c mcClient) selectCatalog(ctx context.Context, businessID, businessName string) (mcCatalog, error) {
	var resp struct {
		Data []mcCatalog `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, url.PathEscape(businessID)+"/owned_product_catalogs",
		url.Values{"fields": {"id,name,vertical"}, "limit": {"100"}}, nil, &resp); err != nil {
		return mcCatalog{}, err
	}
	var first mcCatalog
	for _, k := range resp.Data {
		if k.Vertical != "" && k.Vertical != "commerce" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k.Name), mcCatalogName) {
			return k, nil
		}
		if first.ID == "" {
			first = k
		}
	}
	if first.ID != "" {
		return first, nil
	}
	name := mcCatalogName
	var created struct {
		ID string `json:"id"`
	}
	if err := c.call(ctx, http.MethodPost, url.PathEscape(businessID)+"/owned_product_catalogs", nil,
		map[string]any{"name": name, "vertical": "commerce"}, &created); err != nil {
		return mcCatalog{}, err
	}
	if created.ID == "" {
		return mcCatalog{}, apperr.Unprocessable("channel_bad_response", "Meta created no catalog")
	}
	_ = businessName
	return mcCatalog{ID: created.ID, Name: name, Vertical: "commerce"}, nil
}

// --- the provider ------------------------------------------------------------------------------------------------

type mcProvider struct {
	Unsupported
	c       mcClient
	catalog string
	brand   string
	caps    Capabilities
}

func newMetaCatalog(cfg Config) (Provider, error) {
	g := cfg.Grant
	if strings.TrimSpace(g.AccessToken) == "" || !metaIDRe.MatchString(strings.TrimSpace(g.AccountID)) {
		return nil, lvNotConfigured(PlatformMetaCatalog, "the connection has no Meta token or catalog; reconnect it")
	}
	prof, _ := ProfileOf(PlatformMetaCatalog)
	brand := strings.TrimSpace(g.Extra["business_name"])
	if brand == "" {
		brand = strings.TrimSpace(g.AccountName)
	}
	return &mcProvider{c: mcClient{http: newLVHTTP(PlatformMetaCatalog, cfg.Config), graph: mcGraph(cfg), ver: mcVersion(cfg), token: g.AccessToken,
		secret: cfg.App.ClientSecret}, catalog: strings.TrimSpace(g.AccountID), brand: lvClean(brand, 100), caps: prof.Capabilities}, nil
}

var metaIDRe = regexp.MustCompile(`^[0-9]{3,32}$`)

// proofOf is appsecret_proof: HMAC-SHA256(app secret, access token), hex.
func proofOf(secret, token string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

func (p *mcProvider) Platform() string           { return PlatformMetaCatalog }
func (p *mcProvider) Capabilities() Capabilities { return p.caps }

// Account reads the catalog and its business.
func (p *mcProvider) Account(ctx context.Context) (AccountInfo, error) {
	var k struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Business *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"business"`
	}
	if err := p.c.call(ctx, http.MethodGet, url.PathEscape(p.catalog), url.Values{"fields": {"id,name,business{id,name}"}}, nil, &k); err != nil {
		return AccountInfo{}, err
	}
	name := lvClean(k.Name, 200)
	if k.Business != nil && k.Business.Name != "" {
		name = lvClean(k.Business.Name+" · "+k.Name, 200)
	}
	return AccountInfo{ExternalID: cmp.Or(k.ID, p.catalog), Name: name}, nil
}

// Revoke removes only the catalog_management permission (DELETE /me/permissions/catalog_management): the same
// person's Page and WhatsApp connections (closer) keep working. A system user token cannot be revoked this way.
func (p *mcProvider) Revoke(ctx context.Context) error {
	err := p.c.call(ctx, http.MethodDelete, "me/permissions/catalog_management", nil, nil, nil)
	if err != nil && !IsRetryable(err) && !errors.Is(err, ErrUnauthorized) {
		return ErrUnsupported
	}
	if errors.Is(err, ErrUnauthorized) {
		return nil // already invalid
	}
	return err
}
