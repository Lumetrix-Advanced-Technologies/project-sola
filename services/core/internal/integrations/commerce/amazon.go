package commerce

import (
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
	"github.com/patihash/owletly/core/internal/platform/money"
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
	region := strings.ToLower(orDefault(cfg.Setting("region"), strings.TrimSpace(g.Extra["region"])))
	if _, ok := amzRegions[region]; !ok {
		return nil, lvNotConfigured(PlatformAmazon, "the connection has no selling region; reconnect it")
	}
	var mps []string
	for _, id := range strings.Split(orDefault(cfg.Setting("marketplace_ids"), g.Extra["marketplace_ids"]), ",") {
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

// --- orders (Orders API v2026-01-01) --------------------------------------------------------------------------------

// amzMoney is the SP-API Money shape (amount is a decimal string).
type amzMoney struct {
	Amount       json.Number `json:"amount"`
	CurrencyCode string      `json:"currencyCode"`
}

func (m *amzMoney) minor(cur string) int64 {
	if m == nil {
		return 0
	}
	c := m.CurrencyCode
	if c == "" {
		c = cur
	}
	v, _ := lvMinor(string(m.Amount), c)
	return v
}

type amzBreakdown struct {
	Type     string   `json:"type"`
	Subtotal amzMoney `json:"subtotal"`
}

// amzTax is the TAX dataset of an order or an order item (includedData TAX): who collects and remits the tax.
type amzTax struct {
	TaxCollections []struct {
		Model            string `json:"model"`            // MARKETPLACE_FACILITATOR
		ResponsibleParty string `json:"responsibleParty"` // e.g. "Amazon Services, Inc."
	} `json:"taxCollections"`
}

// facilitator reports whether the marketplace collects and remits the tax (marketplace facilitator / deemed supplier).
func (t *amzTax) facilitator() bool {
	if t == nil {
		return false
	}
	for _, c := range t.TaxCollections {
		if m := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(c.Model), "_", "")); m == "MARKETPLACEFACILITATOR" {
			return true
		}
	}
	return false
}

type amzOrder struct {
	OrderID         string   `json:"orderId"`
	CreatedTime     string   `json:"createdTime"`
	LastUpdatedTime string   `json:"lastUpdatedTime"`
	Programs        []string `json:"programs"`
	SalesChannel    struct {
		ChannelName   string `json:"channelName"`
		MarketplaceID string `json:"marketplaceId"`
	} `json:"salesChannel"`
	Buyer *struct {
		BuyerName  string `json:"buyerName"`
		BuyerEmail string `json:"buyerEmail"`
	} `json:"buyer"`
	Recipient *struct {
		DeliveryAddress *struct {
			Name            string `json:"name"`
			AddressLine1    string `json:"addressLine1"`
			AddressLine2    string `json:"addressLine2"`
			AddressLine3    string `json:"addressLine3"`
			City            string `json:"city"`
			DistrictOrCount string `json:"districtOrCounty"`
			StateOrRegion   string `json:"stateOrRegion"`
			PostalCode      string `json:"postalCode"`
			CountryCode     string `json:"countryCode"`
			Phone           string `json:"phone"`
		} `json:"deliveryAddress"`
	} `json:"recipient"`
	Proceeds *struct {
		GrandTotal *amzMoney      `json:"grandTotal"`
		Breakdowns []amzBreakdown `json:"breakdowns"`
	} `json:"proceeds"`
	Fulfillment *struct {
		FulfillmentStatus string `json:"fulfillmentStatus"`
		FulfilledBy       string `json:"fulfilledBy"`
	} `json:"fulfillment"`
	OrderItems []amzOrderItem `json:"orderItems"`
	Tax        *amzTax        `json:"tax"`
	Packages   []struct {
		PackageReferenceID string `json:"packageReferenceId"`
		CreatedTime        string `json:"createdTime"`
		PackageStatus      *struct {
			Status string `json:"status"`
		} `json:"packageStatus"`
		Carrier        string `json:"carrier"`
		ShipTime       string `json:"shipTime"`
		TrackingNumber string `json:"trackingNumber"`
	} `json:"packages"`
}

