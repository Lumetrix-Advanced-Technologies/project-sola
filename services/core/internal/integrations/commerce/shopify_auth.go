package commerce

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- authorization ----------------------------------------------------------------------------------------------

type shopifyAuth struct {
	cfg  Config
	http *http.Client
	now  func() time.Time
}

func newShopifyAuth(cfg Config) (Authorizer, error) {
	if strings.TrimSpace(cfg.App.ClientID) == "" || strings.TrimSpace(cfg.App.ClientSecret) == "" {
		return nil, ikit.NotConfigured("commerce.shopify", "app client id or secret missing")
	}
	return &shopifyAuth{cfg: cfg, http: liveHTTP(cfg), now: liveClock(cfg)}, nil
}

func (a *shopifyAuth) AuthorizeURL(req AuthRequest) (string, error) {
	shop, err := shopifyShop(cmp.Or(req.ShopDomain, a.cfg.ShopDomain))
	if err != nil {
		return "", err
	}
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("shopify: state and redirect_uri are required")
	}
	scopes := append([]string{}, req.Scopes...)
	if len(scopes) == 0 {
		p, _ := ProfileOf(PlatformShopify)
		scopes = append(scopes, p.Scopes...)
	}
	for _, s := range shopifyRequiredScopes {
		if !containsString(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	q := url.Values{"client_id": {a.cfg.App.ClientID}, "scope": {strings.Join(scopes, ",")}, "redirect_uri": {req.RedirectURI},
		"state": {req.State}}
	return shopifyOrigin(a.cfg, shop) + "/admin/oauth/authorize?" + q.Encode(), nil
}

// shopifyQueryMessage builds the string Shopify signs on an OAuth / app-proxy query: every parameter except hmac
// (and the legacy signature), sorted by key, "key=value" joined by "&"; '%' and '&' in values and '=' in keys are
// escaped; repeated keys render as ["a", "b"].
func shopifyQueryMessage(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		if k == "hmac" || k == "signature" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	esc := func(s string, key bool) string {
		s = strings.ReplaceAll(s, "%", "%25")
		s = strings.ReplaceAll(s, "&", "%26")
		if key {
			s = strings.ReplaceAll(s, "=", "%3D")
		}
		return s
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vs := q[k]
		v := ""
		if len(vs) == 1 {
			v = esc(vs[0], false)
		} else {
			quoted := make([]string, len(vs))
			for i, x := range vs {
				quoted[i] = `"` + esc(x, false) + `"`
			}
			v = "[" + strings.Join(quoted, ", ") + "]"
		}
		parts = append(parts, esc(k, true)+"="+v)
	}
	return strings.Join(parts, "&")
}

// shopifyVerifyQuery checks the hex HMAC-SHA256 of a Shopify-signed query in constant time.
func shopifyVerifyQuery(q url.Values, secret string) bool {
	got, err := hex.DecodeString(q.Get("hmac"))
	if err != nil || len(got) != sha256.Size || secret == "" {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(shopifyQueryMessage(q)))
	return hmac.Equal(got, m.Sum(nil))
}

type shopifyTokenResponse struct {
	AccessToken           string `json:"access_token"`
	Scope                 string `json:"scope"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshToken          string `json:"refresh_token"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	Error                 string `json:"error"`
	ErrorDescription      string `json:"error_description"`
	Errors                any    `json:"errors"`
}

func (a *shopifyAuth) Exchange(ctx context.Context, cb Callback) (Grant, error) {
	q := cb.Query
	if q == nil {
		return Grant{}, apperr.BadRequest("shopify_callback_invalid", "the Shopify callback carried no query")
	}
	if !shopifyVerifyQuery(q, a.cfg.App.ClientSecret) {
		return Grant{}, apperr.Unauthorized("the Shopify callback signature is invalid")
	}
	shop, err := shopifyShop(q.Get("shop"))
	if err != nil {
		return Grant{}, apperr.BadRequest("shopify_shop_invalid", "the callback names an invalid shop")
	}
	if want := strings.TrimSpace(a.cfg.ShopDomain); want != "" {
		if w, err := shopifyShop(want); err != nil || w != shop {
			return Grant{}, apperr.BadRequest("shopify_shop_mismatch", "the callback is for a different shop than the one being connected")
		}
	}
	if cb.State != "" && q.Get("state") != cb.State {
		return Grant{}, apperr.BadRequest("invalid_state", "state mismatch")
	}
	ts, err := strconv.ParseInt(q.Get("timestamp"), 10, 64)
	if err != nil || !WithinWindow(time.Unix(ts, 0), a.now(), shopifyCallbackWindow) {
		return Grant{}, apperr.BadRequest("shopify_callback_expired", "the Shopify callback is too old; connect again")
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		code = strings.TrimSpace(cb.Code)
	}
	if code == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "Shopify did not return an authorization code")
	}
	tr, err := a.token(ctx, shop, map[string]any{"client_id": a.cfg.App.ClientID, "client_secret": a.cfg.App.ClientSecret,
		"code": code, "expiring": 1})
	if err != nil {
		return Grant{}, err
	}
	g := a.grant(tr, shop)
	return g, nil
}

