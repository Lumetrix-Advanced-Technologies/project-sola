package payments

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Rails (ADR-0021 §3): the tenant's country pack decides which providers exist for it; a provider can take a
// new payment only when it is (a) offered by the pack, (b) enabled in the tenant's settings (unset: the pack's
// ProvidersEnabledByDefault — Bangladesh: bKash; Nagad is Owletly's own subscription rail only since 2026-12-07) and
// not killed by its own flag, and (c) ready: bKash merchant credentials complete / the Stripe connected account can take charges / the merchant's SSLCommerz
// store saved, or the platform runs in simulator mode. Existing attempts always finish (webhooks, pulls, refunds)
// whatever the enablement, because the money already moved or may still move.
//
// The Bangladesh card contingency (D-585 / D-586, founders 2026-12-03) is DORMANT: the pack lists sslcommerz as a
// GATED provider (and card as a gated method); effectivePack offers them only while the operator switch
// payments.bd_card_contingency is on for the workspace (global or per tenant). While it is off a Bangladeshi
// workspace sees sslcommerz unavailable with reason contingency_off; a workspace of any other pack never sees it.
//
// An operator may narrow what the pack offers in (a) for one workspace, never widen it: the provider override
// (override.go, BUG-0481) withholds pack providers, which are then unavailable with reason operator_override.

// methodsOf are the checkout methods each provider serves (countrypack.Method*).
var methodsOf = map[string][]string{
	countrypack.ProviderBkash:  {countrypack.MethodBkash},
	countrypack.ProviderStripe: {countrypack.MethodCard},
	countrypack.ProviderNagad:  {countrypack.MethodNagad},
	// SSLCommerz's hosted page shows cards (and, with channels "all" / "auto" once direct bKash is off, the store's
	// wallets too); at checkout it is the card method.
	countrypack.ProviderSSLCommerz: {countrypack.MethodCard},
}

// contingencyOn reports whether the operator switch of the Bangladesh card contingency is on for the tenant.
func (s *service) contingencyOn(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags.Enabled(ctx, tenantID, FlagBDCardContingency)
}

// contingencyPack is the tenant's pack with its dormant contingency providers and methods offered while the switch is
// on: what an operator override may choose from (override.go).
func (s *service) contingencyPack(ctx context.Context, tenantID uuid.UUID, pack countrypack.Pack) countrypack.Pack {
	if len(pack.CheckoutPaymentProvidersGated) > 0 && s.contingencyOn(ctx, tenantID) {
		return pack.WithCheckoutContingency()
	}
	return pack
}

// effectivePack is the tenant's pack as payments applies it: the contingency's providers while its switch is on, then
// narrowed by the operator's provider override when one is stored (BUG-0481; a read error is returned, never taken as
// "no override", so a withheld provider is never offered by accident).
func (s *service) effectivePack(ctx context.Context, tenantID uuid.UUID, pack countrypack.Pack) (countrypack.Pack, error) {
	pack = s.contingencyPack(ctx, tenantID, pack)
	o, found, err := s.storedOverride(ctx, tenantID)
	if err != nil {
		return pack, err
	}
	if found {
		pack = pack.WithProviderOverride(o.Providers)
	}
	return pack, nil
}

// profile returns the tenant's workspace profile (country pack) through identity's port.
func (s *service) profile(ctx context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return contracts.WorkspaceProfile{}, apperr.Unavailable("workspace_unavailable", "the workspace profile is not available")
	}
	return ws.Profile(ctx, tenantID)
}

// railState is one provider for one tenant.
type railState struct {
	contracts.PaymentProviderStatus
	Killed  bool
	Account *ProviderAccount
	cfg     Settings
}

func (r railState) usable() bool { return r.Available && r.Enabled && r.Ready }

// gate returns the typed error that keeps a new payment from using this provider (nil = usable).
func (r railState) gate(pack countrypack.Pack) error {
	switch {
	case !r.Available:
		return providerUnavailable(r.Name, pack)
	case r.Killed:
		return apperr.From(errProviderDisabled).WithMessage("payment provider %s is switched off by operations", r.Name).
			WithMeta("provider", r.Name).WithMeta("reason", reasonKilled)
	case !r.Enabled:
		return apperr.From(errProviderDisabled).WithMessage("payment provider %s is not enabled for this workspace", r.Name).
			WithMeta("provider", r.Name).WithMeta("reason", reasonDisabled)
	case !r.Ready:
		return apperr.From(errProviderNotReady).WithMessage("payment provider %s is not set up yet (%s)", r.Name, r.Reason).
			WithMeta("provider", r.Name).WithMeta("reason", r.Reason)
	}
	return nil
}