type amzOrderItem struct {
	OrderItemID     string  `json:"orderItemId"`
	QuantityOrdered int64   `json:"quantityOrdered"`
	Tax             *amzTax `json:"tax"`
	Product         struct {
		ASIN      string `json:"asin"`
		Title     string `json:"title"`
		SellerSKU string `json:"sellerSku"`
		Price     *struct {
			UnitPrice *amzMoney `json:"unitPrice"`
		} `json:"price"`
	} `json:"product"`
	Proceeds *struct {
		ProceedsTotal *amzMoney      `json:"proceedsTotal"`
		Breakdowns    []amzBreakdown `json:"breakdowns"`
	} `json:"proceeds"`
	Fulfillment *struct {
		QuantityFulfilled   int64 `json:"quantityFulfilled"`
		QuantityUnfulfilled int64 `json:"quantityUnfulfilled"`
	} `json:"fulfillment"`
	Cancellation *struct {
		CancellationRequest *struct {
			CancelReason string `json:"cancelReason"`
		} `json:"cancellationRequest"`
		CancellationExecution *struct {
			CancelReason string `json:"cancelReason"`
		} `json:"cancellationExecution"`
	} `json:"cancellation"`
}

// amzOrderStatus maps fulfillment.fulfillmentStatus (+ packages) to the normalised order and payment statuses.
// Amazon collects the buyer's money (it charges at shipment); an order Amazon accepted (UNSHIPPED onwards) is
// recorded as paid on the channel (platform_collected, D-587).
func amzOrderStatus(o amzOrder) (status, payment string) {
	fs := ""
	if o.Fulfillment != nil {
		fs = strings.ToUpper(o.Fulfillment.FulfillmentStatus)
	}
	switch fs {
	case "PENDING", "PENDING_AVAILABILITY", "UNFULFILLABLE", "":
		return OrderPending, PaymentPending
	case "UNSHIPPED":
		return OrderPaid, PaymentPaid
	case "PARTIALLY_SHIPPED":
		return OrderProcessing, PaymentPaid
	case "SHIPPED":
		delivered := len(o.Packages) > 0
		for _, pk := range o.Packages {
			if pk.PackageStatus == nil || !strings.EqualFold(pk.PackageStatus.Status, "DELIVERED") {
				delivered = false
			}
		}
		if delivered {
			return OrderDelivered, PaymentPaid
		}
		return OrderShipped, PaymentPaid
	case "CANCELLED":
		return OrderCancelled, PaymentPending
	}
	return OrderPending, PaymentPending
}

// amzUSMarketplace is Amazon.com: every US state with a sales tax makes Amazon the marketplace facilitator, so the
// sales tax of an Amazon.com order is Amazon's to collect and remit even when the TAX dataset is missing.
const amzUSMarketplace = "ATVPDKIKX0DER"

// amzTaxRemitted reports whether Amazon collects and remits the order's tax (TAX dataset taxCollections model
// MARKETPLACE_FACILITATOR on the order or an item; Amazon.com without the dataset). 2026-12-05 review: the tax of
// marketplace-facilitator orders (US sales tax, UK / EU deemed-supplier VAT) was booked as the merchant's output tax.
func amzTaxRemitted(o amzOrder) bool {
	if o.Tax.facilitator() {
		return true
	}
	seen := o.Tax != nil
	for _, it := range o.OrderItems {
		if it.Tax.facilitator() {
			return true
		}
		seen = seen || it.Tax != nil
	}
	return !seen && o.SalesChannel.MarketplaceID == amzUSMarketplace
}

// AmazonPIIRetentionDays is the SP-API Data Protection Policy limit: buyer PII is kept at most 30 days after the
// order is delivered or cancelled (Profile.PIIRetentionDays; connect's retention sweep removes it).
const AmazonPIIRetentionDays = 30

