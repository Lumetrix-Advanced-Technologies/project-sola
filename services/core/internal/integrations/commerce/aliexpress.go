package commerce

import (
	"bytes"
	"cmp"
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
		return c, cmp.Or(e.Message, e.Msg), true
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
		return lvStatusError(PlatformAliExpress, liveResponse{Status: http.StatusServiceUnavailable}, c.http.now(), 0, "")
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
	r, err := c.http.do(ctx, ikit.Request{Method: http.MethodPost, URL: endpoint, Body: []byte(p.Encode()),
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
		g.AccountID = cmp.Or(string(t.HavanaID), string(t.SellerID))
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
