package commerce

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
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

// Daraz live adapter (Daraz Open Platform, Lazada-style "IOP" protocol; kb/architecture/integrations/daraz.md).
//
//   - Auth: seller OAuth "code for token". The consent page is per venture (https://api.daraz.com.bd/oauth/authorize
//     for Bangladesh, .pk, .lk, .com.np); /auth/token/create and /auth/token/refresh run on https://api.daraz.com/rest.
//     The token response names the seller's country and seller id: the account is "<country>:<seller_id>".
//   - Every call is signed: HEX_UPPER(HMAC-SHA256(app_secret, api_path + k1 + v1 + k2 + v2 ...)) over every
//     parameter except "sign", sorted by name in ASCII order, with system parameters app_key, timestamp (ms),
//     sign_method=sha256 and access_token. https://open.daraz.com/doc/doc.htm#/?docId=502 (and docId=503, sample).
//   - API base per venture: https://api.daraz.com.bd/rest (BD), api.daraz.pk (PK), api.daraz.lk (LK),
//     api.daraz.com.np (NP).
//   - Webhooks ("Daraz Webhook", docId=653): Authorization = hex(HMAC-SHA256(app_secret, app_key + raw body)); Daraz
//     retries every 30 minutes, up to 12 times.
//
// Daraz collects every buyer payment (prepaid and cash on delivery) and settles it in statements: orders are always
// platform_collected; owletly only records them (D-587). Standard orders ship through Daraz logistics
// (fulfilled_by_channel) unless the item is "seller own fleet" (delivery_option_sof = 1).

const (
	darazAuthBase = "https://api.daraz.com/rest"
	// darazWebhookHorizon: 12 retries 30 minutes apart.
	darazWebhookHorizon = 6*time.Hour + 30*time.Minute
	darazInventoryBatch = 20 // UpdatePriceQuantity: at most 50 SKUs, 20 recommended
	darazOrderItemBatch = 50
)

type darazVenture struct {
	host, currency string
	tz             *time.Location
}

// darazVentures are the ventures in this build (ISO country → API host, currency, statement time zone).
var darazVentures = map[string]darazVenture{
	"BD": {host: "https://api.daraz.com.bd", currency: "BDT", tz: time.FixedZone("BST", 6*3600)},
	"PK": {host: "https://api.daraz.pk", currency: "PKR", tz: time.FixedZone("PKT", 5*3600)},
	"LK": {host: "https://api.daraz.lk", currency: "LKR", tz: time.FixedZone("SLST", 5*3600+1800)},
	"NP": {host: "https://api.daraz.com.np", currency: "NPR", tz: time.FixedZone("NPT", 5*3600+2700)},
}

func init() {
	Register(PlatformDaraz, Adapter{Provider: newDarazProvider, Authorizer: newDarazAuth, Verifier: darazWebhooks{}})
}

func darazRegion(r string) (string, darazVenture, error) {
	r = strings.ToUpper(strings.TrimSpace(r))
	if r == "" {
		r = "BD" // Bangladesh first
	}
	v, ok := darazVentures[r]
	if !ok {
		return "", darazVenture{}, apperr.Invalid("invalid region", apperr.Field("region", "unsupported", "Daraz region must be BD, PK, LK or NP"))
	}
	return r, v, nil
}

// darazSign signs an API call (see the file comment). Empty values are skipped, as the official SDKs do.
func darazSign(apiPath string, params map[string]string, secret string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || k == "" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(apiPath)
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(params[k])
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(b.String()))
	return strings.ToUpper(hex.EncodeToString(m.Sum(nil)))
}

// darazClient signs and sends calls.
type darazClient struct {
	base, appKey, secret, token string
	http                        *http.Client
	now                         func() time.Time
}

type darazEnvelope struct {
	Code      flexString      `json:"code"`
	Type      string          `json:"type"`
	Message   string          `json:"message"`
	RequestID string          `json:"request_id"`
	Data      json.RawMessage `json:"data"`
	Result    json.RawMessage `json:"result"`
	Detail    []struct {
		Field     string     `json:"field"`
		Message   string     `json:"message"`
		SellerSKU string     `json:"seller_sku"`
		SkuID     flexString `json:"sku_id"`
	} `json:"detail"`
}

var darazWaitRe = regexp.MustCompile(`(\d+)\s*(?:s\b|sec|second)`)

// classify turns a Daraz error envelope into the commerce error contract.
func (c *darazClient) classify(env darazEnvelope) error {
	code := env.Code.String()
	msg := platformMessage(env.Message)
	lc, lm := strings.ToLower(code), strings.ToLower(msg)
	switch {
	case strings.Contains(lc, "accesstoken") || code == "IllegalRefreshToken" || code == "InvalidRefreshToken":
		return ErrUnauthorized
	case strings.Contains(lc, "calllimit") || code == "901" || code == "E901" || strings.Contains(lm, "too frequent") ||
		strings.Contains(lm, "exceeded the limit"):
		d := 5 * time.Second
		if m := darazWaitRe.FindStringSubmatch(lm); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				d = time.Duration(n) * time.Second
			}
		}
		return &RateLimitError{Platform: PlatformDaraz, RetryAfter: min(d, MaxRetryAfter)}
	case code == "6" || code == "15" || code == "1000" || strings.EqualFold(env.Type, "ISP") || lc == "servicetimeout" ||
		lc == "internalerror" || strings.Contains(lc, "systemerror"):
		return ikit.Unavailable(PlatformDaraz, fmt.Errorf("daraz error %s", truncate(code, 40)))
	case code == "IncompleteSignature" || code == "MissingParameter" || code == "InvalidApiPath" || code == "InvalidAppKey":
		return apperr.Internal(fmt.Errorf("daraz: request refused (%s): %s", truncate(code, 40), msg))
	case code == "16" || code == "E016" || code == "208" || code == "207" || code == "E0002":
		return ErrNotFound.WithMessage("the Daraz object does not exist")
	}
	return apperr.Unprocessable("daraz_error", platformMessage("Daraz refused the request ("+code+"): "+msg))
}

// call signs and sends one API call. Reads use GET with every parameter in the query; writes use POST with the
// system parameters and the signature in the query and the business parameters in the form body (the signature
// covers both).
func (c *darazClient) call(ctx context.Context, method, apiPath string, params map[string]string, withToken bool) (darazEnvelope, error) {
	sys := map[string]string{"app_key": c.appKey, "timestamp": strconv.FormatInt(c.now().UnixMilli(), 10), "sign_method": "sha256"}
	if withToken {
		sys["access_token"] = c.token
	}
	all := map[string]string{}
	for k, v := range params {
		all[k] = v
	}
	for k, v := range sys {
		all[k] = v
	}
	sign := darazSign(apiPath, all, c.secret)
	var req *http.Request
	var err error
	if method == http.MethodGet {
		q := url.Values{}
		for k, v := range all {
			if v != "" {
				q.Set(k, v)
			}
		}
		q.Set("sign", sign)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, c.base+apiPath+"?"+q.Encode(), nil)
	} else {
		q, form := url.Values{}, url.Values{}
		for k, v := range sys {
			q.Set(k, v)
		}
		q.Set("sign", sign)
		for k, v := range params {
			if v != "" {
				form.Set(k, v)
			}
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.base+apiPath+"?"+q.Encode(), strings.NewReader(form.Encode()))
		if req != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
		}
	}
	if err != nil {
		return darazEnvelope{}, apperr.Internal(fmt.Errorf("daraz: build request"))
	}
	req.Header.Set("Accept", "application/json")
	res, err := liveDo(c.http, req, PlatformDaraz, c.now())
	if err != nil {
		return darazEnvelope{}, err
	}
	var env darazEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return darazEnvelope{}, apperr.Unprocessable("daraz_bad_response", "Daraz answered an unreadable body (HTTP "+strconv.Itoa(res.Status)+")")
	}
	if env.Code.String() != "0" && env.Code.String() != "" {
		return env, c.classify(env)
	}
	if res.Status >= 400 {
		return env, apperr.Unprocessable("daraz_http_error", "Daraz answered HTTP "+strconv.Itoa(res.Status))
	}
	return env, nil
}

