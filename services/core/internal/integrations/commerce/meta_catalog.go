package commerce

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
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
	return AccountInfo{ExternalID: orDefault(k.ID, p.catalog), Name: name}, nil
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

// --- items -------------------------------------------------------------------------------------------------------

// mcPrice renders "1850.00 BDT" (amount, space, ISO 4217 code; period decimal separator).
func mcPrice(a money.Amount) string {
	return lvDecimal(a.Minor, a.Currency) + " " + strings.ToUpper(a.Currency)
}

var mcPriceRe = regexp.MustCompile(`[0-9][0-9,]*(\.[0-9]+)?`)

// mcParsePrice reads the formatted price Graph returns on product items ("৳1,850.00", "BDT1,850.00", "1850.00 BDT").
func mcParsePrice(formatted, currency string) money.Amount {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		for _, f := range strings.Fields(formatted) {
			if len(f) == 3 && strings.ToUpper(f) == f && f[0] >= 'A' && f[0] <= 'Z' {
				cur = f
			}
		}
	}
	if cur == "" {
		cur = "BDT"
	}
	m := mcPriceRe.FindString(formatted)
	v, err := lvMinor(strings.ReplaceAll(m, ",", ""), cur)
	if err != nil {
		v = 0
	}
	return money.New(v, cur)
}

func mcAvailability(q *int64) string {
	if q != nil && *q <= 0 {
		return "out of stock"
	}
	return "in stock"
}

var mcGTINRe = regexp.MustCompile(`^[0-9]{8,14}$`)

// itemData builds one PRODUCT_ITEM data map for a variant.
func (p *mcProvider) itemData(in ListingInput, v VariantInput, link string) (map[string]any, error) {
	rid := strings.TrimSpace(orDefault(v.SKU, v.Ref))
	if rid == "" || len(rid) > 100 || strings.Contains(rid, ",") {
		return nil, apperr.Invalid("Meta needs a retailer id (the SKU, at most 100 characters, no commas) for every variant")
	}
	title := lvClean(in.Title, 200)
	if v.Title != "" && len(in.Variants) > 1 {
		title = lvClean(in.Title+" - "+v.Title, 200)
	}
	desc := lvStripHTML(in.Description, 9999)
	if desc == "" {
		desc = title
	}
	brand := lvClean(orDefault(v.Options["brand"], p.brand), 100)
	if brand == "" {
		brand = title
	}
	d := map[string]any{"id": rid, "title": title, "description": desc, "availability": mcAvailability(v.Quantity), "condition": "new",
		"price": mcPrice(v.Price), "link": link, "brand": brand, "status": "active"}
	if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
		d["price"], d["sale_price"] = mcPrice(*v.CompareAt), mcPrice(v.Price)
	}
	if len(in.Images) > 0 {
		d["image_link"] = in.Images[0].URL
		var more []string
		for _, im := range in.Images[1:min(len(in.Images), 21)] {
			more = append(more, im.URL)
		}
		if len(more) > 0 {
			d["additional_image_link"] = strings.Join(more, ",")
		}
	}
	if len(in.Variants) > 1 {
		d["item_group_id"] = lvClean(in.Ref, 100)
	}
	if v.Quantity != nil {
		d["quantity_to_sell_on_facebook"] = max(*v.Quantity, 0)
	}
	if c := v.Options["color"]; c != "" {
		d["color"] = lvClean(c, 200)
	}
	if s := v.Options["size"]; s != "" {
		d["size"] = lvClean(s, 200)
	}
	if b := strings.TrimSpace(v.Barcode); mcGTINRe.MatchString(b) {
		d["gtin"] = b
	}
	if in.Status == ListingPaused || in.Status == ListingArchived {
		d["status"] = "archived"
	}
	return d, nil
}

type mcBatchReq struct {
	Method string         `json:"method"`
	Data   map[string]any `json:"data"`
}

type mcItemMessage struct {
	Message string `json:"message"`
}

type mcValidation struct {
	RetailerID string          `json:"retailer_id"`
	Errors     []mcItemMessage `json:"errors"`
	Warnings   []mcItemMessage `json:"warnings"`
}

type mcBatchResp struct {
	Handles          []string       `json:"handles"`
	ValidationStatus []mcValidation `json:"validation_status"`
}

// batch sends one items_batch call (allowUpsert false for partial updates: an update of an unknown item must not
// create an item with stock fields only).
func (p *mcProvider) batch(ctx context.Context, reqs []mcBatchReq, allowUpsert bool) (mcBatchResp, error) {
	var out mcBatchResp
	err := p.c.call(ctx, http.MethodPost, url.PathEscape(p.catalog)+"/items_batch", nil,
		map[string]any{"item_type": "PRODUCT_ITEM", "allow_upsert": allowUpsert, "requests": reqs}, &out)
	return out, err
}

