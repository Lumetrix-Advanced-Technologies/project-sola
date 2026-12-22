package commerce

import (
	"bytes"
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

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// AliExpress Open Platform dropshipping live adapter (capability sourcing; ADR-0025 §3; doc
// kb/architecture/integrations/aliexpress.md). Alibaba.com B2B has no suitable open API and is deferred (D-743).
//
//   - Connect: OAuth 2.0 code flow. Consent at https://api-sg.aliexpress.com/oauth/authorize
//     (response_type=code, force_auth=true, client_id = app key); the code is exchanged with the system API
//     /auth/token/create and renewed with /auth/token/refresh (GOP protocol, https://api-sg.aliexpress.com/rest…).
//   - Signing (official doc "签名算法" / "HTTP请求示例", docIds 634 and 633): every parameter except sign (and
//     empty values) sorted by name in ASCII order, concatenated name+value; GOP APIs (/rest{path}) put the API path
//     in front; HMAC-SHA256 keyed with the app secret over the UTF-8 bytes; uppercase hex; sign_method=sha256;
//     timestamp in milliseconds. TOP APIs (the dropshipping aliexpress.ds.* family) go to /sync with method as a
//     signed parameter.
//   - Sourcing: aliexpress.ds.text.search (search), aliexpress.ds.product.get (offer with SKUs, supplier cost),
//     aliexpress.ds.freight.query (cheapest delivery option), aliexpress.ds.order.create (dropship order with the
//     buyer's address; out_order_id = owletly's ref for idempotency; NOT paid automatically: the owner pays the
//     supplier in AliExpress), aliexpress.trade.ds.order.get + aliexpress.ds.order.tracking.get (status, tracking).
//   - Throttling: error code 7 "App Call Limited" ("This ban will last for N more seconds") → *RateLimitError.

func init() {
	Register(PlatformAliExpress, Adapter{Provider: newAliExpress, Authorizer: newAliExpressAuth})
}

const (
	aliGateway       = "https://api-sg.aliexpress.com"
	aliSignMethod    = "sha256"
	aliDefaultShipTo = "BD"
	aliCurrency      = "USD"
	aliLanguage      = "en_US"
)

// aliSign is the documented request signature.
func aliSign(secret, apiPath string, params url.Values) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k != "sign" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(apiPath) // "" for TOP APIs (method is a parameter); "/auth/token/create" for GOP APIs
	for _, k := range keys {
		if v := params.Get(k); k != "" && v != "" {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(b.String()))
	return strings.ToUpper(hex.EncodeToString(m.Sum(nil)))
}

type aliClient struct {
	http    lvHTTP
	base    string
	appKey  string
	secret  string
	token   string
	shipTo  string
	curr    string
	lang    string
	authURL string
}

func newAliClient(cfg Config) aliClient {
	base := aliGateway
	if cfg.BaseURL != "" {
		base = strings.TrimRight(cfg.BaseURL, "/")
	}
	c := aliClient{http: newLVHTTP(PlatformAliExpress, cfg.Config), base: base, appKey: strings.TrimSpace(cfg.App.ClientID),
		secret: cfg.App.ClientSecret, token: cfg.Grant.AccessToken, shipTo: aliDefaultShipTo, curr: aliCurrency, lang: aliLanguage,
		authURL: base + "/oauth/authorize"}
	// the connection's platform settings (ship_to, currency) win over the grant's extras and the region
	for _, v := range []string{cfg.Setting("ship_to"), cfg.Grant.Extra["ship_to"], cfg.Region} {
		if v = strings.ToUpper(strings.TrimSpace(v)); len(v) == 2 {
			c.shipTo = v
			break
		}
	}
	for _, v := range []string{cfg.Setting("currency"), cfg.Grant.Extra["currency"]} {
		if v = strings.ToUpper(strings.TrimSpace(v)); len(v) == 3 {
			c.curr = v
			break
		}
	}
	return c
}

var aliBanRe = regexp.MustCompile(`(?i)ban will last for (\d+) more seconds`)

// aliError reads the error shapes of both protocols: {"error_response":{code,msg,sub_code,sub_msg}} (TOP) and
// {"code":"…","message":"…","type":"ISV"} (GOP). code "0" (or none) is success.
func aliError(body []byte) (code, msg string, isErr bool) {
	var e struct {
		ErrorResponse *struct {
			Code    json.RawMessage `json:"code"`
			Msg     string          `json:"msg"`
			SubCode string          `json:"sub_code"`
			SubMsg  string          `json:"sub_msg"`
		} `json:"error_response"`
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Type    string          `json:"type"`
	}
	if json.Unmarshal(body, &e) != nil {
		return "", "", false
	}
	if e.ErrorResponse != nil {
		return strings.Trim(string(e.ErrorResponse.Code), `"`) + "/" + e.ErrorResponse.SubCode, e.ErrorResponse.Msg + " " + e.ErrorResponse.SubMsg, true
	}
	c := strings.Trim(string(e.Code), `"`)
	if c != "" && c != "0" && c != "null" && e.Type != "" {
		return c, orDefault(e.Message, e.Msg), true
	}
	return "", "", false
}

// aliMapError turns an AliExpress error into the commerce error contract.
func (c aliClient) aliMapError(code, msg string) error {
	lc := strings.ToLower(code + " " + msg)
	switch {
	case strings.HasPrefix(code, "7/") || code == "7" || strings.Contains(lc, "call limited") || strings.Contains(lc, "apicalllimit") ||
		strings.Contains(lc, "accesscontrol.limited"):
		wait := 10 * time.Second
		if m := aliBanRe.FindStringSubmatch(msg); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				wait = time.Duration(n) * time.Second
			}
		}
		return &RateLimitError{Platform: PlatformAliExpress, RetryAfter: min(wait, MaxRetryAfter)}
	case strings.Contains(lc, "illegalaccesstoken") || strings.Contains(lc, "invalidsession") || strings.Contains(lc, "illegalrefreshtoken") ||
		strings.HasPrefix(code, "27") || strings.Contains(lc, "missingaccesstoken") || strings.Contains(lc, "session expired"):
		return ErrUnauthorized
	case strings.Contains(lc, "/isp.") || strings.Contains(lc, "serviceunavailable") || strings.Contains(lc, "system error"):
		return lvStatusError(PlatformAliExpress, lvResponse{Status: http.StatusServiceUnavailable}, c.http.now(), 0, "")
	}
	return apperr.Unprocessable("channel_rejected", "AliExpress: "+lvClean(strings.TrimSpace(code+" "+msg), 200))
}

