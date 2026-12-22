package commerce

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Whop live adapter (ADR-0025 §3; doc kb/architecture/integrations/whop.md). Whop sells digital products and
// memberships and collects the buyer's money (platform_collected, D-587).
//
//   - Connect: OAuth 2.1 + PKCE (S256) with OpenID Connect at https://api.whop.com/oauth/ (authorize, token with a
//     JSON body, revoke). Access tokens live 1 hour; refresh tokens ROTATE on every use (the new one is sealed).
//     A single business may instead connect with an Account API key (Grant.Extra["credential"] = "api_key").
//   - API: REST https://api.whop.com/api/v1, Bearer auth, pinned with the Api-Version-Date header; lists return
//     data + page_info (first / after cursors); money is {amount: "10.00" decimal string, currency, decimals}.
//   - Catalog: products (title ≤ 80, description ≤ 1500) and variants (the former plans: one-time or renewal
//     prices). owletly publishes one-time variants with unlimited stock (digital); existing renewal variants keep
//     their billing on update. No inventory capability.
//   - Orders: payments read as orders (lines from line_items); a paid digital payment is delivered by Whop at once
//     (status delivered, fulfilled by the channel); a payment with a shipping address is a physical order to ship.
//     Memberships map to their latest payment.
//   - Payouts: completed withdrawals (amount, fee, markup, net). Whop's per-payment processing fee is not part of
//     a withdrawal (see the doc's gaps).
//   - Webhooks: Standard Webhooks: HMAC-SHA256 over "{webhook-id}.{webhook-timestamp}.{raw body}" keyed with the
//     ws_ secret, base64 in webhook-signature ("v1,<sig>", space separated), timestamp within 5 minutes.

func init() {
	Register(PlatformWhop, Adapter{Provider: newWhop, Authorizer: newWhopAuth, Verifier: whopWebhooks{}})
}

const (
	whopDefaultBase = "https://api.whop.com"
	// whopAPIVersionDate pins request and response shapes (Api-Version-Date; the OpenAPI read on 2026-12-04).
	whopAPIVersionDate = "2026-12-04-1"
	// whopOrderLag re-reads the last hour of payments on every poll (a payment created open and paid minutes later
	// still arrives without its webhook).
	whopOrderLag      = time.Hour
	whopInitialWindow = 30 * 24 * time.Hour
)

// whopScopes are the OAuth scopes owletly requests: openid plus the permissions of the endpoints it calls
// (OpenAPI security requirements, 2026-12-04).
var whopScopes = []string{"openid", "company:basic:read", "access_pass:basic:read", "access_pass:create", "access_pass:update",
	"plan:basic:read", "plan:create", "plan:update", "payment:basic:read", "member:basic:read", "member:email:read", "payout:withdrawal:read"}

var whopVersionRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(-\d+)?$`)

// whopBizRe matches a Whop business (account) id; ids are case-sensitive.
var whopBizRe = regexp.MustCompile(`^biz_[A-Za-z0-9]{4,40}$`)

func whopBase(cfg Config) string {
	if cfg.BaseURL != "" {
		return strings.TrimRight(cfg.BaseURL, "/")
	}
	return whopDefaultBase
}

func whopVersion(app AppCredentials) string {
	if v := strings.TrimSpace(app.APIVersion); whopVersionRe.MatchString(v) {
		return v
	}
	return whopAPIVersionDate
}

// --- authorization ---------------------------------------------------------------------------------------------------

type whopAuth struct {
	http     lvHTTP
	base     string
	clientID string
	version  string
}

func newWhopAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" {
		return nil, lvNotConfigured(PlatformWhop, "the Whop app id (client_id) is not set (OWLETLY_WHOP_CLIENT_ID in the server environment, D-1676)")
	}
	return &whopAuth{http: newLVHTTP(PlatformWhop, cfg.Config), base: whopBase(cfg), clientID: strings.TrimSpace(cfg.App.ClientID),
		version: whopVersion(cfg.App)}, nil
}

// AuthorizeURL is Whop's consent page (PKCE S256 required). When the owner named a business (shop_domain "biz_…",
// case kept by connect) the token is scoped to it with company_id ("tokens are scoped to that account for the
// user", OAuth guide); otherwise the business is picked at Exchange.
func (a *whopAuth) AuthorizeURL(req AuthRequest) (string, error) {
	scopes := whopScopes
	for _, s := range req.Scopes { // only real Whop permissions (the profile's) replace ours
		if strings.Contains(s, ":") || s == "openid" {
			scopes = req.Scopes
			break
		}
	}
	nonce, err := NewState()
	if err != nil {
		return "", err
	}
	extra := map[string]string{"nonce": nonce}
	if biz := strings.TrimSpace(req.ShopDomain); whopBizRe.MatchString(biz) {
		extra["company_id"] = biz
	}
	o := OAuth2{AuthURL: a.base + "/oauth/authorize", ClientID: a.clientID, Scopes: scopes, PKCE: true, ExtraAuth: extra}
	req.Scopes = scopes
	return o.AuthorizeURL(req)
}

// whopToken posts to /oauth/token with a JSON body (the documented shape) and maps the answer.
func (a *whopAuth) whopToken(ctx context.Context, body map[string]string) (Grant, error) {
	b, _ := json.Marshal(body)
	r, err := a.http.do(ctx, lvRequest{Method: http.MethodPost, URL: a.base + "/oauth/token", Body: b, ContentType: "application/json"})
	if err != nil {
		return Grant{}, err
	}
	var tr TokenResponse
	_ = json.Unmarshal(r.Body, &tr)
	switch {
	case r.Status == http.StatusTooManyRequests || tr.Error == "rate_limit_exceeded":
		return Grant{}, lvStatusError(PlatformWhop, lvResponse{Status: http.StatusTooManyRequests, Header: r.Header}, a.http.now(), 0, "")
	case r.Status >= 500:
		return Grant{}, ikit.Unavailable("whop oauth", errors.New("HTTP "+strconv.Itoa(r.Status)))
	case tr.Error == "invalid_grant" || tr.Error == "invalid_client" || r.Status == http.StatusUnauthorized:
		return Grant{}, ErrUnauthorized.WithMessage("Whop refused the authorization (%s); reconnect", lvClean(orDefault(tr.Error, "unauthorized"), 40))
	case r.Status >= 400 || tr.Error != "":
		return Grant{}, apperr.Unprocessable("oauth_error", "Whop refused the token request: "+lvClean(orDefault(tr.Error, "HTTP "+strconv.Itoa(r.Status)), 60))
	case tr.AccessToken == "":
		return Grant{}, apperr.Unprocessable("oauth_bad_response", "Whop returned no access token")
	}
	return tr.Grant(a.http.now(), " "), nil
}

// Exchange trades the code (with the PKCE verifier) for tokens and picks the business to connect.
func (a *whopAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	if strings.TrimSpace(cb.Code) == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "Whop did not return an authorization code")
	}
	if cb.Verifier == "" {
		return Grant{}, errors.New("whop: PKCE verifier missing")
	}
	g, err := a.whopToken(ctx, map[string]string{"grant_type": "authorization_code", "code": cb.Code, "redirect_uri": cb.RedirectURI,
		"client_id": a.clientID, "code_verifier": cb.Verifier})
	if err != nil {
		return Grant{}, err
	}
	want := strings.TrimSpace(cb.ShopDomain)
	acct, err := whopPickAccount(ctx, whopClient{http: a.http, base: a.base, token: g.AccessToken, version: a.version}, want)
	if err != nil {
		return Grant{}, err
	}
	g.AccountID, g.AccountName = acct.ID, lvClean(acct.Title, 200)
	g.Extra = map[string]string{"credential": "oauth"}
	if whopBizRe.MatchString(want) && acct.ID == want {
		g.Extra["company_id"] = want // the authorization was scoped to this business: refresh must send it again
	}
	return g, nil
}

// Refresh renews the access token; Whop rotates the refresh token on every use (the old one stops working).
func (a *whopAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	if g.Extra["credential"] == "api_key" {
		return g, ErrUnsupported // API keys do not expire
	}
	if strings.TrimSpace(g.RefreshToken) == "" {
		return g, ErrUnauthorized.WithMessage("no Whop refresh token; reconnect the channel")
	}
	body := map[string]string{"grant_type": "refresh_token", "refresh_token": g.RefreshToken, "client_id": a.clientID}
	if c := g.Extra["company_id"]; c != "" {
		body["company_id"] = c // required when the authorization was scoped to a business
	}
	ng, err := a.whopToken(ctx, body)
	if err != nil {
		return g, err
	}
	return lvKeepGrant(g, ng), nil
}

// --- transport --------------------------------------------------------------------------------------------------------

type whopClient struct {
	http    lvHTTP
	base    string
	token   string
	version string
}

// whopPageInfo is the cursor block of every list.
type whopPageInfo struct {
	EndCursor   string `json:"end_cursor"`
	HasNextPage bool   `json:"has_next_page"`
}

func (c whopClient) call(ctx context.Context, method, path string, q url.Values, body any, idem string, out any) error {
	u := c.base + "/api/v1" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req := lvRequest{Method: method, URL: u, Header: http.Header{"Authorization": {"Bearer " + c.token}, "Api-Version-Date": {c.version}}}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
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
		var e struct {
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(r.Body, &e)
		msg := e.Message
		if e.Error != nil {
			msg = e.Error.Message
		}
		return lvStatusError(PlatformWhop, r, c.http.now(), 0, msg)
	}
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return lvDecode(PlatformWhop, r.Body, out)
}

type whopAccount struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Route    string `json:"route"`
	Country  string `json:"country"`
	Balances []struct {
		Currency string `json:"currency"`
	} `json:"balances"`
}

// whopPickAccount finds the connected business among those the token can read: the one the owner named (matched
// without regard to case, see AuthorizeURL), else the first.
func whopPickAccount(ctx context.Context, c whopClient, want string) (whopAccount, error) {
	var resp struct {
		Data []whopAccount `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/accounts", url.Values{"first": {"100"}}, nil, "", &resp); err != nil {
		return whopAccount{}, err
	}
	var first whopAccount
	for _, a := range resp.Data {
		if !strings.HasPrefix(a.ID, "biz_") {
			continue
		}
		if a.ID == want {
			return a, nil
		}
		if first.ID == "" {
			first = a
		}
	}
	if strings.HasPrefix(strings.ToLower(want), "biz_") {
		return whopAccount{}, apperr.Unprocessable("whop_business_not_found", "the Whop user does not manage the business "+lvClean(want, 40))
	}
	if first.ID == "" {
		return whopAccount{}, apperr.Unprocessable("whop_no_business", "the Whop user manages no business account to connect")
	}
	return first, nil
}

// whopMoney is Whop's exact money shape.
type whopMoney struct {
	Amount   json.Number `json:"amount"`
	Currency string      `json:"currency"`
}