// MetaItemIssue is one item problem Meta reported (batch validation or processing), surfaced as a listing issue.
type MetaItemIssue struct {
	RetailerID string `json:"retailer_id"`
	Severity   string `json:"severity"` // error | warning
	Message    string `json:"message"`
	Line       int    `json:"line,omitempty"`
}

// MetaBatchStatus is check_batch_request_status for one handle.
type MetaBatchStatus struct {
	Handle      string          `json:"handle"`
	Status      string          `json:"status"` // dispatched | in_progress | finished | error
	ErrorsTotal int             `json:"errors_total_count"`
	Issues      []MetaItemIssue `json:"issues,omitempty"`
}

// Finished reports whether Meta is done with the batch.
func (s MetaBatchStatus) Finished() bool { return s.Status == "finished" || s.Status == "error" }

// BatchStatus polls one batch (connect can call it through a type assertion:
// p.(interface{ BatchStatus(ctx, handle) (commerce.MetaBatchStatus, error) })).
func (p *mcProvider) BatchStatus(ctx context.Context, handle string) (MetaBatchStatus, error) {
	var resp struct {
		Data []struct {
			Status      string `json:"status"`
			ErrorsTotal int    `json:"errors_total_count"`
			Errors      []struct {
				Line    int    `json:"line"`
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"errors"`
			Warnings []struct {
				Line    int    `json:"line"`
				ID      string `json:"id"`
				Message string `json:"message"`
			} `json:"warnings"`
			Handle string `json:"handle"`
		} `json:"data"`
	}
	if err := p.c.call(ctx, http.MethodGet, url.PathEscape(p.catalog)+"/check_batch_request_status", url.Values{"handle": {handle}}, nil, &resp); err != nil {
		return MetaBatchStatus{}, err
	}
	out := MetaBatchStatus{Handle: handle}
	for _, d := range resp.Data {
		out.Status, out.ErrorsTotal = d.Status, out.ErrorsTotal+d.ErrorsTotal
		for _, e := range d.Errors {
			out.Issues = append(out.Issues, MetaItemIssue{RetailerID: e.ID, Severity: "error", Message: lvClean(e.Message, 300), Line: e.Line})
		}
		for _, w := range d.Warnings {
			out.Issues = append(out.Issues, MetaItemIssue{RetailerID: w.ID, Severity: "warning", Message: lvClean(w.Message, 300), Line: w.Line})
		}
	}
	return out, nil
}

func validationIssues(v []mcValidation) []MetaItemIssue {
	var out []MetaItemIssue
	for _, x := range v {
		for _, e := range x.Errors {
			out = append(out, MetaItemIssue{RetailerID: x.RetailerID, Severity: "error", Message: lvClean(e.Message, 300)})
		}
		for _, w := range x.Warnings {
			out = append(out, MetaItemIssue{RetailerID: x.RetailerID, Severity: "warning", Message: lvClean(w.Message, 300)})
		}
	}
	return out
}

func issueErrorsFor(issues []MetaItemIssue, rid string) []string {
	var out []string
	for _, is := range issues {
		if is.RetailerID == rid && is.Severity == "error" {
			out = append(out, is.Message)
		}
	}
	return out
}

// UpsertListing upserts one item per variant (UPDATE with allow_upsert), grouped by item_group_id. Items Meta
// refuses are reported: all refused → an error with Meta's messages; some refused → the listing without them.
// Processing is asynchronous: one status check right away; still in progress → the listing is a draft.
func (p *mcProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperr.Invalid(err.Error())
	}
	link := strings.TrimSpace(in.CheckoutURL)
	if u, err := url.Parse(link); err != nil || u.Scheme != "https" || u.Host == "" {
		return Listing{}, apperr.Invalid("Meta needs the product's https checkout link (Shops send buyers to the seller's own checkout)")
	}
	if len(in.Variants) > mcBatchSize {
		return Listing{}, apperr.Invalid("too many variants for one Meta item group")
	}
	reqs := make([]mcBatchReq, 0, len(in.Variants))
	rids := make([]string, 0, len(in.Variants))
	for _, v := range in.Variants {
		vlink := link
		if u, err := url.Parse(strings.TrimSpace(v.CheckoutURL)); err == nil && u.Scheme == "https" && u.Host != "" {
			vlink = u.String() // the variant's own landing link (the buyer lands on the size they picked)
		}
		d, err := p.itemData(in, v, vlink)
		if err != nil {
			return Listing{}, err
		}
		reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: d})
		rids = append(rids, d["id"].(string))
	}
	resp, err := p.batch(ctx, reqs, true)
	if err != nil {
		return Listing{}, err
	}
	issues := validationIssues(resp.ValidationStatus)
	status := ListingDraft
	if len(resp.Handles) > 0 {
		if st, err := p.BatchStatus(ctx, resp.Handles[0]); err == nil {
			issues = append(issues, st.Issues...)
			if st.Finished() {
				status = ListingActive
			}
		} else if errors.Is(err, ErrUnauthorized) {
			return Listing{}, err
		}
	}
	out := Listing{Title: in.Title, Description: in.Description, Status: status, Images: in.Images, URL: link, UpdatedAt: p.c.http.now()}
	var kept []string
	var refused []string
	for i, v := range in.Variants {
		if errs := issueErrorsFor(issues, rids[i]); len(errs) > 0 {
			refused = append(refused, rids[i]+": "+strings.Join(errs, "; "))
			continue
		}
		kept = append(kept, rids[i])
		out.Variants = append(out.Variants, Variant{ExternalID: rids[i], SKU: v.SKU, Barcode: v.Barcode, Title: v.Title, Options: v.Options,
			Price: v.Price, CompareAt: v.CompareAt, Available: v.Quantity})
	}
	if len(kept) == 0 {
		return Listing{}, apperr.Unprocessable("meta_catalog_rejected", "Meta refused the product"+lvSuffix(strings.Join(refused, " | ")))
	}
	if in.Status == ListingPaused || in.Status == ListingArchived {
		out.Status = ListingPaused
	}
	out.ExternalID = strings.Join(kept, ",")
	return out, nil
}

// SetListingStatus archives (paused / archived) or re-activates every item of a listing.
func (p *mcProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	st := "active"
	if status == ListingPaused || status == ListingArchived {
		st = "archived"
	}
	var reqs []mcBatchReq
	for _, id := range strings.Split(externalListingID, ",") {
		if id = strings.TrimSpace(id); id != "" {
			reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: map[string]any{"id": id, "status": st}})
		}
	}
	if len(reqs) == 0 {
		return ErrNotFound
	}
	resp, err := p.batch(ctx, reqs, false)
	if err != nil {
		return err
	}
	if issues := validationIssues(resp.ValidationStatus); len(issues) > 0 {
		for _, is := range issues {
			if is.Severity == "error" {
				return apperr.Unprocessable("channel_rejected", "Meta rejected the status change"+lvSuffix(is.RetailerID+": "+is.Message))
			}
		}
	}
	return nil
}

// SetInventory sets quantity_to_sell_on_facebook and availability per item (one items_batch call per 1,000
// updates). An item Meta does not know is a permanent failure for that variant.
func (p *mcProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	out := make([]InventoryResult, 0, len(updates))
	for start := 0; start < len(updates); start += mcBatchSize {
		chunk := updates[start:min(start+mcBatchSize, len(updates))]
		var reqs []mcBatchReq
		idx := map[string][]int{}
		base := len(out)
		for i, u := range chunk {
			id := strings.TrimSpace(u.ExternalVariantID)
			q := max(u.Available, 0)
			out = append(out, InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: q})
			if id == "" {
				out[base+i].Error, out[base+i].Permanent = "no Meta retailer id", true
				continue
			}
			idx[id] = append(idx[id], base+i)
			reqs = append(reqs, mcBatchReq{Method: "UPDATE", Data: map[string]any{"id": id, "quantity_to_sell_on_facebook": q,
				"availability": mcAvailability(&q)}})
		}
		if len(reqs) == 0 {
			continue
		}
		resp, err := p.batch(ctx, reqs, false)
		if err != nil {
			return nil, err
		}
		for _, is := range validationIssues(resp.ValidationStatus) {
			if is.Severity != "error" {
				continue
			}
			for _, i := range idx[is.RetailerID] {
				out[i].Error, out[i].Permanent = is.Message, true
			}
		}
	}
	return out, nil
}

// ListListings pages the catalog's items (GET /{catalog-id}/products), grouping the variants of an item group
// within the page; a listing's external id is its retailer ids joined by commas.
func (p *mcProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	params := url.Values{"fields": {"id,retailer_id,retailer_product_group_id,name,description,availability,price,sale_price,currency,url,image_url,additional_image_urls,inventory,color,size,gtin,visibility"},
		"limit": {strconv.Itoa(lvLimit(q.Limit, 100, 500))}}
	if q.Cursor != "" {
		params.Set("after", string(q.Cursor))
	}
	var resp struct {
		Data []struct {
			ID           string   `json:"id"`
			RetailerID   string   `json:"retailer_id"`
			Group        string   `json:"retailer_product_group_id"`
			Name         string   `json:"name"`
			Description  string   `json:"description"`
			Availability string   `json:"availability"`
			Price        string   `json:"price"`
			SalePrice    string   `json:"sale_price"`
			Currency     string   `json:"currency"`
			URL          string   `json:"url"`
			ImageURL     string   `json:"image_url"`
			MoreImages   []string `json:"additional_image_urls"`
			Inventory    *int64   `json:"inventory"`
			Color        string   `json:"color"`
			Size         string   `json:"size"`
			GTIN         string   `json:"gtin"`
			Visibility   string   `json:"visibility"`
		} `json:"data"`
		Paging struct {
			Cursors struct {
				After string `json:"after"`
			} `json:"cursors"`
			Next string `json:"next"`
		} `json:"paging"`
	}
	if err := p.c.call(ctx, http.MethodGet, url.PathEscape(p.catalog)+"/products", params, nil, &resp); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: q.Cursor}
	idx := map[string]int{}
	for _, it := range resp.Data {
		rid := orDefault(it.RetailerID, it.ID)
		v := Variant{ExternalID: rid, SKU: it.RetailerID, Barcode: it.GTIN, Price: mcParsePrice(it.Price, it.Currency), Available: it.Inventory}
		if it.SalePrice != "" {
			if sp := mcParsePrice(it.SalePrice, it.Currency); sp.Minor > 0 && sp.Minor < v.Price.Minor {
				compare := v.Price
				v.Price, v.CompareAt = sp, &compare
			}
		}
		opts := map[string]string{}
		if it.Color != "" {
			opts["color"] = it.Color
		}
		if it.Size != "" {
			opts["size"] = it.Size
		}
		if len(opts) > 0 {
			v.Options = opts
		}
		status := ListingActive
		if it.Visibility == "staging" || it.Availability == "out of stock" {
			status = ListingPaused
		}
		key := it.Group
		if key == "" {
			key = "\x00" + rid
		}
		if i, ok := idx[key]; ok {
			l := &out.Items[i]
			l.ExternalID += "," + rid
			l.Variants = append(l.Variants, v)
			if status == ListingActive {
				l.Status = ListingActive
			}
			continue
		}
		l := Listing{ExternalID: rid, Title: lvClean(it.Name, 200), Description: lvClean(it.Description, 5000), Status: status, URL: it.URL,
			Variants: []Variant{v}}
		if it.ImageURL != "" {
			l.Images = append(l.Images, Image{URL: it.ImageURL})
		}
		for _, im := range it.MoreImages {
			l.Images = append(l.Images, Image{URL: im})
		}
		idx[key] = len(out.Items)
		out.Items = append(out.Items, l)
	}
	if resp.Paging.Next != "" && resp.Paging.Cursors.After != "" {
		out.Next, out.HasMore = Cursor(resp.Paging.Cursors.After), true
	}
	return out, nil
}

// --- product sets ------------------------------------------------------------------------------------------------

// MetaProductSet is a product set (a collection Shops and ads show).
type MetaProductSet struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	RetailerIDs []string `json:"retailer_ids"`
}

// UpsertProductSet creates a product set (existingID "") or replaces its filter; the filter matches retailer ids
// ({"retailer_id": {"is_any": [...]}}). connect can call it through a type assertion.
func (p *mcProvider) UpsertProductSet(ctx context.Context, existingID, name string, retailerIDs []string) (MetaProductSet, error) {
	name = lvClean(name, 100)
	ids := make([]string, 0, len(retailerIDs))
	seen := map[string]bool{}
	for _, r := range retailerIDs {
		if r = strings.TrimSpace(r); r != "" && !seen[r] {
			seen[r] = true
			ids = append(ids, r)
		}
	}
	sort.Strings(ids)
	if name == "" || len(ids) == 0 {
		return MetaProductSet{}, apperr.Invalid("a product set needs a name and at least one product")
	}
	filter, _ := json.Marshal(map[string]any{"retailer_id": map[string]any{"is_any": ids}})
	body := map[string]any{"name": name, "filter": string(filter)}
	var got struct {
		ID      string `json:"id"`
		Success *bool  `json:"success"`
	}
	path := url.PathEscape(p.catalog) + "/product_sets"
	if existingID = strings.TrimSpace(existingID); existingID != "" {
		if !metaIDRe.MatchString(existingID) {
			return MetaProductSet{}, apperr.Invalid("invalid product set id")
		}
		path = url.PathEscape(existingID)
	}
	if err := p.c.call(ctx, http.MethodPost, path, nil, body, &got); err != nil {
		return MetaProductSet{}, err
	}
	id := orDefault(got.ID, existingID)
	if id == "" {
		return MetaProductSet{}, apperr.Unprocessable("channel_bad_response", "Meta returned no product set id")
	}
	return MetaProductSet{ID: id, Name: name, RetailerIDs: ids}, nil
}
