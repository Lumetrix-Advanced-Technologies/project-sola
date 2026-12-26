// Package commerce is the commerce integration kind (ADR-0025 §1, D-740): the stores, marketplaces and catalogs a
// small business sells on (Shopify, WooCommerce, Daraz, Amazon, Whop, Meta catalog, Google Merchant, AliExpress
// sourcing, ...). Owned by module connect. Consumers must not edit; request changes from the owner.
//
// # The adapter contract (read this before adding a platform)
//
// A platform is added as ONE new file in this package (e.g. shopify.go) plus its contract tests
// (shopify_test.go). The file registers itself from init():
//
//	func init() {
//		commerce.Register(commerce.PlatformShopify, commerce.Adapter{
//			Provider:   newShopify,         // Factory: one Provider per connection (its Grant / credentials)
//			Authorizer: newShopifyAuth,     // AuthFactory: consent URL, code exchange, refresh (nil = API keys only)
//			Verifier:   shopifyWebhooks{},  // WebhookVerifier (nil = the platform has no webhooks: poll only)
//		})
//	}
//
// Rules every adapter follows:
//
//   - Official APIs only (ADR-0013 extended by D-743): no scraping, no automated seller-centre sessions.
//   - Pin the API version (Profile.APIVersion); the ops panel shows it.
//   - Implement only the capabilities the platform's Profile declares; embed Unsupported for the rest (every
//     method returns ErrUnsupported). Callers check Capabilities() first and never branch on the platform name.
//   - Normalise into this package's types (types.go). Money is money.Amount (integer minor units, never floats);
//     statuses use the Order*/Payment* constants; quantities are whole units (int64).
//   - Errors: ErrUnauthorized when the token is invalid or revoked (the owner must reconnect), ErrNotFound for an
//     unknown external object, *RateLimitError (with RetryAfter from Retry-After or the cost bucket) when throttled,
//     ikit.Unavailable(...) for timeouts and 5xx (retried with backoff), apperr 4xx for everything the merchant
//     must fix. Never put tokens, secrets or buyer PII in error messages or logs.
//   - Webhooks: VerifyWebhook checks the signature on the RAW body in constant time (hmac.Equal) BEFORE parsing,
//     and a timestamp window where the platform signs one. A webhook is a hint: connect pulls the object again
//     (GetOrder, ...) before acting on it.
//   - Merchant-supplied URLs (a WooCommerce shop URL) go through ValidateMerchantURL and the requests through
//     SafeHTTPClient (https only; no private, loopback or link-local addresses).
//   - Contract tests use httptest servers that replay request/response shapes taken from the platform's official
//     documentation (cite the page and the date accessed). No test ever calls a real endpoint.
//
// In simulator mode (OWLETLY_INTEGRATIONS_MODE=simulator, the default) every platform resolves to the Simulator
// (simulator.go), which plays the platform's Profile with deterministic data; live adapters are never constructed.
//
// This file is the stable surface other engineers build against: extend it additively only.
package commerce

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Platform is one of the constants below.
type Platform = string

// Platforms in this build (ADR-0025 §3). Platform names are stable ids (URLs, flags connect.<platform>.enabled).
const (
	PlatformShopify        Platform = "shopify"
	PlatformWooCommerce    Platform = "woocommerce"
	PlatformDaraz          Platform = "daraz"
	PlatformAmazon         Platform = "amazon"
	PlatformWhop           Platform = "whop"
	PlatformMetaCatalog    Platform = "meta_catalog"
	PlatformGoogleMerchant Platform = "google_merchant"
	PlatformAliExpress     Platform = "aliexpress"
)

// Capability is one thing a platform can do through its official API.
type Capability string

// Capabilities (ADR-0025 §1).
const (
	CapCatalogRead      Capability = "catalog.read"      // list listings (products, variants, images, price)
	CapCatalogWrite     Capability = "catalog.write"     // create/update listings, pause/activate them
	CapInventoryRead    Capability = "inventory.read"    // read channel-held stock (e.g. Amazon FBA)
	CapInventoryWrite   Capability = "inventory.write"   // set available quantity per external variant/location
	CapOrdersRead       Capability = "orders.read"       // list orders since a cursor, get one
	CapFulfillmentWrite Capability = "fulfillment.write" // mark shipped with tracking
	CapPayoutsRead      Capability = "payouts.read"      // payouts / settlements with fee lines
	CapCustomersRead    Capability = "customers.read"    // buyer details on orders (PII: minimised by connect)
	CapMessages         Capability = "messages"          // buyer messaging (Meta channels live in closer)
	CapSourcing         Capability = "sourcing"          // supplier offers: search, import, place order, tracking
)

