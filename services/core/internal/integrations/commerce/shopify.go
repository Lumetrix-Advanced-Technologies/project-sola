package commerce

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Shopify live adapter (ADR-0025 §3; kb/architecture/integrations/shopify.md).
//
//   - Auth: OAuth authorization code grant for an EXPIRING offline token (`expiring=1`; required for apps created
//     on or after 2026-12-01, public apps since 2026-04-01) with refresh-token rotation; the install/callback query
//     HMAC is verified (constant time) and the shop must match ^[a-zA-Z0-9][a-zA-Z0-9\-]*\.myshopify\.com$.
//     https://shopify.dev/docs/apps/build/authentication-authorization/access-tokens/authorization-code-grant
//   - API: GraphQL Admin API pinned to 2026-10 (AppCredentials.APIVersion overrides), header X-Shopify-Access-Token.
//     Cost-based throttling: a THROTTLED error becomes a *RateLimitError from extensions.cost.throttleStatus, and the
//     adapter refuses a call up front while the last known bucket is nearly empty.
//   - Webhooks: X-Shopify-Hmac-Sha256 = base64(HMAC-SHA256(raw body, app client secret)); orders/*, products/*,
//     inventory_levels/update, app/uninstalled and the mandatory compliance topics customers/data_request,
//     customers/redact, shop/redact (declared in shopify.app.toml; see the integration doc).
//
// Ids are GraphQL GIDs (gid://shopify/Order/123). Owletly never holds buyer money (D-587): orders paid online are
// marked platform_collected; cash-on-delivery orders are not.

const (
	shopifyAPIVersion = "2026-10"
	// shopifyMinBucket: below this many cost points (projected) a call is deferred instead of sent.
	shopifyMinBucket = 50.0
	// shopifyWebhookHorizon: Shopify retries a failed delivery 8 times over 4 hours with the original
	// X-Shopify-Triggered-At, so the (unsigned) trigger time may be that old.
	shopifyWebhookHorizon = 4*time.Hour + 15*time.Minute
	// shopifyCallbackWindow bounds the age of the OAuth callback's signed timestamp.
	shopifyCallbackWindow = time.Hour
)

var shopifyShopRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9\-]*\.myshopify\.com$`)

// shopifyRequiredScopes are added to the profile's scopes: setting inventory needs a location id.
var shopifyRequiredScopes = []string{"read_locations"}

func init() {
	Register(PlatformShopify, Adapter{Provider: newShopifyProvider, Authorizer: newShopifyAuth, Verifier: shopifyWebhooks{}})
}

// shopifyShop normalises and validates a shop domain ("dhaka-threads", "https://Dhaka-Threads.myshopify.com/").
func shopifyShop(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.TrimSuffix(s, "/")
	if s != "" && !strings.Contains(s, ".") {
		s += ".myshopify.com"
	}
	if len(s) > 255 || !shopifyShopRe.MatchString(s) {
		return "", apperr.Invalid("invalid shop", apperr.Field("shop_domain", "invalid", "your-shop.myshopify.com"))
	}
	return s, nil
}

func shopifyOrigin(cfg Config, shop string) string {
	if b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); b != "" {
		return b // sandbox / contract tests
	}
	return "https://" + shop
}

func shopifyVersion(cfg Config) string {
	if v := strings.TrimSpace(cfg.App.APIVersion); v != "" {
		return v
	}
	return shopifyAPIVersion
}

// --- authorization ----------------------------------------------------------------------------------------------

type shopifyAuth struct {
	cfg  Config
	http *http.Client
	now  func() time.Time
}

func newShopifyAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, ikit.NotConfigured("commerce.shopify", "app client id or secret missing")
	}
	return &shopifyAuth{cfg: cfg, http: liveHTTP(cfg), now: liveClock(cfg)}, nil
}

func (a *shopifyAuth) AuthorizeURL(req AuthRequest) (string, error) {
	shop, err := shopifyShop(orDefault(req.ShopDomain, a.cfg.ShopDomain))
	if err != nil {
		return "", err
	}
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("shopify: state and redirect_uri are required")
	}
	scopes := append([]string{}, req.Scopes...)
	if len(scopes) == 0 {
		p, _ := ProfileOf(PlatformShopify)
		scopes = append(scopes, p.Scopes...)
	}
	for _, s := range shopifyRequiredScopes {
		if !containsString(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	q := url.Values{"client_id": {a.cfg.App.ClientID}, "scope": {strings.Join(scopes, ",")}, "redirect_uri": {req.RedirectURI},
		"state": {req.State}}
	return shopifyOrigin(a.cfg, shop) + "/admin/oauth/authorize?" + q.Encode(), nil
}

// shopifyQueryMessage builds the string Shopify signs on an OAuth / app-proxy query: every parameter except hmac
// (and the legacy signature), sorted by key, "key=value" joined by "&"; '%' and '&' in values and '=' in keys are
// escaped; repeated keys render as ["a", "b"].
func shopifyQueryMessage(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		if k == "hmac" || k == "signature" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	esc := func(s string, key bool) string {
		s = strings.ReplaceAll(s, "%", "%25")
		s = strings.ReplaceAll(s, "&", "%26")
		if key {
			s = strings.ReplaceAll(s, "=", "%3D")
		}
		return s
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vs := q[k]
		v := ""
		if len(vs) == 1 {
			v = esc(vs[0], false)
		} else {
			quoted := make([]string, len(vs))
			for i, x := range vs {
				quoted[i] = `"` + esc(x, false) + `"`
			}
			v = "[" + strings.Join(quoted, ", ") + "]"
		}
		parts = append(parts, esc(k, true)+"="+v)
	}
	return strings.Join(parts, "&")
}

// shopifyVerifyQuery checks the hex HMAC-SHA256 of a Shopify-signed query in constant time.
func shopifyVerifyQuery(q url.Values, secret string) bool {
	got, err := hex.DecodeString(q.Get("hmac"))
	if err != nil || len(got) != sha256.Size || secret == "" {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(shopifyQueryMessage(q)))
	return hmac.Equal(got, m.Sum(nil))
}

type shopifyTokenResponse struct {
	AccessToken           string `json:"access_token"`
	Scope                 string `json:"scope"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshToken          string `json:"refresh_token"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	Error                 string `json:"error"`
	ErrorDescription      string `json:"error_description"`
	Errors                any    `json:"errors"`
}

func (a *shopifyAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	q := cb.Query
	if q == nil {
		return Grant{}, apperr.BadRequest("shopify_callback_invalid", "the Shopify callback carried no query")
	}
	if !shopifyVerifyQuery(q, a.cfg.App.ClientSecret) {
		return Grant{}, apperr.Unauthorized("the Shopify callback signature is invalid")
	}
	shop, err := shopifyShop(q.Get("shop"))
	if err != nil {
		return Grant{}, apperr.BadRequest("shopify_shop_invalid", "the callback names an invalid shop")
	}
	if want := strings.TrimSpace(a.cfg.ShopDomain); want != "" {
		if w, err := shopifyShop(want); err != nil || w != shop {
			return Grant{}, apperr.BadRequest("shopify_shop_mismatch", "the callback is for a different shop than the one being connected")
		}
	}
	if cb.State != "" && q.Get("state") != cb.State {
		return Grant{}, apperr.BadRequest("invalid_state", "state mismatch")
	}
	ts, err := strconv.ParseInt(q.Get("timestamp"), 10, 64)
	if err != nil || !WithinWindow(time.Unix(ts, 0), a.now(), shopifyCallbackWindow) {
		return Grant{}, apperr.BadRequest("shopify_callback_expired", "the Shopify callback is too old; connect again")
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		code = strings.TrimSpace(cb.Code)
	}
	if code == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "Shopify did not return an authorization code")
	}
	tr, err := a.token(ctx, shop, map[string]any{"client_id": a.cfg.App.ClientID, "client_secret": a.cfg.App.ClientSecret,
		"code": code, "expiring": 1})
	if err != nil {
		return Grant{}, err
	}
	g := a.grant(tr, shop)
	return g, nil
}

func (a *shopifyAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	if strings.TrimSpace(g.RefreshToken) == "" {
		return Grant{}, ErrUnsupported // non-expiring offline token
	}
	shop, err := shopifyShop(orDefault(g.ShopDomain, orDefault(a.cfg.ShopDomain, g.AccountID)))
	if err != nil {
		return Grant{}, ErrUnauthorized.WithMessage("the connection has no valid shop domain; reconnect it")
	}
	tr, err := a.token(ctx, shop, map[string]any{"client_id": a.cfg.App.ClientID, "client_secret": a.cfg.App.ClientSecret,
		"grant_type": "refresh_token", "refresh_token": g.RefreshToken})
	if err != nil {
		return Grant{}, err
	}
	ng := a.grant(tr, shop)
	if ng.RefreshToken == "" {
		ng.RefreshToken = g.RefreshToken
	}
	if len(ng.Scopes) == 0 {
		ng.Scopes = g.Scopes
	}
	ng.AccountName = g.AccountName
	return ng, nil
}

func (a *shopifyAuth) grant(tr shopifyTokenResponse, shop string) Grant {
	g := Grant{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken, AccountID: shop, ShopDomain: shop}
	if tr.ExpiresIn > 0 {
		at := a.now().Add(time.Duration(tr.ExpiresIn) * time.Second).UTC()
		g.ExpiresAt = &at
	}
	for _, s := range strings.Split(tr.Scope, ",") {
		if s = strings.TrimSpace(s); s != "" {
			g.Scopes = append(g.Scopes, s)
		}
	}
	return g
}

// token posts to /admin/oauth/access_token (code exchange and refresh share the endpoint).
func (a *shopifyAuth) token(ctx context.Context, shop string, body map[string]any) (shopifyTokenResponse, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, shopifyOrigin(a.cfg, shop)+"/admin/oauth/access_token", bytes.NewReader(b))
	if err != nil {
		return shopifyTokenResponse{}, apperr.Internal(fmt.Errorf("shopify: token request"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := liveDo(a.http, req, PlatformShopify, a.now())
	if err != nil {
		return shopifyTokenResponse{}, err
	}
	var tr shopifyTokenResponse
	_ = json.Unmarshal(res.Body, &tr)
	if res.Status >= 400 || tr.Error != "" || tr.AccessToken == "" {
		code := orDefault(tr.Error, "http_"+strconv.Itoa(res.Status))
		if res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden || res.Status == http.StatusBadRequest ||
			code == "invalid_grant" || code == "invalid_client" || code == "invalid_request" {
			return shopifyTokenResponse{}, ErrUnauthorized.WithMessage("Shopify refused the authorization (%s)", platformMessage(truncate(code, 60)))
		}
		return shopifyTokenResponse{}, apperr.Unprocessable("oauth_error", "Shopify refused the token request: "+platformMessage(truncate(code, 60)))
	}
	return tr, nil
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// --- provider ---------------------------------------------------------------------------------------------------

type shopifyProvider struct {
	Unsupported
	cfg      Config
	shop     string
	endpoint string
	token    string
	http     *http.Client
	now      func() time.Time

	mu       sync.Mutex
	currency string
	location string
	bucket   *CostHint // last throttleStatus seen
	bucketAt time.Time
	lastCost float64
}

func newShopifyProvider(cfg Config) (Provider, error) {
	if strings.TrimSpace(cfg.Grant.AccessToken) == "" {
		return nil, ikit.NotConfigured("commerce.shopify", "the connection has no access token")
	}
	shop, err := shopifyShop(orDefault(cfg.ShopDomain, orDefault(cfg.Grant.ShopDomain, cfg.Grant.AccountID)))
	if err != nil {
		return nil, ikit.NotConfigured("commerce.shopify", "the connection has no valid shop domain")
	}
	return &shopifyProvider{cfg: cfg, shop: shop, token: cfg.Grant.AccessToken, http: liveHTTP(cfg), now: liveClock(cfg),
		endpoint: shopifyOrigin(cfg, shop) + "/admin/api/" + shopifyVersion(cfg) + "/graphql.json"}, nil
}

func (p *shopifyProvider) Platform() string { return PlatformShopify }
func (p *shopifyProvider) Capabilities() Capabilities {
	prof, _ := ProfileOf(PlatformShopify)
	return prof.Capabilities
}

type shopifyGQLError struct {
	Message    string `json:"message"`
	Path       []any  `json:"path"`
	Extensions struct {
		Code string `json:"code"`
	} `json:"extensions"`
}

type shopifyCost struct {
	RequestedQueryCost float64 `json:"requestedQueryCost"`
	ActualQueryCost    float64 `json:"actualQueryCost"`
	ThrottleStatus     struct {
		MaximumAvailable   float64 `json:"maximumAvailable"`
		CurrentlyAvailable float64 `json:"currentlyAvailable"`
		RestoreRate        float64 `json:"restoreRate"`
	} `json:"throttleStatus"`
}

type shopifyUserError struct {
	Field   []string `json:"field"`
	Message string   `json:"message"`
	Code    string   `json:"code"`
}

// preflight refuses a call while the projected bucket is below shopifyMinBucket (no busy retry: connect defers the
// job by RetryAfter).
func (p *shopifyProvider) preflight() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bucket == nil || p.bucket.RestoreRate <= 0 {
		return nil
	}
	elapsed := p.now().Sub(p.bucketAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	projected := p.bucket.Available + elapsed*p.bucket.RestoreRate
	if p.bucket.Max > 0 && projected > p.bucket.Max {
		projected = p.bucket.Max
	}
	need := max(shopifyMinBucket, p.lastCost)
	if projected >= need {
		return nil
	}
	h := CostHint{Requested: need, Available: projected, Max: p.bucket.Max, RestoreRate: p.bucket.RestoreRate}
	return h.Throttled(PlatformShopify)
}

// gql runs one GraphQL Admin API call and decodes data into out.
func (p *shopifyProvider) gql(ctx context.Context, query string, vars map[string]any, out any) error {
	if err := p.preflight(); err != nil {
		return err
	}
	b, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return apperr.Internal(fmt.Errorf("shopify: encode request: %w", err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(b))
	if err != nil {
		return apperr.Internal(fmt.Errorf("shopify: build request"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Shopify-Access-Token", p.token)
	res, err := liveDo(p.http, req, PlatformShopify, p.now())
	if err != nil {
		return err
	}
	switch {
	case res.Status == http.StatusUnauthorized:
		return ErrUnauthorized
	case res.Status == http.StatusForbidden:
		return apperr.Unprocessable("channel_scope_missing", "Shopify refused the call: the app lacks a permission; reconnect to grant it")
	case res.Status == http.StatusPaymentRequired || res.Status == http.StatusLocked || res.Status == http.StatusNotFound:
		return apperr.Unprocessable("shop_unavailable", "the Shopify shop is frozen, locked or closed")
	case res.Status >= 400:
		return apperr.Unprocessable("shopify_http_error", "Shopify answered HTTP "+strconv.Itoa(res.Status))
	}
	var env struct {
		Data       json.RawMessage   `json:"data"`
		Errors     []shopifyGQLError `json:"errors"`
		Extensions struct {
			Cost *shopifyCost `json:"cost"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return apperr.Unprocessable("shopify_bad_response", "Shopify answered an unreadable body")
	}
	var hint *CostHint
	if c := env.Extensions.Cost; c != nil {
		hint = &CostHint{Requested: c.RequestedQueryCost, Available: c.ThrottleStatus.CurrentlyAvailable,
			Max: c.ThrottleStatus.MaximumAvailable, RestoreRate: c.ThrottleStatus.RestoreRate}
		p.mu.Lock()
		p.bucket, p.bucketAt = hint, p.now()
		if c.RequestedQueryCost > 0 {
			p.lastCost = c.RequestedQueryCost
		}
		p.mu.Unlock()
	}
	// Protected customer data the app is not approved for comes back null with a field-level ACCESS_DENIED error
	// and HTTP 200 (https://shopify.dev/docs/apps/launch/protected-customer-data): the rest of the answer is used
	// (the buyer reads as masked). A denial without data or without a field path still fails the call.
	if len(env.Errors) > 0 && len(env.Data) > 0 && string(env.Data) != "null" {
		fieldLevel := true
		for _, e := range env.Errors {
			if e.Extensions.Code != "ACCESS_DENIED" || len(e.Path) < 2 {
				fieldLevel = false
			}
		}
		if fieldLevel {
			env.Errors = nil
		}
	}
	for _, e := range env.Errors {
		switch e.Extensions.Code {
		case "THROTTLED":
			if hint == nil {
				return &RateLimitError{Platform: PlatformShopify, RetryAfter: 2 * time.Second}
			}
			rl := hint.Throttled(PlatformShopify)
			if rl.RetryAfter <= 0 {
				rl.RetryAfter = time.Second
			}
			return rl
		case "ACCESS_DENIED":
			return apperr.Unprocessable("channel_scope_missing", "Shopify denied access: "+platformMessage(e.Message))
		case "MAX_COST_EXCEEDED":
			return apperr.Internal(fmt.Errorf("shopify: query cost too high: %s", platformMessage(e.Message)))
		case "INTERNAL_SERVER_ERROR":
			return ikit.Unavailable(PlatformShopify, fmt.Errorf("internal error"))
		}
	}
	if len(env.Errors) > 0 {
		return apperr.Unprocessable("shopify_graphql_error", "Shopify refused the request: "+platformMessage(env.Errors[0].Message))
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return apperr.Unprocessable("shopify_bad_response", "Shopify answered an unexpected shape")
		}
	}
	return nil
}

func shopifyUserErrors(errs []shopifyUserError) error {
	if len(errs) == 0 {
		return nil
	}
	return unprocessable("shopify_user_error", "Shopify refused the change: "+errs[0].Message)
}

// shopifyGID turns "123" into gid://shopify/<kind>/123 (a GID passes through).
func shopifyGID(kind, id string) string {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "gid://") || id == "" {
		return id
	}
	return "gid://shopify/" + kind + "/" + id
}

type shopifyMoney struct {
	ShopMoney struct {
		Amount       string `json:"amount"`
		CurrencyCode string `json:"currencyCode"`
	} `json:"shopMoney"`
}

func (m shopifyMoney) amount(cur string) money.Amount {
	return mustMinor(m.ShopMoney.Amount, orDefault(m.ShopMoney.CurrencyCode, cur))
}

type shopifyMoneyV2 struct {
	Amount       string `json:"amount"`
	CurrencyCode string `json:"currencyCode"`
}

// Account describes the shop.
func (p *shopifyProvider) Account(ctx context.Context) (AccountInfo, error) {
	var d struct {
		Shop struct {
			ID              string `json:"id"`
			Name            string `json:"name"`
			MyshopifyDomain string `json:"myshopifyDomain"`
			CurrencyCode    string `json:"currencyCode"`
			IanaTimezone    string `json:"ianaTimezone"`
			BillingAddress  struct {
				CountryCodeV2 string `json:"countryCodeV2"`
			} `json:"billingAddress"`
		} `json:"shop"`
	}
	if err := p.gql(ctx, `query owletlyShop { shop { id name myshopifyDomain currencyCode ianaTimezone billingAddress { countryCodeV2 } } }`, nil, &d); err != nil {
		return AccountInfo{}, err
	}
	p.mu.Lock()
	p.currency = d.Shop.CurrencyCode
	p.mu.Unlock()
	return AccountInfo{ExternalID: p.shop, Name: d.Shop.Name, Domain: orDefault(d.Shop.MyshopifyDomain, p.shop),
		Currency: d.Shop.CurrencyCode, Country: d.Shop.BillingAddress.CountryCodeV2, Timezone: d.Shop.IanaTimezone}, nil
}

