package commerce

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Amazon Selling Partner API (SP-API) live adapter (ADR-0025 §3; doc kb/architecture/integrations/amazon.md).
//
//   - Connect: Login with Amazon website authorization workflow. The consent page is Seller Central
//     /apps/authorize/consent?application_id=…&state=…; Amazon returns spapi_oauth_code, selling_partner_id and
//     state to the redirect URI; the code (valid 5 minutes) is exchanged at the LWA token endpoint for an access
//     token (1 hour) and a long-lived refresh token, which connect seals (vault). The selling region and
//     marketplaces are discovered with Sellers getMarketplaceParticipations and kept (sealed) in Grant.Extra.
//   - Orders: Orders API v2026-01-01 searchOrders (lastUpdatedAfter + paginationToken) and getOrder. The v0
//     getOrders / getOrderItems are deprecated (migrate by 2027-03-27). Buyer PII needs no Restricted Data Token in
//     v2026-01-01: it is returned only when the app holds a PII role, and only then do we ask for BUYER.
//   - Shipments: Orders API v0 confirmShipment (merchant-fulfilled orders only; Amazon ships FBA orders).
//   - Listings: Listings Items API 2021-08-01 (offer-only PUT on an existing ASIN / GTIN, PATCH for price and the
//     merchant-fulfilled quantity, searchListingsItems for the catalog read).
//   - FBA stock: FBA Inventory API v1 getInventorySummaries (inventory.read).
//   - Payouts: Finances API v0 financial event groups (one closed group = one settlement / payout).
//   - Notifications (ORDER_CHANGE, …) arrive on Amazon SQS or EventBridge, not HTTPS webhooks: polling is the
//     default path, so this adapter registers no WebhookVerifier.
//   - Throttling: token bucket per operation; HTTP 429 with x-amzn-RateLimit-Limit (requests per second) →
//     *RateLimitError with RetryAfter = ⌈1 / rate⌉.
//   - Requests carry x-amz-access-token (no AWS SigV4 signing; Amazon removed that requirement in 2023).

func init() {
	Register(PlatformAmazon, Adapter{Provider: newAmazon, Authorizer: newAmazonAuth})
}

const (
	amzOrdersVersion   = "2026-01-01"
	amzListingsVersion = "2021-08-01"
	amzLWATokenURL     = "https://api.amazon.com/auth/o2/token"
	amzUserAgent       = "owletly-connect/1.0 (Language=Go; Platform=Linux)"
	// amzInitialWindow is how far back the first order sync looks.
	amzInitialWindow = 30 * 24 * time.Hour
	// amzPayoutWindow is how far back the first payout sync looks.
	amzPayoutWindow = 90 * 24 * time.Hour
)

// amzMarketplace is one Amazon store (marketplace ids and Seller Central URLs from the SP-API docs, 2026-12-04).
type amzMarketplace struct {
	Country, ID, Region, SellerCentral, Currency, Domain string
}