// call sends one signed request. apiPath "" = TOP (/sync, method parameter); a path = GOP (/rest{path}).
func (c aliClient) call(ctx context.Context, method, apiPath string, params url.Values, withToken bool, out any) error {
	if c.appKey == "" || c.secret == "" {
		return lvNotConfigured(PlatformAliExpress, "the AliExpress app key and secret are not set")
	}
	p := url.Values{}
	for k, v := range params {
		p[k] = v
	}
	p.Set("app_key", c.appKey)
	p.Set("timestamp", strconv.FormatInt(c.http.now().UnixMilli(), 10))
	p.Set("sign_method", aliSignMethod)
	p.Set("simplify", "true")
	if withToken {
		if c.token == "" {
			return ErrUnauthorized
		}
		p.Set("access_token", c.token)
	}
	endpoint := c.base + "/sync"
	if apiPath != "" {
		endpoint = c.base + "/rest" + apiPath
	} else {
		p.Set("method", method)
	}
	p.Set("sign", aliSign(c.secret, apiPath, p))
	r, err := c.http.do(ctx, lvRequest{Method: http.MethodPost, URL: endpoint, Body: []byte(p.Encode()),
		ContentType: "application/x-www-form-urlencoded;charset=utf-8"})
	if err != nil {
		return err
	}
	if r.Status < 200 || r.Status > 299 {
		if code, msg, ok := aliError(r.Body); ok && r.Status < 500 {
			return c.aliMapError(code, msg)
		}
		return lvStatusError(PlatformAliExpress, r, c.http.now(), 10*time.Second, "")
	}
	if code, msg, ok := aliError(r.Body); ok {
		return c.aliMapError(code, msg)
	}
	if out == nil {
		return nil
	}
	return lvDecode(PlatformAliExpress, aliUnwrap(r.Body), out)
}

// aliUnwrap drops the TOP envelope {"<method>_response": {…}} when the platform sends it.
func aliUnwrap(body []byte) []byte {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil || len(top) != 1 {
		return body
	}
	for k, v := range top {
		if strings.HasSuffix(k, "_response") && len(v) > 0 && v[0] == '{' {
			return v
		}
	}
	return body
}