func (p *shopifyProvider) shopCurrency(ctx context.Context) (string, error) {
	p.mu.Lock()
	c := p.currency
	p.mu.Unlock()
	if c != "" {
		return c, nil
	}
	a, err := p.Account(ctx)
	return a.Currency, err
}

// primaryLocation is the shop's primary location (QueryRoot.location without an id).
func (p *shopifyProvider) primaryLocation(ctx context.Context) (string, error) {
	p.mu.Lock()
	l := p.location
	p.mu.Unlock()
	if l != "" {
		return l, nil
	}
	var d struct {
		Location *struct {
			ID string `json:"id"`
		} `json:"location"`
	}
	if err := p.gql(ctx, `query owletlyPrimaryLocation { location { id } }`, nil, &d); err != nil {
		return "", err
	}
	if d.Location == nil || d.Location.ID == "" {
		return "", unprocessable("shopify_no_location", "the Shopify shop has no stock location")
	}
	p.mu.Lock()
	p.location = d.Location.ID
	p.mu.Unlock()
	return d.Location.ID, nil
}

// ListLocations lists the shop's locations (LocationLister; needs read_locations, which the adapter always asks
// for): connect's location map maps each to an owletly warehouse. Admin GraphQL QueryRoot.locations (active and
// inactive, includeLegacy false), at most 250.
func (p *shopifyProvider) ListLocations(ctx context.Context) ([]Location, error) {
	primary, _ := p.primaryLocation(ctx) // best effort: marks the default location
	var d struct {
		Locations struct {
			Nodes []struct {
				ID                   string `json:"id"`
				Name                 string `json:"name"`
				IsActive             bool   `json:"isActive"`
				FulfillsOnlineOrders bool   `json:"fulfillsOnlineOrders"`
				Address              struct {
					City        string `json:"city"`
					CountryCode string `json:"countryCode"`
				} `json:"address"`
			} `json:"nodes"`
		} `json:"locations"`
	}
	if err := p.gql(ctx, `query owletlyLocations { locations(first: 250, includeInactive: true) { nodes { id name isActive
		fulfillsOnlineOrders address { city countryCode } } } }`, nil, &d); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(d.Locations.Nodes))
	for _, n := range d.Locations.Nodes {
		if strings.TrimSpace(n.ID) == "" {
			continue
		}
		out = append(out, Location{ExternalID: n.ID, Name: n.Name, Active: n.IsActive, Primary: n.ID == primary,
			FulfillsOnlineOrders: n.FulfillsOnlineOrders, City: n.Address.City, Country: strings.ToUpper(n.Address.CountryCode)})
	}
	return out, nil
}

// --- catalog ----------------------------------------------------------------------------------------------------

const shopifyProductFields = `id title descriptionHtml status updatedAt onlineStoreUrl
	media(first: 10) { nodes { ... on MediaImage { image { url altText } } } }
	variants(first: 100) { nodes { id sku barcode title price compareAtPrice inventoryQuantity
		selectedOptions { name value } inventoryItem { id } } }`

type shopifyProductNode struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	DescriptionHTML string    `json:"descriptionHtml"`
	Status          string    `json:"status"`
	UpdatedAt       time.Time `json:"updatedAt"`
	OnlineStoreURL  string    `json:"onlineStoreUrl"`
	Media           struct {
		Nodes []struct {
			Image *struct {
				URL     string `json:"url"`
				AltText string `json:"altText"`
			} `json:"image"`
		} `json:"nodes"`
	} `json:"media"`
	Variants struct {
		Nodes []shopifyVariantNode `json:"nodes"`
	} `json:"variants"`
}

type shopifyVariantNode struct {
	ID                string  `json:"id"`
	SKU               string  `json:"sku"`
	Barcode           string  `json:"barcode"`
	Title             string  `json:"title"`
	Price             string  `json:"price"`
	CompareAtPrice    *string `json:"compareAtPrice"`
	InventoryQuantity *int64  `json:"inventoryQuantity"`
	SelectedOptions   []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"selectedOptions"`
	InventoryItem struct {
		ID string `json:"id"`
	} `json:"inventoryItem"`
}

func shopifyListingStatus(s string) string {
	switch strings.ToUpper(s) {
	case "ACTIVE":
		return ListingActive
	case "DRAFT":
		return ListingDraft
	case "ARCHIVED":
		return ListingArchived
	}
	return ListingPaused // UNLISTED and anything new: not purchasable through the store
}

func shopifyProductStatus(s string) string {
	switch s {
	case "", ListingActive:
		return "ACTIVE"
	case ListingArchived:
		return "ARCHIVED"
	}
	return "DRAFT"
}

func (n shopifyProductNode) listing(cur string) Listing {
	l := Listing{ExternalID: n.ID, Title: n.Title, Description: n.DescriptionHTML, Status: shopifyListingStatus(n.Status),
		URL: n.OnlineStoreURL, UpdatedAt: n.UpdatedAt}
	for _, m := range n.Media.Nodes {
		if m.Image != nil && m.Image.URL != "" {
			l.Images = append(l.Images, Image{URL: m.Image.URL, Alt: m.Image.AltText})
		}
	}
	for _, v := range n.Variants.Nodes {
		vv := Variant{ExternalID: v.ID, InventoryItemID: v.InventoryItem.ID, SKU: v.SKU, Barcode: v.Barcode, Title: v.Title,
			Price: mustMinor(v.Price, cur), Available: v.InventoryQuantity}
		if v.CompareAtPrice != nil && *v.CompareAtPrice != "" {
			c := mustMinor(*v.CompareAtPrice, cur)
			vv.CompareAt = &c
		}
		if len(v.SelectedOptions) > 0 && !(len(v.SelectedOptions) == 1 && v.SelectedOptions[0].Name == "Title") {
			vv.Options = map[string]string{}
			for _, o := range v.SelectedOptions {
				vv.Options[o.Name] = o.Value
			}
		}
		l.Variants = append(l.Variants, vv)
	}
	return l
}

func shopifyDate(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ListListings pages through products (most recently updated last), with variants and images.
func (p *shopifyProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	vars := map[string]any{"first": limit}
	if q.Cursor != "" {
		vars["after"] = string(q.Cursor)
	}
	if q.UpdatedSince != nil {
		vars["query"] = "updated_at:>='" + shopifyDate(*q.UpdatedSince) + "'"
	}
	var d struct {
		Shop struct {
			CurrencyCode string `json:"currencyCode"`
		} `json:"shop"`
		Products struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []shopifyProductNode `json:"nodes"`
		} `json:"products"`
	}
	if err := p.gql(ctx, `query owletlyProducts($first: Int!, $after: String, $query: String) {
	shop { currencyCode }
	products(first: $first, after: $after, query: $query, sortKey: ID) {
		pageInfo { hasNextPage endCursor }
		nodes { `+shopifyProductFields+` }
	}
}`, vars, &d); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{HasMore: d.Products.PageInfo.HasNextPage, Next: q.Cursor}
	if d.Products.PageInfo.EndCursor != "" {
		out.Next = Cursor(d.Products.PageInfo.EndCursor)
	}
	for _, n := range d.Products.Nodes {
		out.Items = append(out.Items, n.listing(d.Shop.CurrencyCode))
	}
	return out, nil
}

func (p *shopifyProvider) getProduct(ctx context.Context, id string) (Listing, []shopifyVariantNode, error) {
	var d struct {
		Shop struct {
			CurrencyCode string `json:"currencyCode"`
		} `json:"shop"`
		Product *shopifyProductNode `json:"product"`
	}
	if err := p.gql(ctx, `query owletlyProduct($id: ID!) { shop { currencyCode } product(id: $id) { `+shopifyProductFields+` } }`,
		map[string]any{"id": shopifyGID("Product", id)}, &d); err != nil {
		return Listing{}, nil, err
	}
	if d.Product == nil {
		return Listing{}, nil, ErrNotFound.WithMessage("the Shopify product does not exist")
	}
	return d.Product.listing(d.Shop.CurrencyCode), d.Product.Variants.Nodes, nil
}

// shopifyOptions derives Shopify product options (at most 3) from the variants' option maps; a listing without
// options uses Shopify's default "Title" option.
func shopifyOptions(vs []VariantInput) ([]string, error) {
	seen := map[string]bool{}
	var names []string
	for _, v := range vs {
		for k := range v.Options {
			if k = strings.TrimSpace(k); k != "" && !seen[k] {
				seen[k] = true
				names = append(names, k)
			}
		}
	}
	sort.Strings(names)
	if len(names) > 3 {
		return nil, unprocessable("shopify_too_many_options", "Shopify allows at most 3 options (size, colour, ...) per product")
	}
	if len(names) == 0 && len(vs) > 1 {
		return []string{"Variant"}, nil
	}
	return names, nil
}

func shopifyOptionValues(names []string, v VariantInput, i int) []map[string]any {
	if len(names) == 0 {
		return []map[string]any{{"optionName": "Title", "name": "Default Title"}}
	}
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		val := strings.TrimSpace(v.Options[n])
		if val == "" {
			if n == "Variant" {
				val = orDefault(strings.TrimSpace(v.Title), orDefault(v.SKU, "Option "+strconv.Itoa(i+1)))
			} else {
				val = "Default"
			}
		}
		out = append(out, map[string]any{"optionName": n, "name": val})
	}
	return out
}

func shopifyDescriptionHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>")
}

// UpsertListing creates a product (productSet) or updates one (productUpdate + productVariantsBulkUpdate/Create;
// never deletes a variant the merchant added on Shopify), then sets the variants' initial quantities.
func (p *shopifyProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	cur, err := p.shopCurrency(ctx)
	if err != nil {
		return Listing{}, err
	}
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, cur) {
			return Listing{}, unprocessable("currency_mismatch", "the Shopify shop sells in "+cur+", the price is in "+v.Price.Currency)
		}
	}
	id := strings.TrimSpace(in.ExternalID)
	if id == "" { // a retried create finds the product by the first SKU
		if id, err = p.productBySKU(ctx, in.Variants); err != nil {
			return Listing{}, err
		}
	}
	if id == "" {
		if id, err = p.createProduct(ctx, in); err != nil {
			return Listing{}, err
		}
	} else if err := p.updateProduct(ctx, id, in); err != nil {
		return Listing{}, err
	}
	l, nodes, err := p.getProduct(ctx, id)
	if err != nil {
		return Listing{}, err
	}
	var ups []InventoryUpdate
	for _, v := range in.Variants {
		if v.Quantity == nil {
			continue
		}
		for _, n := range nodes {
			if (v.ExternalID != "" && n.ID == shopifyGID("ProductVariant", v.ExternalID)) || (v.SKU != "" && n.SKU == v.SKU) {
				ups = append(ups, InventoryUpdate{ExternalVariantID: n.ID, InventoryItemID: n.InventoryItem.ID, Available: max(*v.Quantity, 0)})
				break
			}
		}
	}
	if len(ups) > 0 {
		res, err := p.SetInventory(ctx, ups)
		if err != nil {
			return l, err
		}
		for _, r := range res {
			if r.Error != "" {
				return l, unprocessable("shopify_inventory_refused", "Shopify refused the initial quantity: "+r.Error)
			}
		}
	}
	return l, nil
}

func (p *shopifyProvider) productBySKU(ctx context.Context, vs []VariantInput) (string, error) {
	sku := ""
	for _, v := range vs {
		if strings.TrimSpace(v.SKU) != "" {
			sku = strings.TrimSpace(v.SKU)
			break
		}
	}
	if sku == "" {
		return "", nil
	}
	var d struct {
		ProductVariants struct {
			Nodes []struct {
				SKU     string `json:"sku"`
				Product struct {
					ID string `json:"id"`
				} `json:"product"`
			} `json:"nodes"`
		} `json:"productVariants"`
	}
	if err := p.gql(ctx, `query owletlyVariantBySku($query: String!) { productVariants(first: 5, query: $query) { nodes { sku product { id } } } }`,
		map[string]any{"query": "sku:" + strconv.Quote(sku)}, &d); err != nil {
		return "", err
	}
	for _, n := range d.ProductVariants.Nodes {
		if n.SKU == sku {
			return n.Product.ID, nil
		}
	}
	return "", nil
}

func shopifyVariantMoney(v VariantInput) map[string]any {
	m := map[string]any{"price": minorDecimal(v.Price)}
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		m["compareAtPrice"] = minorDecimal(*v.CompareAt)
	}
	if strings.TrimSpace(v.Barcode) != "" {
		m["barcodes"] = []map[string]any{{"value": strings.TrimSpace(v.Barcode)}}
	}
	return m
}

func (p *shopifyProvider) createProduct(ctx context.Context, in ListingInput) (string, error) {
	names, err := shopifyOptions(in.Variants)
	if err != nil {
		return "", err
	}
	var opts []map[string]any
	if len(names) == 0 {
		opts = []map[string]any{{"name": "Title", "values": []map[string]any{{"name": "Default Title"}}}}
	} else {
		for _, n := range names {
			var vals []map[string]any
			seen := map[string]bool{}
			for i, v := range in.Variants {
				val := shopifyOptionValues([]string{n}, v, i)[0]["name"].(string)
				if !seen[val] {
					seen[val] = true
					vals = append(vals, map[string]any{"name": val})
				}
			}
			opts = append(opts, map[string]any{"name": n, "values": vals})
		}
	}
	var variants []map[string]any
	for i, v := range in.Variants {
		m := shopifyVariantMoney(v)
		m["optionValues"] = shopifyOptionValues(names, v, i)
		m["sku"] = strings.TrimSpace(v.SKU)
		m["inventoryItem"] = map[string]any{"tracked": true}
		m["metafields"] = []map[string]any{{"namespace": "owletly", "key": "ref", "type": "single_line_text_field", "value": orDefault(v.Ref, v.SKU)}}
		variants = append(variants, m)
	}
	input := map[string]any{"title": strings.TrimSpace(in.Title), "descriptionHtml": shopifyDescriptionHTML(in.Description),
		"status": shopifyProductStatus(in.Status), "productOptions": opts, "variants": variants,
		"metafields": []map[string]any{{"namespace": "owletly", "key": "ref", "type": "single_line_text_field", "value": orDefault(in.Ref, in.Title)}}}
	var files []map[string]any
	for _, im := range in.Images {
		if strings.HasPrefix(im.URL, "https://") {
			files = append(files, map[string]any{"originalSource": im.URL, "contentType": "IMAGE", "alt": im.Alt})
		}
	}
	if len(files) > 0 {
		input["files"] = files
	}
	var d struct {
		ProductSet struct {
			Product *struct {
				ID string `json:"id"`
			} `json:"product"`
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productSet"`
	}
	if err := p.gql(ctx, `mutation owletlyProductSet($input: ProductSetInput!) {
	productSet(synchronous: true, input: $input) { product { id } userErrors { field message code } }
}`, map[string]any{"input": input}, &d); err != nil {
		return "", err
	}
	if err := shopifyUserErrors(d.ProductSet.UserErrors); err != nil {
		return "", err
	}
	if d.ProductSet.Product == nil || d.ProductSet.Product.ID == "" {
		return "", unprocessable("shopify_bad_response", "Shopify did not return the created product")
	}
	return d.ProductSet.Product.ID, nil
}

