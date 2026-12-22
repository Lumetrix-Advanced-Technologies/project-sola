package commerce

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Google Merchant Center live adapter: the Merchant API v1 (ADR-0025 §3; doc kb/architecture/integrations/
// google-merchant.md). The Content API for Shopping was sunset on 2026-08-18; this adapter never calls it.
//
//   - Connect: Google OAuth 2.0 (authorization code, access_type=offline + prompt=consent so a refresh token is
//     issued, scope https://www.googleapis.com/auth/content). The Merchant Center account is read with
//     accounts_v1 accounts.list; owletly's API data source ("Owletly"; "owletly" before D-1081, matched too) is
//     found or created (datasources_v1).
//   - Catalog: products_v1 productInputs:insert (an insert with the same offerId, language and data source
//     replaces the input: idempotent upsert), productInputs.patch with updateMask for availability and pause,
//     products.list / products.get for the processed products and their status (disapprovals with the issue
//     list; see GoogleProductIssue). Each owletly variant is one Google product (offerId = SKU, itemGroupId =
//     the owletly template id when there are several).
//   - Stock: online availability (IN_STOCK / OUT_OF_STOCK) by patch; per-store local inventory with
//     inventories_v1 localInventories:insert (LocationID = the Business Profile store code).
//   - No orders, payouts or webhooks (Google sends shoppers to the shop's own pages). Product status push
//     notifications (notifications_v1) carry no signature we could verify, so status is polled.
//   - Quotas: per method per minute and per day; HTTP 429 RESOURCE_EXHAUSTED → *RateLimitError (60 s default).

func init() {
	Register(PlatformGoogleMerchant, Adapter{Provider: newGoogleMerchant, Authorizer: newGoogleAuth})
}

const (
	gmcAuthURL   = "https://accounts.google.com/o/oauth2/v2/auth"
	gmcTokenURL  = "https://oauth2.googleapis.com/token"
	gmcRevokeURL = "https://oauth2.googleapis.com/revoke"
	gmcAPIBase   = "https://merchantapi.googleapis.com"
	gmcScope     = "https://www.googleapis.com/auth/content"
	// gmcDataSource is the displayName of owletly's API data source, shown in Merchant Center (D-1081, BUG-1142).
	// ensureDataSource matches it case-insensitively: the "owletly" sources created before 2026-12-22 are reused,
	// never duplicated.
	gmcDataSource = "Owletly"
	// gmcQuotaWait is the default wait on RESOURCE_EXHAUSTED (quotas are per minute).
	gmcQuotaWait = time.Minute
)

func gmcURLs(cfg Config) (api, token, revoke string) {
	api, token, revoke = gmcAPIBase, gmcTokenURL, gmcRevokeURL
	if cfg.BaseURL != "" {
		api = strings.TrimRight(cfg.BaseURL, "/")
	}
	if v := strings.TrimSpace(cfg.App.Extra["token_url"]); v != "" {
		token = v
	}
	if v := strings.TrimSpace(cfg.App.Extra["revoke_url"]); v != "" {
		revoke = v
	}
	return api, token, revoke
}

// --- authorization ---------------------------------------------------------------------------------------------------

type gmcAuth struct {
	http  lvHTTP
	api   string
	oauth OAuth2
}

func newGoogleAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, lvNotConfigured(PlatformGoogleMerchant, "the Google OAuth client id and secret are not set (OWLETLY_GOOGLE_CLIENT_ID and OWLETLY_GOOGLE_CLIENT_SECRET in the server environment, D-1676)")
	}
	h := newLVHTTP(PlatformGoogleMerchant, cfg.Config)
	api, token, _ := gmcURLs(cfg)
	return &gmcAuth{http: h, api: api, oauth: OAuth2{AuthURL: gmcAuthURL, TokenURL: token, ClientID: cfg.App.ClientID,
		ClientSecret: cfg.App.ClientSecret, Scopes: []string{gmcScope}, AuthStyle: AuthStyleParams, HTTP: h.client, Now: h.now,
		ExtraAuth: map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true"}}}, nil
}

// AuthorizeURL is Google's consent screen for the content scope (offline access).
func (a *gmcAuth) AuthorizeURL(req AuthRequest) (string, error) {
	req.Scopes = []string{gmcScope}
	return a.oauth.AuthorizeURL(req)
}

// Exchange trades the code, checks the content scope and the refresh token were granted, picks the Merchant
// Center account and makes sure owletly's API data source exists.
func (a *gmcAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	g, err := a.oauth.Exchange(ctx, cb.Code, "", cb.RedirectURI)
	if err != nil {
		return Grant{}, err
	}
	if len(g.Scopes) > 0 && !gmcHasScope(g.Scopes) {
		return Grant{}, apperr.Unprocessable("google_scope_denied", "the Merchant Center permission was not granted; connect again and allow it")
	}
	if g.RefreshToken == "" {
		return Grant{}, apperr.Unprocessable("google_no_offline_access", "Google did not grant offline access; connect again")
	}
	c := gmcClient{http: a.http, api: a.api, token: g.AccessToken}
	var resp struct {
		Accounts []gmcAccount `json:"accounts"`
	}
	if err := c.call(ctx, http.MethodGet, "/accounts/v1/accounts", url.Values{"pageSize": {"50"}}, nil, &resp); err != nil {
		return Grant{}, err
	}
	var acct gmcAccount
	for _, x := range resp.Accounts {
		if x.AccountID != "" && (acct.AccountID == "" || (acct.TestAccount && !x.TestAccount)) {
			acct = x
		}
	}
	if acct.AccountID == "" {
		return Grant{}, apperr.Unprocessable("google_no_merchant_account", "the Google account has no Merchant Center account; create one at merchants.google.com")
	}
	lang, label := gmcLocale(acct.LanguageCode)
	g.AccountID, g.AccountName = acct.AccountID, lvClean(acct.AccountName, 200)
	g.Extra = map[string]string{"content_language": lang, "feed_label": label}
	if ds, err := c.ensureDataSource(ctx, acct.AccountID); err == nil {
		g.Extra["data_source"] = ds
	} // else: created on the first publish
	return g, nil
}

func gmcHasScope(scopes []string) bool {
	for _, s := range scopes {
		if s == gmcScope {
			return true
		}
	}
	return false
}

// gmcLocale derives the product content language and feed label from the account language ("en-US" → en, US;
// a language without a region → BD, owletly's home market).
func gmcLocale(code string) (lang, label string) {
	lang, region, _ := strings.Cut(strings.ReplaceAll(code, "_", "-"), "-")
	lang = strings.ToLower(strings.TrimSpace(lang))
	if len(lang) != 2 {
		lang = "en"
	}
	label = strings.ToUpper(strings.TrimSpace(region))
	if len(label) != 2 {
		label = "BD"
	}
	return lang, label
}

// Refresh renews the access token (Google keeps the refresh token).
func (a *gmcAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	ng, err := a.oauth.Refresh(ctx, g.RefreshToken)
	if err != nil {
		return g, err
	}
	return lvKeepGrant(g, ng), nil
}

// --- transport -------------------------------------------------------------------------------------------------------

type gmcClient struct {
	http  lvHTTP
	api   string
	token string
}

type gmcAccount struct {
	AccountID    string `json:"accountId"`
	AccountName  string `json:"accountName"`
	LanguageCode string `json:"languageCode"`
	TestAccount  bool   `json:"testAccount"`
	HomePageURI  string `json:"homePageUri"`
	TimeZone     *struct {
		ID string `json:"id"`
	} `json:"timeZone"`
}

func (c gmcClient) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	u := c.api + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req := lvRequest{Method: method, URL: u, Header: http.Header{"Authorization": {"Bearer " + c.token}}}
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
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Status  string `json:"status"`
			} `json:"error"`
		}
		_ = json.Unmarshal(r.Body, &e)
		if e.Error.Status == "RESOURCE_EXHAUSTED" && r.Status != http.StatusTooManyRequests {
			r.Status = http.StatusTooManyRequests // daily quota answers 429 too; normalise any RESOURCE_EXHAUSTED
		}
		return lvStatusError(PlatformGoogleMerchant, r, c.http.now(), gmcQuotaWait, e.Error.Message)
	}
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return lvDecode(PlatformGoogleMerchant, r.Body, out)
}