func (m *whopMoney) minor(cur string) int64 {
	if m == nil {
		return 0
	}
	c := m.Currency
	if c == "" {
		c = cur
	}
	v, _ := lvMinor(string(m.Amount), c)
	return v
}

// --- the provider -----------------------------------------------------------------------------------------------------

type whopProvider struct {
	Unsupported
	c        whopClient
	account  string
	caps     Capabilities
	apiKey   bool
	refresh  string
	clientID string
}

func newWhop(cfg Config) (Provider, error) {
	g := cfg.Grant
	if strings.TrimSpace(g.AccessToken) == "" || !strings.HasPrefix(strings.TrimSpace(g.AccountID), "biz_") {
		return nil, lvNotConfigured(PlatformWhop, "the connection has no Whop credentials or business; reconnect it")
	}
	prof, _ := ProfileOf(PlatformWhop)
	return &whopProvider{c: whopClient{http: newLVHTTP(PlatformWhop, cfg.Config), base: whopBase(cfg), token: g.AccessToken, version: whopVersion(cfg.App)},
		account: strings.TrimSpace(g.AccountID), caps: prof.Capabilities, apiKey: g.Extra["credential"] == "api_key",
		refresh: g.RefreshToken, clientID: strings.TrimSpace(cfg.App.ClientID)}, nil
}

func (p *whopProvider) Platform() string           { return PlatformWhop }
func (p *whopProvider) Capabilities() Capabilities { return p.caps }

// Account reads the connected business.
func (p *whopProvider) Account(ctx context.Context) (AccountInfo, error) {
	var a whopAccount
	if err := p.c.call(ctx, http.MethodGet, "/accounts/"+url.PathEscape(p.account), nil, nil, "", &a); err != nil {
		return AccountInfo{}, err
	}
	cur := "USD"
	if len(a.Balances) > 0 && a.Balances[0].Currency != "" {
		cur = strings.ToUpper(a.Balances[0].Currency)
	}
	info := AccountInfo{ExternalID: a.ID, Name: lvClean(a.Title, 200), Currency: cur, Country: strings.ToUpper(a.Country)}
	if a.Route != "" {
		info.Domain = "whop.com/" + a.Route
	}
	return info, nil
}

// Revoke invalidates the refresh token at Whop (POST /oauth/revoke {token, client_id}); the access token expires
// within the hour. An Account API key is revoked by the owner in the Whop dashboard.
func (p *whopProvider) Revoke(ctx context.Context) error {
	if p.apiKey || p.refresh == "" || p.clientID == "" {
		return ErrUnsupported
	}
	b, _ := json.Marshal(map[string]string{"token": p.refresh, "client_id": p.clientID})
	r, err := p.c.http.do(ctx, lvRequest{Method: http.MethodPost, URL: p.c.base + "/oauth/revoke", Body: b, ContentType: "application/json"})
	if err != nil {
		return err
	}
	return lvStatusError(PlatformWhop, r, p.c.http.now(), 0, "")
}

// --- catalog ---------------------------------------------------------------------------------------------------------

type whopProduct struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
	Route       string `json:"route"`
	UpdatedAt   string `json:"updated_at"`
	CreatedAt   string `json:"created_at"`
}

type whopVariant struct {
	ID              string      `json:"id"`
	Title           string      `json:"title"`
	SKU             string      `json:"sku"`
	Currency        string      `json:"currency"`
	BillingType     string      `json:"billing_type"`
	InitialPrice    json.Number `json:"initial_price"`
	InitialPriceDue *whopMoney  `json:"initial_price_due"`
	RenewalPrice    json.Number `json:"renewal_price"`
	Stock           json.Number `json:"stock"`
	UnlimitedStock  bool        `json:"unlimited_stock"`
	Visibility      string      `json:"visibility"`
	PurchaseURL     string      `json:"purchase_url"`
	Product         *struct {
		ID string `json:"id"`
	} `json:"product"`
}

func whopListingStatus(v string) string {
	switch strings.ToLower(v) {
	case "hidden":
		return ListingPaused
	case "archived":
		return ListingArchived
	case "", "visible", "quick_link":
		return ListingActive
	}
	return ListingActive
}

func whopVisibility(status string) string {
	switch status {
	case ListingPaused, ListingDraft:
		return "hidden"
	case ListingArchived:
		return "archived"
	}
	return "visible"
}

func (v whopVariant) variant() Variant {
	cur := strings.ToUpper(v.Currency)
	var price int64
	switch {
	case v.InitialPriceDue != nil && string(v.InitialPriceDue.Amount) != "":
		price = v.InitialPriceDue.minor(cur)
		if cur == "" {
			cur = strings.ToUpper(v.InitialPriceDue.Currency)
		}
	case strings.EqualFold(v.BillingType, "renewal") && string(v.RenewalPrice) != "":
		price, _ = lvMinor(string(v.RenewalPrice), cur)
	default:
		price, _ = lvMinor(string(v.InitialPrice), cur)
	}
	out := Variant{ExternalID: v.ID, SKU: v.SKU, Title: lvClean(v.Title, 120), Price: money.New(price, cur)}
	if !v.UnlimitedStock && v.Stock != "" {
		if q, ok := lvWhole(string(v.Stock)); ok {
			q = max(q, 0)
			out.Available = &q
		}
	}
	if b := strings.ToLower(v.BillingType); b != "" {
		out.Options = map[string]string{"billing": b}
	}
	return out
}