// liveAllowed reports whether live money is allowed for the tenant (flag payments.live_mode; ADR-0021 gate).
func (s *service) liveAllowed(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags.Enabled(ctx, tenantID, FlagLiveMode)
}

// modeOf is the mode a provider runs in for the tenant.
func (s *service) modeOf(name string, cfg Settings) string {
	if s.d.Integr.Simulated() {
		return contracts.PaymentModeSimulator
	}
	switch name {
	case countrypack.ProviderBkash:
		if strings.EqualFold(cfg.Credentials.Bkash.Mode, contracts.PaymentModeLive) {
			return contracts.PaymentModeLive
		}
	case countrypack.ProviderStripe:
		if strings.EqualFold(cfg.Stripe.Mode, contracts.PaymentModeLive) {
			return contracts.PaymentModeLive
		}
	case countrypack.ProviderNagad:
		if strings.EqualFold(cfg.Credentials.Nagad.Mode, contracts.PaymentModeLive) {
			return contracts.PaymentModeLive
		}
	case countrypack.ProviderSSLCommerz:
		if strings.EqualFold(cfg.Credentials.SSLCommerz.Mode, contracts.PaymentModeLive) {
			return contracts.PaymentModeLive
		}
	}
	return contracts.PaymentModeTest
}

// railStates computes every known provider for the tenant (pack default first, then other pack providers,
// then providers the pack does not offer).
func (s *service) railStates(ctx context.Context, tenantID uuid.UUID) ([]railState, contracts.WorkspaceProfile, error) {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return nil, prof, err
	}
	if prof.Pack, err = s.effectivePack(ctx, tenantID, prof.Pack); err != nil {
		return nil, prof, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, prof, err
	}
	cfg.ProvidersEnabled = enabledProviders(cfg.ProvidersEnabled, prof.Pack)
	var accounts map[string]ProviderAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		accounts, err = listAccounts(ctx, tx)
		return err
	}); err != nil {
		return nil, prof, err
	}
	names := slices.Clone(prof.Pack.CheckoutPaymentProviders)
	// withheld by an operator override (operator_override), then dormant (contingency_off): listed for this pack only
	for _, n := range append(slices.Clone(prof.Pack.CheckoutPaymentProvidersWithheld), prof.Pack.CheckoutPaymentProvidersGated...) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	contingencyOnly := countrypack.ContingencyProviders()
	for _, n := range knownProviders() {
		if !slices.Contains(names, n) && !slices.Contains(contingencyOnly, n) { // another pack's contingency: never shown
			names = append(names, n)
		}
	}
	out := make([]railState, 0, len(names))
	for _, n := range names {
		var acct *ProviderAccount
		if a, ok := accounts[n]; ok {
			acct = &a
		}
		out = append(out, s.railState(ctx, tenantID, n, cfg, prof, acct))
	}
	return out, prof, nil
}

func (s *service) railState(ctx context.Context, tenantID uuid.UUID, name string, cfg Settings, prof contracts.WorkspaceProfile, acct *ProviderAccount) railState {
	r := railState{PaymentProviderStatus: contracts.PaymentProviderStatus{Name: name, Available: prof.Pack.OffersProvider(name),
		Default: name == prof.Pack.DefaultCheckoutProvider(), Mode: s.modeOf(name, cfg), Methods: slices.Clone(methodsOf[name])},
		Account: acct, cfg: cfg}
	if r.Methods == nil {
		r.Methods = []string{}
	}
	r.RefundMode = contracts.PaymentRefundModeAPI
	if caps, ok := payment.CapabilitiesOf(name); ok {
		r.RefundMode = refundModeOf(caps)
	}
	r.Killed = !s.d.Flags.Enabled(ctx, tenantID, providerFlag(name))
	enabled := slices.Contains(enabledProviders(cfg.ProvidersEnabled, prof.Pack), name)
	r.Enabled = enabled && !r.Killed
	r.Ready, r.Reason = s.readiness(ctx, tenantID, name, cfg, acct)
	switch { // the first reason that blocks a new payment
	case !r.Available && prof.Pack.WithholdsProvider(name):
		r.Reason = reasonOverride
	case !r.Available && prof.Pack.GatesProvider(name):
		r.Reason = reasonContingency
	case !r.Available:
		r.Reason = reasonNotInPack
	case r.Killed:
		r.Reason = reasonKilled
	case !enabled:
		r.Reason = reasonDisabled
	}
	return r
}

