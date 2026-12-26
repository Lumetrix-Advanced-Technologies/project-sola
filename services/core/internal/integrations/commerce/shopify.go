package commerce

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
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
	shop, err := shopifyShop(cmp.Or(cfg.ShopDomain, cmp.Or(cfg.Grant.ShopDomain, cfg.Grant.AccountID)))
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
	return mustMinor(m.ShopMoney.Amount, cmp.Or(m.ShopMoney.CurrencyCode, cur))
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
	return AccountInfo{ExternalID: p.shop, Name: d.Shop.Name, Domain: cmp.Or(d.Shop.MyshopifyDomain, p.shop),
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
