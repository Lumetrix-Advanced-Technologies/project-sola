package payments

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Stripe Connect onboarding (ADR-0021 §7, Flow B international; founders' rule D-587, BUG-0565): each merchant gets
// its OWN full Stripe account — the Standard-equivalent controller properties (payment.MerchantOwnedController), so
// the merchant holds the Stripe relationship, is the seller and merchant of record, pays Stripe's fees and handles
// refunds and disputes in its own Stripe Dashboard, and Stripe — never the platform (the team's Stripe account, held
// by Lumetrix) — bears what the merchant's balance cannot cover. Charges are direct charges on it (Stripe-Account
// header) with no application fee: Owletly takes no custody and no cut. Onboarding happens on Stripe's hosted page
// (account link; Stripe collects the KYC); readiness follows charges_enabled AND the controller properties from
// account.updated webhooks and status refreshes. An account that is not merchant-owned (a legacy Express test
// account) is never charged on (reason reconnect_required); connecting again replaces it with the merchant's own.

// ConnectResult is the answer of POST /v1/payments/providers/stripe/connect.
type ConnectResult struct {
	Account       ProviderAccount `json:"account"`
	OnboardingURL string          `json:"onboarding_url"`
	ExpiresAt     time.Time       `json:"expires_at"`
	Test          bool            `json:"test"`
	// Relationship: the merchant's own full Stripe account, the merchant is the seller, Owletly takes no cut (D-587).
	Relationship Relationship `json:"relationship"`
	// Replaced is the previous connected account when it was not merchant-owned and a new one was created. Added
	// 2026-12-03.
	Replaced string `json:"replaced_account_id,omitempty"`
}

func withQuery(raw, k, v string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set(k, v)
	u.RawQuery = q.Encode()
	return u.String()
}

// ConnectStripe creates (or reuses) the tenant's own full Stripe account and returns a fresh onboarding link. A stored
// account Owletly refuses to charge on (not merchant-owned, last_error account_not_merchant_owned) is replaced by a new
// one: Stripe cannot change an account's type or dashboard after creation.
func (s *service) ConnectStripe(ctx context.Context, tenantID uuid.UUID) (ConnectResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return ConnectResult{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return ConnectResult{}, err
	}
	name := countrypack.ProviderStripe
	if !prof.Pack.OffersProvider(name) {
		return ConnectResult{}, providerUnavailable(name, prof.Pack)
	}
	if !s.d.Flags.Enabled(ctx, tenantID, providerFlag(name)) {
		return ConnectResult{}, apperr.From(errProviderDisabled).WithMessage("payment provider stripe is switched off by operations").
			WithMeta("provider", name).WithMeta("reason", reasonKilled)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ConnectResult{}, err
	}
	platform, err := s.platformStripeClient(ctx, cfg.Stripe, tenantID)
	if err != nil {
		return ConnectResult{}, err
	}
	accts, ok := payment.AsAccounts(platform)
	if !ok {
		return ConnectResult{}, apperr.From(payment.ErrNotSupported).WithMessage("connected accounts are not available")
	}
	var existing ProviderAccount
	var found bool
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		existing, found, err = getAccount(ctx, tx, name, false)
		return err
	}); err != nil {
		return ConnectResult{}, err
	}
	now := s.now()
	acct := existing
	replaced := ""
	if found && existing.ExternalAccountID != "" && existing.LastError == errNotMerchantOwned {
		replaced = existing.ExternalAccountID
	}
	if !found || existing.ExternalAccountID == "" || replaced != "" {
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeAccount, tenantID.String(), 1, "")
		if replaced != "" { // one replacement per refused account (a retry gets the same new account)
			key, err = payment.IdempotencyKey(tenantID, payment.PurposeAccount, replaced, 1, "replace")
		}
		if err != nil {
			return ConnectResult{}, err
		}
		email := ""
		if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
			if owners, err := ws.Owners(ctx, tenantID); err == nil && len(owners) > 0 {
				email = owners[0].Email
			}
		}
		created, err := accts.CreateAccount(ctx, payment.AccountRequest{IdempotencyKey: key, TenantID: tenantID, Reference: tenantID.String(),
			Country: prof.Country, Email: email, BusinessName: prof.Name})
		if err != nil {
			inc(s.met.errors, name, "account")
			return ConnectResult{}, err
		}
		if !created.MerchantOwned() { // never store or onboard an account the platform would be liable for (D-587)
			inc(s.met.errors, name, "account_not_merchant_owned")
			s.d.Log.Error("payments: stripe created a connected account that is not merchant-owned", "tenant_id", tenantID,
				"external_account_id", created.ID, "type", created.Type)
			return ConnectResult{}, apperr.Unavailable(errNotMerchantOwned,
				"Stripe did not create your own full Stripe account; nothing was connected. Please contact Owletly support.")
		}
		if !found {
			acct = ProviderAccount{ID: newID(), Provider: name, CreatedAt: now}
		}
		acct.ExternalAccountID, acct.LastError, acct.ConnectedAt = created.ID, "", nil
		acct.Country, acct.DefaultCurrency = created.Country, created.DefaultCurrency
		acct.ChargesEnabled, acct.PayoutsEnabled, acct.DetailsSubmitted = created.ChargesEnabled, created.PayoutsEnabled, created.DetailsSubmitted
		acct.Requirements = append([]string{}, created.CurrentlyDue...)
	}
	acct.Mode = s.modeOf(name, cfg)
	acct.Capabilities = capabilitiesJSON(platform.Capabilities())
	acct.DisconnectedAt = nil
	acct.Status = acctPending
	if acct.ChargesEnabled {
		acct.Status = acctActive
	} else if acct.DetailsSubmitted {
		acct.Status = acctRestricted
	}
	if acct.Status == acctActive && acct.ConnectedAt == nil {
		acct.ConnectedAt = &now
	}
	acct.UpdatedAt, acct.LastSyncedAt = now, &now
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := upsertAccount(ctx, tx, tenantID, acct); err != nil {
			return err
		}
		after := map[string]any{"external_account_id": acct.ExternalAccountID, "mode": acct.Mode, "account": "merchant_owned_full"}
		if replaced != "" {
			after["replaced_account_id"] = replaced
			if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.account_replaced", "payments.provider", name,
				map[string]any{"external_account_id": replaced, "reason": errNotMerchantOwned}, after)); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.connect_started", "payments.provider", name, nil, after)); err != nil {
			return err
		}
		return s.accountTransition(ctx, tx, tenantID, existing, acct, "")
	}); err != nil {
		return ConnectResult{}, err
	}
	link, err := accts.AccountLink(ctx, payment.AccountLinkRequest{AccountID: acct.ExternalAccountID,
		RefreshURL: withQuery(cfg.ConnectReturnURL, "stripe", "refresh"), ReturnURL: withQuery(cfg.ConnectReturnURL, "stripe", "return")})
	if err != nil {
		inc(s.met.errors, name, "account_link")
		return ConnectResult{}, err
	}
	var out ProviderAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		out, _, err = getAccount(ctx, tx, name, false)
		return err
	}); err != nil {
		return ConnectResult{}, err
	}
	return ConnectResult{Account: out, OnboardingURL: link.URL, ExpiresAt: link.ExpiresAt, Test: acct.Mode != contracts.PaymentModeLive,
		Relationship: relationshipOf(name), Replaced: replaced}, nil
}