// readiness says whether the provider could take a charge for the tenant right now (ignoring enablement).
func (s *service) readiness(ctx context.Context, tenantID uuid.UUID, name string, cfg Settings, acct *ProviderAccount) (bool, string) {
	if acct != nil && acct.ExternalAccountID != "" && acct.Status == acctDisabled {
		return false, reasonDisconnected // the merchant disconnected its connected account (also in simulator mode)
	}
	if acct != nil && acct.ExternalAccountID != "" && acct.LastError == errNotMerchantOwned {
		return false, reasonReconnect // never charge on an account the platform would be liable for (D-587; also in simulator mode)
	}
	if acct != nil && acct.ExternalAccountID != "" && otherEnvironment(acct.Mode, s.modeOf(name, cfg)) {
		// a simulated account does not exist at Stripe, nor a Stripe account in the simulator: connect again, as its
		// status pull says (409 account_other_environment), in both directions (BUG-0493)
		return false, reasonReconnect
	}
	if acct != nil && acct.ExternalAccountID != "" && acct.LastError == errOtherEnvironment && stripeModeSwitch(acct.Mode, s.modeOf(name, cfg)) {
		// recorded in Stripe's other mode, and its status pull found Stripe does not know it in this one (BUG-1005): its
		// row may still say active, but a charge on it would fail at Stripe
		return false, reasonReconnect
	}
	if s.d.Integr.Simulated() {
		return true, ""
	}
	live := s.modeOf(name, cfg) == contracts.PaymentModeLive
	switch name {
	case countrypack.ProviderBkash:
		if !cfg.Credentials.Bkash.Complete() {
			return false, reasonCredsMissing
		}
	case countrypack.ProviderNagad:
		if !cfg.Credentials.Nagad.Complete() {
			return false, reasonCredsMissing
		}
	case countrypack.ProviderSSLCommerz:
		if !cfg.Credentials.SSLCommerz.Complete() {
			return false, reasonCredsMissing
		}
	case countrypack.ProviderStripe:
		if !cfg.Stripe.Configured() {
			return false, reasonPlatformMiss
		}
		if acct == nil || acct.ExternalAccountID == "" {
			return false, reasonOnboarding
		}
		if !acct.ChargesEnabled {
			if acct.Status == acctRestricted && acct.LastError == errNotMerchantOwned {
				return false, reasonReconnect
			}
			return false, reasonOnboarding
		}
	default:
		return false, reasonCredsMissing
	}
	if live && !s.liveAllowed(ctx, tenantID) {
		return false, reasonLiveGated
	}
	return true, ""
}