func (a *shopifyAuth) Refresh(ctx context.Context, g Grant) (Grant, error) {
	if strings.TrimSpace(g.RefreshToken) == "" {
		return Grant{}, ErrUnsupported // non-expiring offline token
	}
	shop, err := shopifyShop(cmp.Or(g.ShopDomain, cmp.Or(a.cfg.ShopDomain, g.AccountID)))
	if err != nil {
		return Grant{}, ErrUnauthorized.WithMessage("the connection has no valid shop domain; reconnect it")
	}
	tr, err := a.token(ctx, shop, map[string]any{"client_id": a.cfg.App.ClientID, "client_secret": a.cfg.App.ClientSecret,
		"grant_type": "refresh_token", "refresh_token": g.RefreshToken})
	if err != nil {
		return Grant{}, err
	}
	ng := a.grant(tr, shop)
	if ng.RefreshToken == "" {
		ng.RefreshToken = g.RefreshToken
	}
	if len(ng.Scopes) == 0 {
		ng.Scopes = g.Scopes
	}
	ng.AccountName = g.AccountName
	return ng, nil
}

func (a *shopifyAuth) grant(tr shopifyTokenResponse, shop string) Grant {
	g := Grant{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken, AccountID: shop, ShopDomain: shop}
	if tr.ExpiresIn > 0 {
		at := a.now().Add(time.Duration(tr.ExpiresIn) * time.Second).UTC()
		g.ExpiresAt = &at
	}
	for _, s := range strings.Split(tr.Scope, ",") {
		if s = strings.TrimSpace(s); s != "" {
			g.Scopes = append(g.Scopes, s)
		}
	}
	return g
}

// token posts to /admin/oauth/access_token (code exchange and refresh share the endpoint).
func (a *shopifyAuth) token(ctx context.Context, shop string, body map[string]any) (shopifyTokenResponse, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, shopifyOrigin(a.cfg, shop)+"/admin/oauth/access_token", bytes.NewReader(b))
	if err != nil {
		return shopifyTokenResponse{}, apperr.Internal(fmt.Errorf("shopify: token request"))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := liveDo(a.http, req, PlatformShopify, a.now())
	if err != nil {
		return shopifyTokenResponse{}, err
	}
	var tr shopifyTokenResponse
	_ = json.Unmarshal(res.Body, &tr)
	if res.Status >= 400 || tr.Error != "" || tr.AccessToken == "" {
		code := cmp.Or(tr.Error, "http_"+strconv.Itoa(res.Status))
		if res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden || res.Status == http.StatusBadRequest ||
			code == "invalid_grant" || code == "invalid_client" || code == "invalid_request" {
			return shopifyTokenResponse{}, ErrUnauthorized.WithMessage("Shopify refused the authorization (%s)", platformMessage(truncate(code, 60)))
		}
		return shopifyTokenResponse{}, apperr.Unprocessable("oauth_error", "Shopify refused the token request: "+platformMessage(truncate(code, 60)))
	}
	return tr, nil
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