// ListListings pages the business's products with their variants (one extra call per page for the variants).
func (p *whopProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	params := url.Values{"account_id": {p.account}, "first": {strconv.Itoa(lvLimit(q.Limit, 25, 100))}, "order": {"created_at"}, "direction": {"asc"}}
	if q.Cursor != "" {
		params.Set("after", string(q.Cursor))
	}
	var resp struct {
		Data     []whopProduct `json:"data"`
		PageInfo whopPageInfo  `json:"page_info"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/products", params, nil, "", &resp); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Items: make([]Listing, 0, len(resp.Data)), Next: q.Cursor}
	if len(resp.Data) > 0 {
		vq := url.Values{"account_id": {p.account}, "first": {"100"}}
		for _, pr := range resp.Data {
			vq.Add("product_ids", pr.ID)
		}
		var vs struct {
			Data []whopVariant `json:"data"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/variants", vq, nil, "", &vs); err != nil {
			return Page[Listing]{}, err
		}
		byProduct := map[string][]Variant{}
		for _, v := range vs.Data {
			if v.Product != nil {
				byProduct[v.Product.ID] = append(byProduct[v.Product.ID], v.variant())
			}
		}
		for _, pr := range resp.Data {
			l := Listing{ExternalID: pr.ID, Title: lvClean(pr.Title, 200), Description: lvClean(pr.Description, 1500),
				Status: whopListingStatus(pr.Visibility), Variants: byProduct[pr.ID], UpdatedAt: lvTime(orDefault(pr.UpdatedAt, pr.CreatedAt))}
			if pr.Route != "" {
				l.URL = "https://whop.com/" + pr.Route
			}
			if l.Variants == nil {
				l.Variants = []Variant{}
			}
			out.Items = append(out.Items, l)
		}
	}
	if resp.PageInfo.HasNextPage && resp.PageInfo.EndCursor != "" {
		out.Next, out.HasMore = Cursor(resp.PageInfo.EndCursor), true
	}
	return out, nil
}

// UpsertListing creates a product with one-time variants (Idempotency-Key per owletly ref, so a retried create
// returns the same object) or updates an existing product and its variants.
func (p *whopProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperr.Invalid(err.Error())
	}
	status := orDefault(in.Status, ListingActive)
	prodBody := map[string]any{"title": lvClean(in.Title, 80), "visibility": whopVisibility(status)}
	if in.Description != "" {
		prodBody["description"] = lvClean(in.Description, 1500)
	}
	var pr whopProduct
	if in.ExternalID == "" {
		prodBody["account_id"] = p.account
		prodBody["metadata"] = map[string]string{"owletly_ref": in.Ref}
		if err := p.c.call(ctx, http.MethodPost, "/products", nil, prodBody, "owletly-product-"+in.Ref, &pr); err != nil {
			return Listing{}, err
		}
	} else if err := p.c.call(ctx, http.MethodPatch, "/products/"+url.PathEscape(in.ExternalID), nil, prodBody, "", &pr); err != nil {
		return Listing{}, err
	}
	if pr.ID == "" {
		pr.ID = in.ExternalID
	}
	out := Listing{ExternalID: pr.ID, Title: in.Title, Description: in.Description, Status: status, Images: in.Images, UpdatedAt: p.c.http.now()}
	if pr.Route != "" {
		out.URL = "https://whop.com/" + pr.Route
	}
	for _, v := range in.Variants {
		cur := strings.ToLower(orDefault(v.Price.Currency, "USD"))
		body := map[string]any{"initial_price": json.Number(lvDecimal(v.Price.Minor, cur)), "currency": cur}
		if t := lvClean(orDefault(v.Title, in.Title), 30); t != "" {
			body["title"] = t
		}
		if v.SKU != "" {
			body["sku"] = lvClean(v.SKU, 100)
		}
		var got whopVariant
		if v.ExternalID == "" {
			body["account_id"], body["product_id"], body["billing_type"] = p.account, pr.ID, "one_time"
			body["unlimited_stock"], body["visibility"] = true, "visible"
			body["metadata"] = map[string]string{"owletly_ref": v.Ref}
			if err := p.c.call(ctx, http.MethodPost, "/variants", nil, body, "owletly-variant-"+orDefault(v.Ref, v.SKU), &got); err != nil {
				return Listing{}, err
			}
		} else if err := p.c.call(ctx, http.MethodPatch, "/variants/"+url.PathEscape(v.ExternalID), nil, body, "", &got); err != nil {
			return Listing{}, err
		}
		if got.ID == "" {
			got.ID = v.ExternalID
		}
		nv := Variant{ExternalID: got.ID, SKU: v.SKU, Title: v.Title, Options: v.Options, Price: money.New(v.Price.Minor, cur)}
		out.Variants = append(out.Variants, nv)
		if out.URL == "" && got.PurchaseURL != "" {
			out.URL = got.PurchaseURL
		}
	}
	return out, nil
}

// SetListingStatus hides (paused), shows (active) or archives a product.
func (p *whopProvider) SetListingStatus(ctx context.Context, id, status string) error {
	return p.c.call(ctx, http.MethodPatch, "/products/"+url.PathEscape(id), nil, map[string]any{"visibility": whopVisibility(status)}, "", nil)
}

// --- orders (payments) -------------------------------------------------------------------------------------------------