func (p *shopifyProvider) updateProduct(ctx context.Context, id string, in ListingInput) error {
	id = shopifyGID("Product", id)
	prod := map[string]any{"id": id, "title": strings.TrimSpace(in.Title)}
	if strings.TrimSpace(in.Description) != "" {
		prod["descriptionHtml"] = shopifyDescriptionHTML(in.Description)
	}
	if in.Status != "" {
		prod["status"] = shopifyProductStatus(in.Status)
	}
	var d struct {
		ProductUpdate struct {
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productUpdate"`
	}
	if err := p.gql(ctx, `mutation owletlyProductUpdate($product: ProductUpdateInput!) {
	productUpdate(product: $product) { product { id } userErrors { field message } }
}`, map[string]any{"product": prod}, &d); err != nil {
		return err
	}
	if err := shopifyUserErrors(d.ProductUpdate.UserErrors); err != nil {
		return err
	}
	_, nodes, err := p.getProduct(ctx, id)
	if err != nil {
		return err
	}
	var updates, creates []map[string]any
	names, err := shopifyOptions(in.Variants)
	if err != nil {
		return err
	}
	for i, v := range in.Variants {
		m := shopifyVariantMoney(v)
		matched := ""
		for _, n := range nodes {
			if (v.ExternalID != "" && n.ID == shopifyGID("ProductVariant", v.ExternalID)) || (v.SKU != "" && n.SKU == v.SKU) {
				matched = n.ID
				break
			}
		}
		if matched != "" {
			m["id"] = matched
			if v.SKU != "" {
				m["inventoryItem"] = map[string]any{"sku": strings.TrimSpace(v.SKU), "tracked": true}
			}
			updates = append(updates, m)
			continue
		}
		m["optionValues"] = shopifyOptionValues(names, v, i)
		m["inventoryItem"] = map[string]any{"sku": strings.TrimSpace(v.SKU), "tracked": true}
		creates = append(creates, m)
	}
	if len(updates) > 0 {
		var u struct {
			ProductVariantsBulkUpdate struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"productVariantsBulkUpdate"`
		}
		if err := p.gql(ctx, `mutation owletlyVariantsUpdate($productId: ID!, $variants: [ProductVariantsBulkInput!]!) {
	productVariantsBulkUpdate(productId: $productId, variants: $variants) { productVariants { id } userErrors { field message } }
}`, map[string]any{"productId": id, "variants": updates}, &u); err != nil {
			return err
		}
		if err := shopifyUserErrors(u.ProductVariantsBulkUpdate.UserErrors); err != nil {
			return err
		}
	}
	if len(creates) > 0 {
		var c struct {
			ProductVariantsBulkCreate struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"productVariantsBulkCreate"`
		}
		if err := p.gql(ctx, `mutation owletlyVariantsCreate($productId: ID!, $variants: [ProductVariantsBulkInput!]!) {
	productVariantsBulkCreate(productId: $productId, variants: $variants, strategy: REMOVE_STANDALONE_VARIANT) { productVariants { id } userErrors { field message } }
}`, map[string]any{"productId": id, "variants": creates}, &c); err != nil {
			return err
		}
		if err := shopifyUserErrors(c.ProductVariantsBulkCreate.UserErrors); err != nil {
			return err
		}
	}
	return nil
}

// SetListingStatus pauses (DRAFT) or re-activates (ACTIVE) a product.
func (p *shopifyProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	var st string
	switch status {
	case ListingActive:
		st = "ACTIVE"
	case ListingPaused, ListingDraft:
		st = "DRAFT"
	case ListingArchived:
		st = "ARCHIVED"
	default:
		return unprocessable("invalid_status", "unknown listing status "+status)
	}
	var d struct {
		ProductUpdate *struct {
			Product *struct {
				ID string `json:"id"`
			} `json:"product"`
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"productUpdate"`
	}
	if err := p.gql(ctx, `mutation owletlyProductStatus($product: ProductUpdateInput!) {
	productUpdate(product: $product) { product { id } userErrors { field message } }
}`, map[string]any{"product": map[string]any{"id": shopifyGID("Product", externalListingID), "status": st}}, &d); err != nil {
		return err
	}
	if d.ProductUpdate == nil {
		return unprocessable("shopify_bad_response", "Shopify did not answer the status change")
	}
	if err := shopifyUserErrors(d.ProductUpdate.UserErrors); err != nil {
		return err
	}
	if d.ProductUpdate.Product == nil {
		return ErrNotFound.WithMessage("the Shopify product does not exist")
	}
	return nil
}

// --- inventory --------------------------------------------------------------------------------------------------

// SetInventory sets "available" quantities (inventorySetQuantities, @idempotent, changeFromQuantity null: owletly
// leads stock, so the set is absolute). A quantity Shopify refuses is reported per variant; the rest is applied.
func (p *shopifyProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	if len(updates) == 0 {
		return nil, nil
	}
	results := make([]InventoryResult, len(updates))
	type item struct {
		idx      int
		itemID   string
		location string
	}
	var missing []string
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if strings.TrimSpace(u.InventoryItemID) == "" {
			missing = append(missing, shopifyGID("ProductVariant", u.ExternalVariantID))
		}
	}
	itemOf := map[string]string{}
	if len(missing) > 0 {
		var d struct {
			Nodes []*struct {
				ID            string `json:"id"`
				InventoryItem *struct {
					ID string `json:"id"`
				} `json:"inventoryItem"`
			} `json:"nodes"`
		}
		if err := p.gql(ctx, `query owletlyInventoryItems($ids: [ID!]!) { nodes(ids: $ids) { ... on ProductVariant { id inventoryItem { id } } } }`,
			map[string]any{"ids": missing}, &d); err != nil {
			return nil, err
		}
		for _, n := range d.Nodes {
			if n != nil && n.InventoryItem != nil {
				itemOf[n.ID] = n.InventoryItem.ID
			}
		}
	}
	var items []item
	for i, u := range updates {
		it := strings.TrimSpace(u.InventoryItemID)
		if it == "" {
			it = itemOf[shopifyGID("ProductVariant", u.ExternalVariantID)]
		}
		if it == "" {
			results[i].Error, results[i].Permanent = "the variant does not exist on Shopify", true
			continue
		}
		loc := strings.TrimSpace(u.LocationID)
		if loc == "" {
			var err error
			if loc, err = p.primaryLocation(ctx); err != nil {
				return nil, err
			}
		}
		items = append(items, item{idx: i, itemID: shopifyGID("InventoryItem", it), location: shopifyGID("Location", loc)})
	}
	for start := 0; start < len(items); start += 100 {
		chunk := items[start:min(start+100, len(items))]
		for attempt := 0; attempt < 2 && len(chunk) > 0; attempt++ {
			qs := make([]map[string]any, len(chunk))
			for j, it := range chunk {
				qs[j] = map[string]any{"inventoryItemId": it.itemID, "locationId": it.location,
					"quantity": results[it.idx].Available, "changeFromQuantity": nil}
			}
			key := newIdempotencyKey()
			var d struct {
				InventorySetQuantities struct {
					UserErrors []shopifyUserError `json:"userErrors"`
				} `json:"inventorySetQuantities"`
			}
			if err := p.gql(ctx, `mutation owletlySetQuantities($input: InventorySetQuantitiesInput!, $idempotencyKey: String!) {
	inventorySetQuantities(input: $input) @idempotent(key: $idempotencyKey) {
		inventoryAdjustmentGroup { reason }
		userErrors { field message code }
	}
}`, map[string]any{"idempotencyKey": key, "input": map[string]any{"name": "available", "reason": "correction",
				"referenceDocumentUri": "owletly://stock-sync/" + key, "quantities": qs}}, &d); err != nil {
				return nil, err
			}
			ue := d.InventorySetQuantities.UserErrors
			if len(ue) == 0 {
				break
			}
			bad := map[int]shopifyUserError{}
			for _, e := range ue {
				if j, ok := shopifyQuantityIndex(e.Field); ok && j < len(chunk) {
					bad[j] = e
				}
			}
			if len(bad) == 0 { // the whole batch was refused: report it on every item (retryable)
				for _, it := range chunk {
					results[it.idx].Error = platformMessage(ue[0].Message)
				}
				break
			}
			var rest []item
			for j, it := range chunk {
				if e, ok := bad[j]; ok {
					results[it.idx].Error = platformMessage(e.Message)
					results[it.idx].Permanent = true
					continue
				}
				rest = append(rest, it)
			}
			chunk = rest // the batch is atomic: resend the valid quantities once
			if attempt == 1 {
				for _, it := range chunk {
					results[it.idx].Error = "not applied: Shopify refused the batch"
				}
			}
		}
	}
	return results, nil
}

// shopifyQuantityIndex finds i in a userError field path ["input", "quantities", "i", ...].
func shopifyQuantityIndex(field []string) (int, bool) {
	for k := 0; k+1 < len(field); k++ {
		if field[k] == "quantities" {
			if i, err := strconv.Atoi(field[k+1]); err == nil && i >= 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// --- orders -----------------------------------------------------------------------------------------------------

const shopifyLineFields = `id sku title quantity variant { id } product { id }
		originalUnitPriceSet { shopMoney { amount currencyCode } }
		totalDiscountSet { shopMoney { amount currencyCode } }`

const shopifyOrderFields = `id name createdAt updatedAt processedAt cancelledAt cancelReason test
	displayFinancialStatus displayFulfillmentStatus currencyCode taxesIncluded paymentGatewayNames note email phone
	totalPriceSet { shopMoney { amount currencyCode } }
	totalShippingPriceSet { shopMoney { amount currencyCode } }
	totalTaxSet { shopMoney { amount currencyCode } }
	totalDiscountsSet { shopMoney { amount currencyCode } }
	totalRefundedSet { shopMoney { amount currencyCode } }
	customer { id displayName }
	shippingAddress { name address1 address2 city province zip countryCodeV2 phone }
	lineItems(first: 100) { pageInfo { hasNextPage endCursor } nodes { ` + shopifyLineFields + ` } }
	fulfillments(first: 10) { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }`

type shopifyOrderNode struct {
	ID                       string       `json:"id"`
	Name                     string       `json:"name"`
	CreatedAt                time.Time    `json:"createdAt"`
	UpdatedAt                time.Time    `json:"updatedAt"`
	ProcessedAt              *time.Time   `json:"processedAt"`
	CancelledAt              *time.Time   `json:"cancelledAt"`
	CancelReason             string       `json:"cancelReason"`
	Test                     bool         `json:"test"`
	DisplayFinancialStatus   string       `json:"displayFinancialStatus"`
	DisplayFulfillmentStatus string       `json:"displayFulfillmentStatus"`
	CurrencyCode             string       `json:"currencyCode"`
	TaxesIncluded            bool         `json:"taxesIncluded"`
	PaymentGatewayNames      []string     `json:"paymentGatewayNames"`
	Note                     string       `json:"note"`
	Email                    string       `json:"email"`
	Phone                    string       `json:"phone"`
	TotalPriceSet            shopifyMoney `json:"totalPriceSet"`
	TotalShippingPriceSet    shopifyMoney `json:"totalShippingPriceSet"`
	TotalTaxSet              shopifyMoney `json:"totalTaxSet"`
	TotalDiscountsSet        shopifyMoney `json:"totalDiscountsSet"`
	TotalRefundedSet         shopifyMoney `json:"totalRefundedSet"` // refunded to the buyer so far (ExternalOrder.Refunded)
	Customer                 *struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"customer"`
	ShippingAddress *struct {
		Name          string `json:"name"`
		Address1      string `json:"address1"`
		Address2      string `json:"address2"`
		City          string `json:"city"`
		Province      string `json:"province"`
		Zip           string `json:"zip"`
		CountryCodeV2 string `json:"countryCodeV2"`
		Phone         string `json:"phone"`
	} `json:"shippingAddress"`
	LineItems    shopifyLineItems         `json:"lineItems"`
	Fulfillments []shopifyFulfillmentNode `json:"fulfillments"`
}

type shopifyLineItemNode struct {
	ID       string `json:"id"`
	SKU      string `json:"sku"`
	Title    string `json:"title"`
	Quantity int64  `json:"quantity"`
	Variant  *struct {
		ID string `json:"id"`
	} `json:"variant"`
	Product *struct {
		ID string `json:"id"`
	} `json:"product"`
	OriginalUnitPriceSet shopifyMoney `json:"originalUnitPriceSet"`
	TotalDiscountSet     shopifyMoney `json:"totalDiscountSet"`
}

type shopifyLineItems struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []shopifyLineItemNode `json:"nodes"`
}

// shopifyMaxLinePages bounds the follow-up reads of an order's line items (250 per page beyond the first 100).
const shopifyMaxLinePages = 20

// completeLines reads the rest of an order's line items when the order query returned only the first 100
// (2026-12-05 review: a 130-line wholesale order imported 100 lines and booked the rest as shipping). An order
// whose lines still cannot all be read is returned with LinesIncomplete (Validate refuses it; connect retries).
func (p *shopifyProvider) completeLines(ctx context.Context, n *shopifyOrderNode) {
	for i := 0; i < shopifyMaxLinePages && n.LineItems.PageInfo.HasNextPage && n.LineItems.PageInfo.EndCursor != ""; i++ {
		var d struct {
			Order *struct {
				LineItems shopifyLineItems `json:"lineItems"`
			} `json:"order"`
		}
		if err := p.gql(ctx, `query owletlyOrderLines($id: ID!, $after: String) { order(id: $id) {
	lineItems(first: 250, after: $after) { pageInfo { hasNextPage endCursor } nodes { `+shopifyLineFields+` } } } }`,
			map[string]any{"id": shopifyGID("Order", n.ID), "after": n.LineItems.PageInfo.EndCursor}, &d); err != nil || d.Order == nil {
			return // still incomplete: order() marks it
		}
		n.LineItems.Nodes = append(n.LineItems.Nodes, d.Order.LineItems.Nodes...)
		n.LineItems.PageInfo = d.Order.LineItems.PageInfo
	}
}

type shopifyFulfillmentNode struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	DisplayStatus string    `json:"displayStatus"`
	CreatedAt     time.Time `json:"createdAt"`
	TrackingInfo  []struct {
		Company string `json:"company"`
		Number  string `json:"number"`
		URL     string `json:"url"`
	} `json:"trackingInfo"`
}

// shopifyCOD reports a cash-on-delivery gateway: the merchant's courier collects the money. Every other gateway
// (Shopify Payments, bKash / SSLCOMMERZ apps, manual bank deposit) is money that moves outside owletly's courier.
func shopifyCOD(gateways []string) bool {
	for _, g := range gateways {
		l := strings.ToLower(strings.TrimSpace(g))
		if strings.Contains(l, "cash on delivery") || strings.Contains(l, "(cod)") || l == "cod" || l == "cash_on_delivery" {
			return true
		}
	}
	return false
}

func (f shopifyFulfillmentNode) fulfillment(orderID string) Fulfillment {
	out := Fulfillment{ExternalID: f.ID, ExternalOrderID: orderID, CreatedAt: f.CreatedAt, Status: "shipped"}
	switch strings.ToUpper(f.DisplayStatus) {
	case "DELIVERED":
		out.Status = "delivered"
	case "CANCELED", "FAILURE", "LABEL_VOIDED":
		out.Status = "cancelled"
	case "LABEL_PRINTED", "LABEL_PURCHASED", "SUBMITTED", "CONFIRMED", "READY_FOR_PICKUP":
		out.Status = "pending"
	}
	if strings.EqualFold(f.Status, "CANCELLED") {
		out.Status = "cancelled"
	}
	if len(f.TrackingInfo) > 0 {
		out.Carrier, out.TrackingNumber, out.TrackingURL = f.TrackingInfo[0].Company, f.TrackingInfo[0].Number, f.TrackingInfo[0].URL
	}
	return out
}

// order maps a Shopify order (status table: kb/architecture/integrations/shopify.md §6).
func (n shopifyOrderNode) order() ExternalOrder {
	cur := strings.ToUpper(orDefault(n.CurrencyCode, n.TotalPriceSet.ShopMoney.CurrencyCode))
	o := ExternalOrder{ExternalID: n.ID, Number: n.Name, Currency: cur, Note: n.Note, PlacedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
		Shipping: n.TotalShippingPriceSet.amount(cur), Tax: n.TotalTaxSet.amount(cur), Total: n.TotalPriceSet.amount(cur),
		Discount: money.New(0, cur), Refunded: n.TotalRefundedSet.amount(cur)}
	if n.ProcessedAt != nil && !n.ProcessedAt.IsZero() {
		o.PlacedAt = *n.ProcessedAt
	}
	if len(n.PaymentGatewayNames) > 0 {
		o.PaymentMethod = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(n.PaymentGatewayNames[0]), " ", "_"))
	}
	cod := shopifyCOD(n.PaymentGatewayNames)
	o.PlatformCollected = !cod
	fin := strings.ToUpper(n.DisplayFinancialStatus)
	switch fin {
	case "PAID":
		o.PaymentStatus = PaymentPaid
	case "PARTIALLY_REFUNDED":
		o.PaymentStatus = PaymentPartRef
	case "REFUNDED":
		o.PaymentStatus = PaymentRefunded
	default: // PENDING, AUTHORIZED, PARTIALLY_PAID, VOIDED, EXPIRED
		o.PaymentStatus = PaymentPending
		if cod {
			o.PaymentStatus = PaymentCOD
		}
	}
	ful := strings.ToUpper(n.DisplayFulfillmentStatus)
	switch {
	case n.CancelledAt != nil:
		o.Status = OrderCancelled
		o.CancelReason = strings.ToLower(n.CancelReason)
		if fin == "REFUNDED" {
			o.Status = OrderRefunded
		}
	case fin == "REFUNDED":
		o.Status = OrderRefunded
	case fin == "VOIDED" || fin == "EXPIRED":
		o.Status = OrderCancelled
	case ful == "FULFILLED":
		o.Status = OrderShipped
	case ful == "PARTIALLY_FULFILLED" || ful == "IN_PROGRESS" || ful == "PENDING_FULFILLMENT" || ful == "OPEN":
		o.Status = OrderProcessing
	case ful == "RESTOCKED":
		o.Status = OrderReturned
	case fin == "PAID" || fin == "PARTIALLY_REFUNDED" || cod:
		o.Status = OrderPaid
	default:
		o.Status = OrderPending
	}
	delivered := len(n.Fulfillments) > 0
	for _, f := range n.Fulfillments {
		ff := f.fulfillment(n.ID)
		o.Fulfillments = append(o.Fulfillments, ff)
		if ff.Status != "delivered" && ff.Status != "cancelled" {
			delivered = false
		}
	}
	if delivered && o.Status == OrderShipped {
		o.Status = OrderDelivered
	}
	if n.Customer != nil {
		o.Customer = Customer{ExternalID: n.Customer.ID, Name: n.Customer.DisplayName}
	}
	o.Customer.Email, o.Customer.Phone = n.Email, n.Phone
	if a := n.ShippingAddress; a != nil {
		o.ShippingAddress = Address{Name: a.Name, Line1: a.Address1, Line2: a.Address2, City: a.City, Region: a.Province,
			PostCode: a.Zip, Country: a.CountryCodeV2, Phone: a.Phone}
		if o.Customer.Name == "" {
			o.Customer.Name = a.Name
		}
		if o.Customer.Phone == "" {
			o.Customer.Phone = a.Phone
		}
	}
	// protected customer data not granted: Shopify returns the fields empty
	o.Customer.Masked = o.Customer.Name == "" && o.Customer.Phone == "" && o.Customer.Email == ""
	for _, li := range n.LineItems.Nodes {
		if li.Quantity <= 0 {
			continue
		}
		l := ExternalLine{ExternalLineID: li.ID, SKU: li.SKU, Title: li.Title, Quantity: li.Quantity,
			UnitPrice: li.OriginalUnitPriceSet.amount(cur), Discount: li.TotalDiscountSet.amount(cur)}
		if li.Variant != nil {
			l.ExternalVariantID = li.Variant.ID
		}
		if li.Product != nil {
			l.ExternalListingID = li.Product.ID
		}
		o.Lines = append(o.Lines, l)
	}
	o.Test = n.Test
	if n.LineItems.PageInfo.HasNextPage { // lines missing: never balance a partial order into shipping
		o.LinesIncomplete = true
		return o
	}
	// line discounts already include order-level allocations; anything unallocated (shipping discounts) or extra
	// (tips, duties) is reconciled against the authoritative total
	balanceOrder(&o)
	return o
}