// --- authorization ----------------------------------------------------------------------------------------------

type darazAuth struct {
	cfg Config
	c   darazClient
}

func newDarazAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, ikit.NotConfigured("commerce.daraz", "app key or app secret missing")
	}
	base := darazAuthBase
	if b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); b != "" {
		base = b + "/rest"
	}
	return &darazAuth{cfg: cfg, c: darazClient{base: base, appKey: cfg.App.ClientID, secret: cfg.App.ClientSecret, http: liveHTTP(cfg),
		now: liveClock(cfg)}}, nil
}

func (a *darazAuth) AuthorizeURL(req AuthRequest) (string, error) {
	region, v, err := darazRegion(orDefault(req.Region, a.cfg.Region))
	if err != nil {
		return "", err
	}
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("daraz: state and redirect_uri are required")
	}
	host := v.host
	if b := strings.TrimRight(strings.TrimSpace(a.cfg.BaseURL), "/"); b != "" {
		host = b
	}
	q := url.Values{"response_type": {"code"}, "force_auth": {"true"}, "redirect_uri": {req.RedirectURI}, "client_id": {a.cfg.App.ClientID},
		"state": {req.State}, "country": {strings.ToLower(region)}}
	return host + "/oauth/authorize?" + q.Encode(), nil
}

type darazToken struct {
	AccessToken      string     `json:"access_token"`
	RefreshToken     string     `json:"refresh_token"`
	ExpiresIn        flexString `json:"expires_in"`
	RefreshExpiresIn flexString `json:"refresh_expires_in"`
	Country          string     `json:"country"`
	AccountID        flexString `json:"account_id"`
	Code             flexString `json:"code"`
	Message          string     `json:"message"`
	Type             string     `json:"type"`
	UserInfo         *struct {
		Country   string     `json:"country"`
		SellerID  flexString `json:"seller_id"`
		ShortCode string     `json:"short_code"`
	} `json:"user_info"`
	CountryUserInfo []struct {
		Country   string     `json:"country"`
		SellerID  flexString `json:"seller_id"`
		ShortCode string     `json:"short_code"`
	} `json:"country_user_info"`
}

// fetchToken performs the token call and decodes the top-level token fields.
func (a *darazAuth) fetchToken(ctx context.Context, apiPath string, params map[string]string) (darazToken, error) {
	sys := map[string]string{"app_key": a.c.appKey, "timestamp": strconv.FormatInt(a.c.now().UnixMilli(), 10), "sign_method": "sha256"}
	all := map[string]string{}
	for k, v := range params {
		all[k] = v
	}
	for k, v := range sys {
		all[k] = v
	}
	q, form := url.Values{}, url.Values{}
	for k, v := range sys {
		q.Set(k, v)
	}
	q.Set("sign", darazSign(apiPath, all, a.c.secret))
	for k, v := range params {
		form.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.c.base+apiPath+"?"+q.Encode(), strings.NewReader(form.Encode()))
	if err != nil {
		return darazToken{}, apperr.Internal(fmt.Errorf("daraz: build token request"))
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	req.Header.Set("Accept", "application/json")
	res, err := liveDo(a.c.http, req, PlatformDaraz, a.c.now())
	if err != nil {
		return darazToken{}, err
	}
	var t darazToken
	if err := json.Unmarshal(res.Body, &t); err != nil {
		return darazToken{}, apperr.Unprocessable("oauth_bad_response", "Daraz answered an unreadable token response")
	}
	if code := t.Code.String(); (code != "" && code != "0") || t.AccessToken == "" {
		env := darazEnvelope{Code: t.Code, Type: t.Type, Message: t.Message}
		if cerr := a.c.classify(env); cerr != nil {
			if _, ok := RetryAfterOf(cerr); ok || isUnavailable(cerr) {
				return darazToken{}, cerr
			}
		}
		return darazToken{}, ErrUnauthorized.WithMessage("Daraz refused the authorization (%s)", platformMessage(truncate(orDefault(code, "no_token"), 40)))
	}
	return t, nil
}

func (a *darazAuth) grant(t darazToken, prev Grant) (Grant, error) {
	country, seller, short := "", "", ""
	if t.UserInfo != nil {
		country, seller, short = t.UserInfo.Country, t.UserInfo.SellerID.String(), t.UserInfo.ShortCode
	}
	if seller == "" && len(t.CountryUserInfo) > 0 {
		country, seller, short = t.CountryUserInfo[0].Country, t.CountryUserInfo[0].SellerID.String(), t.CountryUserInfo[0].ShortCode
	}
	if country == "" {
		country, _, _ = strings.Cut(t.Country, ",")
	}
	if country == "" && prev.Extra != nil {
		country = prev.Extra["country"]
	}
	country = strings.ToUpper(strings.TrimSpace(country))
	if seller == "" && prev.AccountID != "" {
		_, seller, _ = strings.Cut(prev.AccountID, ":")
	}
	if seller == "" {
		seller = t.AccountID.String()
	}
	if _, ok := darazVentures[country]; !ok {
		return Grant{}, apperr.Unprocessable("daraz_venture_unsupported", "this Daraz seller account is not in Bangladesh, Pakistan, Sri Lanka or Nepal")
	}
	if seller == "" {
		return Grant{}, apperr.Unprocessable("account_unknown", "Daraz did not identify the seller")
	}
	now := a.c.now()
	g := Grant{AccessToken: t.AccessToken, AccountID: strings.ToLower(country) + ":" + seller, AccountName: orDefault(short, prev.AccountName),
		Extra: map[string]string{"country": country, "seller_id": seller}}
	if n, err := strconv.ParseInt(t.ExpiresIn.String(), 10, 64); err == nil && n > 0 {
		at := now.Add(time.Duration(n) * time.Second).UTC()
		g.ExpiresAt = &at
	}
	if n, err := strconv.ParseInt(t.RefreshExpiresIn.String(), 10, 64); err == nil && n > 0 {
		g.RefreshToken = t.RefreshToken // refresh_expires_in = 0: the token cannot be refreshed
	}
	return g, nil
}

func (a *darazAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	code := strings.TrimSpace(cb.Code)
	if code == "" && cb.Query != nil {
		code = strings.TrimSpace(cb.Query.Get("code"))
	}
	if code == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "Daraz did not return an authorization code")
	}
	if cb.Query != nil && cb.State != "" && cb.Query.Get("state") != "" && cb.Query.Get("state") != cb.State {
		return Grant{}, apperr.BadRequest("invalid_state", "state mismatch")
	}
	t, err := a.fetchToken(ctx, "/auth/token/create", map[string]string{"code": code})
	if err != nil {
		return Grant{}, err
	}
	return a.grant(t, Grant{})
}

func (a *darazAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	if strings.TrimSpace(g.RefreshToken) == "" {
		return Grant{}, ErrUnauthorized.WithMessage("the Daraz authorization cannot be renewed; reconnect the channel")
	}
	t, err := a.fetchToken(ctx, "/auth/token/refresh", map[string]string{"refresh_token": g.RefreshToken})
	if err != nil {
		return Grant{}, err
	}
	ng, err := a.grant(t, g)
	if err != nil {
		return Grant{}, err
	}
	if ng.RefreshToken == "" {
		ng.RefreshToken = g.RefreshToken // the refresh token's own expiry is not reset by a refresh
	}
	return ng, nil
}

// --- provider ---------------------------------------------------------------------------------------------------

type darazProvider struct {
	Unsupported
	c       darazClient
	region  string
	venture darazVenture
	account string
}