// AllCapabilities lists every capability in display order.
var AllCapabilities = []Capability{CapCatalogRead, CapCatalogWrite, CapInventoryRead, CapInventoryWrite, CapOrdersRead,
	CapFulfillmentWrite, CapPayoutsRead, CapCustomersRead, CapMessages, CapSourcing}

// Capabilities is a set of capabilities.
type Capabilities []Capability

// Has reports whether c is in the set.
func (cs Capabilities) Has(c Capability) bool { return slices.Contains(cs, c) }

// Strings returns the capabilities as strings.
func (cs Capabilities) Strings() []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return out
}

// AuthKind is one of the constants below.
type AuthKind = string

// Auth kinds (Profile.Auth).
const (
	AuthOAuth2     AuthKind = "oauth2"      // authorization code (Shopify offline token, Login with Amazon, Daraz, Google, Meta)
	AuthOAuth2PKCE AuthKind = "oauth2_pkce" // OAuth 2.1 authorization code + PKCE S256 (Whop)
	AuthKeyGrant   AuthKind = "key_grant"   // the platform POSTs API keys to our callback after consent (WooCommerce /wc-auth/v1/authorize)
	AuthAPIKey     AuthKind = "api_key"     // keys the owner pastes (developer fallback)
)

// Profile describes a platform: what it can do and how it connects. The simulator plays exactly this profile.
type Profile struct {
	Platform     Platform     `json:"platform"`
	Name         string       `json:"name"`
	Kind         string       `json:"kind" ts:"PlatformKind"` // store | marketplace | catalog | digital | sourcing
	Auth         AuthKind     `json:"auth"`
	Capabilities Capabilities `json:"capabilities"`
	Scopes       []string     `json:"scopes,omitempty"`
	APIVersion   string       `json:"api_version"`
	// NeedsShopDomain: the owner names the shop first (Shopify *.myshopify.com, WooCommerce https URL).
	NeedsShopDomain bool     `json:"needs_shop_domain"`
	Regions         []string `json:"regions,omitempty"` // ISO countries the platform serves sellers in (empty = global)
	// Collects: the channel collects the buyer's money (owletly only records it as platform_collected, D-587).
	Collects bool `json:"collects_payment"`
	// ChannelFulfils: the channel can ship orders itself (Amazon FBA, Daraz delivery).
	ChannelFulfils bool   `json:"channel_fulfils"`
	Docs           string `json:"docs"`      // official API documentation
	LiveGate       string `json:"live_gate"` // what must be cleared before live mode (ADR-0025 §3, F-1..F-6)
	RateLimit      string `json:"rate_limit"`
	// LandingLink: the channel sends buyers to the shop's own page (Meta catalog offsite checkout, Google Merchant
	// Center's product link): connect fills ListingInput.CheckoutURL with the product's owletly checkout link.
	LandingLink bool `json:"landing_link,omitempty"`
	// APIKeyPaste: a single business may connect by pasting an account API key (POST /v1/connect/connections/api-key)
	// instead of the consent flow (Whop Account API keys).
	APIKeyPaste bool `json:"api_key_paste,omitempty"`
	// FeesAtPayment: the channel keeps its fee from each payment before the money reaches the merchant's balance
	// (Whop): ExternalOrder.ChannelFee is set and payouts do not report those fees again.
	FeesAtPayment bool `json:"fees_at_payment,omitempty"`
	// Settings are the per-connection platform settings the owner (or operator) may set (validated by connect and
	// passed to the adapter as Config.Settings at the callback and on every call).
	Settings []SettingSpec `json:"settings,omitempty"`
	// PIIRetentionDays: the platform's policy limits how long buyer data may be kept after an order closes (Amazon's
	// SP-API Data Protection Policy: 30 days after delivery or cancellation). connect removes it on time (its
	// retention sweep) and passes the limit as Config.PIIRetentionDays; 0 = no platform limit.
	PIIRetentionDays int `json:"pii_retention_days,omitempty" ts:"-"`
	// Simulator economics (fees the simulator charges in payouts; basis points / minor units).
	SimFeeBps           int64 `json:"-"`
	SimShippingFeeMinor int64 `json:"-"`
}

