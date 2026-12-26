package payments

import (
	"context"
	"net/http"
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
	Relationship Relationship `json:"relationship" ts:"?"`
	// Replaced is the previous connected account when a new one was created in its place: it was not merchant-owned
	// (added 2026-12-03), or it was recorded in the other environment (simulated vs Stripe; 2026-12-13, BUG-0493).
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
// one: Stripe cannot change an account's type or dashboard after creation. So is one recorded in the other environment
// (a Stripe account while payments are simulated, a simulated one with Stripe; otherEnvironment, BUG-0493), and one
// recorded in Stripe's other mode that Stripe does not know in this one (stripeModeSwitch, BUG-1005).
func (s *service) ConnectStripe(ctx context.Context, tenantID uuid.UUID) (ConnectResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return ConnectResult{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return ConnectResult{}, err
	}
	name := countrypack.ProviderStripe
	if err := s.stripeOffered(ctx, tenantID, prof.Pack); err != nil {
		return ConnectResult{}, err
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
	mode := s.modeOf(name, cfg)
	acct := existing
	replaced, replacedWhy := "", ""
	if found && existing.ExternalAccountID != "" {
		switch {
		case existing.LastError == errNotMerchantOwned:
			replaced, replacedWhy = existing.ExternalAccountID, errNotMerchantOwned
		case otherEnvironment(existing.Mode, mode):
			// a Stripe account cannot be onboarded in (nor copied into) the simulator, and a simulated one does not
			// exist at Stripe: this environment's own account replaces it (BUG-0493)
			replaced, replacedWhy = existing.ExternalAccountID, errOtherEnvironment
		case stripeModeSwitch(existing.Mode, mode):
			// recorded while the platform keys were in Stripe's other mode (test vs live): only Stripe can say whether
			// this mode knows it. One Connect Stripe created through the API exists only in its own mode and is replaced
			// like an account of the other environment; an OAuth-linked Standard account exists in both and is kept
			// (BUG-1005: the live key's account link of a test-mode account failed on every try)
			if _, err := accts.RetrieveAccount(ctx, existing.ExternalAccountID); err != nil {
				if !stripeAccountGone(err) {
					inc(s.met.errors, name, "account_retrieve")
					return ConnectResult{}, err
				}
				replaced, replacedWhy = existing.ExternalAccountID, errOtherEnvironment
			}
		}
	}
	if !found || existing.ExternalAccountID == "" || replaced != "" {
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeAccount, tenantID.String(), 1, "")
		if replaced != "" { // one replacement per replaced account (a retry gets the same new account)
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
	acct.Mode = mode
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
	before := replacedState(existing, found)
	if replacedWhy == errOtherEnvironment {
		before.Status = acctPending // never connected in this environment: replacing it is no disconnect
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := upsertAccount(ctx, tx, tenantID, acct); err != nil {
			return err
		}
		after := map[string]any{"external_account_id": acct.ExternalAccountID, "mode": acct.Mode, "account": "merchant_owned_full"}
		if replaced != "" {
			after["replaced_account_id"] = replaced
			if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.account_replaced", "payments.provider", name,
				map[string]any{"external_account_id": replaced, "reason": replacedWhy, "mode": existing.Mode}, after)); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.connect_started", "payments.provider", name, nil, after)); err != nil {
			return err
		}
		return s.accountTransition(ctx, tx, tenantID, before, acct, "")
	}); err != nil {
		return ConnectResult{}, err
	}
	if found && replaced == "" && existing.ExternalAccountID != "" {
		restoreSimAccount(platform, tenantID, existing) // the simulator may have lost it at a restart (BUG-0493); the row as recorded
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

// stripeOffered refuses Stripe onboarding (connect, link, and the link's OAuth return) unless the workspace's pack as
// payments applies it offers Stripe (effectivePack): never for a country whose pack has no Stripe, nor while an
// operator override withholds it (422 provider_unavailable, reason operator_override; BUG-0481), so a merchant cannot
// onboard the provider an operator took away. Accounts already connected stay as they are (refresh, disconnect,
// account events), like payments already started. ConnectStripe and LinkStripe also check Stripe's kill flag.
func (s *service) stripeOffered(ctx context.Context, tenantID uuid.UUID, pack countrypack.Pack) error {
	pack, err := s.effectivePack(ctx, tenantID, pack)
	if err != nil {
		return err
	}
	if !pack.OffersProvider(countrypack.ProviderStripe) {
		return providerUnavailable(countrypack.ProviderStripe, pack)
	}
	return nil
}

// replacedState is what a Stripe connection (Connect onboarding, a linked account) replaces, as accountTransition
// compares it. The simulator-mode placeholder (syncLocalAccounts: a Stripe row with no connected account, active while
// the simulated rail takes payments) was never a connected account: replacing it with the account being onboarded is
// not a disconnect (BUG-0491: payments.provider.disconnected was published), and the connected account publishes
// connected, with its id, once it can take charges. A placeholder left by simulator mode on a deployment that went live
// is treated the same.
func replacedState(existing ProviderAccount, found bool) ProviderAccount {
	if found && existing.ExternalAccountID == "" {
		existing.Status = acctPending
	}
	return existing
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
	current := s.modeOf(name, cfg)
	if otherEnvironment(acct.Mode, current) {
		return ProviderAccount{}, s.refuseOtherEnvironment(ctx, tenantID, acct, current)
	}
	platform, err := s.platformStripeClient(ctx, cfg.Stripe, tenantID)
	if err != nil {
		return ProviderAccount{}, err
	}
	accts, ok := payment.AsAccounts(platform)
	if !ok {
		return ProviderAccount{}, apperr.From(payment.ErrNotSupported).WithMessage("connected accounts are not available")
	}
	restoreSimAccount(platform, tenantID, acct)
	st, err := accts.RetrieveAccount(ctx, acct.ExternalAccountID)
	if err != nil && stripeModeSwitch(acct.Mode, current) && stripeAccountGone(err) {
		// recorded in Stripe's other mode and unknown in this one (an account Connect Stripe created with the test key,
		// asked with the live key): connect again, like an account of the other environment (BUG-1005: not_found or
		// not_configured on every pull, the hourly job failing every hour)
		return ProviderAccount{}, s.refuseOtherEnvironment(ctx, tenantID, acct, current)
	}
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
	if stripeModeSwitch(acct.Mode, current) {
		// Stripe knows it in this mode too (an OAuth-linked Standard account has one id in both): the row says so
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE payments.provider_accounts SET mode=$2 WHERE provider=$1 AND external_account_id=$3`,
				name, current, acct.ExternalAccountID)
			return err
		}); err != nil {
			return ProviderAccount{}, err
		}
	}
	var out ProviderAccount
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		out, _, err = getAccount(ctx, tx, name, false)
		return err
	})
	return out, err
}

// restoreSimAccount gives the Stripe simulator back a connected account it lost (BUG-0493). Simulated accounts live
// in the simulator (memory, and OWLETLY_SIM_STATE_DIR when set), while the workspace's row is the lasting record: an
// owletly-core restarted without a state directory, or one whose directory was emptied, answered not_found for the
// account, so the status page and the hourly payments.refresh_connect job failed (a warning every hour, last_error
// not_found) and a pending onboarding could not be finished after a deploy. The row's state comes back as it was; a
// refused account (account_not_merchant_owned) comes back refused. An account the simulator still knows is left as
// it is. A live adapter is not a simulator: nothing happens; nor for a row recorded in test or live mode (a real Stripe
// account is never mirrored into the simulator).
func restoreSimAccount(platform payment.Provider, tenantID uuid.UUID, acct ProviderAccount) {
	sim, err := payment.AsSimulator(platform)
	if err != nil || acct.ExternalAccountID == "" || acct.Mode != contracts.PaymentModeSimulator {
		return
	}
	a := payment.Account{ID: acct.ExternalAccountID, Country: acct.Country, DefaultCurrency: acct.DefaultCurrency,
		ChargesEnabled: acct.ChargesEnabled, PayoutsEnabled: acct.PayoutsEnabled, DetailsSubmitted: acct.DetailsSubmitted,
		CurrentlyDue: acct.Requirements}
	if acct.LastError == errNotMerchantOwned {
		a.Type = "express" // a legacy platform-liable test account: never charged on (D-587)
	}
	_, _ = sim.RestoreAccount(tenantID, tenantID.String(), a)
}

// errOtherEnvironment is the reason audited (payments.provider.account_replaced) when Connect Stripe replaces a
// connected account recorded in the other environment, and the 409 and last_error of a status pull of one
// (otherEnvironment; BUG-0493) or of one Stripe does not know in its current mode (stripeModeSwitch; BUG-1005).
const errOtherEnvironment = "account_other_environment"

// otherEnvironment reports whether a connected account recorded in mode recorded belongs to the other environment than
// the one now in use: a simulated account never existed at Stripe, and a Stripe account (test or live mode) never in the
// simulator, so neither can be onboarded, refreshed or restored here (BUG-0493: Connect Stripe in simulator mode copied
// a test-mode account into the simulator and relabelled its row simulator). Stripe's own test and live modes are not
// decided here, since the row cannot tell: see stripeModeSwitch.
func otherEnvironment(recorded, now string) bool {
	return recorded != "" && (recorded == contracts.PaymentModeSimulator) != (now == contracts.PaymentModeSimulator)
}

// stripeModeSwitch reports whether a Stripe account was recorded in Stripe's other mode than the platform keys use now
// (test vs live, after OWLETLY_STRIPE_SECRET_KEY changed from a test to a live key or back: the mode follows the key,
// D-1676). An account Connect Stripe created through the API with a test key exists only in test mode (and a live one
// only in live mode), while an OAuth-linked Standard account has one id in both; nothing on the row tells them apart,
// so Stripe's answer decides (stripeAccountGone): ConnectStripe
// replaces an account this mode does not know, and its status pull is refused as one of the other environment
// (BUG-1005: a test-mode account answered not_found every hour after the switch to live and could never be onboarded).
func stripeModeSwitch(recorded, now string) bool {
	return recorded != "" && recorded != now && recorded != contracts.PaymentModeSimulator && now != contracts.PaymentModeSimulator
}

// stripeAccountGone reports whether Stripe's answer to a request for a connected account says the platform key cannot
// see it: 404 resource_missing, or 403 (account_invalid, "does not have access to account … or that account does not
// exist"). A rejected key (401) or an outage is not: those say nothing about the account.
func stripeAccountGone(err error) bool {
	e := apperr.From(err)
	if e.Kind == apperr.KindNotFound {
		return true
	}
	status, _ := e.Meta["http_status"].(int)
	return status == http.StatusForbidden || e.Meta["provider_code"] == "account_invalid"
}

// refuseOtherEnvironment answers a status pull of a connected account recorded in the other environment
// (otherEnvironment): neither the simulator nor Stripe knows it, so neither is asked. Before, the pull answered
// not_found every time and the hourly payments.refresh_connect warned about it every hour (BUG-0493). So does a pull of
// one recorded in Stripe's other mode that Stripe answered as unknown (stripeModeSwitch, BUG-1005). The row says why
// (last_error account_other_environment, written once; a refused account stays refused) until Connect Stripe replaces
// the account; the refresh job skips the workspace (module.go runConnectRefresh). now is the mode in use.
func (s *service) refuseOtherEnvironment(ctx context.Context, tenantID uuid.UUID, acct ProviderAccount, now string) error {
	_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.provider_accounts SET last_error=$2, updated_at=$3
			WHERE provider=$1 AND last_error IS DISTINCT FROM $2 AND last_error IS DISTINCT FROM $4`,
			countrypack.ProviderStripe, errOtherEnvironment, s.now(), errNotMerchantOwned)
		return err
	})
	where := "with Stripe while payments are simulated here"
	switch {
	case acct.Mode == contracts.PaymentModeSimulator:
		where = "while payments were simulated, so it does not exist at Stripe"
	case now != contracts.PaymentModeSimulator: // Stripe's other mode (BUG-1005)
		where = "while Stripe was in " + acct.Mode + " mode, and Stripe does not know it in " + now + " mode"
	}
	return apperr.Conflict(errOtherEnvironment, "this workspace's Stripe account was connected "+where+
		": connect Stripe again to set up its account").WithMeta("mode", acct.Mode)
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
