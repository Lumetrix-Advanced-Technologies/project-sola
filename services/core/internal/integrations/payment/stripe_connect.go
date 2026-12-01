package payment

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patihash/sola/core/internal/platform/apperr"
)

// Stripe Connect onboarding for Flow B (ADR-0021 §7): each international merchant gets its own Express
// connected account; Sola charges on it directly (Stripe-Account header), so the merchant is the merchant of
// record and Sola takes no custody. These calls use the PLATFORM key (the team's Stripe account) and never
// send Stripe-Account.

type stAccount struct {
	ID               string `json:"id"`
	Country          string `json:"country"`
	Email            string `json:"email"`
	DefaultCurrency  string `json:"default_currency"`
	ChargesEnabled   bool   `json:"charges_enabled"`
	PayoutsEnabled   bool   `json:"payouts_enabled"`
	DetailsSubmitted bool   `json:"details_submitted"`
	Requirements     *struct {
		CurrentlyDue []string `json:"currently_due"`
	} `json:"requirements"`
}

func fromStripeAccount(a *stAccount) Account {
	out := Account{ID: a.ID, Country: a.Country, Email: a.Email, DefaultCurrency: cur(a.DefaultCurrency),
		ChargesEnabled: a.ChargesEnabled, PayoutsEnabled: a.PayoutsEnabled, DetailsSubmitted: a.DetailsSubmitted}
	if a.Requirements != nil {
		out.CurrentlyDue = append([]string(nil), a.Requirements.CurrentlyDue...)
	}
	return out
}

// CreateAccount implements Accounts: an Express account with card_payments and transfers requested.
func (s *stripeProvider) CreateAccount(ctx context.Context, req AccountRequest) (Account, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Account{}, err
	}
	country := strings.ToUpper(strings.TrimSpace(req.Country))
	if len(country) != 2 {
		return Account{}, apperr.Invalid("invalid account request", apperr.Field("country", "invalid", "ISO 3166-1 alpha-2 country code"))
	}
	f := url.Values{}
	f.Set("type", "express")
	f.Set("country", country)
	if req.Email != "" {
		f.Set("email", req.Email)
	}
	if req.BusinessName != "" {
		f.Set("business_profile[name]", req.BusinessName)
	}
	f.Set("capabilities[card_payments][requested]", "true")
	f.Set("capabilities[transfers][requested]", "true")
	setMeta(f, "metadata", simMeta(req.TenantID, OwnerPayments, PurposeAccount, req.Reference, req.Metadata))
	var a stAccount
	if err := s.call(ctx, http.MethodPost, "/v1/accounts", f, req.IdempotencyKey, "", &a); err != nil {
		return Account{}, err
	}
	return fromStripeAccount(&a), nil
}

// AccountLink implements Accounts: a hosted onboarding link (type account_onboarding).
func (s *stripeProvider) AccountLink(ctx context.Context, req AccountLinkRequest) (AccountLink, error) {
	if !strings.HasPrefix(req.AccountID, "acct_") {
		return AccountLink{}, apperr.NotFound("account", req.AccountID)
	}
	if err := validURL("refresh_url", req.RefreshURL, true); err != nil {
		return AccountLink{}, err
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return AccountLink{}, err
	}
	f := url.Values{"account": {req.AccountID}, "refresh_url": {req.RefreshURL}, "return_url": {req.ReturnURL}, "type": {"account_onboarding"}}
	var out struct {
		URL       string `json:"url"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := s.call(ctx, http.MethodPost, "/v1/account_links", f, "", "", &out); err != nil {
		return AccountLink{}, err
	}
	return AccountLink{URL: out.URL, ExpiresAt: time.Unix(out.ExpiresAt, 0).UTC()}, nil
}

// RetrieveAccount implements Accounts (charges_enabled / details_submitted decide readiness).
func (s *stripeProvider) RetrieveAccount(ctx context.Context, id string) (Account, error) {
	if !strings.HasPrefix(id, "acct_") {
		return Account{}, apperr.NotFound("account", id)
	}
	var a stAccount
	if err := s.call(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(id), nil, "", "", &a); err != nil {
		return Account{}, err
	}
	return fromStripeAccount(&a), nil
}