// amzPIIAllowed: buyer PII (BUYER) is requested only when the app holds a PII role (pii_role in the grant or app
// extras) AND the caller enforces the policy's retention (Config.PIIRetentionDays within 1..30). Without retention the
// role is not used (2026-12-05 review: with pii_role on, buyers' names, e-mails and addresses were kept forever).
func amzPIIAllowed(cfg Config) bool {
	role := strings.EqualFold(cfg.Grant.Extra["pii_role"], "true") || strings.EqualFold(cfg.App.Extra["pii_role"], "true")
	return role && cfg.PIIRetentionDays > 0 && cfg.PIIRetentionDays <= AmazonPIIRetentionDays
}

// amzIncluded is the includedData of order reads (BUYER only with a PII role: v2026-01-01 returns PII by role).
func (p *amzProvider) amzIncluded() string {
	inc := []string{"PROCEEDS", "FULFILLMENT", "PACKAGES", "CANCELLATION", "RECIPIENT", "TAX"}
	if p.pii {
		inc = append(inc, "BUYER")
	}
	return strings.Join(inc, ",")
}

// mapOrder normalises an SP-API order.
func (p *amzProvider) mapOrder(o amzOrder) ExternalOrder {
	cur := p.primary.Currency
	if o.Proceeds != nil && o.Proceeds.GrandTotal != nil && o.Proceeds.GrandTotal.CurrencyCode != "" {
		cur = o.Proceeds.GrandTotal.CurrencyCode
	} else {
		for _, it := range o.OrderItems {
			if it.Product.Price != nil && it.Product.Price.UnitPrice != nil && it.Product.Price.UnitPrice.CurrencyCode != "" {
				cur = it.Product.Price.UnitPrice.CurrencyCode
				break
			}
		}
	}
	cur = strings.ToUpper(cur)
	if mp, ok := amzMarketplaceFor(o.SalesChannel.MarketplaceID); ok && cur == "" {
		cur = mp.Currency
	}
	status, pay := amzOrderStatus(o)
	out := ExternalOrder{ExternalID: o.OrderID, Number: o.OrderID, Status: status, PaymentStatus: pay, PaymentMethod: "amazon",
		PlatformCollected: true, Currency: cur, PlacedAt: lvTime(o.CreatedTime), UpdatedAt: lvTime(o.LastUpdatedTime)}
	if o.Fulfillment != nil && strings.EqualFold(o.Fulfillment.FulfilledBy, "AMAZON") {
		out.FulfilledByChannel = true
	}
	z := func(v int64) money.Amount { return money.New(v, cur) }
	itemDiscounts := false
	var shipping, tax int64
	for _, it := range o.OrderItems {
		if it.Cancellation != nil && it.Cancellation.CancellationExecution != nil && out.CancelReason == "" {
			out.CancelReason = lvClean(it.Cancellation.CancellationExecution.CancelReason, 200)
		}
		qty := it.QuantityOrdered
		if qty <= 0 {
			continue // a cancelled item
		}
		var lineTotal, disc int64
		haveItem := false
		if it.Proceeds != nil {
			for _, b := range it.Proceeds.Breakdowns {
				v := b.Subtotal.minor(cur)
				switch strings.ToUpper(b.Type) {
				case "ITEM":
					lineTotal, haveItem = lineTotal+v, true
				case "DISCOUNT":
					disc += lvAbs(v)
					itemDiscounts = true
				case "TAX":
					tax += v
				case "SHIPPING", "GIFT_WRAP", "COD_FEE", "OTHER":
					shipping += v
				}
			}
		}
		if !haveItem && it.Product.Price != nil && it.Product.Price.UnitPrice != nil {
			lineTotal = it.Product.Price.UnitPrice.minor(cur) * qty
		}
		unit, extra := lvSplitLine(lineTotal, qty)
		out.Lines = append(out.Lines, ExternalLine{ExternalLineID: it.OrderItemID, ExternalListingID: it.Product.ASIN,
			ExternalVariantID: it.Product.SellerSKU, SKU: it.Product.SellerSKU, Title: lvClean(it.Product.Title, 300), Quantity: qty,
			UnitPrice: z(unit), Discount: z(disc + extra)})
	}
	if o.Proceeds != nil {
		if len(o.Proceeds.Breakdowns) > 0 { // order-level breakdowns aggregate the items: they win over the item sums
			shipping, tax = 0, 0
			for _, b := range o.Proceeds.Breakdowns {
				v := b.Subtotal.minor(cur)
				switch strings.ToUpper(b.Type) {
				case "TAX":
					tax += v
				case "SHIPPING", "GIFT_WRAP", "COD_FEE", "OTHER", "DELIVERY_TIP":
					shipping += v
				case "DISCOUNT":
					if !itemDiscounts {
						out.Discount = z(lvAbs(v))
					}
				}
			}
		}
		if o.Proceeds.GrandTotal != nil {
			out.Total = z(o.Proceeds.GrandTotal.minor(cur))
		}
	}
	out.Shipping, out.Tax = z(max(shipping, 0)), z(max(tax, 0))
	if out.Discount.Currency == "" {
		out.Discount = z(0)
	}
	if len(out.Lines) == 0 { // a fully cancelled order: keep its identity so connect can record the skip
		for _, it := range o.OrderItems {
			out.Lines = append(out.Lines, ExternalLine{ExternalLineID: it.OrderItemID, ExternalListingID: it.Product.ASIN,
				ExternalVariantID: it.Product.SellerSKU, SKU: it.Product.SellerSKU, Title: lvClean(it.Product.Title, 300), Quantity: 1,
				UnitPrice: z(0), Discount: z(0)})
			break
		}
		out.Total = z(0)
	}
	if amzTaxRemitted(o) {
		out.RemitTax() // not the seller's tax: the order is owed (and imported) without it
	}
	if o.Buyer != nil && (o.Buyer.BuyerName != "" || o.Buyer.BuyerEmail != "") {
		out.Customer = Customer{Name: lvClean(o.Buyer.BuyerName, 200), Email: lvClean(o.Buyer.BuyerEmail, 200)}
	} else {
		out.Customer = Customer{Masked: true} // no PII role: Amazon withholds the buyer
	}
	if o.Recipient != nil && o.Recipient.DeliveryAddress != nil {
		a := o.Recipient.DeliveryAddress
		line2 := strings.TrimSpace(strings.Join([]string{a.AddressLine2, a.AddressLine3}, " "))
		out.ShippingAddress = Address{Name: lvClean(a.Name, 200), Line1: lvClean(a.AddressLine1, 300), Line2: lvClean(line2, 300),
			City: lvClean(a.City, 120), District: lvClean(a.DistrictOrCount, 120), Region: lvClean(a.StateOrRegion, 120),
			PostCode: lvClean(a.PostalCode, 20), Country: strings.ToUpper(a.CountryCode), Phone: lvClean(a.Phone, 40)}
		out.ShippingAddress.IsComplete = a.AddressLine1 != "" && a.City != ""
	}
	for _, pk := range o.Packages {
		st := "shipped"
		if pk.PackageStatus != nil {
			switch strings.ToUpper(pk.PackageStatus.Status) {
			case "DELIVERED":
				st = "delivered"
			case "PENDING":
				st = "pending"
			case "CANCELLED", "UNDELIVERABLE":
				st = "cancelled"
			}
		}
		at := lvTime(pk.ShipTime)
		if at.IsZero() {
			at = lvTime(pk.CreatedTime)
		}
		out.Fulfillments = append(out.Fulfillments, Fulfillment{ExternalID: pk.PackageReferenceID, ExternalOrderID: o.OrderID, Status: st,
			Carrier: lvClean(pk.Carrier, 60), TrackingNumber: lvClean(pk.TrackingNumber, 120), ByChannel: out.FulfilledByChannel, CreatedAt: at})
	}
	return out
}

