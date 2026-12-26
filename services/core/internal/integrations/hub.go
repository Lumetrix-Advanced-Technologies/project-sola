// Package integrations resolves provider adapters by kind and name
// (contract §8, ADR-0012). Owned by Platform; each kind package is owned by
// the module named in its header comment.
//
//	p, err := d.Integr.Courier("steadfast", creds)   // creds from the owning module's settings
//	sim, _ := courier.AsSimulator(p)                // tests: inspect the simulator
//	pay, err := d.Integr.Payment(pack.DefaultCheckoutProvider(), creds) // kind payment (ADR-0021)
//
// Mode (OWLETLY_INTEGRATIONS_MODE):
//   - "simulator" (default): every name resolves to that kind's simulator
//     (one instance per kind+name, cached, so tests can inspect it). Live
//     adapters are never constructed — no real call can happen.
//   - "live": the registered live adapter for name is built with the given
//     credentials; a missing adapter or credentials → 422
//     integration_not_configured. Owner teams add live adapters as new files
//     in their kind package that call <kind>.Register(name, factory) in init().
//
// The commerce simulator (kind commerce, ADR-0025, owner connect) plays every platform profile; its webhooks go to
// POST <SelfURL>/hooks/connect/simulator (or SetCommerceDeliverer). See Commerce / CommerceAuthorizer.
//
// Payment simulators (kind payment, ADR-0021) additionally render their hosted page at
// <PublicBaseURL>/pay/sim/<token> (the checkout app's TEST page) and deliver signed webhooks to
// POST <SelfURL>/hooks/<owner>/simulator (owletly-core itself), or to the deliverer set with SetPaymentDeliverer
// (tests: in-process). Without either, deliveries are only recorded (payment.Simulator.Deliveries).
//
// Platform credentials (D-1676): Owletly's own accounts at providers (the Meta app, the Lumetrix Stripe account, the
// partner apps, the SMS aggregators, ...) are read from OWLETLY_<PROVIDER>_<FIELD> by platform/config and handed to
// the hub once at start (Options.Platform). Modules read them with Platform / PlatformCredentials / Configured, and
// a live adapter built by the hub gets the platform fields its kind owns injected when the caller left them out
// (Stripe's secret key, the Meta app secret; platformDefaults). Per-WORKSPACE credentials never come from here.
//
// Credentials are never logged; use ikit.Config.Masked for display.
package integrations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// Kinds.
const (
	KindCourier   = "courier"
	KindWallet    = "wallet"
	KindTelephony = "telephony"
	KindChannel   = "channel"
	KindAds       = "ads"
	KindBrain     = "brain"
	KindPayment   = "payment"  // ADR-0021: bKash, Stripe (wallets and cards; both money flows)
	KindCommerce  = "commerce" // ADR-0025: stores, marketplaces, catalogs, sourcing (owner: connect)
)

// Credentials are provider secrets (from the owning module's tenant settings).
type Credentials = map[string]string

// Options configure a Hub.
type Options struct {
	Mode          string // simulator | live (default simulator)
	BrainURL      string // "" = local heuristics only
	BrainAPIKey   string // OWLETLY_BRAIN_API_KEY, sent as a bearer key ("" = none)
	BrainTimeout  time.Duration
	WebhookSecret string // signs simulator webhooks (dev); defaults to the link secret
	// PublicBaseURL is OWLETLY_PUBLIC_BASE_URL: payment simulators' hosted TEST pages live under it.
	PublicBaseURL string
	// SelfURL is owletly-core's own base URL (e.g. http://127.0.0.1:8080): payment simulators POST their signed
	// webhooks to <SelfURL>/hooks/<owner>/simulator. "" = record only (unless SetPaymentDeliverer is used).
	SelfURL string
	// SimStateDir keeps the commerce simulator's channels and the payment simulators' sessions, refunds and
	// subscriptions across restarts (config OWLETLY_SIM_STATE_DIR: dev, test and the alpha; ignored in live mode).
	// "" = memory only.
	SimStateDir string
	Clock       clock.Clock
	Log         *slog.Logger
	HTTP        *http.Client
	// Platform are Owletly's own credentials at providers (config.Config.Credentials, D-1676).
	Platform config.PlatformCredentials
}

