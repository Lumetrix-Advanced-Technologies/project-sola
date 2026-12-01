// Package integrations resolves provider adapters by kind and name
// (contract §8, ADR-0012). Owned by Platform; each kind package is owned by
// the module named in its header comment.
//
//	p, err := d.Integr.Courier("steadfast", creds)   // creds from the owning module's settings
//	sim, _ := courier.AsSimulator(p)                // tests: inspect the simulator
//
// Mode (SOLA_INTEGRATIONS_MODE):
//   - "simulator" (default): every name resolves to that kind's simulator
//     (one instance per kind+name, cached, so tests can inspect it). Live
//     adapters are never constructed — no real call can happen.
//   - "live": the registered live adapter for name is built with the given
//     credentials; a missing adapter or credentials → 422
//     integration_not_configured. Owner teams add live adapters as new files
//     in their kind package that call <kind>.Register(name, factory) in init().
//
// Credentials are never logged; use ikit.Config.Masked for display.
package integrations

import (
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/patihash/sola/core/internal/integrations/ads"
	"github.com/patihash/sola/core/internal/integrations/brain"
	"github.com/patihash/sola/core/internal/integrations/channel"
	"github.com/patihash/sola/core/internal/integrations/courier"
	"github.com/patihash/sola/core/internal/integrations/ikit"
	"github.com/patihash/sola/core/internal/integrations/telephony"
	"github.com/patihash/sola/core/internal/integrations/wallet"
	"github.com/patihash/sola/core/internal/platform/clock"
	"github.com/patihash/sola/core/internal/platform/config"
)

// Kinds.
const (
	KindCourier   = "courier"
	KindWallet    = "wallet"
	KindTelephony = "telephony"
	KindChannel   = "channel"
	KindAds       = "ads"
	KindBrain     = "brain"
)

// Credentials are provider secrets (from the owning module's tenant settings).
type Credentials = map[string]string

// Options configure a Hub.
type Options struct {
	Mode          string // simulator | live (default simulator)
	BrainURL      string // "" = local heuristics only
	BrainTimeout  time.Duration
	WebhookSecret string // signs simulator webhooks (dev); defaults to the link secret
	Clock         clock.Clock
	Log           *slog.Logger
	HTTP          *http.Client
}

// Hub resolves adapters.
type Hub struct {
	opts  Options
	brain brain.Client

	mu   sync.Mutex
	sims map[string]any // "kind/name" -> simulator instance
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
	return &Hub{opts: opts, brain: brain.New(opts.BrainURL, opts.BrainTimeout, opts.Log), sims: map[string]any{}}
}

// FromConfig builds a hub from sola-core configuration.
func FromConfig(cfg config.Config, clk clock.Clock, log *slog.Logger) *Hub {
	return NewHub(Options{Mode: cfg.IntegrationsMode, BrainURL: cfg.BrainURL, WebhookSecret: cfg.LinkSecret, Clock: clk, Log: log})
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
	return f(h.cfg(name, creds))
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

// Brain returns the sola-brain client (HTTP with local heuristic fallback).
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
		{Kind: KindBrain, Owner: "closer", Adapters: []string{"http", "heuristic"}},
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}
