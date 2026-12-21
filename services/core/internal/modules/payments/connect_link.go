package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Linking a merchant's EXISTING Stripe account at launch (founders' C-15 option 2, D-1093; alpha-plan P2f). Beside the
// full Stripe account Owletly creates for each international merchant (connect.go), a merchant who already has a Stripe
// account links it with Stripe's Connect OAuth:
//
//  1. POST /v1/payments/providers/stripe/link (manage) → Stripe's authorise URL with a SIGNED state (tenant, expiry;
//     key derived from OWLETLY_LINK_SECRET, domain-separated) and the redirect /public/v1/payments/stripe/oauth.
//  2. The merchant approves on connect.stripe.com and comes back to GET /public/v1/payments/stripe/oauth?code&state.
//  3. Owletly verifies the state, exchanges the one-time code (never retried: Stripe revokes the link when a code is
//     consumed twice), pulls the account and keeps it ONLY when it is the merchant's own Standard account (D-587: the
//     merchant is the seller and bears refunds and disputes; Stripe bears what its balance cannot cover). The account
//     then works exactly like a created one: direct charges, no application fee, readiness from account.updated.
//
// Controls: flag payments.stripe.link_existing (kill switch, default on); setting stripe.connect_client_id (ca_…, global,
// operator only). In simulator mode the simulator approves at once and links a TEST Standard account.

// FlagLinkExisting is the kill switch of linking an existing Stripe account.
const FlagLinkExisting = "payments.stripe.link_existing"

// Errors of the link flow.
const (
	errLinkDisabled  = "stripe_link_disabled"
	errLinkState     = "stripe_link_state_invalid"
	errLinkNotOwned  = "stripe_link_not_merchant_owned"
	errLinkNoClient  = "stripe_connect_client_missing"
	linkStateVersion = 1
	linkStateTTL     = 30 * time.Minute
)

// LinkResult answers POST /v1/payments/providers/stripe/link.
type LinkResult struct {
	AuthorizeURL string    `json:"authorize_url"`
	ExpiresAt    time.Time `json:"expires_at"`
	Test         bool      `json:"test"`
	// Relationship: the merchant's own Stripe account, the merchant is the seller, Owletly takes no cut (D-587).
	Relationship Relationship `json:"relationship"`
}

// linkKey derives the state MAC key (domain-separated from every other link token).
func linkKey(secret string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("owletly/payments/stripe-oauth-state/v1"))
	return m.Sum(nil)
}

