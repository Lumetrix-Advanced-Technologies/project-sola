package commerce

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// OAuth 2.0 / 2.1 helper for live adapters (RFC 6749 authorization code, RFC 7636 PKCE S256, RFC 6749 §6 refresh).
// Adapters wrap it with their platform's endpoints and quirks:
//
//	o := commerce.OAuth2{AuthURL: "https://whop.com/oauth", TokenURL: "https://api.whop.com/oauth/token",
//		ClientID: app.ClientID, ClientSecret: app.ClientSecret, PKCE: true, HTTP: cfg.HTTP}
//	u, _ := o.AuthorizeURL(req)            // req.CodeChallenge from NewPKCE
//	g, err := o.Exchange(ctx, cb.Code, cb.Verifier, cb.RedirectURI)
//
// Token responses are parsed defensively (expires_in as number or string); error responses become apperr values
// whose message never contains the client secret or a token.

// NewState returns a 256-bit URL-safe random state (CSRF token for the consent round trip).
func NewState() (string, error) { return randomToken(32) }

// NewPKCE returns a PKCE verifier (43–128 chars, RFC 7636 §4.1) and its S256 challenge.
func NewPKCE() (verifier, challenge string, err error) {
	verifier, err = randomToken(48)
	if err != nil {
		return "", "", err
	}
	return verifier, ChallengeS256(verifier), nil
}

// ChallengeS256 is BASE64URL(SHA256(verifier)) without padding.
func ChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Client authentication at the token endpoint.
const (
	AuthStyleParams = "params" // client_id / client_secret in the form body (default)
	AuthStyleBasic  = "basic"  // HTTP Basic (RFC 6749 §2.3.1)
	AuthStyleNone   = "none"   // public client: client_id only (PKCE)
)

// OAuth2 is a platform's OAuth endpoints and app credentials.
type OAuth2 struct {
	AuthURL      string
	TokenURL     string
	ClientID     string
	ClientSecret string
	Scopes       []string
	ScopeSep     string // default " "
	PKCE         bool   // send code_challenge (S256) / code_verifier
	AuthStyle    string // AuthStyle*; default params
	// ExtraAuth adds query parameters to the authorize URL (e.g. Shopify grant_options[]=, Google access_type=offline).
	ExtraAuth map[string]string
	// ClientIDParam renames client_id in the authorize URL (Shopify uses client_id, LWA uses application_id).
	ClientIDParam string
	HTTP          *http.Client
	Now           func() time.Time
}

func (o OAuth2) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// AuthorizeURL builds the consent URL.
func (o OAuth2) AuthorizeURL(req AuthRequest) (string, error) {
	u, err := url.Parse(o.AuthURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("oauth: invalid authorize URL")
	}
	if req.State == "" || req.RedirectURI == "" {
		return "", errors.New("oauth: state and redirect_uri are required")
	}
	if o.PKCE && req.CodeChallenge == "" {
		return "", errors.New("oauth: PKCE platform needs a code challenge")
	}
	q := u.Query()
	q.Set("response_type", "code")
	idParam := o.ClientIDParam
	if idParam == "" {
		idParam = "client_id"
	}
	q.Set(idParam, o.ClientID)
	q.Set("redirect_uri", req.RedirectURI)
	q.Set("state", req.State)
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = o.Scopes
	}
	if len(scopes) > 0 {
		sep := o.ScopeSep
		if sep == "" {
			sep = " "
		}
		q.Set("scope", strings.Join(scopes, sep))
	}
	if o.PKCE {
		q.Set("code_challenge", req.CodeChallenge)
		q.Set("code_challenge_method", "S256")
	}
	for k, v := range o.ExtraAuth {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// TokenResponse is the RFC 6749 §5.1 response (plus common extras).
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    any    `json:"expires_in"`
	Scope        string `json:"scope"`
	IDToken      string `json:"id_token"`
	// Error fields (RFC 6749 §5.2).
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (t TokenResponse) expiresIn() (time.Duration, bool) {
	switch v := t.ExpiresIn.(type) {
	case float64:
		if v > 0 {
			return time.Duration(v) * time.Second, true
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			return time.Duration(n) * time.Second, true
		}
	}
	return 0, false
}

// Grant converts the response (ExpiresAt from expires_in).
func (t TokenResponse) Grant(now time.Time, scopeSep string) Grant {
	g := Grant{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken}
	if d, ok := t.expiresIn(); ok {
		at := now.Add(d).UTC()
		g.ExpiresAt = &at
	}
	if t.Scope != "" {
		if scopeSep == "" {
			scopeSep = " "
		}
		for _, s := range strings.Split(t.Scope, scopeSep) {
			if s = strings.TrimSpace(s); s != "" {
				g.Scopes = append(g.Scopes, s)
			}
		}
	}
	return g
}

// Exchange trades an authorization code for tokens.
func (o OAuth2) Exchange(ctx context.Context, code, verifier, redirectURI string) (Grant, error) {
	if strings.TrimSpace(code) == "" {
		return Grant{}, apperr.BadRequest("oauth_code_missing", "the platform did not return an authorization code")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI}}
	if o.PKCE {
		if verifier == "" {
			return Grant{}, errors.New("oauth: PKCE verifier missing")
		}
		form.Set("code_verifier", verifier)
	}
	return o.token(ctx, form)
}