type whopPayment struct {
	ID              string     `json:"id"`
	AccountID       string     `json:"account_id"`
	Status          string     `json:"status"`
	Substatus       string     `json:"substatus"`
	Currency        string     `json:"currency"`
	Total           *whopMoney `json:"total"`
	AmountAfterFees *whopMoney `json:"amount_after_fees"` // what the account keeps: total less Whop's fees
	Subtotal        *whopMoney `json:"subtotal"`
	TaxAmount       *whopMoney `json:"tax_amount"`
	TaxBehavior     string     `json:"tax_behavior"`
	RefundedAmount  *whopMoney `json:"refunded_amount"`
	PaymentMethod   string     `json:"payment_method_type"`
	CreatedAt       string     `json:"created_at"`
	UpdatedAt       string     `json:"updated_at"`
	PaidAt          string     `json:"paid_at"`
	RefundedAt      string     `json:"refunded_at"`
	ProductID       string     `json:"product_id"`
	VariantID       string     `json:"variant_id"`
	MembershipID    string     `json:"membership_id"`
	CustomerEmail   string     `json:"customer_email"`
	CustomerPhone   string     `json:"customer_phone"`
	BillingReason   string     `json:"billing_reason"`
	ShipmentID      string     `json:"shipment_id"`
	ShippingAddress *struct {
		Name       string `json:"name"`
		Line1      string `json:"line1"`
		Line2      string `json:"line2"`
		City       string `json:"city"`
		State      string `json:"state"`
		PostalCode string `json:"postal_code"`
		Country    string `json:"country"`
	} `json:"shipping_address"`
	User *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"user"`
	LineItems []struct {
		ID             string      `json:"id"`
		Label          string      `json:"label"`
		ProductID      string      `json:"product_id"`
		VariantID      string      `json:"variant_id"`
		SKU            string      `json:"sku"`
		Quantity       json.Number `json:"quantity"`
		Subtotal       *whopMoney  `json:"subtotal"`
		DiscountAmount *whopMoney  `json:"discount_amount"`
	} `json:"line_items"`
}

// whopOrderStatus maps (status, substatus) and whether the order ships physically.
func whopOrderStatus(p whopPayment, physical bool) (status, payment string) {
	sub := strings.ToLower(p.Substatus)
	switch strings.ToLower(p.Status) {
	case "paid":
		switch sub {
		case "refunded", "auto_refunded", "dispute_lost", "resolution_lost":
			return OrderRefunded, PaymentRefunded
		case "partially_refunded":
			if physical {
				return OrderPaid, PaymentPartRef
			}
			return OrderDelivered, PaymentPartRef
		}
		if physical {
			return OrderPaid, PaymentPaid
		}
		return OrderDelivered, PaymentPaid // Whop grants the digital access at payment
	case "void", "uncollectible":
		return OrderCancelled, PaymentPending
	}
	return OrderPending, PaymentPending // draft, open, pending, authorized, unresolved
}

func (p *whopProvider) mapPayment(w whopPayment) ExternalOrder {
	cur := strings.ToUpper(w.Currency)
	if cur == "" && w.Total != nil {
		cur = strings.ToUpper(w.Total.Currency)
	}
	z := func(v int64) money.Amount { return money.New(v, cur) }
	physical := w.ShippingAddress != nil && w.ShippingAddress.Line1 != ""
	st, pay := whopOrderStatus(w, physical)
	o := ExternalOrder{ExternalID: w.ID, Number: w.ID, Status: st, PaymentStatus: pay, PaymentMethod: "whop", PlatformCollected: true,
		Currency: cur, FulfilledByChannel: !physical, PlacedAt: lvTime(orDefault(w.PaidAt, w.CreatedAt)), UpdatedAt: lvTime(orDefault(w.UpdatedAt, w.CreatedAt)),
		Shipping: z(0), Discount: z(0)}
	if w.PaymentMethod != "" {
		o.PaymentMethod = "whop:" + w.PaymentMethod
	}
	for i, li := range w.LineItems {
		qty, _ := lvWhole(string(li.Quantity))
		if qty <= 0 {
			qty = 1
		}
		total := li.Subtotal.minor(cur)
		unit, extra := lvSplitLine(total, qty)
		id := li.ID
		if id == "" {
			id = w.ID + "-" + strconv.Itoa(i+1)
		}
		o.Lines = append(o.Lines, ExternalLine{ExternalLineID: id, ExternalListingID: li.ProductID, ExternalVariantID: li.VariantID,
			SKU: li.SKU, Title: lvClean(li.Label, 300), Quantity: qty, UnitPrice: z(unit), Discount: z(li.DiscountAmount.minor(cur) + extra)})
	}
	if len(o.Lines) == 0 { // payments before item snapshots: the variant itself
		sub := w.Subtotal.minor(cur)
		if w.Subtotal == nil {
			sub = w.Total.minor(cur) - w.TaxAmount.minor(cur)
		}
		o.Lines = []ExternalLine{{ExternalLineID: w.ID + "-1", ExternalListingID: w.ProductID, ExternalVariantID: w.VariantID, Quantity: 1,
			UnitPrice: z(max(sub, 0)), Discount: z(0)}}
	}
	o.Tax = z(w.TaxAmount.minor(cur))
	o.Total = z(w.Total.minor(cur))
	o.Refunded = z(max(w.RefundedAmount.minor(cur), 0)) // partial refunds add up (ExternalOrder.Refunded)
	o.ChannelFee = z(0)
	if w.AmountAfterFees != nil && w.Total != nil { // Whop keeps its fee at payment: the balance gets amount_after_fees
		if fee := o.Total.Minor - w.AmountAfterFees.minor(cur); fee > 0 && fee <= o.Total.Minor {
			o.ChannelFee = z(fee)
		}
	}
	if w.Total != nil {
		// whatever the line items do not explain (a promo code on the whole payment) is the order discount
		sum := int64(0)
		for _, l := range o.Lines {
			sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
		}
		tax := o.Tax.Minor
		if strings.EqualFold(w.TaxBehavior, "inclusive") {
			tax = 0
		}
		if d := sum + tax - o.Total.Minor; d > 0 {
			o.Discount = z(d)
		}
	}
	if w.User != nil || w.CustomerEmail != "" {
		o.Customer = Customer{Email: lvClean(w.CustomerEmail, 200), Phone: lvClean(w.CustomerPhone, 40)}
		if w.User != nil {
			o.Customer.ExternalID = w.User.ID
			o.Customer.Name = lvClean(orDefault(w.User.Name, w.User.Username), 200)
		}
	} else {
		o.Customer = Customer{Masked: true}
	}
	if physical {
		a := w.ShippingAddress
		o.ShippingAddress = Address{Name: lvClean(a.Name, 200), Line1: lvClean(a.Line1, 300), Line2: lvClean(a.Line2, 300), City: lvClean(a.City, 120),
			Region: lvClean(a.State, 120), PostCode: lvClean(a.PostalCode, 20), Country: strings.ToUpper(a.Country), IsComplete: a.City != ""}
	}
	if st == OrderRefunded {
		o.CancelReason = "refunded on Whop"
	}
	return o
}

// whopOrderCursor: phase c reads new paid payments by created_after; phase r reads payments refunded after the
// refund watermark; After is the page cursor inside the current phase.
type whopOrderCursor struct {
	Phase    string `json:"p"`
	Created  string `json:"c"`
	Refunded string `json:"r"`
	After    string `json:"a,omitempty"`
	Max      string `json:"m,omitempty"`
}

// ListOrders pages paid payments (oldest first), then payments refunded since the last pass. The first sync looks
// back 30 days; every poll re-reads the last hour (idempotent imports).
func (p *whopProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	var c whopOrderCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[ExternalOrder]{}, err
	}
	now := p.c.http.now()
	if lvTime(c.Created).IsZero() {
		start := now.Add(-whopInitialWindow).Format(time.RFC3339)
		c = whopOrderCursor{Phase: "c", Created: start, Refunded: start}
	}
	if c.Phase != "r" {
		c.Phase = "c"
	}
	params := url.Values{"account_id": {p.account}, "first": {strconv.Itoa(lvLimit(q.Limit, 50, 100))}, "order": {"created_at"}, "direction": {"asc"}}
	if c.Phase == "c" {
		params.Set("created_after", c.Created)
		params.Add("statuses", "paid")
	} else {
		params.Set("refunded_after", c.Refunded)
	}
	if c.After != "" {
		params.Set("after", c.After)
	}
	var resp struct {
		Data     []whopPayment `json:"data"`
		PageInfo whopPageInfo  `json:"page_info"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/payments", params, nil, "", &resp); err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{Items: make([]ExternalOrder, 0, len(resp.Data))}
	maxSeen := lvTime(c.Max)
	for _, w := range resp.Data {
		out.Items = append(out.Items, p.mapPayment(w))
		t := lvTime(w.CreatedAt)
		if c.Phase == "r" {
			t = lvTime(w.RefundedAt)
		}
		if t.After(maxSeen) {
			maxSeen = t
		}
	}
	next := c
	next.Max = ""
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	switch {
	case resp.PageInfo.HasNextPage && resp.PageInfo.EndCursor != "":
		next.After, out.HasMore = resp.PageInfo.EndCursor, true
	case c.Phase == "c":
		// new payments read: move the watermark (keeping the lag) and read refunds now
		next.Created = whopWatermark(lvTime(c.Created), maxSeen, now)
		next.Phase, next.After, next.Max, out.HasMore = "r", "", "", true
	default:
		next.Refunded = whopWatermark(lvTime(c.Refunded), maxSeen, now)
		next.Phase, next.After, next.Max = "c", "", ""
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// whopWatermark advances a window start to the newest item seen, but never past now − lag.
func whopWatermark(start, seen, now time.Time) string {
	if seen.After(start) {
		start = seen
	}
	if limit := now.Add(-whopOrderLag); start.After(limit) {
		start = limit
	}
	return start.UTC().Format(time.RFC3339)
}

// GetOrder reads a payment (pay_), a membership's latest payment (mem_) or a refund's payment (rf_): webhooks name
// any of them.
func (p *whopProvider) GetOrder(ctx context.Context, id string) (ExternalOrder, error) {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return ExternalOrder{}, ErrNotFound
	case strings.HasPrefix(id, "mem_"):
		var resp struct {
			Data []whopPayment `json:"data"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/payments", url.Values{"account_id": {p.account}, "membership_id": {id}, "first": {"1"},
			"order": {"created_at"}, "direction": {"desc"}}, nil, "", &resp); err != nil {
			return ExternalOrder{}, err
		}
		if len(resp.Data) == 0 {
			return ExternalOrder{}, ErrNotFound // a free membership: nothing was sold
		}
		return p.mapPayment(resp.Data[0]), nil
	case strings.HasPrefix(id, "rf_"):
		var rf struct {
			PaymentID string `json:"payment_id"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/refunds/"+url.PathEscape(id), nil, nil, "", &rf); err != nil {
			return ExternalOrder{}, err
		}
		if rf.PaymentID == "" {
			return ExternalOrder{}, ErrNotFound
		}
		id = rf.PaymentID
	}
	var w whopPayment
	if err := p.c.call(ctx, http.MethodGet, "/payments/"+url.PathEscape(id), nil, nil, "", &w); err != nil {
		return ExternalOrder{}, err
	}
	if w.AccountID != "" && w.AccountID != p.account {
		return ExternalOrder{}, ErrNotFound // another business's payment
	}
	return p.mapPayment(w), nil
}

// --- payouts ---------------------------------------------------------------------------------------------------------

type whopPayout struct {
	ID         string `json:"id"`
	Amount     string `json:"amount"`
	FeeAmount  string `json:"fee_amount"`
	MarkupFee  string `json:"markup_fee"`
	NetAmount  string `json:"net_amount"`
	FeePaidBy  string `json:"fee_paid_by"`
	Currency   string `json:"currency"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	ArrivalEst string `json:"estimated_arrival"`
}

// whopPayoutFinal reports whether a withdrawal's amounts and outcome are final (completed = money reached the bank).
func whopPayoutFinal(status string) (final, paid bool) {
	switch strings.ToLower(status) {
	case "completed":
		return true, true
	case "reversed", "canceled", "failed", "denied":
		return true, false
	}
	return false, false // requested, in_review, processing
}

func (w whopPayout) payout() (Payout, error) {
	cur := strings.ToUpper(w.Currency)
	gross, err := lvMinor(w.Amount, cur)
	if err != nil {
		return Payout{}, err
	}
	var fees int64
	if !strings.EqualFold(w.FeePaidBy, "platform") {
		f1, _ := lvMinor(w.FeeAmount, cur)
		f2, _ := lvMinor(w.MarkupFee, cur)
		fees = max(f1+f2, 0)
	}
	net := gross - fees
	if w.NetAmount != "" {
		if v, err := lvMinor(w.NetAmount, cur); err == nil {
			net = v
		}
	}
	m := func(v int64) money.Amount { return money.New(v, cur) }
	po := Payout{ExternalID: w.ID, Status: PayoutPaidOut, Currency: cur, Gross: m(gross), Fees: m(fees), Shipping: m(0), Refunds: m(0),
		Adjustments: m(net - (gross - fees)), Net: m(net), PaidAt: lvTimePtr(orDefault(w.ArrivalEst, w.CreatedAt))}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: m(gross), Description: "Whop balance withdrawn"}}
	if fees > 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutFee, Amount: m(-fees), Description: "Whop payout fee"})
	}
	if po.Adjustments.Minor != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments, Description: "payout adjustment"})
	}
	return po, nil
}

// whopPayoutCursor: created_after window start, page cursor, the oldest non-final withdrawal seen in this scan, and
// the floor (the first scan's window start: a recheck never reads further back).
type whopPayoutCursor struct {
	After   string `json:"a"`
	Page    string `json:"p,omitempty"`
	Pending string `json:"o,omitempty"`
	Max     string `json:"m,omitempty"`
	Floor   string `json:"f,omitempty"`
}

// whopPayoutRecheck is how far back every scan re-reads withdrawals: a completed withdrawal Whop reverses later
// (status reversed) is returned again with its new status so connect reverses the posting (2026-12-05 review: the
// window moved past it and the reversal never reached books).
const whopPayoutRecheck = 14 * 24 * time.Hour

// ListPayouts returns completed withdrawals and final withdrawals that did not pay out (reversed, canceled, failed,
// denied → PayoutFailed: connect books nothing for them and reverses a posting whose withdrawal was reversed later).
// Pending withdrawals are held back until final. Every scan re-reads the last whopPayoutRecheck days.
func (p *whopProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	var c whopPayoutCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[Payout]{}, err
	}
	now := p.c.http.now()
	if lvTime(c.After).IsZero() {
		start := now.Add(-amzPayoutWindow).Format(time.RFC3339)
		c = whopPayoutCursor{After: start, Floor: start}
	}
	after := c.After
	if c.Page == "" { // a new scan: re-read the recheck window (never before the first scan's window)
		re := now.Add(-whopPayoutRecheck)
		if f := lvTime(c.Floor); !f.IsZero() && re.Before(f) {
			re = f
		}
		if a := lvTime(after); !lvTime(c.Floor).IsZero() && re.Before(a) {
			after = re.UTC().Format(time.RFC3339)
		}
	}
	params := url.Values{"account_id": {p.account}, "created_after": {after}, "first": {strconv.Itoa(lvLimit(q.Limit, 50, 100))}}
	if c.Page != "" {
		params.Set("after", c.Page)
	}
	var resp struct {
		Data     []whopPayout `json:"data"`
		PageInfo whopPageInfo `json:"page_info"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/payouts", params, nil, "", &resp); err != nil {
		return Page[Payout]{}, err
	}
	pending, maxSeen := lvTime(c.Pending), lvTime(c.Max)
	out := Page[Payout]{}
	for _, w := range resp.Data {
		at := lvTime(w.CreatedAt)
		if at.After(maxSeen) {
			maxSeen = at
		}
		final, paid := whopPayoutFinal(w.Status)
		if !final {
			if !at.IsZero() && (pending.IsZero() || at.Before(pending)) {
				pending = at
			}
			continue
		}
		po, err := w.payout()
		if err != nil {
			continue
		}
		if !paid {
			po.Status = PayoutFailed // never reached the bank (or came back): connect posts nothing / reverses
		}
		out.Items = append(out.Items, po)
	}
	next := whopPayoutCursor{After: c.After, Floor: c.Floor}
	if !pending.IsZero() {
		next.Pending = pending.Format(time.RFC3339)
	}
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	if resp.PageInfo.HasNextPage && resp.PageInfo.EndCursor != "" {
		next.Page, out.HasMore = resp.PageInfo.EndCursor, true
	} else {
		start := lvTime(c.After)
		switch {
		case !pending.IsZero():
			start = pending.Add(-time.Second) // created_after: keep the oldest pending withdrawal inside the window
		case maxSeen.After(start):
			start = maxSeen
		}
		next = whopPayoutCursor{After: start.Format(time.RFC3339), Floor: c.Floor}
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// --- webhooks (Standard Webhooks) ---------------------------------------------------------------------------------------

type whopWebhooks struct{}

// whopKey derives the HMAC key: the ws_ secret's own bytes (Whop's helper), or the base64 key of a Standard
// Webhooks whsec_ secret.
func whopKey(secret string) []byte {
	if rest, ok := strings.CutPrefix(secret, "whsec_"); ok {
		if k, err := base64.StdEncoding.DecodeString(rest); err == nil {
			return k
		}
	}
	return []byte(secret)
}

// whopSign returns the webhook-signature value of a delivery (tests, docs).
func whopSign(secret, id string, ts int64, body []byte) string {
	m := hmac.New(sha256.New, whopKey(secret))
	m.Write([]byte(id + "." + strconv.FormatInt(ts, 10) + "."))
	m.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// whopTopics maps Whop event types to normalised topics (unknown types stay "whop.<type>": stored, not acted on).
var whopTopics = map[string]string{
	"payment.succeeded": TopicOrderCreated, "payment.created": TopicOrderUpdated, "payment.pending": TopicOrderUpdated,
	"payment.failed": TopicOrderUpdated, "payment.canceled": TopicOrderUpdated, "payment.authorized": TopicOrderUpdated,
	"refund.created": TopicOrderUpdated, "refund.updated": TopicOrderUpdated, "dispute.created": TopicOrderUpdated,
	"dispute.updated": TopicOrderUpdated, "membership.activated": TopicOrderCreated, "membership.updated": TopicOrderUpdated,
	"payout.created": TopicPayoutCreated, "payout.updated": TopicPayoutCreated, "payout.reversed": TopicPayoutCreated,
	"product.created": TopicListingUpdated, "product.updated": TopicListingUpdated, "product.published": TopicListingUpdated,
	"product.unpublished": TopicListingUpdated, "product.deleted": TopicListingDeleted, "app_installation.deleted": TopicAppUninstalled,
}

// VerifyWebhook checks webhook-signature over "{webhook-id}.{webhook-timestamp}.{raw body}" in constant time and
// the timestamp window, then reads the envelope ({id, type, timestamp, account_id | company_id, data}).
func (whopWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	id := strings.TrimSpace(req.Header.Get("webhook-id"))
	tsRaw := strings.TrimSpace(req.Header.Get("webhook-timestamp"))
	sigs := strings.Fields(req.Header.Get("webhook-signature"))
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if id == "" || err != nil || ts <= 0 || len(sigs) == 0 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	matched := false
	for _, s := range req.Secrets {
		if s == "" {
			continue
		}
		m := hmac.New(sha256.New, whopKey(s))
		m.Write([]byte(id + "." + tsRaw + "."))
		m.Write(req.Body)
		want := m.Sum(nil)
		for _, sig := range sigs {
			v, b64, ok := strings.Cut(sig, ",")
			if !ok || v != "v1" {
				continue
			}
			got, err := base64.StdEncoding.DecodeString(b64)
			if err == nil && hmac.Equal(got, want) {
				matched = true
			}
		}
	}
	if !matched {
		return WebhookEvent{}, ErrInvalidSignature
	}
	at := time.Unix(ts, 0).UTC()
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	if !WithinWindow(at, now, req.Tolerance) {
		return WebhookEvent{}, ErrSignatureExpired
	}
	var env struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		AccountID string `json:"account_id"`
		CompanyID string `json:"company_id"`
		Data      struct {
			ID           string `json:"id"`
			PaymentID    string `json:"payment_id"`
			AccountID    string `json:"account_id"`
			CompanyID    string `json:"company_id"`
			MembershipID string `json:"membership_id"`
			Payment      *struct {
				ID string `json:"id"`
			} `json:"payment"`
		} `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &env); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_webhook", "unreadable Whop webhook body")
	}
	ev := WebhookEvent{ID: id, Platform: PlatformWhop, Topic: whopTopics[env.Type], ObjectID: env.Data.ID, OccurredAt: at, Verified: true,
		AccountID: orDefault(env.AccountID, orDefault(env.CompanyID, orDefault(env.Data.AccountID, env.Data.CompanyID)))}
	if ev.Topic == "" {
		ev.Topic = "whop." + lvClean(env.Type, 60)
	}
	if t := lvTime(env.Timestamp); !t.IsZero() {
		ev.OccurredAt = t
	}
	switch {
	case strings.HasPrefix(env.Type, "refund."), strings.HasPrefix(env.Type, "dispute."):
		switch {
		case env.Data.PaymentID != "":
			ev.ObjectID = env.Data.PaymentID
		case env.Data.Payment != nil && env.Data.Payment.ID != "":
			ev.ObjectID = env.Data.Payment.ID
		}
	}
	return ev, nil
}