func newDarazProvider(cfg Config) (Provider, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, ikit.NotConfigured("commerce.daraz", "app key or app secret missing")
	}
	if strings.TrimSpace(cfg.Grant.AccessToken) == "" {
		return nil, ikit.NotConfigured("commerce.daraz", "the connection has no access token")
	}
	reg := cfg.Setting("country") // the connection's platform setting wins over what the grant recorded
	if reg == "" {
		reg = cfg.Grant.Extra["country"]
	}
	if reg == "" {
		reg, _, _ = strings.Cut(cfg.Grant.AccountID, ":")
	}
	if reg == "" {
		reg = cfg.Region
	}
	region, v, err := darazRegion(reg)
	if err != nil {
		return nil, ikit.NotConfigured("commerce.daraz", "unknown venture")
	}
	base := v.host + "/rest"
	if b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); b != "" {
		base = b + "/rest"
	}
	return &darazProvider{region: region, venture: v, account: cfg.Grant.AccountID,
		c: darazClient{base: base, appKey: cfg.App.ClientID, secret: cfg.App.ClientSecret, token: cfg.Grant.AccessToken,
			http: liveHTTP(cfg), now: liveClock(cfg)}}, nil
}

func (p *darazProvider) Platform() string { return PlatformDaraz }
func (p *darazProvider) Capabilities() Capabilities {
	prof, _ := ProfileOf(PlatformDaraz)
	return prof.Capabilities
}

func (p *darazProvider) get(ctx context.Context, apiPath string, params map[string]string, out any) error {
	env, err := p.c.call(ctx, http.MethodGet, apiPath, params, true)
	if err != nil {
		return err
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return apperr.Unprocessable("daraz_bad_response", "Daraz answered an unexpected shape for "+apiPath)
		}
	}
	return nil
}

// Account describes the seller (GetSeller).
func (p *darazProvider) Account(ctx context.Context) (AccountInfo, error) {
	var d struct {
		Name      string     `json:"name"`
		SellerID  flexString `json:"seller_id"`
		ShortCode string     `json:"short_code"`
	}
	if err := p.get(ctx, "/seller/get", nil, &d); err != nil {
		return AccountInfo{}, err
	}
	id := p.account
	if id == "" && d.SellerID != "" {
		id = strings.ToLower(p.region) + ":" + d.SellerID.String()
	}
	return AccountInfo{ExternalID: id, Name: orDefault(d.Name, d.ShortCode), Currency: p.venture.currency, Country: p.region,
		Timezone: map[string]string{"BD": "Asia/Dhaka", "PK": "Asia/Karachi", "LK": "Asia/Colombo", "NP": "Asia/Kathmandu"}[p.region]}, nil
}

// darazTime parses Daraz time stamps ("2018-02-09T22:44:30+08:00", "2014-10-15 19:12:15 +0800", "2021-03-01
// 00:09:18" in the venture's zone, or epoch milliseconds).
func (p *darazProvider) darazTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e11 {
		return time.UnixMilli(n).UTC()
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05 -0700", "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, p.venture.tz); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func darazISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05-07:00") }

// errDarazMasked: Daraz masks prices, order details and statements ("1***") until the app passes the DataMoat
// sensitive-data review (https://open.daraz.com/doc/doc.htm#/?docId=492). A masked amount is never imported as 0.
var errDarazMasked = apperr.Unprocessable("daraz_data_masked",
	"Daraz masks amounts for this app until its sensitive-data access (DataMoat review) is approved")

func darazMaskedAmount(vals ...flexString) bool {
	for _, v := range vals {
		if strings.Contains(string(v), "*") {
			return true
		}
	}
	return false
}

func (o darazOrder) masked(items []darazItem) bool {
	if darazMaskedAmount(o.ShippingFee, o.Price) {
		return true
	}
	for _, it := range items {
		if darazMaskedAmount(it.ItemPrice, it.VoucherSeller) {
			return true
		}
	}
	return false
}

// --- catalog ----------------------------------------------------------------------------------------------------

type darazSku struct {
	SkuID        flexString `json:"SkuId"`
	SellerSku    string     `json:"SellerSku"`
	ShopSku      string     `json:"ShopSku"`
	Status       string     `json:"Status"`
	Quantity     *int64     `json:"quantity"`
	Available    *int64     `json:"Available"`
	Price        flexString `json:"price"`
	SpecialPrice flexString `json:"special_price"`
	URL          string     `json:"Url"`
	Barcode      string     `json:"barcode_ean"`
	ColorFamily  string     `json:"color_family"`
	Size         string     `json:"size"`
}