// aliList decodes a list sent either as a JSON array (simplified format) or wrapped in an object holding one array
// (the TOP format, e.g. {"ae_item_sku_info_d_t_o": [...]}).
type aliList[T any] []T

func (l *aliList[T]) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '[' {
		var xs []T
		if err := json.Unmarshal(b, &xs); err != nil {
			return err
		}
		*l = xs
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for _, v := range m {
		if v = bytes.TrimSpace(v); len(v) > 0 && v[0] == '[' {
			var xs []T
			if err := json.Unmarshal(v, &xs); err != nil {
				return err
			}
			*l = xs
			return nil
		}
	}
	return nil
}

// aliStr reads a field AliExpress sends as a string or a number.
type aliStr string

func (s *aliStr) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = aliStr(v)
		return nil
	}
	*s = aliStr(b)
	return nil
}

func aliHTTPS(u string) string {
	u = strings.TrimSpace(u)
	switch {
	case strings.HasPrefix(u, "//"):
		return "https:" + u
	case strings.HasPrefix(u, "http://"):
		return "https://" + strings.TrimPrefix(u, "http://")
	}
	return u
}

// --- authorization ----------------------------------------------------------------------------------------------------

type aliAuth struct{ c aliClient }

func newAliExpressAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, lvNotConfigured(PlatformAliExpress, "the AliExpress app key and secret are not set (OWLETLY_ALIEXPRESS_APP_KEY and OWLETLY_ALIEXPRESS_APP_SECRET in the server environment, D-1676)")
	}
	return &aliAuth{c: newAliClient(cfg)}, nil
}

// AuthorizeURL is the AliExpress seller / buyer consent page.
func (a *aliAuth) AuthorizeURL(req AuthRequest) (string, error) {
	if req.State == "" || req.RedirectURI == "" {
		return "", errors.New("aliexpress: state and redirect_uri are required")
	}
	q := url.Values{"response_type": {"code"}, "force_auth": {"true"}, "redirect_uri": {req.RedirectURI}, "client_id": {a.c.appKey}, "state": {req.State}}
	return a.c.authURL + "?" + q.Encode(), nil
}

type aliToken struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        aliStr `json:"expires_in"`
	RefreshExpiresIn aliStr `json:"refresh_expires_in"`
	UserID           aliStr `json:"user_id"`
	SellerID         aliStr `json:"seller_id"`
	HavanaID         aliStr `json:"havana_id"`
	UserNick         string `json:"user_nick"`
	AccountPlatform  string `json:"account_platform"`
	Locale           string `json:"locale"`
}

func (a *aliAuth) grant(t aliToken) (Grant, error) {
	if t.AccessToken == "" {
		return Grant{}, apperr.Unprocessable("oauth_bad_response", "AliExpress returned no access token")
	}
	now := a.c.http.now()
	g := Grant{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, AccountID: string(t.UserID), AccountName: lvClean(t.UserNick, 200),
		Extra: map[string]string{"account_platform": t.AccountPlatform}}
	if g.AccountID == "" {
		g.AccountID = orDefault(string(t.HavanaID), string(t.SellerID))
	}
	if n, err := strconv.ParseInt(string(t.ExpiresIn), 10, 64); err == nil && n > 0 {
		at := now.Add(time.Duration(n) * time.Second)
		g.ExpiresAt = &at
	}
	if n, err := strconv.ParseInt(string(t.RefreshExpiresIn), 10, 64); err == nil && n > 0 {
		g.Extra["refresh_expires_at"] = now.Add(time.Duration(n) * time.Second).Format(time.RFC3339)
	}
	return g, nil
}

// Exchange calls /auth/token/create with the code (GOP, signed with the path).
func (a *aliAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	if strings.TrimSpace(cb.Code) == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "AliExpress did not return an authorization code")
	}
	var t aliToken
	if err := a.c.call(ctx, "", "/auth/token/create", url.Values{"code": {cb.Code}}, false, &t); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			return Grant{}, err
		}
		return Grant{}, err
	}
	g, err := a.grant(t)
	if err != nil {
		return Grant{}, err
	}
	if g.AccountID == "" {
		return Grant{}, apperr.Unprocessable("account_unknown", "AliExpress did not identify the account")
	}
	return g, nil
}