// amzOrderCursor is the orders sync position: the lastUpdatedAfter window start, the pagination token of the
// window being read (valid 24 h, used with the same parameters) and the newest lastUpdatedTime seen in it.
type amzOrderCursor struct {
	After string `json:"a"`
	Token string `json:"t,omitempty"`
	Max   string `json:"m,omitempty"`
}

// ListOrders pages searchOrders by lastUpdatedAfter. The first sync looks back 30 days.
func (p *amzProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	var c amzOrderCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[ExternalOrder]{}, err
	}
	now := p.http.now()
	if lvTime(c.After).IsZero() {
		c = amzOrderCursor{After: now.Add(-amzInitialWindow).Format(time.RFC3339)}
	}
	params := url.Values{"marketplaceIds": {strings.Join(p.marketplaces, ",")}, "lastUpdatedAfter": {c.After},
		"maxResultsPerPage": {strconv.Itoa(lvLimit(q.Limit, 100, 100))}, "includedData": {p.amzIncluded()}}
	if c.Token != "" {
		params.Set("paginationToken", c.Token)
	}
	var resp struct {
		Orders     []amzOrder `json:"orders"`
		Pagination *struct {
			NextToken string `json:"nextToken"`
		} `json:"pagination"`
		LastUpdatedBefore string `json:"lastUpdatedBefore"`
	}
	err := p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders", params, nil, &resp)
	if err != nil && c.Token != "" && apperr.HasCode(err, "channel_rejected") {
		// the token expired (24 h): read the window again from its start (imports are idempotent)
		c.Token = ""
		params.Del("paginationToken")
		err = p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders", params, nil, &resp)
	}
	if err != nil {
		return Page[ExternalOrder]{}, err
	}
	maxSeen := lvTime(c.Max)
	out := Page[ExternalOrder]{Items: make([]ExternalOrder, 0, len(resp.Orders))}
	for _, o := range resp.Orders {
		out.Items = append(out.Items, p.mapOrder(o))
		if t := lvTime(o.LastUpdatedTime); t.After(maxSeen) {
			maxSeen = t
		}
	}
	next := amzOrderCursor{After: c.After}
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	if resp.Pagination != nil && resp.Pagination.NextToken != "" {
		next.Token = resp.Pagination.NextToken
		out.HasMore = true
	} else {
		// the window is read: the next one starts where Amazon's window ended (lastUpdatedBefore) or at the
		// newest update seen; orders updated at exactly that instant are read again (imports are idempotent)
		start := lvTime(c.After)
		if t := lvTime(resp.LastUpdatedBefore); t.After(start) {
			start = t
		}
		if maxSeen.After(start) {
			start = maxSeen
		}
		next = amzOrderCursor{After: start.Format(time.RFC3339)}
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// GetOrder reads one order (webhook hint pull, fulfillment checks).
func (p *amzProvider) GetOrder(ctx context.Context, id string) (ExternalOrder, error) {
	o, err := p.getOrder(ctx, id)
	if err != nil {
		return ExternalOrder{}, err
	}
	return p.mapOrder(o), nil
}

func (p *amzProvider) getOrder(ctx context.Context, id string) (amzOrder, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return amzOrder{}, ErrNotFound
	}
	var resp struct {
		Order amzOrder `json:"order"`
	}
	if err := p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders/"+url.PathEscape(id),
		url.Values{"includedData": {p.amzIncluded()}}, nil, &resp); err != nil {
		return amzOrder{}, err
	}
	if resp.Order.OrderID == "" {
		return amzOrder{}, ErrNotFound
	}
	return resp.Order, nil
}

