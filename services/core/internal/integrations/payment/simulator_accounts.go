package payment

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- Accounts (connected-account onboarding) -----------------------------------------------------------------

func (s *Simulator) requireConnect() error {
	if !s.caps.Connect {
		return notSupported(s.name, "connected accounts")
	}
	return nil
}

// CreateAccount implements Accounts.
func (s *Simulator) CreateAccount(_ context.Context, req AccountRequest) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("account"); err != nil {
		return Account{}, err
	}
	fp := req.TenantID.String() + "|" + strings.ToUpper(req.Country)
	if id, found, err := s.keyed("account", req.IdempotencyKey, fp); err != nil {
		return Account{}, err
	} else if found {
		return cloneAccount(s.accounts[id].acct), nil
	}
	ctl := MerchantOwnedController // the merchant's own full Stripe account, like the real adapter creates (D-587)
	a := &simAccount{tenant: req.TenantID, ref: req.Reference, acct: Account{ID: s.id("simacct", req.IdempotencyKey),
		Country: strings.ToUpper(req.Country), Email: req.Email, CurrentlyDue: []string{"business_profile.url", "external_account"},
		Type: "standard", Controller: &ctl}}
	s.accounts[a.acct.ID] = a
	s.acctOrder = append(s.acctOrder, a.acct.ID)
	s.keys["account|"+req.IdempotencyKey] = simKeyed{id: a.acct.ID, fingerprint: fp}
	return cloneAccount(a.acct), nil
}

// AccountLink implements Accounts: a TEST onboarding page (Complete with approve finishes onboarding).
func (s *Simulator) AccountLink(_ context.Context, req AccountLinkRequest) (AccountLink, error) {
	if err := s.requireConnect(); err != nil {
		return AccountLink{}, err
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return AccountLink{}, err
	}
	if err := validURL("refresh_url", req.RefreshURL, true); err != nil {
		return AccountLink{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	a, ok := s.accounts[req.AccountID]
	if !ok {
		return AccountLink{}, apperr.NotFound("account", req.AccountID)
	}
	exp := s.clk.Now().Add(5 * time.Minute)
	// the refresh URL rides in the signed token: an expired link leads there for a new one, as Stripe's does (BUG-0999)
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindOnboarding, O: OwnerPayments, T: a.tenant, I: a.acct.ID, L: req.RefreshURL,
		E: exp.Unix()})
	if len(tok) > simMaxToken {
		return AccountLink{}, apperr.Invalid("invalid account link", apperr.Field("refresh_url", "too_long", "the refresh URL is too long"))
	}
	return AccountLink{URL: s.pageURL(tok), ExpiresAt: exp}, nil
}

// RetrieveAccount implements Accounts.
func (s *Simulator) RetrieveAccount(_ context.Context, id string) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	a, ok := s.accounts[id]
	if !ok {
		return Account{}, apperr.NotFound("account", id)
	}
	return cloneAccount(a.acct), nil
}

// CompleteOnboarding marks a connected account as able to take charges and delivers account.updated.
func (s *Simulator) CompleteOnboarding(ctx context.Context, accountID string) (Account, error) {
	s.mu.Lock()
	a, ok := s.accounts[accountID]
	if !ok {
		s.mu.Unlock()
		return Account{}, apperr.NotFound("account", accountID)
	}
	var pending []int
	if !a.acct.ChargesEnabled {
		a.acct.ChargesEnabled, a.acct.PayoutsEnabled, a.acct.DetailsSubmitted, a.acct.CurrentlyDue = true, true, true, nil
		state := cloneAccount(a.acct)
		ev := Event{ID: s.nextID("simevt"), Type: EventAccountUpdated, ProviderType: "simulator." + EventAccountUpdated,
			Provider: s.name, Mode: ModeSimulator, CreatedAt: s.clk.Now(), Account: a.acct.ID, TenantID: a.tenant,
			Owner: OwnerPayments, Reference: a.ref, Status: "enabled", AccountState: &state}
		pending = s.queue(OwnerPayments, ev)
	}
	out := cloneAccount(a.acct)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// RestoreAccount puts back a connected account this simulator lost — a restart without a state directory (memory
// only), or a directory emptied at alpha graduation — from the platform's own record of it (payments'
// provider_accounts row), so RetrieveAccount, AccountLink and the TEST onboarding page work again instead of
// answering not_found after every deploy (BUG-0493). An account the simulator knows is never overwritten: its state
// is returned unchanged. A zero Type and Controller restore the merchant's own Standard account (what CreateAccount
// and CompleteOAuth make). No event is delivered.
func (s *Simulator) RestoreAccount(tenant uuid.UUID, ref string, a Account) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	if strings.TrimSpace(a.ID) == "" {
		return Account{}, apperr.Invalid("invalid account", apperr.Field("id", "required", "the account id is required"))
	}
	known := func() (Account, bool) { // caller holds s.mu
		if cur, ok := s.accounts[a.ID]; ok {
			return cloneAccount(cur.acct), true
		}
		return Account{}, false
	}
	s.mu.rLock() // the usual case (every status pull): known, nothing to write
	got, ok := known()
	s.mu.rUnlock()
	if ok {
		return got, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if got, ok := known(); ok { // another process restored it meanwhile (shared state directory)
		return got, nil
	}
	if a.Type == "" && a.Controller == nil {
		ctl := MerchantOwnedController
		a.Type, a.Controller = "standard", &ctl
	}
	a.Country = strings.ToUpper(a.Country)
	sa := &simAccount{tenant: tenant, ref: ref, acct: cloneAccount(a)}
	s.accounts[a.ID] = sa
	s.acctOrder = append(s.acctOrder, a.ID)
	return cloneAccount(sa.acct), nil
}

// Accounts lists connected accounts (oldest first).
func (s *Simulator) Accounts() []Account {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Account, 0, len(s.acctOrder))
	for _, id := range s.acctOrder {
		out = append(out, cloneAccount(s.accounts[id].acct))
	}
	return out
}