// Refresh calls /auth/token/refresh (only while refresh_expires_in > 0; afterwards the owner authorises again).
func (a *aliAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	if strings.TrimSpace(g.RefreshToken) == "" {
		return g, ErrUnauthorized.WithMessage("no AliExpress refresh token; reconnect the channel")
	}
	if t := lvTime(g.Extra["refresh_expires_at"]); !t.IsZero() && !a.c.http.now().Before(t) {
		return g, ErrUnauthorized.WithMessage("the AliExpress authorization expired; reconnect the channel")
	}
	var t aliToken
	if err := a.c.call(ctx, "", "/auth/token/refresh", url.Values{"refresh_token": {g.RefreshToken}}, false, &t); err != nil {
		return g, err
	}
	ng, err := a.grant(t)
	if err != nil {
		return g, err
	}
	return lvKeepGrant(g, ng), nil
}

// --- the provider ------------------------------------------------------------------------------------------------------

type aliProvider struct {
	Unsupported
	c       aliClient
	account string
	name    string
	caps    Capabilities
}

func newAliExpress(cfg Config) (Provider, error) {
	if strings.TrimSpace(cfg.Grant.AccessToken) == "" {
		return nil, lvNotConfigured(PlatformAliExpress, "the connection has no AliExpress token; reconnect it")
	}
	if strings.TrimSpace(cfg.App.ClientID) == "" || cfg.App.ClientSecret == "" {
		return nil, lvNotConfigured(PlatformAliExpress, "the AliExpress app key and secret are not set")
	}
	prof, _ := ProfileOf(PlatformAliExpress)
	return &aliProvider{c: newAliClient(cfg), account: cfg.Grant.AccountID, name: cfg.Grant.AccountName, caps: prof.Capabilities}, nil
}

func (p *aliProvider) Platform() string           { return PlatformAliExpress }
func (p *aliProvider) Capabilities() Capabilities { return p.caps }

// Account is the authorised AliExpress account (no API call: the token carries it).
func (p *aliProvider) Account(context.Context) (AccountInfo, error) {
	return AccountInfo{ExternalID: p.account, Name: orDefault(p.name, "AliExpress"), Currency: p.c.curr, Country: p.c.shipTo}, nil
}

// SearchOffers runs aliexpress.ds.text.search (cursor = page index).
func (p *aliProvider) SearchOffers(ctx context.Context, q OfferQuery) (Page[SourcingOffer], error) {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return Page[SourcingOffer]{}, apperr.Invalid("type what to search for")
	}
	page := 1
	if n, err := strconv.Atoi(string(q.Cursor)); err == nil && n > 0 {
		page = n
	}
	size := lvLimit(q.Limit, 20, 50)
	params := url.Values{"keyWord": {lvClean(text, 100)}, "local": {p.c.lang}, "countryCode": {p.c.shipTo}, "currency": {p.c.curr},
		"pageSize": {strconv.Itoa(size)}, "pageIndex": {strconv.Itoa(page)}}
	var resp struct {
		Code aliStr `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			TotalCount aliStr `json:"totalCount"`
			Products   aliList[struct {
				ItemID                      aliStr `json:"itemId"`
				Title                       string `json:"title"`
				ItemMainPic                 string `json:"itemMainPic"`
				ItemURL                     string `json:"itemUrl"`
				SalePrice                   string `json:"salePrice"`
				SalePriceCurrency           string `json:"salePriceCurrency"`
				TargetSalePrice             string `json:"targetSalePrice"`
				TargetSalePriceCurrency     string `json:"targetSalePriceCurrency"`
				TargetOriginalPrice         string `json:"targetOriginalPrice"`
				TargetOriginalPriceCurrency string `json:"targetOriginalPriceCurrency"`
			}] `json:"products"`
		} `json:"data"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.text.search", "", params, true, &resp); err != nil {
		return Page[SourcingOffer]{}, err
	}
	if c := string(resp.Code); c != "" && c != "0" && c != "00" && c != "200" {
		return Page[SourcingOffer]{}, p.c.aliMapError(c, resp.Msg)
	}
	out := Page[SourcingOffer]{Items: []SourcingOffer{}}
	for _, it := range resp.Data.Products {
		price, cur := it.TargetSalePrice, it.TargetSalePriceCurrency
		if price == "" {
			price, cur = it.SalePrice, it.SalePriceCurrency
		}
		cur = strings.ToUpper(orDefault(cur, p.c.curr))
		amt, err := lvAmount(price, cur)
		if err != nil {
			continue
		}
		o := SourcingOffer{ExternalID: string(it.ItemID), Title: lvClean(it.Title, 300), Price: amt, ShippingCost: money.New(0, cur),
			URL: aliHTTPS(it.ItemURL)}
		if it.ItemMainPic != "" {
			o.Images = []Image{{URL: aliHTTPS(it.ItemMainPic)}}
		}
		out.Items = append(out.Items, o)
	}
	total, _ := strconv.Atoi(string(resp.Data.TotalCount))
	out.Next = Cursor(strconv.Itoa(page))
	if page*size < total && len(resp.Data.Products) > 0 {
		out.Next, out.HasMore = Cursor(strconv.Itoa(page+1)), true
	}
	return out, nil
}

