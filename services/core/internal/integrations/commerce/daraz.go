package commerce

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	region, v, err := darazRegion(cmp.Or(req.Region, a.cfg.Region))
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
		return darazToken{}, ErrUnauthorized.WithMessage("Daraz refused the authorization (%s)", platformMessage(truncate(cmp.Or(code, "no_token"), 40)))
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
	g := Grant{AccessToken: t.AccessToken, AccountID: strings.ToLower(country) + ":" + seller, AccountName: cmp.Or(short, prev.AccountName),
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
	return AccountInfo{ExternalID: id, Name: cmp.Or(d.Name, d.ShortCode), Currency: p.venture.currency, Country: p.region,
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