// ListOrders scans orders updated at or after the cursor (sorted by id: stable while orders change). The first
// scan reads 30 days; orders closed before the connection's first scan are history and never imported (skipHistory).
func (p *shopifyProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	vars := map[string]any{"first": limit, "query": "updated_at:>='" + shopifyDate(sc.Since) + "'"}
	if sc.Page != "" {
		vars["after"] = sc.Page
	}
	var d struct {
		Orders struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []shopifyOrderNode `json:"nodes"`
		} `json:"orders"`
	}
	if err := p.gql(ctx, `query owletlyOrders($first: Int!, $after: String, $query: String!) {
	orders(first: $first, after: $after, query: $query, sortKey: ID) {
		pageInfo { hasNextPage endCursor }
		nodes { `+shopifyOrderFields+` }
	}
}`, vars, &d); err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{}
	for _, n := range d.Orders.Nodes {
		sc.see(n.UpdatedAt)
		p.completeLines(ctx, &n)
		o := n.order()
		if sc.skipHistory(o) {
			continue
		}
		out.Items = append(out.Items, o)
	}
	if d.Orders.PageInfo.HasNextPage && d.Orders.PageInfo.EndCursor != "" {
		out.HasMore, out.Next = true, sc.more(d.Orders.PageInfo.EndCursor)
	} else {
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// GetOrder pulls one order (webhooks are hints).
func (p *shopifyProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	var d struct {
		Order *shopifyOrderNode `json:"order"`
	}
	if err := p.gql(ctx, `query owletlyOrder($id: ID!) { order(id: $id) { `+shopifyOrderFields+` } }`,
		map[string]any{"id": shopifyGID("Order", externalOrderID)}, &d); err != nil {
		return ExternalOrder{}, err
	}
	if d.Order == nil {
		return ExternalOrder{}, ErrNotFound.WithMessage("the Shopify order does not exist")
	}
	p.completeLines(ctx, d.Order)
	return d.Order.order(), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment fulfils the open fulfillment orders of an order with tracking. A retry with the same tracking
// number returns the existing fulfillment.
func (p *shopifyProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	oid := shopifyGID("Order", in.ExternalOrderID)
	var d struct {
		Order *struct {
			Fulfillments      []shopifyFulfillmentNode `json:"fulfillments"`
			FulfillmentOrders struct {
				Nodes []struct {
					ID        string `json:"id"`
					Status    string `json:"status"`
					LineItems struct {
						Nodes []struct {
							ID                string `json:"id"`
							RemainingQuantity int64  `json:"remainingQuantity"`
							LineItem          struct {
								ID string `json:"id"`
							} `json:"lineItem"`
						} `json:"nodes"`
					} `json:"lineItems"`
				} `json:"nodes"`
			} `json:"fulfillmentOrders"`
		} `json:"order"`
	}
	if err := p.gql(ctx, `query owletlyFulfillmentOrders($id: ID!) { order(id: $id) {
	fulfillments(first: 20) { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }
	fulfillmentOrders(first: 10) { nodes { id status lineItems(first: 100) { nodes { id remainingQuantity lineItem { id } } } } }
} }`, map[string]any{"id": oid}, &d); err != nil {
		return Fulfillment{}, err
	}
	if d.Order == nil {
		return Fulfillment{}, ErrNotFound.WithMessage("the Shopify order does not exist")
	}
	track := strings.TrimSpace(in.TrackingNumber)
	for _, f := range d.Order.Fulfillments {
		ff := f.fulfillment(oid)
		if track != "" && ff.TrackingNumber == track && ff.Status != "cancelled" {
			return ff, nil
		}
	}
	want := map[string]bool{}
	for _, id := range in.LineIDs {
		want[shopifyGID("LineItem", id)] = true
	}
	var groups []map[string]any
	for _, fo := range d.Order.FulfillmentOrders.Nodes {
		if st := strings.ToUpper(fo.Status); st != "OPEN" && st != "IN_PROGRESS" {
			continue
		}
		var lines []map[string]any
		all := true
		for _, li := range fo.LineItems.Nodes {
			if li.RemainingQuantity <= 0 {
				continue
			}
			if len(want) > 0 && !want[li.LineItem.ID] {
				all = false
				continue
			}
			lines = append(lines, map[string]any{"id": li.ID, "quantity": li.RemainingQuantity})
		}
		if len(lines) == 0 {
			continue
		}
		g := map[string]any{"fulfillmentOrderId": fo.ID}
		if !all {
			g["fulfillmentOrderLineItems"] = lines
		}
		groups = append(groups, g)
	}
	if len(groups) == 0 {
		if n := len(d.Order.Fulfillments); n > 0 { // already fulfilled on Shopify
			return d.Order.Fulfillments[n-1].fulfillment(oid), nil
		}
		return Fulfillment{}, unprocessable("nothing_to_fulfil", "the Shopify order has nothing left to fulfil")
	}
	ful := map[string]any{"lineItemsByFulfillmentOrder": groups, "notifyCustomer": in.NotifyCustomer}
	if track != "" || in.Carrier != "" {
		ti := map[string]any{"company": strings.TrimSpace(in.Carrier), "number": track}
		if strings.HasPrefix(in.TrackingURL, "https://") {
			ti["url"] = in.TrackingURL
		}
		ful["trackingInfo"] = ti
	}
	var r struct {
		FulfillmentCreate struct {
			Fulfillment *shopifyFulfillmentNode `json:"fulfillment"`
			UserErrors  []shopifyUserError      `json:"userErrors"`
		} `json:"fulfillmentCreate"`
	}
	if err := p.gql(ctx, `mutation owletlyFulfil($fulfillment: FulfillmentInput!) {
	fulfillmentCreate(fulfillment: $fulfillment) {
		fulfillment { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }
		userErrors { field message }
	}
}`, map[string]any{"fulfillment": ful}, &r); err != nil {
		return Fulfillment{}, err
	}
	if err := shopifyUserErrors(r.FulfillmentCreate.UserErrors); err != nil {
		return Fulfillment{}, err
	}
	if r.FulfillmentCreate.Fulfillment == nil {
		return Fulfillment{}, unprocessable("shopify_bad_response", "Shopify did not return the fulfillment")
	}
	return r.FulfillmentCreate.Fulfillment.fulfillment(oid), nil
}

// --- payouts ----------------------------------------------------------------------------------------------------

type shopifyPayoutNode struct {
	ID              string         `json:"id"`
	IssuedAt        time.Time      `json:"issuedAt"`
	Status          string         `json:"status"`
	TransactionType string         `json:"transactionType"`
	Net             shopifyMoneyV2 `json:"net"`
	Summary         struct {
		AdjustmentsFee      shopifyMoneyV2 `json:"adjustmentsFee"`
		AdjustmentsGross    shopifyMoneyV2 `json:"adjustmentsGross"`
		ChargesFee          shopifyMoneyV2 `json:"chargesFee"`
		ChargesGross        shopifyMoneyV2 `json:"chargesGross"`
		RefundsFee          shopifyMoneyV2 `json:"refundsFee"`
		RefundsFeeGross     shopifyMoneyV2 `json:"refundsFeeGross"`
		ReservedFundsFee    shopifyMoneyV2 `json:"reservedFundsFee"`
		ReservedFundsGross  shopifyMoneyV2 `json:"reservedFundsGross"`
		RetriedPayoutsFee   shopifyMoneyV2 `json:"retriedPayoutsFee"`
		RetriedPayoutsGross shopifyMoneyV2 `json:"retriedPayoutsGross"`
	} `json:"summary"`
}

// payout maps a Shopify Payments payout: gross = charges, fees = every fee line, refunds = refunded gross, and the
// remainder (adjustments, reserves, retried payouts) is the signed adjustment so that net is exactly what reached
// the bank.
func (n shopifyPayoutNode) payout() Payout {
	cur := strings.ToUpper(n.Net.CurrencyCode)
	amt := func(m shopifyMoneyV2) int64 { return abs64(mustMinor(m.Amount, cur).Minor) }
	net := mustMinor(n.Net.Amount, cur).Minor
	if strings.EqualFold(n.TransactionType, "WITHDRAWAL") && net > 0 {
		net = -net
	}
	s := n.Summary
	gross := amt(s.ChargesGross)
	fees := amt(s.ChargesFee) + amt(s.RefundsFee) + amt(s.AdjustmentsFee) + amt(s.ReservedFundsFee) + amt(s.RetriedPayoutsFee)
	refunds := amt(s.RefundsFeeGross)
	adj := net - (gross - fees - refunds)
	issued := n.IssuedAt
	po := Payout{ExternalID: n.ID, Status: PayoutPaidOut, Currency: cur, Gross: money.New(gross, cur), Fees: money.New(fees, cur),
		Shipping: money.New(0, cur), Refunds: money.New(refunds, cur), Adjustments: money.New(adj, cur), Net: money.New(net, cur),
		PeriodEnd: &issued, PaidAt: &issued}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: po.Gross, Description: "Shopify Payments charges"},
		{Type: PayoutFee, Amount: po.Fees.Neg(), Description: "Shopify Payments fees"}}
	if refunds != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, Amount: po.Refunds.Neg(), Description: "refunds"})
	}
	if adj != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments, Description: "adjustments, reserves and retried payouts"})
	}
	return po
}