type aliProduct struct {
	Result struct {
		BaseInfo struct {
			ProductID    aliStr `json:"product_id"`
			Subject      string `json:"subject"`
			Detail       string `json:"detail"`
			MobileDetail string `json:"mobile_detail"`
			CurrencyCode string `json:"currency_code"`
			Status       string `json:"product_status_type"`
		} `json:"ae_item_base_info_dto"`
		SKUs aliList[struct {
			ID             aliStr `json:"id"`
			SKUID          aliStr `json:"sku_id"`
			SKUAttr        string `json:"sku_attr"`
			SKUPrice       string `json:"sku_price"`
			OfferSalePrice string `json:"offer_sale_price"`
			AvailableStock aliStr `json:"sku_available_stock"`
			CurrencyCode   string `json:"currency_code"`
			Barcode        string `json:"barcode"`
			EANCode        string `json:"ean_code"`
			PropertyDTOs   aliList[struct {
				Name       string `json:"sku_property_name"`
				Value      string `json:"sku_property_value"`
				Definition string `json:"property_value_definition_name"`
				Image      string `json:"sku_image"`
			}] `json:"ae_sku_property_dtos"`
		}] `json:"ae_item_sku_info_dtos"`
		Multimedia struct {
			ImageURLs string `json:"image_urls"`
		} `json:"ae_multimedia_info_dto"`
		Store struct {
			StoreName        string `json:"store_name"`
			StoreID          aliStr `json:"store_id"`
			StoreCountryCode string `json:"store_country_code"`
		} `json:"ae_store_info"`
		Logistics struct {
			DeliveryTime aliStr `json:"delivery_time"`
			ShipTo       string `json:"ship_to_country"`
		} `json:"logistics_info_dto"`
	} `json:"result"`
	RspCode aliStr `json:"rsp_code"`
	RspMsg  string `json:"rsp_msg"`
}