// client builds the payment adapter for the tenant's provider (simulator in simulator mode). It does not check
// enablement: existing attempts must be able to finish. Stripe calls carry the tenant's connected account
// (Stripe-Account: direct charges on the merchant's own full Stripe account; the merchant is the seller and merchant
// of record; no application fee, D-587).
func (s *service) client(ctx context.Context, tenantID uuid.UUID, name string, cfg Settings, acct *ProviderAccount) (payment.Provider, error) {
	if s.d.Integr.Simulated() {
		if name == countrypack.ProviderBkash && cfg.Credentials.Bkash.bkashAPIVersion() == payment.BkashAPIV2 {
			// the bKash simulator's v2 view (BUG-0501): the setting selects the v2 path in simulator mode too
			return s.d.Integr.Payment(name, map[string]string{payment.CredAPIVersion: payment.BkashAPIV2})
		}
		return s.d.Integr.Payment(name, nil)
	}
	live := s.modeOf(name, cfg) == contracts.PaymentModeLive && s.liveAllowed(ctx, tenantID)
	creds := map[string]string{}
	switch name {
	case countrypack.ProviderBkash:
		b := cfg.Credentials.Bkash
		creds = map[string]string{payment.CredAppKey: b.AppKey, payment.CredAppSecret: b.AppSecret, payment.CredUsername: b.Username,
			payment.CredPassword: b.Password, payment.CredMode: orDefault(strings.ToLower(b.Mode), contracts.PaymentModeTest)}
		if v := strings.TrimSpace(b.APIVersion); v != "" { // bKash's API (a platform setting, or an attempt's own; BUG-0501)
			creds[payment.CredAPIVersion] = v
		}
		if b.BaseURL != "" { // an override written for one API serves the other's payments too (bKash's own URL layout)
			creds[payment.CredBaseURL] = payment.BkashBaseURLFor(b.BaseURL, b.bkashAPIVersion())
		}
		if t := strings.TrimSpace(b.IPNTopicARN); t != "" { // the IPN's SNS topic (hooks.go bkashIPNHook)
			creds[payment.CredIPNTopicARN] = t
		}
	case countrypack.ProviderNagad:
		n := cfg.Credentials.Nagad
		creds = map[string]string{payment.CredMerchantID: n.MerchantID, payment.CredMerchantNumber: n.MerchantNumber,
			payment.CredMerchantPrivateKey: n.MerchantPrivateKey, payment.CredPGPublicKey: n.PGPublicKey,
			payment.CredMode: orDefault(strings.ToLower(n.Mode), contracts.PaymentModeTest)}
		if n.BaseURL != "" {
			creds[payment.CredBaseURL] = n.BaseURL
		}
	case countrypack.ProviderSSLCommerz:
		sc := cfg.Credentials.SSLCommerz
		creds = map[string]string{payment.CredStoreID: sc.StoreID, payment.CredStorePasswd: sc.StorePasswd,
			payment.CredMode: orDefault(strings.ToLower(sc.Mode), contracts.PaymentModeTest), payment.CredMultiCardName: s.sslChannels(ctx, tenantID, cfg)}
		if sc.BaseURL != "" {
			creds[payment.CredBaseURL] = sc.BaseURL
		}
		if cfg.ReturnBaseURL != "" { // the IPN listener (a hint only: every IPN is pulled, D-057)
			creds[payment.CredIPNURL] = strings.TrimRight(cfg.ReturnBaseURL, "/") + "/hooks/" + ModuleID + "/" + countrypack.ProviderSSLCommerz
		}
	case countrypack.ProviderStripe:
		creds = s.stripeCreds(cfg.Stripe)
		if acct != nil && acct.ExternalAccountID != "" {
			creds[payment.CredAccountID] = acct.ExternalAccountID
		}
	default:
		return nil, apperr.NotFound("payment provider", name)
	}
	if live {
		creds[payment.CredLiveEnabled] = "true"
	}
	return s.d.Integr.Payment(name, creds)
}

// sslChannels is the multi_card_name the merchant's SSLCommerz page is limited to: cards only, every channel of the
// store (""), or — auto, the default — cards only while Owletly's direct bKash can take payments for the workspace,
// every channel once bKash is off (the contingency keeps wallets reachable through SSLCommerz, D-585). bKash is the
// only direct wallet that counts: Nagad is not a shopper rail (D-1120), so a workspace's stored Nagad credentials never
// keep the page on cards (until 2026-12-07 the rule read "bKash or Nagad … once both are off").
func (s *service) sslChannels(ctx context.Context, tenantID uuid.UUID, cfg Settings) string {
	switch strings.ToLower(strings.TrimSpace(cfg.Credentials.SSLCommerz.Channels)) {
	case ChannelsCards:
		return payment.SSLCommerzCardsOnly
	case ChannelsAll:
		return ""
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return payment.SSLCommerzCardsOnly
	}
	if prof.Pack, err = s.effectivePack(ctx, tenantID, prof.Pack); err != nil {
		return payment.SSLCommerzCardsOnly
	}
	cfg.ProvidersEnabled = enabledProviders(cfg.ProvidersEnabled, prof.Pack)
	if s.railState(ctx, tenantID, countrypack.ProviderBkash, cfg, prof, nil).usable() {
		return payment.SSLCommerzCardsOnly
	}
	return ""
}

func (s *service) stripeCreds(p StripePlatform) map[string]string {
	creds := map[string]string{payment.CredSecretKey: p.SecretKey, payment.CredWebhookSecret: p.ConnectWebhookSecret}
	if p.APIVersion != "" {
		creds[payment.CredAPIVersion] = p.APIVersion
	}
	if p.BaseURL != "" {
		creds[payment.CredBaseURL] = p.BaseURL
	}
	return creds
}