// RefreshStripe pulls the connected account's state from Stripe (GET …/providers/stripe/status, the hourly
// refresh job, unverified account events).
func (s *service) RefreshStripe(ctx context.Context, tenantID uuid.UUID) (ProviderAccount, error) {
	name := countrypack.ProviderStripe
	var acct ProviderAccount
	var found bool
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		acct, found, err = getAccount(ctx, tx, name, false)
		return err
	}); err != nil {
		return ProviderAccount{}, err
	}
	if !found || acct.ExternalAccountID == "" {
		return ProviderAccount{}, apperr.NotFound("stripe connected account", nil).WithMessage("this workspace has not started Stripe onboarding")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ProviderAccount{}, err
	}
	platform, err := s.platformStripeClient(ctx, cfg.Stripe, tenantID)
	if err != nil {
		return ProviderAccount{}, err
	}
	accts, ok := payment.AsAccounts(platform)
	if !ok {
		return ProviderAccount{}, apperr.From(payment.ErrNotSupported).WithMessage("connected accounts are not available")
	}
	st, err := accts.RetrieveAccount(ctx, acct.ExternalAccountID)
	if err != nil {
		inc(s.met.errors, name, "account_retrieve")
		_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			// a refused account stays refused (reason reconnect_required) whatever the refresh error
			_, err := tx.Exec(ctx, `UPDATE payments.provider_accounts SET updated_at=$3,
				last_error = CASE WHEN last_error = $4 THEN last_error ELSE $2 END WHERE provider=$1`,
				name, truncate(apperr.From(err).Code, 200), s.now(), errNotMerchantOwned)
			return err
		})
		return ProviderAccount{}, err
	}
	if err := s.applyAccountState(ctx, tenantID, name, st); err != nil {
		return ProviderAccount{}, err
	}
	var out ProviderAccount
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		out, _, err = getAccount(ctx, tx, name, false)
		return err
	})
	return out, err
}