// GetOffer reads one supplier product (aliexpress.ds.product.get) with its SKUs, and the cheapest delivery option
// to the ship-to country (aliexpress.ds.freight.query; best effort).
func (p *aliProvider) GetOffer(ctx context.Context, id string) (SourcingOffer, error) {
	id = strings.TrimSpace(id)
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return SourcingOffer{}, ErrNotFound
	}
	var r aliProduct
	if err := p.c.call(ctx, "aliexpress.ds.product.get", "", url.Values{"product_id": {id}, "ship_to_country": {p.c.shipTo},
		"target_currency": {p.c.curr}, "target_language": {"en"}}, true, &r); err != nil {
		return SourcingOffer{}, err
	}
	if c := string(r.RspCode); c != "" && c != "0" && c != "200" {
		if strings.Contains(strings.ToLower(r.RspMsg), "not exist") || strings.Contains(strings.ToLower(r.RspMsg), "not found") {
			return SourcingOffer{}, ErrNotFound
		}
		return SourcingOffer{}, p.c.aliMapError(c, r.RspMsg)
	}
	res := r.Result
	if string(res.BaseInfo.ProductID) == "" && len(res.SKUs) == 0 {
		return SourcingOffer{}, ErrNotFound
	}
	o := SourcingOffer{ExternalID: orDefault(string(res.BaseInfo.ProductID), id), Title: lvClean(res.BaseInfo.Subject, 300),
		Description: lvStripHTML(orDefault(res.BaseInfo.Detail, res.BaseInfo.MobileDetail), 5000), Supplier: lvClean(res.Store.StoreName, 200),
		ShipsFrom: strings.ToUpper(res.Store.StoreCountryCode), URL: "https://www.aliexpress.com/item/" + id + ".html"}
	if n, err := strconv.Atoi(string(res.Logistics.DeliveryTime)); err == nil {
		o.DeliveryDays = n
	}
	for _, u := range strings.Split(res.Multimedia.ImageURLs, ";") {
		if u = aliHTTPS(u); u != "" && len(o.Images) < 10 {
			o.Images = append(o.Images, Image{URL: u})
		}
	}
	best := int64(-1)
	cur := strings.ToUpper(orDefault(res.BaseInfo.CurrencyCode, p.c.curr))
	firstSKU := ""
	for _, s := range res.SKUs {
		scur := strings.ToUpper(orDefault(s.CurrencyCode, cur))
		price := orDefault(s.OfferSalePrice, s.SKUPrice)
		amt, err := lvAmount(price, scur)
		if err != nil {
			continue
		}
		v := Variant{ExternalID: orDefault(s.SKUAttr, string(s.ID)), InventoryItemID: string(s.SKUID), SKU: s.SKUAttr,
			Barcode: orDefault(s.EANCode, s.Barcode), Price: amt}
		if firstSKU == "" {
			firstSKU = string(s.SKUID)
		}
		var title []string
		for _, pd := range s.PropertyDTOs {
			if v.Options == nil {
				v.Options = map[string]string{}
			}
			val := orDefault(pd.Definition, pd.Value)
			v.Options[lvClean(pd.Name, 60)] = lvClean(val, 120)
			title = append(title, val)
		}
		v.Title = lvClean(strings.Join(title, " / "), 200)
		if n, err := strconv.ParseInt(string(s.AvailableStock), 10, 64); err == nil {
			q := max(n, 0)
			v.Available = &q
		}
		o.Variants = append(o.Variants, v)
		if best < 0 || amt.Minor < best {
			best, cur = amt.Minor, scur
		}
	}
	o.Price = money.New(max(best, 0), cur)
	o.ShippingCost = money.New(0, cur)
	if firstSKU != "" {
		fee, days, err := p.freight(ctx, id, firstSKU, cur)
		switch {
		case err == nil:
			o.ShippingCost = fee
			if days > 0 {
				o.DeliveryDays = days
			}
		case IsRetryable(err) || errors.Is(err, ErrUnauthorized):
			return SourcingOffer{}, err
		}
	}
	return o, nil
}

