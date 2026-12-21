package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Linking a merchant's EXISTING Stripe account (Flow B; founders' C-15 option 2, D-1093: "allow linking at launch").
// Stripe's Connect OAuth for Standard accounts: the merchant approves Owletly on connect.stripe.com and comes back with
// a one-time code; the platform exchanges it (POST /oauth/token with the platform's secret key) for the account id
// (stripe_user_id). The account stays the merchant's own full Stripe account (Standard: the merchant is the seller,
// pays Stripe's fees, bears refunds and disputes; Stripe bears what its balance cannot cover) — D-587 holds: payments
// are direct charges on it with no application fee. The deprecated access and refresh tokens Stripe still returns are
// never stored; calls use the platform key with the Stripe-Account header.

// StripeConnectBase is where Stripe's Connect OAuth lives.
const StripeConnectBase = "https://connect.stripe.com"

// OAuthLinkRequest builds the authorise URL.
type OAuthLinkRequest struct {
	ClientID     string `json:"client_id"` // the platform's Connect client id (ca_…)
	State        string `json:"state"`     // signed by the caller (CSRF and tenant binding)
	RedirectURI  string `json:"redirect_uri"`
	Email        string `json:"email,omitempty"`
	Country      string `json:"country,omitempty"`
	BusinessName string `json:"business_name,omitempty"`
}

// OAuthLink is the outcome of a completed authorisation.
type OAuthLink struct {
	AccountID string `json:"account_id"`
	Livemode  bool   `json:"livemode"`
	Scope     string `json:"scope"`
}

// AccountLinker is implemented by providers that can link an existing account (Stripe and its simulator).
type AccountLinker interface {
	OAuthAuthorizeURL(req OAuthLinkRequest) (string, error)
	CompleteOAuth(ctx context.Context, code string) (OAuthLink, error)
}

// AsAccountLinker returns p's account linking when it has it (Connect providers only).
func AsAccountLinker(p Provider) (AccountLinker, bool) {
	l, ok := p.(AccountLinker)
	return l, ok && p.Capabilities().Connect
}

func validateOAuthLink(req OAuthLinkRequest) error {
	var fes []apperr.FieldError
	if !strings.HasPrefix(req.ClientID, "ca_") && !strings.HasPrefix(req.ClientID, "sim_") {
		fes = append(fes, apperr.Field("client_id", "invalid", "the platform's Stripe Connect client id (ca_…)"))
	}
	if len(req.State) < 16 {
		fes = append(fes, apperr.Field("state", "invalid", "a signed state is required"))
	}
	if err := validURL("redirect_uri", req.RedirectURI, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid account link", fes...)
	}
	return nil
}

// connectBase is the OAuth host: Stripe's, or the overridden API base (tests and mocks serve both).
func (s *stripeProvider) connectBase() string {
	if s.base != StripeAPIBase {
		return s.base
	}
	return StripeConnectBase
}

// OAuthAuthorizeURL implements AccountLinker (scope read_write, the only scope a platform may ask for).
func (s *stripeProvider) OAuthAuthorizeURL(req OAuthLinkRequest) (string, error) {
	if err := validateOAuthLink(req); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", req.ClientID)
	q.Set("scope", "read_write")
	q.Set("state", req.State)
	q.Set("redirect_uri", req.RedirectURI)
	if req.Email != "" {
		q.Set("stripe_user[email]", req.Email)
	}
	if c := strings.ToUpper(req.Country); len(c) == 2 {
		q.Set("stripe_user[country]", c)
	}
	if req.BusinessName != "" {
		q.Set("stripe_user[business_name]", req.BusinessName)
	}
	return s.connectBase() + "/oauth/authorize?" + q.Encode(), nil
}

// CompleteOAuth implements AccountLinker: POST /oauth/token grant_type=authorization_code with the platform's secret key.
// The code is single use (Stripe revokes the connection when a code is consumed twice), so callers never retry it.
func (s *stripeProvider) CompleteOAuth(ctx context.Context, code string) (OAuthLink, error) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 255 {
		return OAuthLink{}, apperr.Invalid("invalid code", apperr.Field("code", "invalid", "the authorisation code"))
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.connectBase()+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthLink{}, err
	}
	req.SetBasicAuth(s.creds.SecretKey, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return OAuthLink{}, ikit.Unavailable("stripe", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		StripeUserID     string `json:"stripe_user_id"`
		Livemode         bool   `json:"livemode"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 300 || out.Error != "" || !strings.HasPrefix(out.StripeUserID, "acct_") {
		return OAuthLink{}, ErrRejected.WithMessage("stripe: the account could not be linked (%s)", orStr(out.Error, fmt.Sprint(resp.StatusCode))).
			WithMeta("provider_code", out.Error)
	}
	if out.Livemode != (s.mode == ModeLive) {
		return OAuthLink{}, ErrRejected.WithMessage("stripe: the linked account's mode does not match the platform key's")
	}
	return OAuthLink{AccountID: out.StripeUserID, Livemode: out.Livemode, Scope: out.Scope}, nil
}

// --- simulator ----------------------------------------------------------------------------------------------------------

// OAuthAuthorizeURL implements AccountLinker on the simulator: the "merchant approves" at once and is sent back to the
// redirect URI with a one-time TEST code (there is no real Stripe page to visit in simulator mode).
func (s *Simulator) OAuthAuthorizeURL(req OAuthLinkRequest) (string, error) {
	if err := s.requireConnect(); err != nil {
		return "", err
	}
	if err := validateOAuthLink(req); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := s.nextID("simac")
	s.oauthCodes()[code] = simOAuthCode{email: req.Email, country: strings.ToUpper(req.Country)}
	u, _ := url.Parse(req.RedirectURI)
	q := u.Query()
	q.Set("code", code)
	q.Set("scope", "read_write")
	q.Set("state", req.State)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type simOAuthCode struct {
	email, country string
	used           bool
}

// oauthCodes is the simulator's issued codes (caller holds s.mu).
func (s *Simulator) oauthCodes() map[string]simOAuthCode {
	if s.oauth == nil {
		s.oauth = map[string]simOAuthCode{}
	}
	return s.oauth
}

// CompleteOAuth implements AccountLinker on the simulator: a code is accepted once and links a TEST Standard account
// (the merchant's own, charges enabled); a reused code is refused like Stripe's invalid_grant.
func (s *Simulator) CompleteOAuth(_ context.Context, code string) (OAuthLink, error) {
	if err := s.requireConnect(); err != nil {
		return OAuthLink{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("oauth"); err != nil {
		return OAuthLink{}, err
	}
	c, ok := s.oauthCodes()[code]
	if !ok || c.used {
		return OAuthLink{}, ErrRejected.WithMessage("stripe: the account could not be linked (invalid_grant)").WithMeta("provider_code", "invalid_grant")
	}
	c.used = true
	s.oauthCodes()[code] = c
	ctl := MerchantOwnedController
	a := &simAccount{acct: Account{ID: s.id("simacct", "oauth|"+code), Country: c.country, Email: c.email, ChargesEnabled: true,
		PayoutsEnabled: true, DetailsSubmitted: true, Type: "standard", Controller: &ctl}}
	s.accounts[a.acct.ID] = a
	s.acctOrder = append(s.acctOrder, a.acct.ID)
	return OAuthLink{AccountID: a.acct.ID, Scope: "read_write"}, nil
}