// SettingSpec declares one per-connection platform setting (Profile.Settings). Values are strings; List values
// are comma-separated.
type SettingSpec struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`    // allowed values (List: each item)
	Pattern     string   `json:"pattern,omitempty"` // regexp each value (List: each item) must match
	List        bool     `json:"list,omitempty"`    // comma-separated list
	// Region: the value is also passed as Config.Region (the marketplace country / region the adapter routes to).
	Region bool `json:"region,omitempty"`
}

// Validate checks a value against the spec ("" is always valid: unset).
func (s SettingSpec) Validate(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if len(v) > 500 {
		return fmt.Errorf("%s: at most 500 characters", s.Key)
	}
	items := []string{v}
	if s.List {
		items = strings.Split(v, ",")
		if len(items) > 20 {
			return fmt.Errorf("%s: at most 20 values", s.Key)
		}
	}
	for _, it := range items {
		it = strings.TrimSpace(it)
		if len(s.Enum) > 0 && !slices.Contains(s.Enum, it) {
			return fmt.Errorf("%s: %q is not one of %s", s.Key, it, strings.Join(s.Enum, ", "))
		}
		if s.Pattern != "" && !regexp.MustCompile(s.Pattern).MatchString(it) {
			return fmt.Errorf("%s: %q is not valid", s.Key, it)
		}
	}
	return nil
}

// SettingSpecOf returns the profile's spec for key.
func (p Profile) SettingSpecOf(key string) (SettingSpec, bool) {
	for _, s := range p.Settings {
		if s.Key == key {
			return s, true
		}
	}
	return SettingSpec{}, false
}

var countryPattern = `^[A-Z]{2}$`

// Has reports whether the profile declares c.
func (p Profile) Has(c Capability) bool { return p.Capabilities.Has(c) }

var profiles = map[string]Profile{
	PlatformShopify: {Platform: PlatformShopify, Name: "Shopify", Kind: "store", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryWrite, CapOrdersRead, CapFulfillmentWrite, CapPayoutsRead, CapCustomersRead},
		Scopes:       []string{"read_products", "write_products", "read_inventory", "write_inventory", "read_locations", "read_orders", "write_fulfillments", "read_merchant_managed_fulfillment_orders", "write_merchant_managed_fulfillment_orders", "read_shopify_payments_payouts", "read_customers"},
		APIVersion:   "2026-10", NeedsShopDomain: true, Collects: true,
		Docs:      "https://shopify.dev/docs/api/admin-graphql",
		LiveGate:  "Partner account, app review, App Store billing model (F-1), protected-customer-data request; mandatory compliance webhooks",
		RateLimit: "GraphQL cost-based bucket (restore rate per second); Retry-After on 429",
		SimFeeBps: 290, SimShippingFeeMinor: 0},
	PlatformWooCommerce: {Platform: PlatformWooCommerce, Name: "WooCommerce", Kind: "store", Auth: AuthKeyGrant,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryWrite, CapOrdersRead, CapFulfillmentWrite, CapCustomersRead},
		Scopes:       []string{"read_write"}, APIVersion: "wc/v3", NeedsShopDomain: true,
		Docs:      "https://woocommerce.github.io/woocommerce-rest-api-docs/",
		LiveGate:  "none (the shop must be served over HTTPS)",
		RateLimit: "set by the shop's host; Retry-After honoured"},
	PlatformDaraz: {Platform: PlatformDaraz, Name: "Daraz", Kind: "marketplace", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryWrite, CapOrdersRead, CapFulfillmentWrite, CapPayoutsRead},
		APIVersion:   "open-platform-2024", Regions: []string{"BD", "PK", "LK", "NP"}, Collects: true, ChannelFulfils: true,
		Settings: []SettingSpec{{Key: "country", Label: "Daraz country", Enum: []string{"BD", "PK", "LK", "NP"}, Region: true,
			Description: "The Daraz venture the seller account belongs to (default BD)."}},
		Docs:      "https://open.daraz.com/apps/doc/doc",
		LiveGate:  "Daraz Open Platform ISV app approval (F-4)",
		RateLimit: "per-app QPS limits; error code ApiCallLimit",
		SimFeeBps: 1000, SimShippingFeeMinor: 6000},
	PlatformAmazon: {Platform: PlatformAmazon, Name: "Amazon", Kind: "marketplace", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryRead, CapInventoryWrite, CapOrdersRead, CapFulfillmentWrite, CapPayoutsRead, CapCustomersRead},
		APIVersion:   "sp-api-2026", Collects: true, ChannelFulfils: true,
		Settings: []SettingSpec{
			{Key: "region", Label: "Selling region", Enum: []string{"na", "eu", "fe"}, Region: true,
				Description: "SP-API region of the seller account (na, eu or fe); discovered at connect when unset."},
			{Key: "marketplace_ids", Label: "Marketplaces", List: true, Pattern: `^[A-Z0-9]{10,14}$`,
				Description: "Amazon marketplace ids to sell in (comma-separated, e.g. ATVPDKIKX0DER); the first is the primary marketplace. Unset = every marketplace the seller participates in."},
		},
		Docs:             "https://developer-docs.amazon.com/sp-api/",
		LiveGate:         "Solution Provider Portal registration; buyer PII only with a granted restricted role and the data-protection review (F-3)",
		RateLimit:        "token bucket per operation (x-amzn-RateLimit-Limit); 429 with backoff",
		PIIRetentionDays: AmazonPIIRetentionDays, SimFeeBps: 1500, SimShippingFeeMinor: 0},
	PlatformWhop: {Platform: PlatformWhop, Name: "Whop", Kind: "digital", Auth: AuthOAuth2PKCE,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapOrdersRead, CapPayoutsRead, CapCustomersRead},
		Scopes: []string{"openid", "company:basic:read", "access_pass:basic:read", "access_pass:create", "access_pass:update", "plan:basic:read",
			"plan:create", "plan:update", "payment:basic:read", "member:basic:read", "member:email:read", "payout:withdrawal:read"},
		APIVersion: "2026-12-04-1", Collects: true, APIKeyPaste: true, FeesAtPayment: true,
		Docs:      "https://docs.whop.com/api-reference",
		LiveGate:  "Whop app approval if listed (F-6)",
		RateLimit: "per-key limits; Retry-After on 429",
		SimFeeBps: 300},
	PlatformMetaCatalog: {Platform: PlatformMetaCatalog, Name: "Meta catalog (Facebook & Instagram Shops)", Kind: "catalog", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryWrite},
		Scopes:       []string{"catalog_management", "business_management"},
		APIVersion:   metaapi.Pinned, LandingLink: true,
		Docs:      "https://developers.facebook.com/docs/marketing-api/catalog",
		LiveGate:  "App Review (Advanced Access), Business Verification, Tech Provider (F-2); checkout is offsite (the shop's Owletly checkout link)",
		RateLimit: "Business Use Case rate limits (X-Business-Use-Case-Usage)"},
	PlatformGoogleMerchant: {Platform: PlatformGoogleMerchant, Name: "Google Merchant Center", Kind: "catalog", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapCatalogRead, CapCatalogWrite, CapInventoryWrite},
		Scopes:       []string{"https://www.googleapis.com/auth/content"},
		APIVersion:   "merchantapi-v1", Docs: "https://developers.google.com/merchant/api", LandingLink: true,
		Settings: []SettingSpec{
			{Key: "feed_label", Label: "Feed label", Pattern: `^[A-Z0-9_-]{1,20}$`, Description: "Merchant Center feed label (default: the target country)."},
			{Key: "content_language", Label: "Content language", Pattern: `^[a-z]{2}$`, Description: "Two-letter language of titles and descriptions (default en)."},
			{Key: "country", Label: "Target country", Pattern: countryPattern, Region: true, Description: "Country the products are sold in (default: the workspace country)."},
		},
		LiveGate:  "Google OAuth app verification (F-5)",
		RateLimit: "per-project quotas; 429 RESOURCE_EXHAUSTED"},
	PlatformAliExpress: {Platform: PlatformAliExpress, Name: "AliExpress (dropshipping)", Kind: "sourcing", Auth: AuthOAuth2,
		Capabilities: Capabilities{CapSourcing},
		APIVersion:   "aliexpress-ds-2026", Docs: "https://openservice.aliexpress.com/doc/api.htm",
		Settings: []SettingSpec{
			{Key: "ship_to", Label: "Ship-to country", Pattern: countryPattern, Region: true, Description: "Country supplier offers are priced and shipped to (default BD)."},
			{Key: "currency", Label: "Offer currency", Pattern: `^[A-Z]{3}$`, Description: "Currency offers are quoted in (default USD)."},
		},
		LiveGate:  "AliExpress Open Platform app approval",
		RateLimit: "per-app QPS limits"},
}

// Profiles lists every platform profile (sorted by platform).
func Profiles() []Profile {
	out := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Platform < out[j].Platform })
	return out
}

// ProfileOf returns a platform's profile.
func ProfileOf(platform string) (Profile, bool) { p, ok := profiles[platform]; return p, ok }

// PlatformNames lists every platform id (sorted).
func PlatformNames() []string {
	out := make([]string, 0, len(profiles))
	for k := range profiles {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- errors -----------------------------------------------------------------------------------------------------

var (
	// ErrUnsupported: the platform (or this adapter) does not offer the operation. Check Capabilities first.
	ErrUnsupported = apperr.Unprocessable("capability_not_supported", "this channel does not support the operation")
	// ErrUnauthorized: the token is invalid, expired beyond refresh, or revoked. The owner must reconnect.
	ErrUnauthorized = apperr.Unprocessable("channel_unauthorized", "the channel rejected the connection's credentials; reconnect it")
	// ErrNotFound: the external object does not exist (or is not visible to this connection).
	ErrNotFound = apperr.NotFound("channel object", nil)
	// ErrInvalidSignature: a webhook signature is missing, malformed or wrong.
	ErrInvalidSignature = apperr.Unauthorized("invalid webhook signature")
	// ErrSignatureExpired: a valid signature outside the replay window.
	ErrSignatureExpired = apperr.Unauthorized("webhook signature outside the replay window")
)

// IsRetryable reports whether err is a transient provider failure (outage, timeout, throttling).
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := RetryAfterOf(err); ok {
		return true
	}
	return isUnavailable(err)
}

// --- the provider -----------------------------------------------------------------------------------------------

// Provider is one connection's view of a platform (built per connection from its Grant). Methods outside the
// declared Capabilities return ErrUnsupported (embed Unsupported).
type Provider interface {
	Platform() string
	Capabilities() Capabilities
	// Account describes the connected shop / seller account.
	Account(ctx context.Context) (AccountInfo, error)

	// catalog.read / catalog.write
	ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error)
	UpsertListing(ctx context.Context, in ListingInput) (Listing, error)
	// SetListingStatus pauses (ListingPaused) or re-activates (ListingActive) a listing on the channel.
	SetListingStatus(ctx context.Context, externalListingID, status string) error

	// inventory.write / inventory.read
	SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error)
	GetInventory(ctx context.Context, externalVariantIDs []string) ([]InventoryLevel, error)

	// orders.read (customers.read decides whether buyer details are filled)
	ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error)
	GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error)

	// fulfillment.write
	CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error)

	// payouts.read
	ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error)

	// sourcing
	SearchOffers(ctx context.Context, q OfferQuery) (Page[SourcingOffer], error)
	GetOffer(ctx context.Context, externalOfferID string) (SourcingOffer, error)
	PlaceSourcingOrder(ctx context.Context, in SourcingOrderInput) (SourcingOrder, error)
	GetSourcingOrder(ctx context.Context, externalOrderID string) (SourcingOrder, error)

	// Revoke invalidates the connection's token at the platform where the API allows (ErrUnsupported otherwise).
	Revoke(ctx context.Context) error
}

// Unsupported implements every Provider method with ErrUnsupported; adapters embed it and override what their
// platform supports.
type Unsupported struct{}

func (Unsupported) ListListings(context.Context, ListingQuery) (Page[Listing], error) {
	return Page[Listing]{}, ErrUnsupported
}
func (Unsupported) UpsertListing(context.Context, ListingInput) (Listing, error) {
	return Listing{}, ErrUnsupported
}
func (Unsupported) SetListingStatus(context.Context, string, string) error { return ErrUnsupported }
func (Unsupported) SetInventory(context.Context, []InventoryUpdate) ([]InventoryResult, error) {
	return nil, ErrUnsupported
}
func (Unsupported) GetInventory(context.Context, []string) ([]InventoryLevel, error) {
	return nil, ErrUnsupported
}
func (Unsupported) ListOrders(context.Context, OrderQuery) (Page[ExternalOrder], error) {
	return Page[ExternalOrder]{}, ErrUnsupported
}
func (Unsupported) GetOrder(context.Context, string) (ExternalOrder, error) {
	return ExternalOrder{}, ErrUnsupported
}
func (Unsupported) CreateFulfillment(context.Context, FulfillmentInput) (Fulfillment, error) {
	return Fulfillment{}, ErrUnsupported
}
func (Unsupported) ListPayouts(context.Context, PayoutQuery) (Page[Payout], error) {
	return Page[Payout]{}, ErrUnsupported
}
func (Unsupported) SearchOffers(context.Context, OfferQuery) (Page[SourcingOffer], error) {
	return Page[SourcingOffer]{}, ErrUnsupported
}
func (Unsupported) GetOffer(context.Context, string) (SourcingOffer, error) {
	return SourcingOffer{}, ErrUnsupported
}
func (Unsupported) PlaceSourcingOrder(context.Context, SourcingOrderInput) (SourcingOrder, error) {
	return SourcingOrder{}, ErrUnsupported
}
func (Unsupported) GetSourcingOrder(context.Context, string) (SourcingOrder, error) {
	return SourcingOrder{}, ErrUnsupported
}
func (Unsupported) Revoke(context.Context) error { return ErrUnsupported }

// --- authorization ----------------------------------------------------------------------------------------------

// AuthRequest builds a consent URL. State is the CSRF token connect stores (hashed) and checks on the callback;
// CodeChallenge is the PKCE S256 challenge (OAuth 2.1 platforms; "" otherwise).
type AuthRequest struct {
	State         string
	RedirectURI   string // <callback base>/public/v1/connect/oauth/callback
	Scopes        []string
	CodeChallenge string
	ShopDomain    string // Shopify shop / WooCommerce URL (Profile.NeedsShopDomain)
	Region        string // marketplace country (Daraz BD/PK/LK/NP)
	UserRef       string // opaque reference echoed by key-grant platforms (WooCommerce user_id)
	Currency      string // the workspace currency (the simulator creates the simulated account in it)
	// Account is set on a reconnect: the platform account the connection already holds. Live platforms log the
	// owner in again (connect checks the account at the callback); the simulator's TEST page offers that account.
	Account string
}

// Callback is what the platform sent back to the callback route.
type Callback struct {
	Code         string
	State        string
	ShopDomain   string
	Verifier     string // PKCE verifier stored (sealed) with the state
	RedirectURI  string
	Query        url.Values // the full query (e.g. Shopify's hmac over the query is verified by the adapter)
	Body         []byte     // key-grant platforms POST the keys (WooCommerce)
	ReceivedAt   time.Time
	CallbackKind string // "redirect" | "key_post"
}

// Grant is a connection's credentials. connect seals AccessToken, RefreshToken and Extra (vault) and never
// returns, logs or publishes them.
type Grant struct {
	AccessToken  string            `json:"-"`
	RefreshToken string            `json:"-"`
	ExpiresAt    *time.Time        `json:"expires_at,omitempty"`
	Scopes       []string          `json:"scopes,omitempty"`
	AccountID    string            `json:"account_id"`
	AccountName  string            `json:"account_name,omitempty"`
	ShopDomain   string            `json:"shop_domain,omitempty"`
	Extra        map[string]string `json:"-"` // platform-specific secrets (WooCommerce consumer_secret, seller id, ...)
	// UserID is the platform user who granted access when the platform says (Meta catalog: the app-scoped Facebook
	// user id). connect never stores it: it keeps closer's HMAC of it to match that person's data deletion requests.
	UserID string `json:"-"`
}

// Authorizer runs a platform's connect flow.
type Authorizer interface {
	AuthorizeURL(req AuthRequest) (string, error)
	Exchange(ctx context.Context, cb Callback) (Grant, error)
	// Refresh renews an expiring access token (ErrUnsupported when tokens do not expire).
	Refresh(ctx context.Context, g Grant) (Grant, error)
}

// --- webhooks ---------------------------------------------------------------------------------------------------

// WebhookRequest is a received webhook. Secrets are every secret that may have signed it (rotation);
// Tolerance bounds the replay window for timestamped schemes (≤ 0 = DefaultTolerance).
type WebhookRequest struct {
	Body      []byte
	Header    http.Header
	Query     url.Values
	Secrets   []string
	Now       time.Time
	Tolerance time.Duration
	// ClientID is owletly's app client id at the platform (AppCredentials.ClientID): some platforms sign it with
	// the body (Daraz: HMAC(app_secret, app_key + body)). Not a secret.
	ClientID string
}

// WebhookVerifier checks a webhook on the raw body (constant time) BEFORE parsing and returns the normalised event.
type WebhookVerifier interface {
	VerifyWebhook(req WebhookRequest) (WebhookEvent, error)
}

// WebhookTarget is where a platform must deliver owletly's webhooks for one connection.
type WebhookTarget struct {
	// HooksURL is <callback_base_url>/hooks/connect/<platform> (adapters add their own routing query, e.g.
	// WooCommerce ?account=).
	HooksURL string
}

// WebhookRegistrar is an optional Provider extension: platforms whose webhooks are registered per shop through the
// API (WooCommerce, Shopify shop-level subscriptions). connect calls EnsureWebhooks after a connection is created and
// again whenever the public callback origin changes. It must be idempotent: create what is missing for target,
// remove owletly's own subscriptions that point anywhere else, leave everything else alone. It returns how many
// subscriptions it created or removed.
type WebhookRegistrar interface {
	EnsureWebhooks(ctx context.Context, target WebhookTarget) (int, error)
}

// Location is one of the merchant's stock locations on the channel (Shopify locations): connect's connection setting
// location_map maps each to the owletly warehouse whose stock it shows (added 2026-12-05).
type Location struct {
	ExternalID           string `json:"external_id"` // the id inventory pushes use (Shopify: the Location GID)
	Name                 string `json:"name"`
	Active               bool   `json:"active"`
	Primary              bool   `json:"primary"`                // the shop's default location (pushes without a map go here)
	FulfillsOnlineOrders bool   `json:"fulfills_online_orders"` // the channel routes online orders to it
	City                 string `json:"city,omitempty"`
	Country              string `json:"country,omitempty"` // ISO 3166-1 alpha-2
}

// LocationLister is implemented by providers whose platform keeps stock per location (Shopify; the simulator plays
// it for every platform with inventory). Locations are listed newest-first by the platform's own order, at most 250.
type LocationLister interface {
	ListLocations(ctx context.Context) ([]Location, error)
}

// PrivacyRequest is a data-subject or shop-level privacy request a platform sent (Shopify mandatory compliance
// webhooks). It carries ids only: connect looks the data up itself and never stores the customer's contact details.
type PrivacyRequest struct {
	Topic              string   `json:"topic"`                          // TopicCustomerRedact | TopicShopRedact | TopicCustomerDataRequest
	RequestID          string   `json:"request_id,omitempty"`           // the platform's data request id
	CustomerExternalID string   `json:"customer_external_id,omitempty"` // the platform's customer id
	ExternalOrderIDs   []string `json:"external_order_ids,omitempty"`   // ids as ExternalOrder.ExternalID carries them
}

// PrivacyDecoder is an optional WebhookVerifier extension: it decodes the privacy request of a verified privacy
// webhook body (called by connect after VerifyWebhook accepted the same body).
type PrivacyDecoder interface {
	DecodePrivacy(topic string, body []byte) (PrivacyRequest, error)
}

// --- history policy ---------------------------------------------------------------------------------------------

// HistoryWindow is how far back a new connection imports orders (ADR-0025 §2, D-779): open orders placed in the
// last 30 days before the connection; never orders already closed before it (that history moved stock and money
// outside owletly). connect applies ImportableHistory to every platform, the simulator included.
const HistoryWindow = 30 * 24 * time.Hour

// Closed reports whether a normalised order status is closed (shipped or later, cancelled, returned, refunded).
func Closed(status string) bool {
	switch status {
	case OrderShipped, OrderDelivered, OrderCancelled, OrderReturned, OrderRefunded:
		return true
	}
	return false
}

// ImportableHistory decides whether an order owletly has not seen yet may be imported for a connection made at
// connectedAt: orders placed after the connection always; earlier ones only when placed within HistoryWindow and
// not closed. It returns the reason when not ("history_closed" | "history_too_old").
func ImportableHistory(o ExternalOrder, connectedAt time.Time) (bool, string) {
	if connectedAt.IsZero() || o.PlacedAt.IsZero() || !o.PlacedAt.Before(connectedAt) {
		return true, ""
	}
	if o.PlacedAt.Before(connectedAt.Add(-HistoryWindow)) {
		return false, "history_too_old"
	}
	if Closed(o.Status) {
		return false, "history_closed"
	}
	return true, ""
}

// --- registry ---------------------------------------------------------------------------------------------------

// AppCredentials are owletly's own app credentials at a platform. The id and the secrets come from the server
// environment (OWLETLY_<PLATFORM>_*, D-1676: read once into the integrations hub, never stored by connect); the
// api_version override and the public extras are the operator's (connect.set_app_extras).
type AppCredentials struct {
	ClientID      string
	ClientSecret  string
	WebhookSecret string
	APIVersion    string // override of Profile.APIVersion
	// Extra are platform extras: the public ones operators keep in connect (connect.set_app_extras `extra`: Amazon
	// pii_role / version / lwa_token_url, Meta config_id / whatsapp_config_id, ...) and the ones connect fills from the
	// environment (Amazon application_id = OWLETLY_AMAZON_APP_ID, Meta verify_token = OWLETLY_META_VERIFY_TOKEN).
	Extra map[string]string
}

// Config builds a Provider or Authorizer.
type Config struct {
	ikit.Config                // Name = platform; HTTP, Clock, Log; BaseURL override (sandbox / httptest)
	App         AppCredentials // owletly's app at the platform
	Grant       Grant          // the connection's credentials (Provider only)
	ShopDomain  string
	// Region is the connection's marketplace country / region (the Profile.Settings value marked Region: Daraz
	// country, Amazon region, Google target country, AliExpress ship-to).
	Region string
	// Settings are the connection's platform settings (Profile.Settings; validated by connect). An adapter prefers
	// them over what it discovered at connect time (sealed Grant.Extra).
	Settings map[string]string
	// PIIRetentionDays is the buyer-data retention connect enforces for this connection's orders (days after an order
	// closes; Profile.PIIRetentionDays). An adapter that can fetch buyer PII under a platform policy with a retention
	// limit (Amazon's PII role) only asks for it when this is set within the policy's limit.
	PIIRetentionDays int
}

// Setting returns a platform setting ("" when unset).
func (c Config) Setting(key string) string { return strings.TrimSpace(c.Settings[key]) }

// Factory builds a connection's Provider.
type Factory func(cfg Config) (Provider, error)

// AuthFactory builds a platform's Authorizer.
type AuthFactory func(cfg Config) (Authorizer, error)

// Adapter is what a live platform file registers.
type Adapter struct {
	Provider   Factory
	Authorizer AuthFactory     // nil: API-key connections only
	Verifier   WebhookVerifier // nil: no webhooks (poll only)
}

var registry ikit.Registry[Adapter]

// Register adds a live adapter (call from init in the adapter file). Panics on duplicates and on platforms
// without a Profile.
func Register(platform string, a Adapter) {
	if _, ok := profiles[platform]; !ok && platform != ikit.SimulatorName {
		panic("commerce: no profile for platform " + platform + " (add it to provider.go first)")
	}
	registry.Register(platform, a)
}

// Lookup finds a live adapter.
func Lookup(platform string) (Adapter, bool) { return registry.Lookup(platform) }

// Names lists registered live adapters.
func Names() []string { return registry.Names() }