// freight returns the cheapest delivery option for one unit (aliexpress.ds.freight.query; shipping_fee_cent is in
// cents of shipping_fee_currency).
func (p *aliProvider) freight(ctx context.Context, productID, skuID, cur string) (money.Amount, int, error) {
	req, _ := json.Marshal(map[string]any{"quantity": 1, "shipToCountry": p.c.shipTo, "productId": productID, "language": "en_US",
		"locale": "en_US", "selectedSkuId": skuID, "currency": cur})
	var r struct {
		Result struct {
			Success         bool   `json:"success"`
			Msg             string `json:"msg"`
			DeliveryOptions aliList[struct {
				Code             string `json:"code"`
				ShippingFeeCent  aliStr `json:"shipping_fee_cent"`
				ShippingCurrency string `json:"shipping_fee_currency"`
				FreeShipping     bool   `json:"free_shipping"`
				MaxDeliveryDays  aliStr `json:"max_delivery_days"`
			}] `json:"delivery_options"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.freight.query", "", url.Values{"queryDeliveryReq": {string(req)}}, true, &r); err != nil {
		return money.Amount{}, 0, err
	}
	best, days, bestCur := int64(-1), 0, cur
	for _, d := range r.Result.DeliveryOptions {
		c := strings.ToUpper(orDefault(d.ShippingCurrency, cur))
		fee := int64(0)
		if !d.FreeShipping {
			v, err := lvMinor(string(d.ShippingFeeCent)+"e-2", c)
			if err != nil {
				continue
			}
			fee = v
		}
		if best < 0 || fee < best {
			best, bestCur = fee, c
			days, _ = strconv.Atoi(string(d.MaxDeliveryDays))
		}
	}
	if best < 0 {
		return money.Amount{}, 0, ErrNotFound
	}
	return money.New(best, bestCur), days, nil
}

var aliPhonePrefixes = []struct{ country, prefix string }{{"BD", "+880"}, {"IN", "+91"}, {"PK", "+92"}, {"LK", "+94"}, {"NP", "+977"},
	{"US", "+1"}, {"GB", "+44"}, {"AE", "+971"}, {"SA", "+966"}, {"MY", "+60"}, {"SG", "+65"}}

// PlaceSourcingOrder places the dropship order with the buyer's address (aliexpress.ds.order.create). out_order_id
// is owletly's ref (AliExpress refuses a second order with it). The order is not paid automatically.
func (p *aliProvider) PlaceSourcingOrder(ctx context.Context, in SourcingOrderInput) (SourcingOrder, error) {
	a := in.ShippingAddress
	var fields []apperr.FieldError
	if _, err := strconv.ParseInt(strings.TrimSpace(in.OfferID), 10, 64); err != nil {
		fields = append(fields, apperr.Field("offer_id", "invalid", "an AliExpress product id is numeric"))
	}
	if in.Quantity <= 0 {
		fields = append(fields, apperr.Field("quantity", "invalid", "quantity must be positive"))
	}
	if strings.TrimSpace(in.Ref) == "" {
		fields = append(fields, apperr.Field("ref", "required", "a reference makes the order idempotent"))
	}
	if strings.TrimSpace(a.Line1) == "" || strings.TrimSpace(a.City) == "" || len(strings.TrimSpace(a.Country)) != 2 || strings.TrimSpace(a.Name) == "" {
		fields = append(fields, apperr.Field("shipping_address", "incomplete", "name, address line, city and country are required"))
	}
	if len(fields) > 0 {
		return SourcingOrder{}, apperr.Invalid("the dropship order is incomplete", fields...)
	}
	country := strings.ToUpper(strings.TrimSpace(a.Country))
	addr := map[string]any{"address": lvClean(a.Line1, 200), "city": lvClean(a.City, 100), "country": country,
		"province": lvClean(orDefault(a.Region, orDefault(a.District, a.City)), 100), "full_name": lvClean(a.Name, 100),
		"contact_person": lvClean(a.Name, 100), "locale": "en_US"}
	if a.Line2 != "" || a.Area != "" {
		addr["address2"] = lvClean(strings.TrimSpace(a.Line2+" "+a.Area), 200)
	}
	if a.PostCode != "" {
		addr["zip"] = lvClean(a.PostCode, 20)
	}
	if phone := strings.ReplaceAll(strings.TrimSpace(a.Phone), " ", ""); phone != "" {
		for _, pp := range aliPhonePrefixes {
			if strings.HasPrefix(phone, pp.prefix) {
				addr["phone_country"], phone = pp.prefix, strings.TrimPrefix(phone, pp.prefix)
				break
			}
		}
		addr["mobile_no"] = lvClean(phone, 30)
	}
	item := map[string]any{"product_id": json.Number(strings.TrimSpace(in.OfferID)), "product_count": in.Quantity}
	if in.VariantID != "" {
		item["sku_attr"] = in.VariantID
	}
	if in.Note != "" {
		item["order_memo"] = lvClean(in.Note, 200)
	}
	req, _ := json.Marshal(map[string]any{"out_order_id": lvClean(in.Ref, 64), "logistics_address": addr, "product_items": []any{item}})
	ext, _ := json.Marshal(map[string]any{"payment": map[string]any{"pay_currency": p.c.curr}})
	var r struct {
		Result struct {
			IsSuccess bool            `json:"is_success"`
			ErrorCode string          `json:"error_code"`
			ErrorMsg  string          `json:"error_msg"`
			OrderList json.RawMessage `json:"order_list"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.order.create", "", url.Values{"param_place_order_request4_open_api_d_t_o": {string(req)},
		"ds_extend_request": {string(ext)}}, true, &r); err != nil {
		return SourcingOrder{}, err
	}
	ids := aliOrderIDs(r.Result.OrderList)
	if !r.Result.IsSuccess || len(ids) == 0 {
		switch code := r.Result.ErrorCode; code {
		case "REPEATED_ORDER_ERROR":
			return SourcingOrder{}, apperr.Conflict("aliexpress_duplicate_order", "AliExpress already has an order for this reference")
		case "":
			return SourcingOrder{}, apperr.Unprocessable("aliexpress_order_refused", "AliExpress did not place the order")
		default:
			return SourcingOrder{}, apperr.Unprocessable("aliexpress_order_refused", "AliExpress: "+lvClean(code+" "+r.Result.ErrorMsg, 200)).
				WithMeta("aliexpress_code", lvClean(code, 80))
		}
	}
	return SourcingOrder{ExternalID: ids[0], Status: "placed", Total: money.New(0, p.c.curr), UpdatedAt: p.c.http.now()}, nil
}