// amzCarriers maps carriers to Amazon's CarrierCode values; anything else is sent as "Other" with the name.
var amzCarriers = map[string]string{
	"ups": "UPS", "usps": "USPS", "fedex": "FedEx", "dhl": "DHL", "dhl express": "DHL", "royal mail": "Royal Mail",
	"dpd": "DPD", "hermes": "Hermes", "evri": "Evri", "gls": "GLS", "canada post": "Canada Post", "japan post": "Japan Post",
	"yamato": "Yamato Transport", "aramex": "Aramex", "blue dart": "Blue Dart", "delhivery": "Delhivery", "india post": "India Post",
	"australia post": "Australia Post", "sf express": "SF Express", "4px": "4PX", "yunexpress": "YunExpress", "cainiao": "Cainiao",
}

// CreateFulfillment confirms shipment of a merchant-fulfilled order (Orders API v0 confirmShipment). Amazon ships
// FBA orders itself. A retry with the same tracking number returns the existing package (idempotent).
func (p *amzProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	if strings.TrimSpace(in.TrackingNumber) == "" {
		return Fulfillment{}, apperr.Invalid("Amazon needs a tracking number", apperr.Field("tracking_number", "required", "Amazon needs a tracking number"))
	}
	o, err := p.getOrder(ctx, in.ExternalOrderID)
	if err != nil {
		return Fulfillment{}, err
	}
	if o.Fulfillment != nil && strings.EqualFold(o.Fulfillment.FulfilledBy, "AMAZON") {
		return Fulfillment{}, apperr.Unprocessable("channel_fulfils", "Amazon ships this order (FBA); no shipment confirmation is needed")
	}
	for _, pk := range o.Packages {
		if strings.EqualFold(strings.TrimSpace(pk.TrackingNumber), strings.TrimSpace(in.TrackingNumber)) {
			return Fulfillment{ExternalID: pk.PackageReferenceID, ExternalOrderID: o.OrderID, Status: "shipped", Carrier: pk.Carrier,
				TrackingNumber: pk.TrackingNumber, CreatedAt: lvTime(pk.ShipTime)}, nil
		}
	}
	want := map[string]bool{}
	for _, id := range in.LineIDs {
		want[id] = true
	}
	type item struct {
		OrderItemID string `json:"orderItemId"`
		Quantity    int64  `json:"quantity"`
	}
	var items []item
	for _, it := range o.OrderItems {
		if len(want) > 0 && !want[it.OrderItemID] {
			continue
		}
		q := it.QuantityOrdered
		if it.Fulfillment != nil {
			q = it.Fulfillment.QuantityUnfulfilled
			if q == 0 && it.Fulfillment.QuantityFulfilled == 0 {
				q = it.QuantityOrdered
			}
		}
		if q > 0 {
			items = append(items, item{OrderItemID: it.OrderItemID, Quantity: q})
		}
	}
	if len(items) == 0 {
		return Fulfillment{}, apperr.Unprocessable("nothing_to_ship", "every item of this Amazon order is already shipped or cancelled")
	}
	carrier, name := "Other", strings.TrimSpace(in.Carrier)
	if c, ok := amzCarriers[strings.ToLower(name)]; ok {
		carrier = c
	}
	pkg := map[string]any{"packageReferenceId": strconv.Itoa(len(o.Packages) + 1), "carrierCode": carrier,
		"trackingNumber": strings.TrimSpace(in.TrackingNumber), "shipDate": p.http.now().Format(time.RFC3339), "orderItems": items}
	if carrier == "Other" {
		pkg["carrierName"] = lvClean(orDefault(name, "Courier"), 60)
	}
	mp := o.SalesChannel.MarketplaceID
	if mp == "" {
		mp = p.primary.ID
	}
	if err := p.call(ctx, http.MethodPost, "/orders/v0/orders/"+url.PathEscape(o.OrderID)+"/shipmentConfirmation", nil,
		map[string]any{"marketplaceId": mp, "packageDetail": pkg}, nil); err != nil {
		return Fulfillment{}, err
	}
	return Fulfillment{ExternalID: pkg["packageReferenceId"].(string), ExternalOrderID: o.OrderID, Status: "shipped",
		Carrier: orDefault(name, carrier), TrackingNumber: strings.TrimSpace(in.TrackingNumber), TrackingURL: in.TrackingURL,
		CreatedAt: p.http.now()}, nil
}
