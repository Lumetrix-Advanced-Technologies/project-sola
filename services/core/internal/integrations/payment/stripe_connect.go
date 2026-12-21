package payment

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Stripe Connect onboarding for Flow B (ADR-0021 §7; founders' rule D-587, BUG-0565): each international merchant
// gets its OWN full Stripe account — the Standard-equivalent controller properties (MerchantOwnedController:
// losses.payments=stripe, fees.payer=account, requirement_collection=stripe, stripe_dashboard.type=full), never an
// Express or Custom account, which would make the platform (the team's Stripe account, held by Lumetrix) liable for
// the merchant's fraud, dispute and negative-balance losses. Owletly charges on it directly (Stripe-Account header,
// direct charges, no application fee): the merchant is the seller and merchant of record, pays Stripe's fees, and
// handles refunds and disputes in its own Stripe Dashboard; Owletly takes no custody and no cut. These calls use the
// PLATFORM key (the team's Stripe account) and never send Stripe-Account.

type stAccount struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Country          string `json:"country"`
	Email            string `json:"email"`
	DefaultCurrency  string `json:"default_currency"`
	ChargesEnabled   bool   `json:"charges_enabled"`
	PayoutsEnabled   bool   `json:"payouts_enabled"`
	DetailsSubmitted bool   `json:"details_submitted"`
	Requirements     *struct {
		CurrentlyDue []string `json:"currently_due"`
	} `json:"requirements"`
	Controller *struct {
		Type   string `json:"type"`
		Losses *struct {
			Payments string `json:"payments"`
		} `json:"losses"`
		Fees *struct {
			Payer string `json:"payer"`
		} `json:"fees"`
		RequirementCollection string `json:"requirement_collection"`
		StripeDashboard       *struct {
			Type string `json:"type"`
		} `json:"stripe_dashboard"`
	} `json:"controller"`
}

func fromStripeAccount(a *stAccount) Account {
	out := Account{ID: a.ID, Type: a.Type, Country: a.Country, Email: a.Email, DefaultCurrency: cur(a.DefaultCurrency),
		ChargesEnabled: a.ChargesEnabled, PayoutsEnabled: a.PayoutsEnabled, DetailsSubmitted: a.DetailsSubmitted}
	if a.Requirements != nil {
		out.CurrentlyDue = append([]string(nil), a.Requirements.CurrentlyDue...)
	}
	if c := a.Controller; c != nil {
		ctl := AccountController{RequirementCollection: c.RequirementCollection}
		if c.Losses != nil {
			ctl.LossesPayments = c.Losses.Payments
		}
		if c.Fees != nil {
			ctl.FeesPayer = c.Fees.Payer
		}
		if c.StripeDashboard != nil {
			ctl.DashboardType = c.StripeDashboard.Type
		}
		if ctl != (AccountController{}) {
			out.Controller = &ctl
		}
	}
	return out
}

// CreateAccount implements Accounts: the merchant's own full Stripe account — the Standard controller properties
// (no `type`: Stripe's Accounts v1 controller properties replace it, and the two cannot be combined), with
// card_payments requested (direct charges need it; Stripe requires transfers to be requested with it, although Owletly
// never makes transfers: no destination charges, no separate charges and transfers).
func (s *stripeProvider) CreateAccount(ctx context.Context, req AccountRequest) (Account, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Account{}, err
	}
	country := strings.ToUpper(strings.TrimSpace(req.Country))
	if len(country) != 2 {
		return Account{}, apperr.Invalid("invalid account request", apperr.Field("country", "invalid", "ISO 3166-1 alpha-2 country code"))
	}
	f := url.Values{}
	c := MerchantOwnedController
	f.Set("controller[losses][payments]", c.LossesPayments)
	f.Set("controller[fees][payer]", c.FeesPayer)
	f.Set("controller[requirement_collection]", c.RequirementCollection)
	f.Set("controller[stripe_dashboard][type]", c.DashboardType)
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

// AccountLink implements Accounts: a hosted onboarding link (type account_onboarding: Stripe collects the merchant's
// details and KYC on its own page; Owletly never sees them). The link is single-use and short-lived; after onboarding
// the merchant manages its account in its own Stripe Dashboard.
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

// RetrieveAccount implements Accounts (charges_enabled, details_submitted and the controller properties decide
// readiness: Account.Ready).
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