// Hub resolves adapters.
type Hub struct {
	opts  Options
	brain brain.Client

	mu         sync.Mutex
	platform   config.PlatformCredentials // Options.Platform, replaceable in tests (SetPlatformCredentials)
	sims       map[string]any             // "kind/name" -> simulator instance
	payDeliver payment.Deliverer          // SetPaymentDeliverer override (nil = default)

	commerceSim     *commerce.Simulator // one simulator plays every commerce platform (lazy)
	commerceDeliver commerce.Deliverer  // SetCommerceDeliverer override (nil = default)
}

// NewHub builds a hub from options.
func NewHub(opts Options) *Hub {
	if opts.Mode == "" {
		opts.Mode = config.ModeSimulator
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real{}
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.HTTP == nil {
		opts.HTTP = ikit.DefaultHTTPClient()
	}
	// live mode marks brain requests as real customer data: never an AI backend that may train on them (D-746)
	b := brain.New(opts.BrainURL, opts.BrainTimeout, opts.Log, brain.WithAPIKey(opts.BrainAPIKey), brain.WithLiveData(opts.Mode == config.ModeLive))
	if cp := opts.Platform.ConfiguredProviders(); len(cp) > 0 {
		opts.Log.Info("integrations: platform credentials loaded from the environment", "providers", cp) // names only, never values
	}
	return &Hub{opts: opts, brain: b, sims: map[string]any{}, platform: opts.Platform}
}

// FromConfig builds a hub from owletly-core configuration.
func FromConfig(cfg config.Config, clk clock.Clock, log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	// the pre-D-1676 sealing flow's variables: set but read by nothing (CRED-2 removed the flow). One release of notice,
	// names only, so the value is moved to its OWLETLY_<PROVIDER>_<FIELD> successor instead of configuring nothing.
	for _, d := range cfg.DeprecatedVariables {
		log.Warn("integrations: a retired OWLETLY_CONNECT_* variable is set and no longer read (the sealing flow went with D-1676); "+
			"move the value to its successor in deploy/prod/.env.example §5.7 and remove the variable — this notice goes away next release",
			"variable", d)
	}
	return NewHub(Options{Mode: cfg.IntegrationsMode, BrainURL: cfg.BrainURL, BrainAPIKey: cfg.BrainAPIKey, WebhookSecret: cfg.LinkSecret,
		PublicBaseURL: cfg.PublicBaseURL, SelfURL: SelfURL(cfg.HTTPAddr), SimStateDir: cfg.SimStateDir, Clock: clk, Log: log,
		Platform: cfg.Credentials})
}

// --- platform credentials (D-1676) ------------------------------------------------------------------------------

// Platform returns Owletly's own credentials at providers, typed (config.PlatformCredentials). Modules overlay them
// on their settings: an environment value wins over anything sealed in the database.
func (h *Hub) Platform() config.PlatformCredentials {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.platform
}

// PlatformCredentials returns provider's platform credentials by field name (config.Field*), or nil when the
// provider (config.Provider*) is not configured in the environment.
func (h *Hub) PlatformCredentials(provider string) Credentials { return h.Platform().Map(provider) }

// Configured reports whether provider's platform credentials are set in the environment (every required variable).
func (h *Hub) Configured(provider string) bool { return h.Platform().Configured(provider) }

// ConfiguredProviders lists the providers whose platform credentials are set (sorted; ops presence).
func (h *Hub) ConfiguredProviders() []string { return h.Platform().ConfiguredProviders() }

// SetPlatformCredentials replaces the platform credentials (tests; production loads them once at start).
func (h *Hub) SetPlatformCredentials(pc config.PlatformCredentials) {
	h.mu.Lock()
	h.platform = pc
	h.mu.Unlock()
}

// platformDefaults are the platform fields a live adapter of kind/name receives when the caller left them out: the
// Lumetrix Stripe secret key for payment.stripe, the Meta app secret for every Meta channel and the Meta ads adapter.
// Nothing else is injected: a merchant's bKash / Nagad / SSLCommerz account is theirs (D-587), and the Stripe webhook
// secrets differ per endpoint (billing's and payments'), so the owning module passes those itself.
func (h *Hub) platformDefaults(kind, name string) Credentials {
	pc := h.Platform()
	switch {
	case kind == KindPayment && name == payment.NameStripe:
		if pc.Configured(config.ProviderStripe) {
			return Credentials{payment.CredSecretKey: pc.Stripe.SecretKey}
		}
	case kind == KindChannel, kind == KindAds && name == ads.MetaName:
		if pc.Configured(config.ProviderMeta) {
			return Credentials{channel.CredAppSecret: pc.Meta.AppSecret}
		}
	}
	return nil
}

// SelfURL turns a listen address (OWLETLY_HTTP_ADDR: ":8080", "0.0.0.0:8080", "[::]:8080", "core:8080") into the
// loopback base URL owletly-core reaches itself on ("" when addr is empty or malformed).
func SelfURL(addr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port == "" {
		return ""
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// Mode returns simulator | live.
func (h *Hub) Mode() string { return h.opts.Mode }

// Simulated reports whether adapters are simulators.
func (h *Hub) Simulated() bool { return h.opts.Mode != config.ModeLive }

// WebhookSecret is the secret simulators sign webhooks with (dev/test only).
func (h *Hub) WebhookSecret() string { return h.opts.WebhookSecret }

func (h *Hub) cfg(name string, creds Credentials) ikit.Config {
	return ikit.Config{Name: name, Credentials: creds, HTTP: h.opts.HTTP, Clock: h.opts.Clock,
		Log: h.opts.Log.With("integration", name), WebhookSecret: h.opts.WebhookSecret}
}

// resolve returns a cached simulator in simulator mode, or a fresh live adapter.
func resolve[P any](h *Hub, kind, name string, creds Credentials, lookup func(string) (func(ikit.Config) (P, error), bool)) (P, error) {
	var zero P
	if name == "" {
		name = ikit.SimulatorName
	}
	if h.Simulated() {
		key := kind + "/" + name
		h.mu.Lock()
		defer h.mu.Unlock()
		if s, ok := h.sims[key]; ok {
			return s.(P), nil
		}
		f, ok := lookup(ikit.SimulatorName)
		if !ok {
			return zero, fmt.Errorf("integrations: no %s simulator registered", kind)
		}
		p, err := f(h.cfg(name, nil))
		if err != nil {
			return zero, err
		}
		h.sims[key] = p
		return p, nil
	}
	if name == ikit.SimulatorName {
		return zero, ikit.NotConfigured(kind+"."+name, "simulator adapters are disabled in live mode")
	}
	f, ok := lookup(name)
	if !ok {
		return zero, ikit.NotConfigured(kind+"."+name, "no live adapter registered")
	}
	return f(h.cfg(name, ikit.WithDefaults(h.platformCredentialsFor(kind, name, creds), h.platformDefaults(kind, name))))
}

// platformCredentialsFor: a workspace without a telephony gateway of its own (no base_url) places its calls through
// Owletly's voice gateway (OWLETLY_VOICE_GATEWAY_*, services/telephony-gateway; beta A13). The platform's fields
// replace the workspace's entirely, never field by field: a workspace's own base_url beside Owletly's key would send
// that key to the workspace's server, and a workspace's caller_id beside Owletly's trunk would show a number Owletly
// does not hold. Without the platform credentials the workspace's map is used as it is (integration_not_configured).
func (h *Hub) platformCredentialsFor(kind, name string, creds Credentials) Credentials {
	if kind == KindTelephony && name == telephony.NameGateway && strings.TrimSpace(creds[telephony.CredBaseURL]) == "" {
		if m := h.Platform().Map(config.ProviderVoiceGateway); m != nil {
			return m
		}
	}
	return creds
}

// Courier resolves a courier adapter (steadfast, pathao, redx, ...).
func (h *Hub) Courier(name string, creds Credentials) (courier.Provider, error) {
	return resolve(h, KindCourier, name, creds, func(n string) (func(ikit.Config) (courier.Provider, error), bool) {
		f, ok := courier.Lookup(n)
		return f, ok
	})
}

// Wallet resolves a wallet adapter (bkash, nagad, ...).
func (h *Hub) Wallet(name string, creds Credentials) (wallet.Provider, error) {
	return resolve(h, KindWallet, name, creds, func(n string) (func(ikit.Config) (wallet.Provider, error), bool) {
		f, ok := wallet.Lookup(n)
		return f, ok
	})
}

// Telephony resolves a telephony adapter.
func (h *Hub) Telephony(name string, creds Credentials) (telephony.Provider, error) {
	return resolve(h, KindTelephony, name, creds, func(n string) (func(ikit.Config) (telephony.Provider, error), bool) {
		f, ok := telephony.Lookup(n)
		return f, ok
	})
}

// Channel resolves a channel adapter (messenger, instagram, whatsapp).
func (h *Hub) Channel(name string, creds Credentials) (channel.Provider, error) {
	return resolve(h, KindChannel, name, creds, func(n string) (func(ikit.Config) (channel.Provider, error), bool) {
		f, ok := channel.Lookup(n)
		return f, ok
	})
}

// Ads resolves an ads adapter (meta).
func (h *Hub) Ads(name string, creds Credentials) (ads.Provider, error) {
	return resolve(h, KindAds, name, creds, func(n string) (func(ikit.Config) (ads.Provider, error), bool) {
		f, ok := ads.Lookup(n)
		return f, ok
	})
}

// Payment resolves a payment-provider adapter (bkash, stripe, ...; kind payment, ADR-0021). Callers pick the
// name from the tenant's country pack and degrade on Capabilities, never on the name. Credentials come from the
// owning module's settings: merchant credentials (payments, Flow B) or the team's platform credentials
// (billing, Flow A).
//
// In simulator mode every name resolves to one cached payment.Simulator per name that mimics that provider's
// capabilities (bkash: confirm-required, unsigned hints; stripe: recurring, connected accounts) and never
// constructs a live client; use payment.AsSimulator to drive it (Complete, Renew, Dispute, Payout). The only
// credential read there is bKash's api_version: v2 resolves to the same simulator's BkashV2 view (BUG-0501), so the
// v2 path (Auth & Capture, Void of a hold) runs in simulator mode exactly where the setting selects it live.
func (h *Hub) Payment(name string, creds Credentials) (payment.Provider, error) {
	if name == "" {
		name = ikit.SimulatorName
	}
	if !h.Simulated() {
		return resolve(h, KindPayment, name, creds, func(n string) (func(ikit.Config) (payment.Provider, error), bool) {
			f, ok := payment.Lookup(n)
			return f, ok
		})
	}
	key := KindPayment + "/" + name
	h.mu.Lock()
	defer h.mu.Unlock()
	sim, ok := h.sims[key].(*payment.Simulator)
	if !ok {
		// the state directory keeps what a restart (every deploy) used to lose: refunds of earlier captures (BUG-0861)
		sim = payment.NewSimulator(h.cfg(name, nil), payment.SimOptions{PublicBaseURL: h.opts.PublicBaseURL, Deliver: h.paymentDeliverer(),
			StateDir: h.opts.SimStateDir})
		h.sims[key] = sim
	}
	if name == payment.NameBkash && strings.TrimSpace(creds[payment.CredAPIVersion]) == payment.BkashAPIV2 {
		return sim.BkashV2()
	}
	return sim, nil
}

// SetPaymentDeliverer makes every payment simulator (existing and future) deliver its webhooks through d
// (tests: dispatch into the router in-process). nil restores the default (POST to SelfURL, or record only).
func (h *Hub) SetPaymentDeliverer(d payment.Deliverer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.payDeliver = d
	eff := h.paymentDeliverer()
	for k, s := range h.sims {
		if strings.HasPrefix(k, KindPayment+"/") {
			s.(*payment.Simulator).SetDeliverer(eff)
		}
	}
}

// paymentDeliverer is the effective deliverer (caller holds h.mu).
func (h *Hub) paymentDeliverer() payment.Deliverer {
	if h.payDeliver != nil {
		return h.payDeliver
	}
	if h.opts.SelfURL != "" {
		return httpDeliverer(h.opts.HTTP, strings.TrimRight(h.opts.SelfURL, "/"))
	}
	return nil
}

var hookOwnerRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`) // a module id

// httpDeliverer posts a simulator webhook to <base>/hooks/<owner>/simulator (delivery is synchronous: callers
// of Simulator.Complete / Renew must not hold a database transaction the hook handler needs).
func httpDeliverer(client *http.Client, base string) payment.Deliverer {
	return func(ctx context.Context, owner string, body []byte, hdr http.Header) error {
		if !hookOwnerRe.MatchString(owner) {
			return fmt.Errorf("payment simulator: invalid webhook owner %q", owner)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/hooks/"+owner+"/simulator", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header = hdr.Clone()
		resp, err := client.Do(req)
		if err != nil {
			return ikit.Unavailable("payment simulator delivery", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("payment simulator delivery: POST /hooks/%s/simulator: HTTP %d", owner, resp.StatusCode)
		}
		return nil
	}
}

// --- commerce (ADR-0025, owner connect) ------------------------------------------------------------------------

// Commerce resolves a connection's provider for platform (shopify, daraz, ...). In simulator mode every platform
// resolves to the shared commerce.Simulator playing that platform's profile (cfg.Grant must hold a simulator
// token); in live mode the platform's registered adapter is built with cfg (422 integration_not_configured when
// none is registered). Credentials in cfg are never logged.
func (h *Hub) Commerce(platform string, cfg commerce.Config) (commerce.Provider, error) {
	if _, ok := commerce.ProfileOf(platform); !ok {
		return nil, ikit.NotConfigured(KindCommerce+"."+platform, "unknown platform")
	}
	if h.Simulated() {
		return h.CommerceSimulator().Provider(platform, cfg)
	}
	a, ok := commerce.Lookup(platform)
	if !ok || a.Provider == nil {
		return nil, ikit.NotConfigured(KindCommerce+"."+platform, "no live adapter registered")
	}
	return a.Provider(h.commerceCfg(platform, cfg))
}

// CommerceAuthorizer resolves a platform's connect flow (consent URL, code exchange, refresh).
func (h *Hub) CommerceAuthorizer(platform string, cfg commerce.Config) (commerce.Authorizer, error) {
	if _, ok := commerce.ProfileOf(platform); !ok {
		return nil, ikit.NotConfigured(KindCommerce+"."+platform, "unknown platform")
	}
	if h.Simulated() {
		return h.CommerceSimulator().Authorizer(platform)
	}
	a, ok := commerce.Lookup(platform)
	if !ok || a.Authorizer == nil {
		return nil, ikit.NotConfigured(KindCommerce+"."+platform, "no live connect flow registered")
	}
	return a.Authorizer(h.commerceCfg(platform, cfg))
}

// CommerceVerifier resolves a platform's webhook verifier (nil, false when the platform has none: poll only).
func (h *Hub) CommerceVerifier(platform string) (commerce.WebhookVerifier, bool) {
	if h.Simulated() {
		return h.CommerceSimulator(), true
	}
	a, ok := commerce.Lookup(platform)
	if !ok || a.Verifier == nil {
		return nil, false
	}
	return a.Verifier, true
}

// CommerceLive reports whether a live adapter is registered for platform.
func (h *Hub) CommerceLive(platform string) bool {
	a, ok := commerce.Lookup(platform)
	return ok && a.Provider != nil
}

func (h *Hub) commerceCfg(platform string, cfg commerce.Config) commerce.Config {
	base := h.cfg(platform, nil)
	base.BaseURL = cfg.BaseURL
	if cfg.HTTP != nil {
		base.HTTP = cfg.HTTP
	}
	cfg.Config = base
	return cfg
}

// CommerceSimulator returns the shared commerce simulator (created on first use; its webhooks go to
// POST <SelfURL>/hooks/connect/simulator, or to the deliverer set with SetCommerceDeliverer).
func (h *Hub) CommerceSimulator() *commerce.Simulator {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.commerceSim == nil {
		opts := commerce.SimOptions{Deliver: h.commerceDeliverer()}
		if h.Simulated() {
			opts.StateDir = h.opts.SimStateDir
		}
		h.commerceSim = commerce.NewSimulator(h.cfg(KindCommerce, nil), opts)
	}
	return h.commerceSim
}

// Close releases what the hub keeps open: the commerce and payment simulators write their last changes and close
// their state files (the state directory is shared with other processes, e.g. the CLI seed next to the server;
// 2026-12-05 review: nothing was written on exit). owletly-core and the CLI call it through app.App.Close.
func (h *Hub) Close() error {
	h.mu.Lock()
	sim := h.commerceSim
	var pays []*payment.Simulator
	for k, s := range h.sims {
		if strings.HasPrefix(k, KindPayment+"/") {
			pays = append(pays, s.(*payment.Simulator))
		}
	}
	h.mu.Unlock()
	var errs []error
	for _, p := range pays {
		errs = append(errs, p.Close())
	}
	if sim != nil {
		errs = append(errs, sim.Close())
	}
	return errors.Join(errs...)
}

// SetCommerceDeliverer makes the commerce simulator deliver its webhooks through d (tests: in-process). nil
// restores the default (POST to SelfURL, or record only).
func (h *Hub) SetCommerceDeliverer(d commerce.Deliverer) {
	h.mu.Lock()
	h.commerceDeliver = d
	eff := h.commerceDeliverer()
	sim := h.commerceSim
	h.mu.Unlock()
	if sim != nil {
		sim.SetDeliverer(eff)
	}
}

// commerceDeliverer is the effective deliverer (caller holds h.mu).
func (h *Hub) commerceDeliverer() commerce.Deliverer {
	if h.commerceDeliver != nil {
		return h.commerceDeliver
	}
	if h.opts.SelfURL == "" {
		return nil
	}
	pd := httpDeliverer(h.opts.HTTP, strings.TrimRight(h.opts.SelfURL, "/"))
	return func(ctx context.Context, body []byte, hdr http.Header) error { return pd(ctx, "connect", body, hdr) }
}

// Brain returns the owletly-brain client (HTTP with local heuristic fallback).
func (h *Hub) Brain() brain.Client { return h.brain }

// SetBrain replaces the brain client (tests).
func (h *Hub) SetBrain(c brain.Client) { h.brain = c }

// KindInfo lists the adapters registered for a kind (ops display).
type KindInfo struct {
	Kind     string   `json:"kind"`
	Owner    string   `json:"owner"` // owning module
	Adapters []string `json:"adapters"`
}

// Kinds describes every integration kind.
func (h *Hub) Kinds() []KindInfo {
	out := []KindInfo{
		{Kind: KindCourier, Owner: "shield", Adapters: courier.Names()},
		{Kind: KindWallet, Owner: "shield", Adapters: wallet.Names()},
		{Kind: KindTelephony, Owner: "shield", Adapters: telephony.Names()},
		{Kind: KindChannel, Owner: "closer", Adapters: channel.Names()},
		{Kind: KindAds, Owner: "pulse", Adapters: ads.Names()},
		{Kind: KindPayment, Owner: "payments", Adapters: payment.Names()},
		{Kind: KindCommerce, Owner: "connect", Adapters: append([]string{ikit.SimulatorName}, commerce.Names()...)},
		{Kind: KindBrain, Owner: "closer", Adapters: []string{"http", "heuristic"}},
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}