// signLinkState is version | tenant (16) | nonce (16) | expiry (8) | MAC (16), base64url.
func signLinkState(secret string, tenant uuid.UUID, exp time.Time) string {
	raw := make([]byte, 0, 1+16+16+8+16)
	raw = append(raw, linkStateVersion)
	raw = append(raw, tenant[:]...)
	nonce := ids.New()
	raw = append(raw, nonce[:]...)
	raw = binary.BigEndian.AppendUint64(raw, uint64(exp.Unix()))
	m := hmac.New(sha256.New, linkKey(secret))
	m.Write(raw)
	raw = append(raw, m.Sum(nil)[:16]...)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// parseLinkState returns the tenant of a valid, unexpired state signed with one of secrets (OWLETLY_LINK_SECRET, then
// OWLETLY_LINK_SECRET_PREVIOUS: a merchant on Stripe's page during a rotation still comes back, BUG-0479).
func parseLinkState(secrets []string, state string, now time.Time) (uuid.UUID, error) {
	bad := apperr.BadRequest(errLinkState, "the Stripe link is invalid or expired: start again from Payments")
	raw, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil || len(raw) != 1+16+16+8+16 || raw[0] != linkStateVersion {
		return uuid.Nil, bad
	}
	body, mac := raw[:41], raw[41:]
	signed := false
	for _, secret := range secrets {
		m := hmac.New(sha256.New, linkKey(secret))
		m.Write(body)
		if hmac.Equal(mac, m.Sum(nil)[:16]) {
			signed = true
			break
		}
	}
	if !signed {
		return uuid.Nil, bad
	}
	if exp := time.Unix(int64(binary.BigEndian.Uint64(body[33:41])), 0); now.After(exp) {
		return uuid.Nil, bad
	}
	var tid uuid.UUID
	copy(tid[:], body[1:17])
	return tid, nil
}

// oauthRedirect is the public callback (on owletly-core's public origin).
func oauthRedirect(cfg Settings) string {
	return strings.TrimRight(cfg.ReturnBaseURL, "/") + "/public/v1/payments/stripe/oauth"
}

// LinkStripe starts linking the merchant's existing Stripe account.
func (s *service) LinkStripe(ctx context.Context, tenantID uuid.UUID) (LinkResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return LinkResult{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return LinkResult{}, err
	}
	name := countrypack.ProviderStripe
	if err := s.stripeOffered(ctx, tenantID, prof.Pack); err != nil {
		return LinkResult{}, err
	}
	if !s.d.Flags.Enabled(ctx, tenantID, providerFlag(name)) {
		return LinkResult{}, apperr.From(errProviderDisabled).WithMessage("payment provider stripe is switched off by operations").
			WithMeta("provider", name).WithMeta("reason", reasonKilled)
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagLinkExisting) {
		return LinkResult{}, apperr.Unavailable(errLinkDisabled, "linking an existing Stripe account is switched off; create a new one with Connect Stripe")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return LinkResult{}, err
	}
	clientID := strings.TrimSpace(cfg.Stripe.ConnectClientID)
	if s.d.Integr.Simulated() && clientID == "" {
		clientID = "sim_connect_client"
	}
	if clientID == "" {
		return LinkResult{}, apperr.Unavailable(errLinkNoClient, "linking existing Stripe accounts is not set up yet (ops: payments settings stripe.connect_client_id)")
	}
	platform, err := s.platformStripeClient(ctx, cfg.Stripe, tenantID)
	if err != nil {
		return LinkResult{}, err
	}
	linker, ok := payment.AsAccountLinker(platform)
	if !ok {
		return LinkResult{}, apperr.From(payment.ErrNotSupported).WithMessage("linking an existing Stripe account is not available")
	}
	email := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if owners, err := ws.Owners(ctx, tenantID); err == nil && len(owners) > 0 {
			email = owners[0].Email
		}
	}
	exp := s.now().Add(linkStateTTL)
	state := signLinkState(s.d.Config.LinkSecret, tenantID, exp)
	u, err := linker.OAuthAuthorizeURL(payment.OAuthLinkRequest{ClientID: clientID, State: state, RedirectURI: oauthRedirect(cfg),
		Email: email, Country: prof.Country, BusinessName: prof.Name})
	if err != nil {
		return LinkResult{}, err
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.link_started", "payments.provider", name, nil,
			map[string]any{"expires_at": exp}))
	}); err != nil {
		return LinkResult{}, err
	}
	return LinkResult{AuthorizeURL: u, ExpiresAt: exp, Test: s.modeOf(name, cfg) != contracts.PaymentModeLive, Relationship: relationshipOf(name)}, nil
}