// aliOrderIDs reads order_list as [ids] or {"number": [ids]} (numbers or strings).
func aliOrderIDs(raw json.RawMessage) []string {
	var nums aliList[aliStr]
	if json.Unmarshal(raw, &nums) != nil {
		return nil
	}
	out := make([]string, 0, len(nums))
	for _, n := range nums {
		if s := strings.TrimSpace(string(n)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// aliOrderStatus maps the AliExpress order status (official FAQ "订单状态", docId 712).
func aliOrderStatus(status string, shipped bool, ended bool) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "PLACE_ORDER_SUCCESS":
		return "placed" // awaiting the owner's payment
	case "PAYMENT_PROCESSING", "WAIT_SELLER_EXAMINE_MONEY", "RISK_CONTROL", "RISK_CONTROL_HOLD", "WAIT_SELLER_SEND_GOODS":
		return "paid"
	case "SELLER_PART_SEND_GOODS", "WAIT_BUYER_ACCEPT_GOODS", "FUND_PROCESSING":
		return "shipped"
	case "IN_ISSUE", "IN_FROZEN":
		if shipped {
			return "shipped"
		}
		return "paid"
	case "IN_CANCEL":
		return "cancelled"
	case "FINISH", "ARCHIVE":
		if ended && !shipped {
			return "cancelled"
		}
		return "delivered"
	}
	return "placed"
}

// GetSourcingOrder reads the order (aliexpress.trade.ds.order.get) and its tracking (aliexpress.ds.order.tracking.get).
func (p *aliProvider) GetSourcingOrder(ctx context.Context, id string) (SourcingOrder, error) {
	id = strings.TrimSpace(id)
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return SourcingOrder{}, ErrNotFound
	}
	q, _ := json.Marshal(map[string]any{"order_id": json.Number(id)})
	var r struct {
		Result *struct {
			OrderStatus     string `json:"order_status"`
			LogisticsStatus string `json:"logistics_status"`
			GmtCreate       string `json:"gmt_create"`
			OrderAmount     *struct {
				Amount       string `json:"amount"`
				CurrencyCode string `json:"currency_code"`
			} `json:"order_amount"`
			ChildOrders aliList[struct {
				EndReason string `json:"end_reason"`
			}] `json:"child_order_list"`
			Logistics aliList[struct {
				LogisticsNo      string `json:"logistics_no"`
				LogisticsService string `json:"logistics_service"`
			}] `json:"logistics_info_list"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.trade.ds.order.get", "", url.Values{"single_order_query": {string(q)}}, true, &r); err != nil {
		return SourcingOrder{}, err
	}
	if r.Result == nil || r.Result.OrderStatus == "" {
		return SourcingOrder{}, ErrNotFound
	}
	res := r.Result
	out := SourcingOrder{ExternalID: id, UpdatedAt: p.c.http.now(), Total: money.New(0, p.c.curr)}
	if res.OrderAmount != nil {
		cur := strings.ToUpper(orDefault(res.OrderAmount.CurrencyCode, p.c.curr))
		if amt, err := lvAmount(res.OrderAmount.Amount, cur); err == nil {
			out.Total = amt
		}
	}
	for _, l := range res.Logistics {
		if l.LogisticsNo != "" {
			out.TrackingNumber, out.Carrier = lvClean(l.LogisticsNo, 120), lvClean(l.LogisticsService, 60)
			break
		}
	}
	// the tracking API knows the carrier's name and the latest number (best effort)
	var t struct {
		Result struct {
			Ret  bool `json:"ret"`
			Data struct {
				Lines aliList[struct {
					MailNo      string `json:"mail_no"`
					CarrierName string `json:"carrier_name"`
				}] `json:"tracking_detail_line_list"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.order.tracking.get", "", url.Values{"ae_order_id": {id}, "language": {p.c.lang}}, true, &t); err == nil {
		for _, l := range t.Result.Data.Lines {
			if l.MailNo != "" {
				out.TrackingNumber, out.Carrier = lvClean(l.MailNo, 120), lvClean(orDefault(l.CarrierName, out.Carrier), 60)
				break
			}
		}
	} else if IsRetryable(err) || errors.Is(err, ErrUnauthorized) {
		return SourcingOrder{}, err
	}
	ended := false
	for _, c := range res.ChildOrders {
		if c.EndReason != "" {
			ended = true
		}
	}
	out.Status = aliOrderStatus(res.OrderStatus, out.TrackingNumber != "", ended)
	return out, nil
}