type darazProduct struct {
	ItemID      flexString      `json:"item_id"`
	Status      string          `json:"status"`
	UpdatedTime flexString      `json:"updated_time"`
	Images      json.RawMessage `json:"images"`
	Attributes  struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"attributes"`
	Skus []darazSku `json:"skus"`
}

// darazImages accepts ["url", ...] and "[\"url\", ...]" (GetProductItem returns the list as a JSON string).
func darazImages(raw json.RawMessage) []Image {
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			_ = json.Unmarshal([]byte(s), &list)
		}
	}
	var out []Image
	for _, u := range list {
		if u = strings.TrimSpace(u); u != "" {
			out = append(out, Image{URL: u})
		}
	}
	return out
}

func darazListingStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active", "live":
		return ListingActive
	case "deleted":
		return ListingArchived
	case "pending", "rejected":
		return ListingDraft
	}
	return ListingPaused // inactive, sold-out, suspended
}

// darazVariantID is "<item_id>:<sku_id>" (UpdatePriceQuantity wants both).
func darazVariantID(itemID, skuID string) string {
	itemID, skuID = strings.TrimSpace(itemID), strings.TrimSpace(skuID)
	if itemID == "" {
		return skuID
	}
	return itemID + ":" + skuID
}

func (p *darazProvider) listing(d darazProduct) Listing {
	cur := p.venture.currency
	l := Listing{ExternalID: d.ItemID.String(), Title: d.Attributes.Name, Description: d.Attributes.Description,
		Status: darazListingStatus(d.Status), Images: darazImages(d.Images), UpdatedAt: p.darazTime(d.UpdatedTime.String())}
	for _, s := range d.Skus {
		price := mustMinor(s.Price.String(), cur)
		v := Variant{ExternalID: darazVariantID(d.ItemID.String(), s.SkuID.String()), InventoryItemID: d.ItemID.String(), SKU: s.SellerSku,
			Barcode: s.Barcode, Title: s.ShopSku, Price: price}
		if sp := mustMinor(s.SpecialPrice.String(), cur); sp.Minor > 0 && sp.Minor < price.Minor {
			c := price
			v.Price, v.CompareAt = sp, &c
		}
		if s.Quantity != nil {
			v.Available = s.Quantity
		} else if s.Available != nil {
			v.Available = s.Available
		}
		if s.ColorFamily != "" || s.Size != "" {
			v.Options = map[string]string{}
			if s.ColorFamily != "" {
				v.Options["color_family"] = s.ColorFamily
			}
			if s.Size != "" {
				v.Options["size"] = s.Size
			}
		}
		if l.URL == "" {
			l.URL = s.URL
		}
		l.Variants = append(l.Variants, v)
	}
	return l
}

// ListListings pages through products (GetProducts, filter=all, offset paging).
func (p *darazProvider) ListListings(ctx context.Context, q ListingQuery) (Page[Listing], error) {
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	offset, _ := strconv.Atoi(string(q.Cursor))
	params := map[string]string{"filter": "all", "limit": strconv.Itoa(limit), "offset": strconv.Itoa(max(offset, 0))}
	if q.UpdatedSince != nil {
		params["update_after"] = darazISO(*q.UpdatedSince)
	}
	var d struct {
		TotalProducts flexString     `json:"total_products"`
		Products      []darazProduct `json:"products"`
	}
	if err := p.get(ctx, "/products/get", params, &d); err != nil {
		return Page[Listing]{}, err
	}
	out := Page[Listing]{Next: q.Cursor}
	for _, pr := range d.Products {
		out.Items = append(out.Items, p.listing(pr))
	}
	next := offset + len(d.Products)
	total, _ := strconv.Atoi(d.TotalProducts.String())
	if len(d.Products) > 0 && (next < total || (total == 0 && len(d.Products) == limit)) {
		out.HasMore = true
	}
	out.Next = Cursor(strconv.Itoa(next))
	return out, nil
}

func (p *darazProvider) productItem(ctx context.Context, itemID, sellerSKU string) (darazProduct, error) {
	params := map[string]string{}
	if itemID != "" {
		params["item_id"] = itemID
	} else {
		params["seller_sku"] = sellerSKU
	}
	var d darazProduct
	if err := p.get(ctx, "/product/item/get", params, &d); err != nil {
		return darazProduct{}, err
	}
	if d.ItemID == "" {
		return darazProduct{}, ErrNotFound.WithMessage("the Daraz product does not exist")
	}
	return d, nil
}

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// post sends a write call and returns its envelope.
func (p *darazProvider) post(ctx context.Context, apiPath string, params map[string]string) (darazEnvelope, error) {
	return p.c.call(ctx, http.MethodPost, apiPath, params, true)
}

// UpsertListing updates an existing Daraz product (title, description, prices; quantities through
// UpdatePriceQuantity). A product that does not exist on Daraz yet is created (/product/create) when the input
// names its Daraz category (ListingInput.Category) — with brand and category attributes from ListingInput.Attributes
// and SKU attributes (package dimensions, sale properties) from VariantInput.Attributes, images migrated to Daraz
// first (/image/migrate). Without a category it answers daraz_category_required (create it in Seller Center, or set
// the category). A retried publish finds the product by seller SKU.
func (p *darazProvider) UpsertListing(ctx context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, unprocessable("invalid_listing", err.Error())
	}
	itemID, _, _ := strings.Cut(strings.TrimSpace(in.ExternalID), ":")
	var cur darazProduct
	var err error
	if itemID != "" {
		cur, err = p.productItem(ctx, itemID, "")
	} else {
		for _, v := range in.Variants {
			if strings.TrimSpace(v.SKU) == "" {
				continue
			}
			if cur, err = p.productItem(ctx, "", strings.TrimSpace(v.SKU)); err == nil || !apperr.IsNotFound(err) {
				break
			}
		}
		if err == nil && cur.ItemID == "" {
			err = ErrNotFound
		}
	}
	if err != nil {
		if apperr.IsNotFound(err) {
			if strings.TrimSpace(in.Category) != "" {
				return p.createProduct(ctx, in)
			}
			return Listing{}, apperr.Unprocessable("daraz_category_required",
				"set the product's Daraz category (and brand) to create it, or create it in Daraz Seller Center first; Owletly then links it by seller SKU")
		}
		return Listing{}, err
	}
	bySKU := map[string]darazSku{}
	for _, s := range cur.Skus {
		bySKU[s.SellerSku] = s
	}
	var skus strings.Builder
	var qty []InventoryUpdate
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, p.venture.currency) {
			return Listing{}, unprocessable("currency_mismatch", "Daraz "+p.region+" sells in "+p.venture.currency+", the price is in "+v.Price.Currency)
		}
		s, ok := bySKU[strings.TrimSpace(v.SKU)]
		if !ok && v.ExternalID != "" {
			_, sid, _ := strings.Cut(v.ExternalID, ":")
			for _, x := range cur.Skus {
				if x.SkuID.String() == sid {
					s, ok = x, true
				}
			}
		}
		if !ok {
			return Listing{}, apperr.Unprocessable("daraz_variation_missing",
				"add the variation "+platformMessage(v.SKU)+" in Daraz Seller Center first (Daraz needs its sale properties)")
		}
		price := v.Price
		fmt.Fprintf(&skus, "<Sku><SkuId>%s</SkuId><SellerSku>%s</SellerSku>", xmlText(s.SkuID.String()), xmlText(s.SellerSku))
		if v.CompareAt != nil && v.CompareAt.Minor > price.Minor {
			fmt.Fprintf(&skus, "<price>%s</price><special_price>%s</special_price>", minorDecimal(*v.CompareAt), minorDecimal(price))
		} else {
			fmt.Fprintf(&skus, "<price>%s</price>", minorDecimal(price))
		}
		skus.WriteString("</Sku>")
		if v.Quantity != nil {
			qty = append(qty, InventoryUpdate{ExternalVariantID: darazVariantID(cur.ItemID.String(), s.SkuID.String()), Available: max(*v.Quantity, 0)})
		}
	}
	attrs := "<name>" + xmlText(strings.TrimSpace(in.Title)) + "</name>"
	if strings.TrimSpace(in.Description) != "" {
		attrs += "<description>" + xmlText(in.Description) + "</description>"
	}
	payload := `<?xml version="1.0" encoding="UTF-8"?><Request><Product><ItemId>` + xmlText(cur.ItemID.String()) + `</ItemId><Attributes>` +
		attrs + `</Attributes><Skus>` + skus.String() + `</Skus></Product></Request>`
	if _, err := p.post(ctx, "/product/update", map[string]string{"payload": payload}); err != nil {
		return Listing{}, err
	}
	if len(qty) > 0 {
		res, err := p.SetInventory(ctx, qty)
		if err != nil {
			return Listing{}, err
		}
		for _, r := range res {
			if r.Error != "" {
				return Listing{}, unprocessable("daraz_inventory_refused", "Daraz refused the quantity: "+r.Error)
			}
		}
	}
	fresh, err := p.productItem(ctx, cur.ItemID.String(), "")
	if err != nil {
		return Listing{}, err
	}
	return p.listing(fresh), nil
}

// darazAttrKeyRe: Daraz attribute names (category attributes and SKU attributes are snake_case identifiers).
var darazAttrKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

// darazCategoryRe: Daraz category ids are numeric.
var darazCategoryRe = regexp.MustCompile(`^[0-9]{1,12}$`)

// darazAttrXML renders attributes as <key>value</key> in a stable order (unknown-looking keys are dropped).
func darazAttrXML(b *strings.Builder, attrs map[string]string, skip ...string) {
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		if darazAttrKeyRe.MatchString(k) && !containsString(skip, k) && strings.TrimSpace(attrs[k]) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "<%s>%s</%s>", k, xmlText(strings.TrimSpace(attrs[k])), k)
	}
}

// migrateImage copies a public image into Daraz's image space (/image/migrate) and returns the Daraz URL.
func (p *darazProvider) migrateImage(ctx context.Context, src string) (string, error) {
	payload := `<?xml version="1.0" encoding="UTF-8" ?><Request><Image><Url>` + xmlText(src) + `</Url></Image></Request>`
	env, err := p.post(ctx, "/image/migrate", map[string]string{"payload": payload})
	if err != nil {
		return "", err
	}
	var d struct {
		Image struct {
			URL      string `json:"url"`
			HashCode string `json:"hash_code"`
		} `json:"image"`
	}
	if err := json.Unmarshal(orRaw(env.Data, env.Result), &d); err != nil || d.Image.URL == "" {
		return "", unprocessable("daraz_image_refused", "Daraz did not accept the product image")
	}
	return d.Image.URL, nil
}

func orRaw(a, b json.RawMessage) json.RawMessage {
	if len(a) > 0 && string(a) != "null" {
		return a
	}
	return b
}

// createProduct creates a Daraz product in ListingInput.Category (CreateProduct XML payload: PrimaryCategory,
// Images, Attributes {name, description, brand, …}, Skus {SellerSku, quantity, price, package_*, sale props}).
func (p *darazProvider) createProduct(ctx context.Context, in ListingInput) (Listing, error) {
	cat := strings.TrimSpace(in.Category)
	if !darazCategoryRe.MatchString(cat) {
		return Listing{}, unprocessable("daraz_category_invalid", "the Daraz category must be a numeric category id")
	}
	var imgs []string
	for _, im := range in.Images {
		if len(imgs) >= 8 {
			break
		}
		if !strings.HasPrefix(im.URL, "https://") {
			continue
		}
		u, err := p.migrateImage(ctx, im.URL)
		if err != nil {
			return Listing{}, err
		}
		imgs = append(imgs, u)
	}
	if len(imgs) == 0 {
		return Listing{}, unprocessable("daraz_image_required", "Daraz needs at least one https product image to create a product")
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" ?><Request><Product><PrimaryCategory>` + xmlText(cat) + `</PrimaryCategory><Images>`)
	for _, u := range imgs {
		b.WriteString("<Image>" + xmlText(u) + "</Image>")
	}
	b.WriteString("</Images><Attributes><name>" + xmlText(strings.TrimSpace(in.Title)) + "</name>")
	if d := strings.TrimSpace(in.Description); d != "" {
		b.WriteString("<description>" + xmlText(d) + "</description>")
	}
	b.WriteString("<brand>" + xmlText(orDefault(strings.TrimSpace(in.Attributes["brand"]), "No Brand")) + "</brand>")
	darazAttrXML(&b, in.Attributes, "name", "description", "brand")
	b.WriteString("</Attributes><Skus>")
	for _, v := range in.Variants {
		if v.Price.Currency != "" && !strings.EqualFold(v.Price.Currency, p.venture.currency) {
			return Listing{}, unprocessable("currency_mismatch", "Daraz "+p.region+" sells in "+p.venture.currency+", the price is in "+v.Price.Currency)
		}
		sku := strings.TrimSpace(v.SKU)
		if sku == "" {
			return Listing{}, unprocessable("invalid_listing", "every Daraz SKU needs a seller SKU")
		}
		q := int64(0)
		if v.Quantity != nil {
			q = max(*v.Quantity, 0)
		}
		fmt.Fprintf(&b, "<Sku><SellerSku>%s</SellerSku><quantity>%d</quantity>", xmlText(sku), q)
		if v.CompareAt != nil && v.CompareAt.Minor > v.Price.Minor {
			fmt.Fprintf(&b, "<price>%s</price><special_price>%s</special_price>", minorDecimal(*v.CompareAt), minorDecimal(v.Price))
		} else {
			fmt.Fprintf(&b, "<price>%s</price>", minorDecimal(v.Price))
		}
		darazAttrXML(&b, v.Attributes, "sellersku", "quantity", "price", "special_price")
		b.WriteString("</Sku>")
	}
	b.WriteString("</Skus></Product></Request>")
	env, err := p.post(ctx, "/product/create", map[string]string{"payload": b.String()})
	if err != nil {
		return Listing{}, err
	}
	var d struct {
		ItemID flexString `json:"item_id"`
	}
	if err := json.Unmarshal(orRaw(env.Data, env.Result), &d); err != nil || d.ItemID == "" {
		return Listing{}, unprocessable("daraz_bad_response", "Daraz created the product but returned no item id")
	}
	fresh, err := p.productItem(ctx, d.ItemID.String(), "")
	if err != nil {
		return Listing{}, err
	}
	return p.listing(fresh), nil
}

