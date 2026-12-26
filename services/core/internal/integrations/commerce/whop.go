package commerce

import (
	"cmp"
	"context"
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
		return Grant{}, ErrUnauthorized.WithMessage("Whop refused the authorization (%s); reconnect", lvClean(cmp.Or(tr.Error, "unauthorized"), 40))
	case r.Status >= 400 || tr.Error != "":
		return Grant{}, apperr.Unprocessable("oauth_error", "Whop refused the token request: "+lvClean(cmp.Or(tr.Error, "HTTP "+strconv.Itoa(r.Status)), 60))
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
				Status: whopListingStatus(pr.Visibility), Variants: byProduct[pr.ID], UpdatedAt: lvTime(cmp.Or(pr.UpdatedAt, pr.CreatedAt))}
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
	status := cmp.Or(in.Status, ListingActive)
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
		cur := strings.ToLower(cmp.Or(v.Price.Currency, "USD"))
		body := map[string]any{"initial_price": json.Number(lvDecimal(v.Price.Minor, cur)), "currency": cur}
		if t := lvClean(cmp.Or(v.Title, in.Title), 30); t != "" {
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
			if err := p.c.call(ctx, http.MethodPost, "/variants", nil, body, "owletly-variant-"+cmp.Or(v.Ref, v.SKU), &got); err != nil {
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