// completeLink finishes the OAuth return (public): returns where to send the merchant (the console's connect page).
func (s *service) completeLink(ctx context.Context, q map[string]string) (string, error) {
	tid, err := parseLinkState(s.d.Config.LinkSecrets(), q["state"], s.now())
	if err != nil {
		return "", err
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return "", err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return "", err
	}
	back := func(result string) string {
		return withQuery(withQuery(cfg.ConnectReturnURL, "stripe", "link"), "result", result)
	}
	if q["error"] != "" { // the merchant declined on Stripe (access_denied)
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.d.Audit.Record(ctx, tx, auditEntry(tid, "payments.provider.link_declined", "payments.provider", "stripe", nil,
				map[string]any{"error": truncate(q["error"], 60)}))
		})
		return back("declined"), nil
	}
	if !s.d.Flags.Enabled(ctx, tid, FlagLinkExisting) {
		return back("disabled"), nil
	}
	// Stripe may have been withheld from the workspace since the link started (an operator override, BUG-0481): nothing
	// is linked and the one-time code is left unused
	prof, err := s.profile(ctx, tid)
	if err != nil {
		return "", err
	}
	if err := s.stripeOffered(ctx, tid, prof.Pack); err != nil {
		if !errors.Is(err, errProviderUnavailable) {
			return "", err
		}
		reason, _ := apperr.From(err).Meta["reason"].(string)
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.d.Audit.Record(ctx, tx, auditEntry(tid, "payments.provider.link_refused", "payments.provider", "stripe", nil,
				map[string]any{"reason": reason}))
		}); err != nil {
			return "", err
		}
		return back("unavailable"), nil
	}
	platform, err := s.platformStripeClient(ctx, cfg.Stripe, tid)
	if err != nil {
		return "", err
	}
	linker, ok := payment.AsAccountLinker(platform)
	accts, ok2 := payment.AsAccounts(platform)
	if !ok || !ok2 {
		return "", apperr.From(payment.ErrNotSupported).WithMessage("linking an existing Stripe account is not available")
	}
	link, err := linker.CompleteOAuth(ctx, q["code"])
	if err != nil {
		inc(s.met.errors, "stripe", "oauth")
		s.d.Log.Warn("payments: stripe account link refused", "tenant_id", tid, "code", apperr.From(err).Code)
		return back("failed"), nil
	}
	st, err := accts.RetrieveAccount(ctx, link.AccountID)
	if err != nil {
		inc(s.met.errors, "stripe", "account_retrieve")
		return back("failed"), nil
	}
	if !st.MerchantOwned() { // never charge on an account the platform would be liable for (D-587)
		inc(s.met.errors, "stripe", "account_not_merchant_owned")
		s.d.Log.Error("payments: a linked Stripe account is not the merchant's own Standard account", "tenant_id", tid,
			"external_account_id", link.AccountID, "type", st.Type)
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.d.Audit.Record(ctx, tx, auditEntry(tid, "payments.provider.link_refused", "payments.provider", "stripe", nil,
				map[string]any{"external_account_id": link.AccountID, "reason": errLinkNotOwned, "type": st.Type}))
		})
		return back("not_merchant_owned"), nil
	}
	now := s.now()
	name := countrypack.ProviderStripe
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		existing, found, err := getAccount(ctx, tx, name, true)
		if err != nil {
			return err
		}
		acct := existing
		if !found {
			acct = ProviderAccount{ID: newID(), Provider: name, CreatedAt: now}
		}
		before := replacedState(existing, found) // a placeholder is no connected account (BUG-0491)
		replaced := ""
		if found && existing.ExternalAccountID != "" && existing.ExternalAccountID != link.AccountID {
			replaced = existing.ExternalAccountID
		}
		if found && (existing.ExternalAccountID == "" || replaced != "") {
			// a new account is connected now: the simulator-mode placeholder's date (when the rail was enabled) or the
			// replaced account's is not this account's (BUG-1007); re-linking the same account keeps its date
			acct.ConnectedAt = nil
		}
		acct.ExternalAccountID, acct.LastError, acct.DisconnectedAt = link.AccountID, "", nil
		acct.Country, acct.DefaultCurrency = st.Country, st.DefaultCurrency
		acct.ChargesEnabled, acct.PayoutsEnabled, acct.DetailsSubmitted = st.ChargesEnabled, st.PayoutsEnabled, st.DetailsSubmitted
		acct.Requirements = append([]string{}, st.CurrentlyDue...)
		acct.Mode = s.modeOf(name, cfg)
		acct.Capabilities = capabilitiesJSON(platform.Capabilities())
		acct.Status = acctPending
		switch {
		case st.ChargesEnabled:
			acct.Status = acctActive
		case st.DetailsSubmitted:
			acct.Status = acctRestricted
		}
		if acct.Status == acctActive && acct.ConnectedAt == nil {
			acct.ConnectedAt = &now
		}
		acct.UpdatedAt, acct.LastSyncedAt = now, &now
		if err := upsertAccount(ctx, tx, tid, acct); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tid, "payments.provider.linked", "payments.provider", name,
			map[string]any{"external_account_id": before.ExternalAccountID},
			map[string]any{"external_account_id": link.AccountID, "account": "merchant_owned_standard_linked", "replaced_account_id": replaced,
				"mode": acct.Mode})); err != nil {
			return err
		}
		return s.accountTransition(ctx, tx, tid, before, acct, "")
	})
	if err != nil {
		return "", err
	}
	return back("linked"), nil
}

func (m *Module) linkStripe(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	res, err := m.svc.LinkStripe(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) publicStripeOAuth(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	to, err := m.svc.completeLink(r.Context(), map[string]string{"code": q.Get("code"), "state": q.Get("state"), "error": q.Get("error")})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}