// SetListingStatus deactivates a product (DeactivateProduct) or re-activates its SKUs (UpdateProduct Status).
func (p *darazProvider) SetListingStatus(ctx context.Context, externalListingID, status string) error {
	itemID, _, _ := strings.Cut(strings.TrimSpace(externalListingID), ":")
	if itemID == "" {
		return ErrNotFound.WithMessage("no Daraz item id")
	}
	switch status {
	case ListingPaused, ListingDraft, ListingArchived:
		_, err := p.post(ctx, "/product/deactivate", map[string]string{"apiRequestBody": `<Request><Product><ItemId>` + xmlText(itemID) +
			`</ItemId></Product></Request>`})
		if err != nil && strings.Contains(strings.ToLower(apperr.From(err).Message), "not online") {
			return nil // already inactive
		}
		return err
	case ListingActive:
		cur, err := p.productItem(ctx, itemID, "")
		if err != nil {
			return err
		}
		var skus strings.Builder
		for _, s := range cur.Skus {
			fmt.Fprintf(&skus, "<Sku><SkuId>%s</SkuId><SellerSku>%s</SellerSku><Status>active</Status></Sku>", xmlText(s.SkuID.String()), xmlText(s.SellerSku))
		}
		_, err = p.post(ctx, "/product/update", map[string]string{"payload": `<?xml version="1.0" encoding="UTF-8"?><Request><Product><ItemId>` +
			xmlText(itemID) + `</ItemId><Skus>` + skus.String() + `</Skus></Product></Request>`})
		return err
	}
	return unprocessable("invalid_status", "unknown listing status "+status)
}

// SetInventory sets sellable quantities (UpdatePriceQuantity, 20 SKUs per call). LocationID is a Daraz warehouse
// code (multi-warehouse sellers); "" sets the SKU's single quantity.
func (p *darazProvider) SetInventory(ctx context.Context, updates []InventoryUpdate) ([]InventoryResult, error) {
	results := make([]InventoryResult, len(updates))
	for i, u := range updates {
		results[i] = InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: max(u.Available, 0)}
	}
	for start := 0; start < len(updates); start += darazInventoryBatch {
		end := min(start+darazInventoryBatch, len(updates))
		var b strings.Builder
		b.WriteString(`<Request><Product><Skus>`)
		for i := start; i < end; i++ {
			u := updates[i]
			itemID, skuID, ok := strings.Cut(u.ExternalVariantID, ":")
			if !ok {
				itemID, skuID = strings.TrimSpace(u.InventoryItemID), u.ExternalVariantID
			}
			b.WriteString("<Sku>")
			if itemID != "" {
				fmt.Fprintf(&b, "<ItemId>%s</ItemId>", xmlText(itemID))
			}
			fmt.Fprintf(&b, "<SkuId>%s</SkuId>", xmlText(skuID))
			if loc := strings.TrimSpace(u.LocationID); loc != "" {
				fmt.Fprintf(&b, "<MultiWarehouseInventories><MultiWarehouseInventory><WarehouseCode>%s</WarehouseCode><Quantity>%d</Quantity></MultiWarehouseInventory></MultiWarehouseInventories>",
					xmlText(loc), results[i].Available)
			} else {
				fmt.Fprintf(&b, "<Quantity>%d</Quantity>", results[i].Available)
			}
			b.WriteString("</Sku>")
		}
		b.WriteString(`</Skus></Product></Request>`)
		env, err := p.post(ctx, "/product/price_quantity/update", map[string]string{"payload": b.String()})
		if err == nil {
			continue
		}
		if IsRetryable(err) || apperr.HasCode(err, ErrUnauthorized.Code) {
			return nil, err
		}
		msg := apperr.From(err).Message
		matched := false
		for _, d := range env.Detail {
			for i := start; i < end; i++ {
				_, skuID, _ := strings.Cut(updates[i].ExternalVariantID, ":")
				if d.SkuID.String() != "" && (d.SkuID.String() == skuID || d.SkuID.String() == updates[i].ExternalVariantID) {
					results[i].Error, results[i].Permanent, matched = platformMessage(d.Message), true, true
				}
			}
		}
		for i := start; i < end; i++ {
			if results[i].Error == "" {
				results[i].Error = msg
				if !matched {
					results[i].Permanent = apperr.HasCode(err, ErrNotFound.Code)
				}
			}
		}
	}
	return results, nil
}

// --- orders -----------------------------------------------------------------------------------------------------

type darazAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
	Address1  string `json:"address1"`
	Address2  string `json:"address2"`
	Address3  string `json:"address3"`
	Address4  string `json:"address4"`
	Address5  string `json:"address5"`
	City      string `json:"city"`
	PostCode  string `json:"post_code"`
	Country   string `json:"country"`
}

type darazOrder struct {
	OrderID           flexString   `json:"order_id"`
	OrderNumber       flexString   `json:"order_number"`
	CreatedAt         string       `json:"created_at"`
	UpdatedAt         string       `json:"updated_at"`
	Price             flexString   `json:"price"`
	ShippingFee       flexString   `json:"shipping_fee"`
	PaymentMethod     string       `json:"payment_method"`
	Statuses          []string     `json:"statuses"`
	CustomerFirstName string       `json:"customer_first_name"`
	CustomerLastName  string       `json:"customer_last_name"`
	BuyerNote         string       `json:"buyer_note"`
	AddressShipping   darazAddress `json:"address_shipping"`
}