var amzMarketplaces = []amzMarketplace{
	{"CA", "A2EUQ1WTGCTBG2", "na", "https://sellercentral.amazon.ca", "CAD", "amazon.ca"},
	{"US", "ATVPDKIKX0DER", "na", "https://sellercentral.amazon.com", "USD", "amazon.com"},
	{"MX", "A1AM78C64UM0Y8", "na", "https://sellercentral.amazon.com.mx", "MXN", "amazon.com.mx"},
	{"BR", "A2Q3Y263D00KWC", "na", "https://sellercentral.amazon.com.br", "BRL", "amazon.com.br"},
	{"IE", "A28R8C7NBKEWEA", "eu", "https://sellercentral.amazon.ie", "EUR", "amazon.ie"},
	{"ES", "A1RKKUPIHCS9HS", "eu", "https://sellercentral-europe.amazon.com", "EUR", "amazon.es"},
	{"GB", "A1F83G8C2ARO7P", "eu", "https://sellercentral-europe.amazon.com", "GBP", "amazon.co.uk"},
	{"FR", "A13V1IB3VIYZZH", "eu", "https://sellercentral-europe.amazon.com", "EUR", "amazon.fr"},
	{"BE", "AMEN7PMS3EDWL", "eu", "https://sellercentral.amazon.com.be", "EUR", "amazon.com.be"},
	{"NL", "A1805IZSGTT6HS", "eu", "https://sellercentral.amazon.nl", "EUR", "amazon.nl"},
	{"DE", "A1PA6795UKMFR9", "eu", "https://sellercentral-europe.amazon.com", "EUR", "amazon.de"},
	{"IT", "APJ6JRA9NG5V4", "eu", "https://sellercentral-europe.amazon.com", "EUR", "amazon.it"},
	{"SE", "A2NODRKZP88ZB9", "eu", "https://sellercentral.amazon.se", "SEK", "amazon.se"},
	{"ZA", "AE08WJ6YKNBMC", "eu", "https://sellercentral.amazon.co.za", "ZAR", "amazon.co.za"},
	{"PL", "A1C3SOZRARQ6R3", "eu", "https://sellercentral.amazon.pl", "PLN", "amazon.pl"},
	{"EG", "ARBP9OOSHTCHU", "eu", "https://sellercentral.amazon.eg", "EGP", "amazon.eg"},
	{"TR", "A33AVAJ2PDY3EV", "eu", "https://sellercentral.amazon.com.tr", "TRY", "amazon.com.tr"},
	{"SA", "A17E79C6D8DWNP", "eu", "https://sellercentral.amazon.sa", "SAR", "amazon.sa"},
	{"AE", "A2VIGQ35RCS4UG", "eu", "https://sellercentral.amazon.ae", "AED", "amazon.ae"},
	{"IN", "A21TJRUUN4KGV", "eu", "https://sellercentral.amazon.in", "INR", "amazon.in"},
	{"SG", "A19VAU5U5O7RUS", "fe", "https://sellercentral.amazon.sg", "SGD", "amazon.sg"},
	{"AU", "A39IBJ37TRP1C6", "fe", "https://sellercentral.amazon.com.au", "AUD", "amazon.com.au"},
	{"JP", "A1VC38T7YXB528", "fe", "https://sellercentral.amazon.co.jp", "JPY", "amazon.co.jp"},
}

// amzRegions are the SP-API selling regions and their production endpoints.
var amzRegions = map[string]string{
	"na": "https://sellingpartnerapi-na.amazon.com",
	"eu": "https://sellingpartnerapi-eu.amazon.com",
	"fe": "https://sellingpartnerapi-fe.amazon.com",
}

var amzRegionOrder = []string{"na", "eu", "fe"}

// amzMarketplaceFor finds a marketplace by country code ("UK" is accepted for GB) or marketplace id.
func amzMarketplaceFor(key string) (amzMarketplace, bool) {
	k := strings.ToUpper(strings.TrimSpace(key))
	if k == "UK" {
		k = "GB"
	}
	for _, m := range amzMarketplaces {
		if m.Country == k || m.ID == strings.TrimSpace(key) {
			return m, true
		}
	}
	return amzMarketplace{}, false
}

// amzEndpoint resolves a region's SP-API base URL. A Config.BaseURL override (sandbox, httptest) may contain
// "{region}" (e.g. https://sandbox.sellingpartnerapi-{region}.amazon.com).
func amzEndpoint(base, region string) string {
	if base != "" {
		return strings.TrimRight(strings.ReplaceAll(base, "{region}", region), "/")
	}
	return amzRegions[region]
}

// amzAppIDs splits owletly's app credentials into the SP-API application id (consent URL) and the LWA client id
// (token endpoint): AppCredentials.Extra["application_id"] (OWLETLY_AMAZON_APP_ID, which connect puts in the extra from
// the server environment, D-1676) or, the older way, "<application id>|<LWA client id>" in ClientID (see the integration
// doc, go-live §).
func amzAppIDs(app AppCredentials) (appID, clientID string) {
	clientID = strings.TrimSpace(app.ClientID)
	if a, c, ok := strings.Cut(clientID, "|"); ok {
		appID, clientID = strings.TrimSpace(a), strings.TrimSpace(c)
	}
	if v := strings.TrimSpace(app.Extra["application_id"]); v != "" {
		appID = v
	}
	return appID, clientID
}