// ListPayouts lists Shopify Payments payouts that reached the bank (PAID). Scheduled / in-transit payouts are held
// back (the next scan starts at the oldest of them) so books only ever sees settled money; payouts issued before the
// connection are skipped (they settled sales owletly never imported). A shop without Shopify Payments (every
// Bangladeshi shop) returns an empty page.
func (p *shopifyProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	sc := openScan(q.Cursor, p.now(), 0) // payouts before the connection settled sales owletly never imported
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	since := sc.Since
	switch {
	case sc.Page != "" && !sc.QuerySince.IsZero():
		since = sc.QuerySince // the same query on every page of one scan
	case sc.Page == "" && !sc.Initial && !sc.ClosedBefore.IsZero():
		// every scan re-reads the recheck window (never before the connection): a payout that was PAID and later
		// FAILED at the bank comes back with its new status, and connect reverses its posting (2026-12-05 review)
		re := p.now().Add(-shopifyPayoutRecheck)
		if re.Before(sc.ClosedBefore) {
			re = sc.ClosedBefore
		}
		if re.Before(since) {
			since = re.UTC()
			sc.QuerySince = since
		}
	}
	vars := map[string]any{"first": limit, "query": "issued_at:>='" + since.Format("2006-01-02") + "'"}
	if sc.Page != "" {
		vars["after"] = sc.Page
	}
	var d struct {
		ShopifyPaymentsAccount *struct {
			Payouts struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []shopifyPayoutNode `json:"nodes"`
			} `json:"payouts"`
		} `json:"shopifyPaymentsAccount"`
	}
	if err := p.gql(ctx, `query owletlyPayouts($first: Int!, $after: String, $query: String) {
	shopifyPaymentsAccount {
		payouts(first: $first, after: $after, query: $query) {
			pageInfo { hasNextPage endCursor }
			nodes { id issuedAt status transactionType net { amount currencyCode }
				summary { adjustmentsFee { amount currencyCode } adjustmentsGross { amount currencyCode }
					chargesFee { amount currencyCode } chargesGross { amount currencyCode }
					refundsFee { amount currencyCode } refundsFeeGross { amount currencyCode }
					reservedFundsFee { amount currencyCode } reservedFundsGross { amount currencyCode }
					retriedPayoutsFee { amount currencyCode } retriedPayoutsGross { amount currencyCode } } }
		}
	}
}`, vars, &d); err != nil {
		return Page[Payout]{}, err
	}
	out := Page[Payout]{}
	if d.ShopifyPaymentsAccount == nil {
		out.Next = q.Cursor
		return out, nil
	}
	pg := d.ShopifyPaymentsAccount.Payouts
	for _, n := range pg.Nodes {
		if (sc.Initial && n.IssuedAt.Before(sc.Since)) || (!sc.ClosedBefore.IsZero() && n.IssuedAt.Before(sc.ClosedBefore)) {
			continue
		}
		switch strings.ToUpper(n.Status) {
		case "PAID":
			sc.see(n.IssuedAt)
			out.Items = append(out.Items, n.payout())
		case "SCHEDULED", "IN_TRANSIT":
			sc.hold(n.IssuedAt)
		default: // FAILED, CANCELED: never reached the bank (or bounced after PAID): connect posts nothing / reverses
			sc.see(n.IssuedAt)
			po := n.payout()
			po.Status = PayoutFailed
			out.Items = append(out.Items, po)
		}
	}
	if pg.PageInfo.HasNextPage && pg.PageInfo.EndCursor != "" {
		out.HasMore, out.Next = true, sc.more(pg.PageInfo.EndCursor)
	} else {
		sc.QuerySince = time.Time{}
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// shopifyPayoutRecheck is how far back every payout scan re-reads (a PAID payout can still fail at the bank).
const shopifyPayoutRecheck = 14 * 24 * time.Hour

// Revoke uninstalls owletly from the shop (appUninstall): the token dies and Shopify removes our webhooks.
func (p *shopifyProvider) Revoke(ctx context.Context) error {
	var d struct {
		AppUninstall struct {
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"appUninstall"`
	}
	if err := p.gql(ctx, `mutation owletlyUninstall { appUninstall { app { id } userErrors { field message } } }`, nil, &d); err != nil {
		if apperr.HasCode(err, ErrUnauthorized.Code) {
			return nil // already uninstalled
		}
		return err
	}
	return shopifyUserErrors(d.AppUninstall.UserErrors)
}

// --- webhook subscriptions (WebhookRegistrar) ------------------------------------------------------------------

// shopifyHookTopics are the shop-level subscriptions owletly registers through the API (the mandatory compliance
// topics can only be declared in the app configuration, shopify.app.toml, and stay there).
var shopifyHookTopics = []string{"ORDERS_CREATE", "ORDERS_UPDATED", "ORDERS_CANCELLED", "PRODUCTS_UPDATE", "PRODUCTS_DELETE",
	"INVENTORY_LEVELS_UPDATE", "APP_UNINSTALLED"}

// shopifyHooksPath identifies owletly's own subscriptions (their uri ends with it).
const shopifyHooksPath = "/hooks/connect/shopify"

// EnsureWebhooks implements WebhookRegistrar with webhookSubscriptions / webhookSubscriptionCreate /
// webhookSubscriptionDelete (GraphQL Admin API 2026-10, WebhookSubscriptionInput.uri): each topic of
// shopifyHookTopics delivers to the target; owletly's subscriptions with another uri (an old public origin) are
// deleted; subscriptions of other apps or URLs are never touched.
func (p *shopifyProvider) EnsureWebhooks(ctx context.Context, t WebhookTarget) (int, error) {
	target := strings.TrimSpace(t.HooksURL)
	if !strings.HasPrefix(target, "https://") {
		return 0, apperr.Unprocessable("callback_not_https", "Shopify delivers webhooks to an https URL only (connect setting callback_base_url)")
	}
	var list struct {
		WebhookSubscriptions struct {
			Nodes []struct {
				ID    string `json:"id"`
				Topic string `json:"topic"`
				URI   string `json:"uri"`
			} `json:"nodes"`
		} `json:"webhookSubscriptions"`
	}
	if err := p.gql(ctx, `query owletlyHooks { webhookSubscriptions(first: 100) { nodes { id topic uri } } }`, nil, &list); err != nil {
		return 0, err
	}
	changed := 0
	have := map[string]bool{}
	for _, n := range list.WebhookSubscriptions.Nodes {
		if !strings.HasSuffix(strings.TrimRight(n.URI, "/"), shopifyHooksPath) {
			continue // not owletly's
		}
		if n.URI == target {
			have[n.Topic] = true
			continue
		}
		var d struct {
			Del struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"webhookSubscriptionDelete"`
		}
		if err := p.gql(ctx, `mutation owletlyHookDelete($id: ID!) { webhookSubscriptionDelete(id: $id) { deletedWebhookSubscriptionId userErrors { field message } } }`,
			map[string]any{"id": n.ID}, &d); err != nil {
			return changed, err
		}
		if err := shopifyUserErrors(d.Del.UserErrors); err != nil {
			return changed, err
		}
		changed++
	}
	for _, topic := range shopifyHookTopics {
		if have[topic] {
			continue
		}
		var c struct {
			Create struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"webhookSubscriptionCreate"`
		}
		if err := p.gql(ctx, `mutation owletlyHookCreate($topic: WebhookSubscriptionTopic!, $sub: WebhookSubscriptionInput!) {
  webhookSubscriptionCreate(topic: $topic, webhookSubscription: $sub) { webhookSubscription { id topic uri } userErrors { field message } } }`,
			map[string]any{"topic": topic, "sub": map[string]any{"uri": target}}, &c); err != nil {
			return changed, err
		}
		if err := shopifyUserErrors(c.Create.UserErrors); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// --- webhooks ---------------------------------------------------------------------------------------------------

type shopifyWebhooks struct{}

// DecodePrivacy implements PrivacyDecoder for the mandatory compliance webhooks (privacy-law-compliance docs):
// customers/redact {shop_id, shop_domain, customer {id, email, phone}, orders_to_redact}, customers/data_request
// {…, orders_requested, data_request {id}}, shop/redact {shop_id, shop_domain}. Only ids are kept (orders as GIDs,
// the customer as a GID); the email and phone in the payload are never returned.
func (shopifyWebhooks) DecodePrivacy(topic string, body []byte) (PrivacyRequest, error) {
	var b struct {
		Customer *struct {
			ID json.Number `json:"id"`
		} `json:"customer"`
		OrdersToRedact  []json.Number `json:"orders_to_redact"`
		OrdersRequested []json.Number `json:"orders_requested"`
		DataRequest     *struct {
			ID json.Number `json:"id"`
		} `json:"data_request"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return PrivacyRequest{}, apperr.BadRequest("invalid_body", "the Shopify compliance webhook body is not JSON")
	}
	out := PrivacyRequest{Topic: topic}
	if b.Customer != nil && b.Customer.ID != "" {
		out.CustomerExternalID = shopifyGID("Customer", b.Customer.ID.String())
	}
	if b.DataRequest != nil {
		out.RequestID = b.DataRequest.ID.String()
	}
	for _, id := range append(b.OrdersToRedact, b.OrdersRequested...) {
		if g := shopifyGID("Order", id.String()); g != "" {
			out.ExternalOrderIDs = append(out.ExternalOrderIDs, g)
		}
	}
	return out, nil
}

var shopifyTopics = map[string]string{
	"orders/create":           TopicOrderCreated,
	"orders/updated":          TopicOrderUpdated,
	"orders/paid":             TopicOrderUpdated,
	"orders/fulfilled":        TopicOrderUpdated,
	"orders/edited":           TopicOrderUpdated,
	"orders/cancelled":        TopicOrderCancelled,
	"products/create":         TopicListingUpdated,
	"products/update":         TopicListingUpdated,
	"products/delete":         TopicListingDeleted,
	"inventory_levels/update": TopicInventoryUpdated,
	"app/uninstalled":         TopicAppUninstalled,
	"customers/data_request":  TopicCustomerDataRequest,
	"customers/redact":        TopicCustomerRedact,
	"shop/redact":             TopicShopRedact,
}

// VerifyWebhook checks X-Shopify-Hmac-Sha256 (base64 HMAC-SHA256 of the raw body with the app client secret; the
// connect module passes every app secret that may have signed it) BEFORE parsing, then the trigger time against the
// retry horizon, and normalises the event. The account is the shop domain.
func (shopifyWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	if !VerifyHMACBase64(req.Body, req.Header.Get("X-Shopify-Hmac-Sha256"), req.Secrets...) {
		return WebhookEvent{}, ErrInvalidSignature
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	occurred := now
	if ts := strings.TrimSpace(req.Header.Get("X-Shopify-Triggered-At")); ts != "" {
		at, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return WebhookEvent{}, ErrInvalidSignature
		}
		if !WithinWindow(at, now, max(req.Tolerance, shopifyWebhookHorizon)) {
			return WebhookEvent{}, ErrSignatureExpired
		}
		occurred = at.UTC()
	}
	shop, err := shopifyShop(req.Header.Get("X-Shopify-Shop-Domain"))
	if err != nil {
		return WebhookEvent{}, ErrInvalidSignature
	}
	raw := strings.TrimSpace(req.Header.Get("X-Shopify-Topic"))
	topic, ok := shopifyTopics[raw]
	if !ok {
		topic = "unhandled." + truncate(raw, 60)
	}
	var b struct {
		ID              json.Number `json:"id"`
		AdminGraphqlAPI string      `json:"admin_graphql_api_id"`
		InventoryItemID json.Number `json:"inventory_item_id"`
		ShopDomain      string      `json:"shop_domain"`
		Customer        *struct {
			ID json.Number `json:"id"`
		} `json:"customer"`
	}
	dec := json.NewDecoder(bytes.NewReader(req.Body))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Shopify webhook body is not JSON")
	}
	if b.ShopDomain != "" && !strings.EqualFold(b.ShopDomain, shop) { // compliance payloads name the shop too
		return WebhookEvent{}, ErrInvalidSignature
	}
	obj := ""
	switch topic {
	case TopicOrderCreated, TopicOrderUpdated, TopicOrderCancelled:
		obj = orDefault(b.AdminGraphqlAPI, shopifyGID("Order", b.ID.String()))
	case TopicListingUpdated, TopicListingDeleted:
		obj = orDefault(b.AdminGraphqlAPI, shopifyGID("Product", b.ID.String()))
	case TopicInventoryUpdated:
		obj = shopifyGID("InventoryItem", b.InventoryItemID.String())
	case TopicCustomerRedact, TopicCustomerDataRequest:
		if b.Customer != nil {
			obj = shopifyGID("Customer", b.Customer.ID.String())
		}
	}
	id := strings.TrimSpace(req.Header.Get("X-Shopify-Webhook-Id"))
	if id == "" {
		id = strings.TrimSpace(req.Header.Get("X-Shopify-Event-Id"))
	}
	if id == "" {
		sum := sha256.Sum256(req.Body)
		id = "sha256:" + hex.EncodeToString(sum[:16])
	}
	return WebhookEvent{ID: truncate(id, 200), Platform: PlatformShopify, Topic: topic, AccountID: shop, ObjectID: obj,
		OccurredAt: occurred, Verified: true}, nil
}