// ensureDataSource finds owletly's API primary product data source or creates it (no feed label or language set:
// it accepts every label and language owletly sends).
func (c gmcClient) ensureDataSource(ctx context.Context, account string) (string, error) {
	page := ""
	for i := 0; i < 10; i++ {
		q := url.Values{"pageSize": {"100"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var resp struct {
			DataSources []struct {
				Name                     string          `json:"name"`
				DisplayName              string          `json:"displayName"`
				Input                    string          `json:"input"`
				PrimaryProductDataSource json.RawMessage `json:"primaryProductDataSource"`
			} `json:"dataSources"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := c.call(ctx, http.MethodGet, "/datasources/v1/accounts/"+url.PathEscape(account)+"/dataSources", q, nil, &resp); err != nil {
			return "", err
		}
		for _, d := range resp.DataSources {
			if strings.EqualFold(strings.TrimSpace(d.DisplayName), gmcDataSource) && d.Input == "API" && len(d.PrimaryProductDataSource) > 0 {
				return d.Name, nil
			}
		}
		if resp.NextPageToken == "" {
			break
		}
		page = resp.NextPageToken
	}
	var created struct {
		Name string `json:"name"`
	}
	if err := c.call(ctx, http.MethodPost, "/datasources/v1/accounts/"+url.PathEscape(account)+"/dataSources", nil,
		map[string]any{"displayName": gmcDataSource, "primaryProductDataSource": map[string]any{}}, &created); err != nil {
		return "", err
	}
	if created.Name == "" {
		return "", apperr.Unprocessable("channel_bad_response", "Google created no data source")
	}
	return created.Name, nil
}

// --- the provider -----------------------------------------------------------------------------------------------------

type gmcProvider struct {
	Unsupported
	c          gmcClient
	account    string
	dataSource string
	lang       string
	label      string
	refresh    string
	revokeURL  string
	caps       Capabilities
}

func newGoogleMerchant(cfg Config) (Provider, error) {
	g := cfg.Grant
	if strings.TrimSpace(g.AccessToken) == "" || strings.TrimSpace(g.AccountID) == "" {
		return nil, lvNotConfigured(PlatformGoogleMerchant, "the connection has no Google credentials or Merchant Center account; reconnect it")
	}
	api, _, revoke := gmcURLs(cfg)
	// the connection's platform settings win over what was recorded at connect time
	lang := orDefault(cfg.Setting("content_language"), g.Extra["content_language"])
	label := orDefault(cfg.Setting("feed_label"), orDefault(strings.ToUpper(cfg.Setting("country")), g.Extra["feed_label"]))
	dl, dlabel := gmcLocale("")
	lang, label = orDefault(strings.ToLower(lang), dl), orDefault(label, dlabel)
	prof, _ := ProfileOf(PlatformGoogleMerchant)
	return &gmcProvider{c: gmcClient{http: newLVHTTP(PlatformGoogleMerchant, cfg.Config), api: api, token: g.AccessToken},
		account: strings.TrimSpace(g.AccountID), dataSource: g.Extra["data_source"], lang: lang, label: label, refresh: g.RefreshToken,
		revokeURL: revoke, caps: prof.Capabilities}, nil
}

func (p *gmcProvider) Platform() string           { return PlatformGoogleMerchant }
func (p *gmcProvider) Capabilities() Capabilities { return p.caps }

func (p *gmcProvider) acct() string { return "/accounts/" + url.PathEscape(p.account) }

// Account reads the Merchant Center account.
func (p *gmcProvider) Account(ctx context.Context) (AccountInfo, error) {
	var a gmcAccount
	if err := p.c.call(ctx, http.MethodGet, "/accounts/v1"+p.acct(), nil, nil, &a); err != nil {
		return AccountInfo{}, err
	}
	info := AccountInfo{ExternalID: orDefault(a.AccountID, p.account), Name: lvClean(a.AccountName, 200)}
	if u, err := url.Parse(a.HomePageURI); err == nil && u.Host != "" {
		info.Domain = u.Host
	}
	if a.TimeZone != nil {
		info.Timezone = a.TimeZone.ID
	}
	return info, nil
}

// Revoke revokes the OAuth grant at Google (the refresh token; Google revokes the access tokens with it).
func (p *gmcProvider) Revoke(ctx context.Context) error {
	if p.refresh == "" {
		return ErrUnsupported
	}
	r, err := p.c.http.do(ctx, lvRequest{Method: http.MethodPost, URL: p.revokeURL, Body: []byte(url.Values{"token": {p.refresh}}.Encode()),
		ContentType: "application/x-www-form-urlencoded"})
	if err != nil {
		return err
	}
	if r.Status == http.StatusBadRequest { // invalid_token: already revoked
		return nil
	}
	return lvStatusError(PlatformGoogleMerchant, r, p.c.http.now(), 0, "")
}

func (p *gmcProvider) ensureDS(ctx context.Context) (string, error) {
	if p.dataSource != "" {
		return p.dataSource, nil
	}
	ds, err := p.c.ensureDataSource(ctx, p.account)
	if err != nil {
		return "", err
	}
	p.dataSource = ds
	return ds, nil
}

// gmcSegment encodes a product (input) id for a URL path: the unpadded base64url form the Merchant API accepts for
// ids with characters that are not URL safe (offer ids may contain "/").
func gmcSegment(id string) string { return base64.RawURLEncoding.EncodeToString([]byte(id)) }

// --- catalog ---------------------------------------------------------------------------------------------------------

type gmcPrice struct {
	AmountMicros string `json:"amountMicros"`
	CurrencyCode string `json:"currencyCode"`
}

// gmcMicros converts minor units to micros (1 unit = 1,000,000 micros).
func gmcMicros(a money.Amount) gmcPrice {
	exp := money.Exponent(a.Currency)
	mul := int64(1)
	for i := 0; i < 6-exp; i++ {
		mul *= 10
	}
	return gmcPrice{AmountMicros: strconv.FormatInt(a.Minor*mul, 10), CurrencyCode: strings.ToUpper(a.Currency)}
}

func (g gmcPrice) amount() money.Amount {
	cur := strings.ToUpper(g.CurrencyCode)
	if g.AmountMicros == "" {
		return money.New(0, cur)
	}
	v, err := lvMinor(g.AmountMicros+"e-6", cur)
	if err != nil {
		return money.New(0, cur)
	}
	return money.New(v, cur)
}

type gmcAttributes struct {
	Title                string    `json:"title,omitempty"`
	Description          string    `json:"description,omitempty"`
	Link                 string    `json:"link,omitempty"`
	ImageLink            string    `json:"imageLink,omitempty"`
	AdditionalImageLinks []string  `json:"additionalImageLinks,omitempty"`
	Availability         string    `json:"availability,omitempty"`
	Price                *gmcPrice `json:"price,omitempty"`
	SalePrice            *gmcPrice `json:"salePrice,omitempty"`
	GTINs                []string  `json:"gtins,omitempty"`
	Brand                string    `json:"brand,omitempty"`
	Condition            string    `json:"condition,omitempty"`
	GoogleCategory       string    `json:"googleProductCategory,omitempty"`
	ItemGroupID          string    `json:"itemGroupId,omitempty"`
	IdentifierExists     *bool     `json:"identifierExists,omitempty"`
	Color                string    `json:"color,omitempty"`
	Size                 string    `json:"size,omitempty"`
	Pause                string    `json:"pause,omitempty"`
}

type gmcIssue struct {
	Code                string   `json:"code"`
	Severity            string   `json:"severity"`
	Resolution          string   `json:"resolution"`
	Attribute           string   `json:"attribute"`
	ReportingContext    string   `json:"reportingContext"`
	Description         string   `json:"description"`
	Detail              string   `json:"detail"`
	Documentation       string   `json:"documentation"`
	ApplicableCountries []string `json:"applicableCountries"`
}

type gmcProduct struct {
	Name              string        `json:"name"`
	OfferID           string        `json:"offerId"`
	ContentLanguage   string        `json:"contentLanguage"`
	FeedLabel         string        `json:"feedLabel"`
	Archived          bool          `json:"archived"`
	ProductAttributes gmcAttributes `json:"productAttributes"`
	ProductStatus     *struct {
		LastUpdateDate      string `json:"lastUpdateDate"`
		DestinationStatuses []struct {
			ReportingContext     string   `json:"reportingContext"`
			ApprovedCountries    []string `json:"approvedCountries"`
			PendingCountries     []string `json:"pendingCountries"`
			DisapprovedCountries []string `json:"disapprovedCountries"`
		} `json:"destinationStatuses"`
		ItemLevelIssues []gmcIssue `json:"itemLevelIssues"`
	} `json:"productStatus"`
}

// id is the product (input) id: content_language~feed_label~offer_id (legacy local products start with local~).
func (g gmcProduct) id() string {
	if i := strings.LastIndex(g.Name, "/"); i >= 0 {
		return g.Name[i+1:]
	}
	return g.ContentLanguage + "~" + g.FeedLabel + "~" + g.OfferID
}

// issues maps the product's item-level issues onto the Listing contract (disapprovals first).
func (g gmcProduct) issues() []ListingIssue {
	if g.ProductStatus == nil {
		return nil
	}
	var dis, rest []ListingIssue
	for _, is := range g.ProductStatus.ItemLevelIssues {
		x := ListingIssue{ExternalVariantID: g.id(), Code: lvClean(is.Code, 100), Attribute: lvClean(is.Attribute, 100),
			Message: lvClean(orDefault(is.Description, is.Detail), 300), Resolution: lvClean(is.Detail, 500), Countries: is.ApplicableCountries}
		switch strings.ToUpper(is.Severity) {
		case "DISAPPROVED":
			x.Severity = IssueDisapproved
			dis = append(dis, x)
			continue
		case "DEMOTED":
			x.Severity = IssueDemoted
		default:
			x.Severity = IssueWarning
		}
		rest = append(rest, x)
	}
	return append(dis, rest...)
}

// gmcStatus: archived; approved anywhere → active; only disapproved → paused (the owner sees the issues);
// otherwise pending review → draft. A paused product (pause=ALL) is paused.
func gmcStatus(g gmcProduct) string {
	if g.Archived {
		return ListingArchived
	}
	if strings.EqualFold(g.ProductAttributes.Pause, "ALL") {
		return ListingPaused
	}
	if g.ProductStatus == nil {
		return ListingDraft
	}
	approved, disapproved := false, false
	for _, d := range g.ProductStatus.DestinationStatuses {
		approved = approved || len(d.ApprovedCountries) > 0
		disapproved = disapproved || len(d.DisapprovedCountries) > 0
	}
	switch {
	case approved:
		return ListingActive
	case disapproved:
		return ListingPaused
	}
	return ListingDraft
}

func (g gmcProduct) variant() Variant {
	a := g.ProductAttributes
	v := Variant{ExternalID: g.id(), SKU: g.OfferID, Title: lvClean(a.Title, 300)}
	if a.Price != nil {
		v.Price = a.Price.amount()
	}
	if a.SalePrice != nil && a.Price != nil {
		compare := v.Price
		v.Price, v.CompareAt = a.SalePrice.amount(), &compare
	}
	if len(a.GTINs) > 0 {
		v.Barcode = a.GTINs[0]
	}
	opts := map[string]string{}
	if a.Color != "" {
		opts["color"] = a.Color
	}
	if a.Size != "" {
		opts["size"] = a.Size
	}
	if len(opts) > 0 {
		v.Options = opts
	}
	return v
}

// ListListings pages the processed products, grouping the variants of an itemGroupId within the page (a listing's
// external id is its product ids joined by commas).
func (p *gmcProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	params := url.Values{"pageSize": {strconv.Itoa(lvLimit(q.Limit, 250, 1000))}}
	if q.Cursor != "" {
		params.Set("pageToken", string(q.Cursor))
	}
	var resp struct {
		Products      []gmcProduct `json:"products"`
		NextPageToken string       `json:"nextPageToken"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/products/v1"+p.acct()+"/products", params, nil, &resp); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: q.Cursor}
	idx := map[string]int{}
	for _, g := range resp.Products {
		key := g.ProductAttributes.ItemGroupID
		if key == "" {
			key = "\x00" + g.id()
		}
		v := g.variant()
		if i, ok := idx[key]; ok {
			l := &out.Items[i]
			l.ExternalID += "," + v.ExternalID
			l.Variants = append(l.Variants, v)
			l.Issues = append(l.Issues, g.issues()...)
			if s := gmcStatus(g); s == ListingActive {
				l.Status = ListingActive
			}
			continue
		}
		a := g.ProductAttributes
		l := Listing{ExternalID: v.ExternalID, Title: lvClean(a.Title, 300), Description: lvClean(a.Description, 5000), Status: gmcStatus(g),
			Variants: []Variant{v}, URL: a.Link, Issues: g.issues()}
		if g.ProductStatus != nil {
			l.UpdatedAt = lvTime(g.ProductStatus.LastUpdateDate)
		}
		if a.ImageLink != "" {
			l.Images = append(l.Images, Image{URL: a.ImageLink})
		}
		for _, im := range a.AdditionalImageLinks {
			l.Images = append(l.Images, Image{URL: im})
		}
		idx[key] = len(out.Items)
		out.Items = append(out.Items, l)
	}
	if resp.NextPageToken != "" {
		out.Next, out.HasMore = Cursor(resp.NextPageToken), true
	}
	return out, nil
}

func gmcAvailability(q *int64) string {
	if q != nil && *q <= 0 {
		return "OUT_OF_STOCK"
	}
	return "IN_STOCK"
}

// UpsertListing inserts one product input per variant (insert replaces an existing input: no create/update split).
func (p *gmcProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperr.Invalid(err.Error())
	}
	ds, err := p.ensureDS(ctx)
	if err != nil {
		return Listing{}, err
	}
	link := strings.TrimSpace(in.CheckoutURL)
	out := Listing{Title: in.Title, Description: in.Description, Status: ListingDraft, Images: in.Images, URL: link, UpdatedAt: p.c.http.now()}
	var ids []string
	for _, v := range in.Variants {
		offer := strings.TrimSpace(orDefault(v.SKU, v.Ref))
		if offer == "" || len(offer) > 50 || strings.Contains(offer, ",") {
			return Listing{}, apperr.Invalid("Google needs an offer id (the SKU, at most 50 characters, no commas) for every variant")
		}
		attrs := gmcAttributes{Title: lvClean(in.Title, 150), Description: lvStripHTML(in.Description, 5000), Link: orDefault(strings.TrimSpace(v.CheckoutURL), orDefault(link, v.Options["link"])),
			Availability: gmcAvailability(v.Quantity), Condition: "NEW", Color: v.Options["color"], Size: v.Options["size"],
			Brand: orDefault(in.Attributes["brand"], v.Options["brand"]), GoogleCategory: lvClean(in.Category, 250)}
		if c := strings.ToUpper(strings.TrimSpace(in.Attributes["condition"])); c == "NEW" || c == "USED" || c == "REFURBISHED" {
			attrs.Condition = c
		}
		if v.Title != "" && len(in.Variants) > 1 {
			attrs.Title = lvClean(in.Title+" - "+v.Title, 150)
		}
		price := gmcMicros(v.Price)
		attrs.Price = &price
		if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
			list, sale := gmcMicros(*v.CompareAt), price
			attrs.Price, attrs.SalePrice = &list, &sale
		}
		if b := strings.TrimSpace(v.Barcode); b != "" {
			attrs.GTINs = []string{b}
		} else if attrs.Brand == "" {
			no := false
			attrs.IdentifierExists = &no // handmade / unbranded goods have no GTIN
		}
		if len(in.Images) > 0 {
			attrs.ImageLink = in.Images[0].URL
			for _, im := range in.Images[1:min(len(in.Images), 11)] {
				attrs.AdditionalImageLinks = append(attrs.AdditionalImageLinks, im.URL)
			}
		}
		if len(in.Variants) > 1 {
			attrs.ItemGroupID = lvClean(in.Ref, 50)
		}
		if in.Status == ListingPaused {
			attrs.Pause = "ALL"
		}
		body := map[string]any{"offerId": offer, "contentLanguage": p.lang, "feedLabel": p.label, "productAttributes": attrs}
		var got struct {
			Name    string `json:"name"`
			Product string `json:"product"`
		}
		if err := p.c.call(ctx, http.MethodPost, "/products/v1"+p.acct()+"/productInputs:insert", url.Values{"dataSource": {ds}}, body, &got); err != nil {
			return Listing{}, err
		}
		id := p.lang + "~" + p.label + "~" + offer
		if i := strings.LastIndex(got.Name, "/"); i >= 0 {
			id = got.Name[i+1:]
		}
		ids = append(ids, id)
		out.Variants = append(out.Variants, Variant{ExternalID: id, SKU: v.SKU, Barcode: v.Barcode, Title: v.Title, Options: v.Options,
			Price: v.Price, CompareAt: v.CompareAt, Available: v.Quantity})
	}
	out.ExternalID = strings.Join(ids, ",")
	if in.Status == ListingPaused {
		out.Status = ListingPaused
	}
	return out, nil // Google reviews the product: it is draft (pending) until processed
}

// patchInput patches one product input's attributes named in mask (an attribute in the mask without a value is
// removed, which is how pause is lifted).
func (p *gmcProvider) patchInput(ctx context.Context, id string, mask string, attrs gmcAttributes) error {
	ds, err := p.ensureDS(ctx)
	if err != nil {
		return err
	}
	name := "accounts/" + p.account + "/productInputs/" + id
	return p.c.call(ctx, http.MethodPatch, "/products/v1"+p.acct()+"/productInputs/"+gmcSegment(id),
		url.Values{"dataSource": {ds}, "updateMask": {mask}}, map[string]any{"name": name, "productAttributes": attrs}, nil)
}

// SetListingStatus pauses (pause = ALL) or resumes every product of a listing.
func (p *gmcProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	var attrs gmcAttributes
	if status == ListingPaused || status == ListingArchived {
		attrs.Pause = "ALL"
	}
	for _, id := range strings.Split(externalListingID, ",") {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if err := p.patchInput(ctx, id, "productAttributes.pause", attrs); err != nil {
			return err
		}
	}
	return nil
}

// SetInventory sets online availability (LocationID "") by patch, or a store's local inventory (LocationID = store
// code) with localInventories:insert.
func (p *gmcProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	out := make([]InventoryResult, 0, len(updates))
	for _, u := range updates {
		id := strings.TrimSpace(u.ExternalVariantID)
		res := InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
		if id == "" {
			res.Error, res.Permanent = "no Google product id", true
			out = append(out, res)
			continue
		}
		q := res.Available
		var err error
		if store := strings.TrimSpace(u.LocationID); store == "" {
			err = p.patchInput(ctx, id, "productAttributes.availability", gmcAttributes{Availability: gmcAvailability(&q)})
		} else {
			avail := "IN_STOCK"
			if q <= 0 {
				avail = "OUT_OF_STOCK"
			} else if q < 3 {
				avail = "LIMITED_AVAILABILITY"
			}
			err = p.c.call(ctx, http.MethodPost, "/inventories/v1"+p.acct()+"/products/"+gmcSegment(id)+"/localInventories:insert", nil,
				map[string]any{"storeCode": store, "localInventoryAttributes": map[string]any{"availability": avail, "quantity": strconv.FormatInt(q, 10)}}, nil)
		}
		if err != nil {
			if IsRetryable(err) || errors.Is(err, ErrUnauthorized) || ctx.Err() != nil {
				return nil, err
			}
			res.Error, res.Permanent = apperr.From(err).Message, apperr.IsNotFound(err)
		}
		out = append(out, res)
	}
	return out, nil
}

// GoogleProductIssue is one Merchant Center item-level issue of a product (disapprovals and warnings the owner
// must fix). ListListings also carries them as Listing.Issues (the contract field connect stores on the links);
// ProductIssues reads them for given product ids.
type GoogleProductIssue struct {
	ExternalVariantID string   `json:"external_variant_id"`
	Code              string   `json:"code"`
	Severity          string   `json:"severity"` // NOT_IMPACTED | DEMOTED | DISAPPROVED
	Attribute         string   `json:"attribute,omitempty"`
	Description       string   `json:"description"`
	Detail            string   `json:"detail,omitempty"`
	Documentation     string   `json:"documentation,omitempty"`
	Countries         []string `json:"countries,omitempty"`
	Fixable           bool     `json:"fixable"` // the business can resolve it (resolution = merchant_action)
}

// ProductIssues reads the processed products and returns their item-level issues (disapprovals first).
func (p *gmcProvider) ProductIssues(ctx context.Context, ids []string) ([]GoogleProductIssue, error) {
	var out []GoogleProductIssue
	for _, id := range ids {
		var g gmcProduct
		if err := p.c.call(ctx, http.MethodGet, "/products/v1"+p.acct()+"/products/"+gmcSegment(id), nil, nil, &g); err != nil {
			if apperr.IsNotFound(err) {
				continue // not processed yet (minutes after an insert)
			}
			return nil, err
		}
		if g.ProductStatus == nil {
			continue
		}
		var dis, rest []GoogleProductIssue
		for _, is := range g.ProductStatus.ItemLevelIssues {
			x := GoogleProductIssue{ExternalVariantID: id, Code: is.Code, Severity: is.Severity, Attribute: is.Attribute,
				Description: lvClean(is.Description, 300), Detail: lvClean(is.Detail, 500), Documentation: is.Documentation,
				Countries: is.ApplicableCountries, Fixable: strings.EqualFold(is.Resolution, "merchant_action")}
			if is.Severity == "DISAPPROVED" {
				dis = append(dis, x)
			} else {
				rest = append(rest, x)
			}
		}
		out = append(append(out, dis...), rest...)
	}
	return out, nil
}