// --- authorization (Login with Amazon, website workflow) -----------------------------------------------------------

type amzAuth struct {
	http     lvHTTP
	appID    string
	oauth    OAuth2
	base     string
	beta     bool
	pref     string // marketplace country of the consent request (tries its region first)
	lwaToken string
}

func newAmazonAuth(cfg Config) (Authorizer, error) {
	appID, clientID := amzAppIDs(cfg.App)
	if clientID == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, lvNotConfigured(PlatformAmazon, "the LWA client id and secret are not set (OWLETLY_AMAZON_CLIENT_ID and OWLETLY_AMAZON_CLIENT_SECRET in the server environment, D-1676)")
	}
	h := newLVHTTP(PlatformAmazon, cfg.Config)
	tokenURL := amzLWATokenURL
	if v := strings.TrimSpace(cfg.App.Extra["lwa_token_url"]); v != "" {
		tokenURL = v
	}
	a := &amzAuth{http: h, appID: appID, base: cfg.BaseURL, pref: cfg.Region, lwaToken: tokenURL,
		beta: strings.EqualFold(cfg.App.Extra["version"], "beta")}
	a.oauth = OAuth2{TokenURL: tokenURL, ClientID: clientID, ClientSecret: cfg.App.ClientSecret, AuthStyle: AuthStyleParams,
		HTTP: h.client, Now: h.now}
	return a, nil
}

// AuthorizeURL is the Seller Central consent page of the marketplace the owner chose (AuthRequest.Region, a
// country code such as US, GB, IN or AE; default US).
func (a *amzAuth) AuthorizeURL(req AuthRequest) (string, error) {
	if a.appID == "" {
		return "", errors.New("amazon: the SP-API application id is not set")
	}
	if req.State == "" {
		return "", errors.New("amazon: state is required")
	}
	region := req.Region
	if region == "" {
		region = "US"
	}
	mp, ok := amzMarketplaceFor(region)
	if !ok {
		return "", errors.New("amazon: unknown marketplace " + lvClean(region, 10))
	}
	q := url.Values{"application_id": {a.appID}, "state": {req.State}}
	if req.RedirectURI != "" {
		q.Set("redirect_uri", req.RedirectURI)
	}
	if a.beta {
		q.Set("version", "beta") // draft apps (before listing) are authorised with version=beta
	}
	return mp.SellerCentral + "/apps/authorize/consent?" + q.Encode(), nil
}

// Exchange trades spapi_oauth_code for LWA tokens and discovers the seller's region and marketplaces.
func (a *amzAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	code := cb.Code
	spid := ""
	if cb.Query != nil {
		if v := cb.Query.Get("spapi_oauth_code"); v != "" {
			code = v
		}
		spid = strings.TrimSpace(cb.Query.Get("selling_partner_id"))
	}
	if spid == "" {
		return Grant{}, apperr.BadRequest("amazon_seller_missing", "Amazon did not return the selling partner id")
	}
	g, err := a.oauth.Exchange(ctx, code, "", cb.RedirectURI)
	if err != nil {
		return Grant{}, err
	}
	region, parts, err := a.discover(ctx, g.AccessToken)
	if err != nil {
		return Grant{}, err
	}
	ids := make([]string, 0, len(parts))
	for _, p := range parts {
		ids = append(ids, p.Marketplace.ID)
	}
	first := parts[0]
	g.AccountID = spid
	g.AccountName = lvClean(first.StoreName, 200)
	g.Extra = map[string]string{"region": region, "marketplace_ids": strings.Join(ids, ","),
		"country": strings.ToUpper(first.Marketplace.CountryCode), "currency": strings.ToUpper(first.Marketplace.DefaultCurrencyCode),
		"domain": first.Marketplace.DomainName}
	return g, nil
}