// platformStripeClient is the team's platform Stripe account without a connected account: Connect onboarding
// and Connect webhook verification. liveTenant decides the live gate (uuid.Nil = global flag only).
func (s *service) platformStripeClient(ctx context.Context, p StripePlatform, liveTenant uuid.UUID) (payment.Provider, error) {
	if s.d.Integr.Simulated() {
		return s.d.Integr.Payment(countrypack.ProviderStripe, nil)
	}
	if missing := p.Missing(); len(missing) > 0 {
		return nil, apperr.Unavailable("platform_not_configured", "the platform Stripe account is not configured: set "+strings.Join(missing, " and ")+
			" in the server environment (deploy/prod/.env, D-1676)")
	}
	creds := s.stripeCreds(p)
	if strings.EqualFold(p.Mode, contracts.PaymentModeLive) && s.d.Flags.Enabled(ctx, liveTenant, FlagLiveMode) {
		creds[payment.CredLiveEnabled] = "true"
	}
	return s.d.Integr.Payment(countrypack.ProviderStripe, creds)
}

// clientFor builds the adapter for a provider from the tenant's current settings (webhook parsing, settlements). An
// existing attempt's own operations use clientForAttempt.
func (s *service) clientFor(ctx context.Context, tenantID uuid.UUID, provider string) (payment.Provider, error) {
	return s.clientWith(ctx, tenantID, provider, "")
}

// clientForAttempt builds the adapter for an existing attempt: its provider, on the API the attempt was created on
// (BUG-0501 review). An operator's switch of credentials.bkash.api_version applies to new payments only: a payment made on
// v1.2.0-beta is still queried, executed and refunded through v1.2.0-beta after the workspace moved to v2 (and back),
// since nobody knows yet whether bKash's v2 accepts v1 paymentIDs. Attempts that recorded no API were made on bKash's
// default (v1.2.0-beta).
func (s *service) clientForAttempt(ctx context.Context, tenantID uuid.UUID, a Attempt) (payment.Provider, error) {
	return s.clientWith(ctx, tenantID, a.Provider, a.api())
}

func (s *service) clientWith(ctx context.Context, tenantID uuid.UUID, provider, api string) (payment.Provider, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if api != "" && provider == countrypack.ProviderBkash {
		cfg.Credentials.Bkash.APIVersion = api
	}
	var acct *ProviderAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, ok, err := getAccount(ctx, tx, provider, false)
		if ok {
			acct = &a
		}
		return err
	}); err != nil {
		return nil, err
	}
	return s.client(ctx, tenantID, provider, cfg, acct)
}

// api is the provider API attempt a was created on, for providers with more than one (bKash: its recorded API, or
// v1.2.0-beta for an attempt that recorded none); "" otherwise.
func (a Attempt) api() string {
	if a.Provider != countrypack.ProviderBkash {
		return ""
	}
	return orDefault(a.providerAPI, payment.BkashAPIV1)
}

// clientAPI is the API an adapter speaks for the attempt's provider ("" for providers with one API): recorded on a new
// attempt (CreatePayment), and compared by speaksAPI.
func clientAPI(provider string, c payment.Provider) string {
	if provider != countrypack.ProviderBkash {
		return ""
	}
	if v, ok := c.(interface{ APIVersion() string }); ok {
		return orDefault(v.APIVersion(), payment.BkashAPIV1)
	}
	return payment.BkashAPIV1
}

// speaksAPI reports whether c (a hook's client, built from today's settings) speaks attempt a's API.
func speaksAPI(c payment.Provider, a Attempt) bool { return clientAPI(a.Provider, c) == a.api() }

// ListProviders implements contracts.Payments.
func (s *service) ListProviders(ctx context.Context, tenantID uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	states, _, err := s.railStates(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.PaymentProviderStatus, len(states))
	for i, r := range states {
		out[i] = r.PaymentProviderStatus
	}
	return out, nil
}

// providerViews is the merchant's providers page.
func (s *service) providerViews(ctx context.Context, tenantID uuid.UUID) ([]ProviderView, error) {
	states, _, err := s.railStates(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderView, 0, len(states))
	for _, r := range states {
		v := ProviderView{PaymentProviderStatus: r.PaymentProviderStatus, Killed: r.Killed, Account: r.Account,
			Test: r.Mode != contracts.PaymentModeLive, Contingency: slices.Contains(countrypack.ContingencyProviders(), r.Name),
			Relationship: relationshipOf(r.Name)}
		if r.Available {
			if c, err := s.client(ctx, tenantID, r.Name, r.cfg, r.Account); err == nil {
				caps := c.Capabilities()
				v.Capabilities = &caps
			}
		}
		out = append(out, v)
	}
	return out, nil
}