// Refresh renews tokens with a refresh token (the platform may rotate the refresh token; keep the old one when it
// does not return a new one).
func (o OAuth2) Refresh(ctx context.Context, refreshToken string) (Grant, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return Grant{}, ErrUnauthorized.WithMessage("no refresh token; reconnect the channel")
	}
	g, err := o.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
	if err == nil && g.RefreshToken == "" {
		g.RefreshToken = refreshToken
	}
	return g, err
}

func (o OAuth2) token(ctx context.Context, form url.Values) (Grant, error) {
	style := o.AuthStyle
	if style == "" {
		style = AuthStyleParams
	}
	switch style {
	case AuthStyleParams:
		form.Set("client_id", o.ClientID)
		if o.ClientSecret != "" {
			form.Set("client_secret", o.ClientSecret)
		}
	case AuthStyleNone:
		form.Set("client_id", o.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Grant{}, fmt.Errorf("oauth: token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if style == AuthStyleBasic {
		req.SetBasicAuth(url.QueryEscape(o.ClientID), url.QueryEscape(o.ClientSecret))
	}
	client := o.HTTP
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return Grant{}, ikit.Unavailable("oauth token endpoint", errors.New("request failed"))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return Grant{}, &RateLimitError{RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After"), o.now())}
	}
	if resp.StatusCode >= 500 {
		return Grant{}, ikit.Unavailable("oauth token endpoint", fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	var tr TokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return Grant{}, apperr.Unprocessable("oauth_bad_response", fmt.Sprintf("token endpoint answered HTTP %d with an unreadable body", resp.StatusCode))
	}
	if resp.StatusCode >= 400 || tr.Error != "" {
		code := tr.Error
		if code == "" {
			code = "http_" + strconv.Itoa(resp.StatusCode)
		}
		if code == "invalid_grant" || code == "invalid_client" || code == "unauthorized_client" {
			return Grant{}, ErrUnauthorized.WithMessage("the platform refused the authorization (%s)", code)
		}
		return Grant{}, apperr.Unprocessable("oauth_error", "the platform refused the token request: "+truncate(code, 60))
	}
	if tr.AccessToken == "" {
		return Grant{}, apperr.Unprocessable("oauth_bad_response", "token endpoint returned no access token")
	}
	return tr.Grant(o.now(), o.ScopeSep), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// NeedsRefresh reports whether a grant expires within skew (false for grants without expiry).
func NeedsRefresh(g Grant, now time.Time, skew time.Duration) bool {
	return g.ExpiresAt != nil && !now.Add(skew).Before(*g.ExpiresAt)
}