type amzParticipation struct {
	Marketplace struct {
		ID                  string `json:"id"`
		Name                string `json:"name"`
		CountryCode         string `json:"countryCode"`
		DefaultCurrencyCode string `json:"defaultCurrencyCode"`
		DomainName          string `json:"domainName"`
	} `json:"marketplace"`
	Participation struct {
		IsParticipating      bool `json:"isParticipating"`
		HasSuspendedListings bool `json:"hasSuspendedListings"`
	} `json:"participation"`
	StoreName string `json:"storeName"`
}

// discover finds the region whose endpoint accepts the token (a refresh token is issued for one region) and the
// marketplaces the seller participates in there. The requested marketplace's region is tried first.
func (a *amzAuth) discover(ctx context.Context, token string) (string, []amzParticipation, error) {
	order := append([]string(nil), amzRegionOrder...)
	if mp, ok := amzMarketplaceFor(a.pref); ok {
		sort.SliceStable(order, func(i, j int) bool { return order[i] == mp.Region && order[j] != mp.Region })
	}
	for _, region := range order {
		parts, err := amzParticipations(ctx, a.http, amzEndpoint(a.base, region), token)
		if err != nil {
			if errors.Is(err, ErrUnauthorized) || apperr.HasCode(err, "channel_forbidden") {
				continue // not this region
			}
			return "", nil, err
		}
		if len(parts) > 0 {
			return region, parts, nil
		}
	}
	return "", nil, apperr.Unprocessable("amazon_no_marketplace", "the Amazon account does not sell in any marketplace this app can reach")
}

func amzParticipations(ctx context.Context, h lvHTTP, endpoint, token string) ([]amzParticipation, error) {
	r, err := amzDo(ctx, h, token, http.MethodGet, endpoint+"/sellers/v1/marketplaceParticipations", nil, nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		Payload []amzParticipation `json:"payload"`
	}
	if err := lvDecode(PlatformAmazon, r.Body, &body); err != nil {
		return nil, err
	}
	out := make([]amzParticipation, 0, len(body.Payload))
	for _, p := range body.Payload {
		if p.Participation.IsParticipating && p.Marketplace.ID != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// Refresh renews the LWA access token (the refresh token does not rotate; region and marketplaces carry over).
func (a *amzAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	ng, err := a.oauth.Refresh(ctx, g.RefreshToken)
	if err != nil {
		return g, err
	}
	return lvKeepGrant(g, ng), nil
}

// --- transport ------------------------------------------------------------------------------------------------------

// amzErrors is the SP-API error body.
type amzErrors struct {
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details string `json:"details"`
	} `json:"errors"`
}

func (e amzErrors) first() (code, msg string) {
	if len(e.Errors) == 0 {
		return "", ""
	}
	return e.Errors[0].Code, e.Errors[0].Message
}

// amzDo sends one SP-API call with the LWA access token and maps the answer to the commerce error contract.
func amzDo(ctx context.Context, h lvHTTP, token, method, rawURL string, q url.Values, body any) (lvResponse, error) {
	if len(q) > 0 {
		rawURL += "?" + q.Encode()
	}
	req := lvRequest{Method: method, URL: rawURL, Header: http.Header{
		"X-Amz-Access-Token": {token},
		"X-Amz-Date":         {h.now().Format("20060102T150405Z")},
		"User-Agent":         {amzUserAgent},
	}}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return lvResponse{}, err
		}
		req.Body, req.ContentType = b, "application/json"
	}
	r, err := h.do(ctx, req)
	if err != nil {
		return r, err
	}
	if r.Status >= 200 && r.Status < 300 {
		return r, nil
	}
	var e amzErrors
	_ = json.Unmarshal(r.Body, &e)
	code, msg := e.first()
	if r.Status == http.StatusForbidden && (code == "Unauthorized" || code == "InvalidAccessToken") &&
		(strings.Contains(strings.ToLower(msg), "token") || code == "InvalidAccessToken") {
		return r, ErrUnauthorized // expired / revoked access token (the owner removed the app)
	}
	wait := time.Duration(0)
	if v := r.Header.Get("x-amzn-RateLimit-Limit"); v != "" {
		if rate, perr := strconv.ParseFloat(strings.TrimSpace(v), 64); perr == nil {
			wait = lvRateWait(rate)
		}
	}
	return r, lvStatusError(PlatformAmazon, r, h.now(), wait, msg)
}