// DisconnectStripe stops using the connected account for new payments (the account itself stays at Stripe and
// belongs to the merchant; existing payments still finish and refund).
func (s *service) DisconnectStripe(ctx context.Context, tenantID uuid.UUID, reason string) (ProviderAccount, error) {
	name := countrypack.ProviderStripe
	var out ProviderAccount
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, ok, err := getAccount(ctx, tx, name, true)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.NotFound("stripe connected account", nil)
		}
		before := p
		now := s.now()
		p.Status, p.DisconnectedAt, p.UpdatedAt = acctDisabled, &now, now
		if err := upsertAccount(ctx, tx, tenantID, p); err != nil {
			return err
		}
		out = p
		if before.Status == acctActive {
			return s.accountTransition(ctx, tx, tenantID, before, p, orDefault(truncate(redactCards(reason), 200), "disconnected by the merchant"))
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.disconnected", "payments.provider", name, nil,
			map[string]any{"external_account_id": p.ExternalAccountID}))
	})
	return out, err
}

// syncLocalAccounts keeps provider_accounts rows of credential-based rails (bKash; and every rail in simulator
// mode, where no onboarding exists) in line with settings and readiness, publishing connected / disconnected
// when a rail starts or stops being able to take payments.
func (s *service) syncLocalAccounts(ctx context.Context, tenantID uuid.UUID) error {
	states, _, err := s.railStates(ctx, tenantID)
	if err != nil {
		return err
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, r := range states {
			if r.Name == countrypack.ProviderStripe && !s.d.Integr.Simulated() {
				continue // Connect manages it (onboarding, account.updated)
			}
			if r.Name == countrypack.ProviderStripe && r.Account != nil && r.Account.ExternalAccountID != "" {
				continue // a simulated Connect account: account.updated manages it
			}
			p, found, err := getAccount(ctx, tx, r.Name, true)
			if err != nil {
				return err
			}
			if !found && !(r.Available && slices.Contains(r.cfg.ProvidersEnabled, r.Name)) {
				continue
			}
			before := p
			if !found {
				p = ProviderAccount{ID: newID(), Provider: r.Name, CreatedAt: now}
				before.Status = acctPending
			}
			want := acctPending
			switch {
			case !r.Available || !slices.Contains(r.cfg.ProvidersEnabled, r.Name):
				want = acctDisabled
			case r.Ready:
				want = acctActive
			}
			if found && p.Status == want && p.Mode == r.Mode {
				continue
			}
			p.Status, p.Mode, p.UpdatedAt, p.LastSyncedAt = want, r.Mode, now, &now
			p.ChargesEnabled = want == acctActive
			p.PayoutsEnabled, p.DetailsSubmitted = p.ChargesEnabled, p.ChargesEnabled || p.DetailsSubmitted
			if c, err := s.client(ctx, tenantID, r.Name, r.cfg, r.Account); err == nil {
				p.Capabilities = capabilitiesJSON(c.Capabilities())
			}
			if want == acctActive && p.ConnectedAt == nil {
				p.ConnectedAt = &now
			}
			if want == acctDisabled {
				p.DisconnectedAt = &now
			} else {
				p.DisconnectedAt = nil
			}
			if err := upsertAccount(ctx, tx, tenantID, p); err != nil {
				return err
			}
			reason := ""
			if want != acctActive {
				reason = strings.TrimSpace(r.Reason)
			}
			if err := s.accountTransition(ctx, tx, tenantID, before, p, reason); err != nil {
				return err
			}
		}
		return nil
	})
}