type darazItem struct {
	OrderItemID       flexString `json:"order_item_id"`
	OrderID           flexString `json:"order_id"`
	ProductID         flexString `json:"product_id"`
	SkuID             flexString `json:"sku_id"`
	SKU               string     `json:"sku"`
	ShopSKU           string     `json:"shop_sku"`
	Name              string     `json:"name"`
	Status            string     `json:"status"`
	ItemPrice         flexString `json:"item_price"`
	PaidPrice         flexString `json:"paid_price"`
	VoucherSeller     flexString `json:"voucher_seller"`
	VoucherPlatform   flexString `json:"voucher_platform"`
	Currency          string     `json:"currency"`
	TrackingCode      string     `json:"tracking_code"`
	ShipmentProvider  string     `json:"shipment_provider"`
	PackageID         string     `json:"package_id"`
	DeliveryOptionSOF flexString `json:"delivery_option_sof"`
	UpdatedAt         string     `json:"updated_at"`
	Reason            string     `json:"reason"`
}

// darazItemStatus maps an order-item status (table in the integration doc §6).
func darazItemStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "unpaid":
		return OrderPending
	case "pending", "topack":
		return OrderPaid
	case "packed", "ready_to_ship", "ready_to_ship_pending", "repacked", "toship":
		return OrderProcessing
	case "shipped", "lost_by_3pl", "damaged_by_3pl": // left the seller; Daraz settles losses in the statement
		return OrderShipped
	case "delivered":
		return OrderDelivered
	case "canceled", "cancelled":
		return OrderCancelled
	case "returned", "failed", "shipped_back", "shipped_back_success", "shipped_back_failed", "package_scrapped", "back_to_shipper":
		return OrderReturned
	}
	return OrderPending
}

var darazStatusRank = map[string]int{OrderPending: 0, OrderPaid: 1, OrderProcessing: 2, OrderShipped: 3, OrderDelivered: 4, OrderReturned: 5}

// darazOrderStatus aggregates item statuses: cancelled only when every item is; otherwise the least advanced of the
// live items (returned only when every live item came back).
func darazOrderStatus(items []darazItem) string {
	live := []string{}
	for _, it := range items {
		if st := darazItemStatus(it.Status); st != OrderCancelled {
			live = append(live, st)
		}
	}
	if len(live) == 0 {
		return OrderCancelled
	}
	allReturned := true
	best := OrderReturned
	for _, st := range live {
		if st != OrderReturned {
			allReturned = false
			if darazStatusRank[st] < darazStatusRank[best] {
				best = st
			}
		}
	}
	if allReturned {
		return OrderReturned
	}
	return best
}

func (p *darazProvider) order(o darazOrder, items []darazItem) ExternalOrder {
	cur := p.venture.currency
	id := o.OrderID.String()
	out := ExternalOrder{ExternalID: id, Number: orDefault(o.OrderNumber.String(), id), Currency: cur, PlatformCollected: true,
		FulfilledByChannel: true, Note: o.BuyerNote, PlacedAt: p.darazTime(o.CreatedAt), UpdatedAt: p.darazTime(o.UpdatedAt),
		Discount: money.New(0, cur), Tax: money.New(0, cur), Shipping: mustMinor(o.ShippingFee.String(), cur)}
	out.Status = darazOrderStatus(items)
	method := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	out.PaymentMethod = "daraz_" + orDefault(strings.ReplaceAll(method, " ", "_"), "unknown")
	switch {
	case out.Status == OrderPending:
		out.PaymentStatus = PaymentPending
	case out.Status == OrderReturned || out.Status == OrderRefunded:
		out.PaymentStatus = PaymentRefunded
	case method == "cod" || strings.Contains(method, "cash"):
		out.PaymentStatus = PaymentCOD // Daraz collects it on delivery
		if out.Status == OrderDelivered {
			out.PaymentStatus = PaymentPaid
		}
	default:
		out.PaymentStatus = PaymentPaid
	}
	if out.Status == OrderCancelled && out.PaymentStatus == PaymentPaid {
		out.PaymentStatus = PaymentRefunded
	}
	type group struct {
		line ExternalLine
		ids  []string
	}
	groups := map[string]*group{}
	var order []string
	allCancelled := out.Status == OrderCancelled
	packages := map[string]bool{}
	for _, it := range items {
		if it.DeliveryOptionSOF.String() == "1" {
			out.FulfilledByChannel = false // seller own fleet
		}
		if !allCancelled && darazItemStatus(it.Status) == OrderCancelled {
			continue
		}
		vid := darazVariantID(it.ProductID.String(), it.SkuID.String())
		if vid == "" {
			vid = it.SKU
		}
		g := groups[vid]
		if g == nil {
			g = &group{line: ExternalLine{ExternalVariantID: vid, ExternalListingID: it.ProductID.String(), SKU: it.SKU, Title: it.Name,
				UnitPrice: mustMinor(it.ItemPrice.String(), cur), Discount: money.New(0, cur)}}
			groups[vid] = g
			order = append(order, vid)
		}
		g.line.Quantity++
		g.line.Discount = money.New(g.line.Discount.Minor+abs64(mustMinor(it.VoucherSeller.String(), cur).Minor), cur)
		g.ids = append(g.ids, it.OrderItemID.String())
		if it.TrackingCode != "" && !packages[it.TrackingCode] {
			packages[it.TrackingCode] = true
			st := "shipped"
			switch darazItemStatus(it.Status) {
			case OrderProcessing, OrderPaid:
				st = "pending"
			case OrderDelivered:
				st = "delivered"
			case OrderCancelled:
				st = "cancelled"
			}
			out.Fulfillments = append(out.Fulfillments, Fulfillment{ExternalID: orDefault(it.PackageID, it.TrackingCode), ExternalOrderID: id,
				Status: st, Carrier: it.ShipmentProvider, TrackingNumber: it.TrackingCode, ByChannel: it.DeliveryOptionSOF.String() != "1",
				CreatedAt: p.darazTime(it.UpdatedAt)})
		}
		if it.Reason != "" && out.CancelReason == "" && darazItemStatus(it.Status) == OrderCancelled {
			out.CancelReason = platformMessage(it.Reason)
		}
	}
	sum := int64(0)
	for _, k := range order {
		g := groups[k]
		g.line.ExternalLineID = strings.Join(g.ids, ",")
		out.Lines = append(out.Lines, g.line)
		sum += g.line.UnitPrice.Minor*g.line.Quantity - g.line.Discount.Minor
	}
	// the seller's side of the order: item prices less seller-funded vouchers, plus the shipping the buyer paid
	// (platform vouchers are funded by Daraz and settled in the statement)
	out.Total = money.New(sum+out.Shipping.Minor, cur)
	a := o.AddressShipping
	phone := a.Phone
	masked := strings.Contains(phone, "*")
	if masked {
		phone = ""
	}
	out.ShippingAddress = Address{Name: strings.TrimSpace(a.FirstName + " " + a.LastName), Line1: a.Address1, Line2: a.Address2,
		Area: a.Address5, City: orDefault(a.Address4, a.City), Region: a.Address3, PostCode: a.PostCode, Country: p.region, Phone: phone}
	out.Customer = Customer{Name: strings.TrimSpace(o.CustomerFirstName + " " + o.CustomerLastName), Phone: phone, Masked: masked || phone == ""}
	return out
}

// orderItems fetches the items of up to 50 orders (GetMultipleOrderItems).
func (p *darazProvider) orderItems(ctx context.Context, ids []string) (map[string][]darazItem, error) {
	out := map[string][]darazItem{}
	for start := 0; start < len(ids); start += darazOrderItemBatch {
		chunk := ids[start:min(start+darazOrderItemBatch, len(ids))]
		var d []struct {
			OrderID    flexString  `json:"order_id"`
			OrderItems []darazItem `json:"order_items"`
		}
		if err := p.get(ctx, "/orders/items/get", map[string]string{"order_ids": "[" + strings.Join(chunk, ",") + "]"}, &d); err != nil {
			return nil, err
		}
		for _, o := range d {
			out[o.OrderID.String()] = append(out[o.OrderID.String()], o.OrderItems...)
		}
	}
	return out, nil
}