// --- the provider ---------------------------------------------------------------------------------------------------

type amzProvider struct {
	Unsupported
	http         lvHTTP
	token        string
	sellerID     string
	endpoint     string
	marketplaces []string
	primary      amzMarketplace
	pii          bool
	caps         Capabilities
}

func newAmazon(cfg Config) (Provider, error) {
	g := cfg.Grant
	if strings.TrimSpace(g.AccessToken) == "" || strings.TrimSpace(g.AccountID) == "" {
		return nil, lvNotConfigured(PlatformAmazon, "the connection has no Amazon credentials; reconnect it")
	}
	// the connection's platform settings (owner / operator) win over what was discovered at connect
	region := strings.ToLower(cmp.Or(cfg.Setting("region"), strings.TrimSpace(g.Extra["region"])))
	if _, ok := amzRegions[region]; !ok {
		return nil, lvNotConfigured(PlatformAmazon, "the connection has no selling region; reconnect it")
	}
	var mps []string
	for _, id := range strings.Split(cmp.Or(cfg.Setting("marketplace_ids"), g.Extra["marketplace_ids"]), ",") {
		if id = strings.TrimSpace(id); id != "" {
			mps = append(mps, id)
		}
	}
	if len(mps) == 0 {
		return nil, lvNotConfigured(PlatformAmazon, "the connection has no marketplace; reconnect it")
	}
	prof, _ := ProfileOf(PlatformAmazon)
	p := &amzProvider{http: newLVHTTP(PlatformAmazon, cfg.Config), token: g.AccessToken, sellerID: g.AccountID,
		endpoint: amzEndpoint(cfg.BaseURL, region), marketplaces: mps, caps: prof.Capabilities,
		pii: amzPIIAllowed(cfg)}
	p.primary, _ = amzMarketplaceFor(mps[0])
	if p.primary.ID == "" {
		p.primary = amzMarketplace{ID: mps[0], Region: region, Currency: strings.ToUpper(g.Extra["currency"]), Country: g.Extra["country"]}
	}
	return p, nil
}

func (p *amzProvider) Platform() string           { return PlatformAmazon }
func (p *amzProvider) Capabilities() Capabilities { return p.caps }

func (p *amzProvider) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	r, err := amzDo(ctx, p.http, p.token, method, p.endpoint+path, q, body)
	if err != nil {
		return err
	}
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return lvDecode(PlatformAmazon, r.Body, out)
}

// Account reads the seller's store in the connection's primary marketplace.
func (p *amzProvider) Account(ctx context.Context) (AccountInfo, error) {
	parts, err := amzParticipations(ctx, p.http, p.endpoint, p.token)
	if err != nil {
		return AccountInfo{}, err
	}
	for _, x := range parts {
		if x.Marketplace.ID == p.primary.ID || p.primary.ID == "" {
			return AccountInfo{ExternalID: p.sellerID, Name: lvClean(x.StoreName, 200), Domain: x.Marketplace.DomainName,
				Currency: strings.ToUpper(x.Marketplace.DefaultCurrencyCode), Country: strings.ToUpper(x.Marketplace.CountryCode)}, nil
		}
	}
	if len(parts) > 0 {
		x := parts[0]
		return AccountInfo{ExternalID: p.sellerID, Name: lvClean(x.StoreName, 200), Domain: x.Marketplace.DomainName,
			Currency: strings.ToUpper(x.Marketplace.DefaultCurrencyCode), Country: strings.ToUpper(x.Marketplace.CountryCode)}, nil
	}
	return AccountInfo{}, ErrNotFound
}

// Revoke: the SP-API has no token revocation endpoint; the seller removes the app in Seller Central
// (Apps and Services → Manage Your Apps). connect still deletes the sealed credentials.
func (p *amzProvider) Revoke(context.Context) error { return ErrUnsupported }

// AmazonPIIRetentionDays is the SP-API Data Protection Policy limit: buyer PII is kept at most 30 days after the
// order is delivered or cancelled (Profile.PIIRetentionDays; connect's retention sweep removes it).
const AmazonPIIRetentionDays = 30