// ListOrders scans orders updated at or after the cursor, sorted by creation (stable while orders change), and
// fetches their items in one call per page. The first scan reads 30 days; closed history is never imported.
func (p *darazProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.c.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset, _ := strconv.Atoi(sc.Page)
	var d struct {
		CountTotal flexString   `json:"countTotal"`
		Orders     []darazOrder `json:"orders"`
	}
	if err := p.get(ctx, "/orders/get", map[string]string{"update_after": darazISO(sc.Since), "sort_by": "created_at",
		"sort_direction": "ASC", "offset": strconv.Itoa(max(offset, 0)), "limit": strconv.Itoa(limit)}, &d); err != nil {
		return Page[ExternalOrder]{}, err
	}
	ids := make([]string, 0, len(d.Orders))
	for _, o := range d.Orders {
		ids = append(ids, o.OrderID.String())
	}
	items := map[string][]darazItem{}
	if len(ids) > 0 {
		var err error
		if items, err = p.orderItems(ctx, ids); err != nil {
			return Page[ExternalOrder]{}, err
		}
	}
	out := Page[ExternalOrder]{}
	for _, o := range d.Orders {
		if o.masked(items[o.OrderID.String()]) {
			return Page[ExternalOrder]{}, errDarazMasked
		}
		sc.see(p.darazTime(o.UpdatedAt))
		eo := p.order(o, items[o.OrderID.String()])
		if sc.skipHistory(eo) {
			continue
		}
		out.Items = append(out.Items, eo)
	}
	next := offset + len(d.Orders)
	total, _ := strconv.Atoi(d.CountTotal.String())
	if len(d.Orders) == limit && (total == 0 || next < total) {
		out.HasMore, out.Next = true, sc.more(strconv.Itoa(next))
	} else {
		out.Next = sc.done(p.c.now())
	}
	return out, nil
}

// GetOrder pulls one order with its items (webhooks are hints).
func (p *darazProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	id := strings.TrimSpace(externalOrderID)
	var o darazOrder
	if err := p.get(ctx, "/order/get", map[string]string{"order_id": id}, &o); err != nil {
		return ExternalOrder{}, err
	}
	if o.OrderID == "" {
		return ExternalOrder{}, ErrNotFound.WithMessage("the Daraz order does not exist")
	}
	var items []darazItem
	if err := p.get(ctx, "/order/items/get", map[string]string{"order_id": id}, &items); err != nil {
		return ExternalOrder{}, err
	}
	if o.masked(items) {
		return ExternalOrder{}, errDarazMasked
	}
	return p.order(o, items), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment marks items ready to ship. With a tracking number (the seller's own courier, "dropship"):
// SetStatusToReadyToShip with shipment_provider + tracking_number. Without one (Daraz logistics): Pack with
// shipping_allocate_type TFS (Daraz allocates the carrier and returns the tracking number) then ReadyToShip on the
// package. A retry finds the items already packed / ready to ship and returns their package.
func (p *darazProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	oid := strings.TrimSpace(in.ExternalOrderID)
	var items []darazItem
	if err := p.get(ctx, "/order/items/get", map[string]string{"order_id": oid}, &items); err != nil {
		return Fulfillment{}, err
	}
	if len(items) == 0 {
		return Fulfillment{}, ErrNotFound.WithMessage("the Daraz order has no items")
	}
	want := map[string]bool{}
	for _, l := range in.LineIDs {
		for _, id := range strings.Split(l, ",") {
			if id = strings.TrimSpace(id); id != "" {
				want[id] = true
			}
		}
	}
	track := strings.TrimSpace(in.TrackingNumber)
	var todo []string
	var done *Fulfillment
	for _, it := range items {
		iid := it.OrderItemID.String()
		if len(want) > 0 && !want[iid] {
			continue
		}
		switch darazItemStatus(it.Status) {
		case OrderPaid:
			todo = append(todo, iid)
		case OrderProcessing, OrderShipped, OrderDelivered:
			if track == "" || it.TrackingCode == track {
				f := Fulfillment{ExternalID: orDefault(it.PackageID, it.TrackingCode), ExternalOrderID: oid, Status: "pending",
					Carrier: it.ShipmentProvider, TrackingNumber: it.TrackingCode, ByChannel: track == "", CreatedAt: p.c.now()}
				done = &f
			}
		}
	}
	if len(todo) == 0 {
		if done != nil {
			return *done, nil
		}
		return Fulfillment{}, unprocessable("nothing_to_fulfil", "the Daraz order has no item waiting to be packed")
	}
	ids := "[" + strings.Join(todo, ",") + "]"
	if track != "" {
		if strings.TrimSpace(in.Carrier) == "" {
			return Fulfillment{}, unprocessable("carrier_required", "a shipment provider is required with a tracking number")
		}
		if _, err := p.post(ctx, "/order/rts", map[string]string{"delivery_type": "dropship", "order_item_ids": ids,
			"shipment_provider": strings.TrimSpace(in.Carrier), "tracking_number": track}); err != nil {
			return Fulfillment{}, err
		}
		return Fulfillment{ExternalID: track, ExternalOrderID: oid, Status: "pending", Carrier: strings.TrimSpace(in.Carrier),
			TrackingNumber: track, TrackingURL: in.TrackingURL, CreatedAt: p.c.now()}, nil
	}
	packReq, _ := json.Marshal(map[string]any{"pack_order_list": []map[string]any{{"order_id": oid, "order_item_list": todo}},
		"delivery_type": "dropship", "shipping_allocate_type": "TFS"})
	env, err := p.post(ctx, "/order/fulfill/pack", map[string]string{"packReq": string(packReq)})
	if err != nil {
		return Fulfillment{}, err
	}
	var pr struct {
		Success   flexString `json:"success"`
		ErrorCode flexString `json:"error_code"`
		ErrorMsg  string     `json:"error_msg"`
		Data      struct {
			PackOrderList []struct {
				OrderItemList []struct {
					OrderItemID      flexString `json:"order_item_id"`
					ItemErrCode      flexString `json:"item_err_code"`
					Msg              string     `json:"msg"`
					TrackingNumber   string     `json:"tracking_number"`
					ShipmentProvider string     `json:"shipment_provider"`
					PackageID        string     `json:"package_id"`
				} `json:"order_item_list"`
			} `json:"pack_order_list"`
		} `json:"data"`
	}
	_ = json.Unmarshal(env.Result, &pr)
	var f Fulfillment
	pkgs := map[string]bool{}
	for _, po := range pr.Data.PackOrderList {
		for _, it := range po.OrderItemList {
			if c := it.ItemErrCode.String(); c != "" && c != "0" {
				return Fulfillment{}, unprocessable("daraz_pack_refused", "Daraz refused to pack the item: "+orDefault(it.Msg, c))
			}
			if it.PackageID != "" {
				pkgs[it.PackageID] = true
				f = Fulfillment{ExternalID: it.PackageID, ExternalOrderID: oid, Status: "pending", Carrier: it.ShipmentProvider,
					TrackingNumber: it.TrackingNumber, ByChannel: true, CreatedAt: p.c.now()}
			}
		}
	}
	if len(pkgs) == 0 {
		return Fulfillment{}, unprocessable("daraz_pack_refused", "Daraz did not create a package: "+orDefault(pr.ErrorMsg, pr.ErrorCode.String()))
	}
	var list []map[string]string
	for id := range pkgs {
		list = append(list, map[string]string{"package_id": id})
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["package_id"] < list[j]["package_id"] })
	rtsReq, _ := json.Marshal(map[string]any{"packages": list})
	env, err = p.post(ctx, "/order/package/rts", map[string]string{"readyToShipReq": string(rtsReq)})
	if err != nil {
		return Fulfillment{}, err
	}
	var rr struct {
		Data struct {
			Packages []struct {
				PackageID   string     `json:"package_id"`
				ItemErrCode flexString `json:"item_err_code"`
				Msg         string     `json:"msg"`
			} `json:"packages"`
		} `json:"data"`
	}
	_ = json.Unmarshal(env.Result, &rr)
	for _, pk := range rr.Data.Packages {
		if c := pk.ItemErrCode.String(); c != "" && c != "0" {
			return Fulfillment{}, unprocessable("daraz_rts_refused", "Daraz refused ready-to-ship: "+orDefault(pk.Msg, c))
		}
	}
	return f, nil
}

// --- payouts ----------------------------------------------------------------------------------------------------

type darazStatement struct {
	StatementNumber    string     `json:"statement_number"`
	CreatedAt          string     `json:"created_at"`
	UpdatedAt          string     `json:"updated_at"`
	OpeningBalance     flexString `json:"opening_balance"`
	ClosingBalance     flexString `json:"closing_balance"`
	ItemRevenue        flexString `json:"item_revenue"`
	OtherRevenueTotal  flexString `json:"other_revenue_total"`
	FeesTotal          flexString `json:"fees_total"`
	FeesOnRefundsTotal flexString `json:"fees_on_refunds_total"`
	Refunds            flexString `json:"refunds"`
	ShipmentFee        flexString `json:"shipment_fee"`
	ShipmentFeeCredit  flexString `json:"shipment_fee_credit"`
	GuaranteeDeposit   flexString `json:"guarantee_deposit"`
	Payout             flexString `json:"payout"`
	Paid               flexString `json:"paid"`
}

// settled reports whether Daraz paid the statement out ("paid" is a flag or the paid amount).
func (s darazStatement) settled(cur string) bool {
	v := strings.ToLower(s.Paid.String())
	switch v {
	case "1", "true", "yes", "paid":
		return true
	case "", "0", "false", "no", "unpaid", "not paid":
		return false
	}
	a, err := decimalMinor(strings.Fields(v)[0], cur)
	return err == nil && a.Minor != 0
}

func (p *darazProvider) payout(s darazStatement) Payout {
	cur := p.venture.currency
	netStr := s.Payout.String()
	if f := strings.Fields(netStr); len(f) == 2 { // "1234.50 BDT"
		netStr, cur = f[0], strings.ToUpper(f[1])
	}
	amt := func(f flexString) int64 { return abs64(mustMinor(f.String(), cur).Minor) }
	net := mustMinor(netStr, cur).Minor
	gross := amt(s.ItemRevenue) + amt(s.ShipmentFeeCredit)
	if o := mustMinor(s.OtherRevenueTotal.String(), cur).Minor; o > 0 {
		gross += o
	}
	fees := amt(s.FeesTotal) + amt(s.FeesOnRefundsTotal)
	ship := amt(s.ShipmentFee)
	refunds := amt(s.Refunds)
	adj := net - (gross - fees - ship - refunds) // balances carried, deposits, negative other revenue
	end := p.darazTime(s.CreatedAt)
	po := Payout{ExternalID: s.StatementNumber, Status: PayoutPaidOut, Currency: cur, Gross: money.New(gross, cur), Fees: money.New(fees, cur),
		Shipping: money.New(ship, cur), Refunds: money.New(refunds, cur), Adjustments: money.New(adj, cur), Net: money.New(net, cur)}
	if !end.IsZero() {
		po.PeriodEnd = &end
	}
	if paid := p.darazTime(s.UpdatedAt); !paid.IsZero() {
		po.PaidAt = &paid
	}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: po.Gross, Description: "item revenue and shipping fees paid by buyers"},
		{Type: PayoutFee, Amount: po.Fees.Neg(), Description: "Daraz fees"},
		{Type: PayoutShipping, Amount: po.Shipping.Neg(), Description: "shipping fees charged by Daraz"}}
	if refunds != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, Amount: po.Refunds.Neg(), Description: "refunds"})
	}
	if adj != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments,
			Description: "balance carried between statements, deposits and other adjustments"})
	}
	return po
}

// ListPayouts lists statements Daraz paid out (GetPayoutStatus). Unpaid statements are held back (the next scan
// starts at the oldest of them) so books only sees settled money; statements before the connection are skipped.
func (p *darazProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	sc := openScan(q.Cursor, p.c.now(), 0)
	var d []darazStatement
	if err := p.get(ctx, "/finance/payout/status/get", map[string]string{"created_after": sc.Since.In(p.venture.tz).Format("2006-01-02")}, &d); err != nil {
		return Page[Payout]{}, err
	}
	out := Page[Payout]{}
	for _, s := range d {
		created := p.darazTime(s.CreatedAt)
		if s.StatementNumber == "" || (sc.Initial && created.Before(sc.Since)) {
			continue
		}
		if darazMaskedAmount(s.Payout, s.ItemRevenue, s.FeesTotal) {
			return Page[Payout]{}, errDarazMasked
		}
		if !s.settled(p.venture.currency) {
			sc.hold(created)
			continue
		}
		sc.see(created)
		out.Items = append(out.Items, p.payout(s))
	}
	out.Next = sc.done(p.c.now())
	return out, nil
}

// --- webhooks ---------------------------------------------------------------------------------------------------

type darazWebhooks struct{}

// darazWebhookSig is HMAC-SHA256(app_secret, app_key + body) (docId=653: "Base = {your_app_key} + message body").
func darazWebhookSig(appKey, secret string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(appKey))
	m.Write(body)
	return m.Sum(nil)
}

// VerifyWebhook checks the Authorization header = hex(HMAC-SHA256(app_secret, app_key + raw body)) in constant time
// BEFORE parsing, then the push time (signed, in the body) against Daraz's retry horizon. The app key is owletly's
// Daraz app key (WebhookRequest.ClientID, = AppCredentials.ClientID); the secrets are the app secret(s).
func (darazWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	sig, err := hex.DecodeString(strings.TrimSpace(req.Header.Get("Authorization")))
	if err != nil || len(sig) != sha256.Size {
		return WebhookEvent{}, ErrInvalidSignature
	}
	appKey := strings.TrimSpace(req.ClientID)
	if appKey == "" {
		return WebhookEvent{}, ErrInvalidSignature
	}
	ok := false
	for _, s := range req.Secrets {
		if s == "" {
			continue
		}
		if hmac.Equal(sig, darazWebhookSig(appKey, s, req.Body)) {
			ok = true
		}
	}
	if !ok {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var b struct {
		SellerID    flexString `json:"seller_id"`
		MessageType flexString `json:"message_type"`
		Timestamp   flexString `json:"timestamp"`
		Site        string     `json:"site"`
		Data        struct {
			TradeOrderID flexString `json:"trade_order_id"`
			OrderID      flexString `json:"order_id"`
			ItemID       flexString `json:"item_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &b); err != nil || b.SellerID == "" {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Daraz webhook body is not a Daraz message")
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts, err := strconv.ParseInt(b.Timestamp.String(), 10, 64)
	if err != nil || ts <= 0 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	at := time.Unix(ts, 0)
	if ts > 1e11 {
		at = time.UnixMilli(ts)
	}
	if !WithinWindow(at, now, max(req.Tolerance, darazWebhookHorizon)) {
		return WebhookEvent{}, ErrSignatureExpired
	}
	country := strings.ToLower(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(b.Site)), "daraz_"))
	if _, ok := darazVentures[strings.ToUpper(country)]; !ok {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Daraz webhook names an unknown venture")
	}
	topic, obj := "unhandled.daraz_"+truncate(b.MessageType.String(), 10), ""
	if oid := orDefault(b.Data.TradeOrderID.String(), b.Data.OrderID.String()); oid != "" {
		topic, obj = TopicOrderUpdated, oid
	} else if b.Data.ItemID != "" {
		topic, obj = TopicListingUpdated, b.Data.ItemID.String()
	}
	sum := sha256.Sum256(req.Body) // a retry carries the same body: the inbox drops it
	return WebhookEvent{ID: "daraz:" + hex.EncodeToString(sum[:16]), Platform: PlatformDaraz, Topic: topic,
		AccountID: country + ":" + b.SellerID.String(), ObjectID: obj, OccurredAt: at.UTC(), Verified: true}, nil
}
