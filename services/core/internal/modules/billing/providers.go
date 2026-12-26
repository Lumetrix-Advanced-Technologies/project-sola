package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Flow A providers and settlement accounts (founders' decisions of 2026-12-02; one holder since D-1675, ADR-0028).
//
// A billing RAIL is the legal side of Owletly's invoices: its invoice profile (public issuer line, country-locked tax
// regime, filing time zone), its gapless invoice sequence. A rail has one or more PROVIDERS, each a settlement ACCOUNT
// of the one HOLDER, Lumetrix (Owletly's sole owner, seller of record and issuer on every rail):
//
//	rail bkash (Bangladesh)       holder Lumetrix   accounts: bKash merchant account, Nagad merchant account
//	rail stripe (international)   holder Lumetrix   account:  Stripe account
//
// The payer of a Bangladeshi invoice chooses bKash or Nagad at pay time (console buttons, or the pay link's
// ?provider=); the provider that collects an invoice is recorded on it (invoices.provider) and is its account in
// the revenue report. A provider can take a NEW payment only when it is enabled (flag billing.provider.<name>.enabled,
// default on; per workspace or global) and ready (its PLATFORM credentials complete in billing's global settings,
// or simulator mode). Attempts already opened always finish (callbacks, pulls), whatever the flags.

// rails are the billing rails, in display order.
var rails = []string{countrypack.RailBkash, countrypack.RailStripe}

// accountLabels name each settlement account (the revenue report, the console's pay buttons).
var accountLabels = map[string][3]string{ // label, Bangla label, account label
	payment.NameBkash:  {"bKash", "বিকাশ", "bKash merchant account"},
	payment.NameNagad:  {"Nagad", "নগদ", "Nagad merchant account"},
	payment.NameStripe: {"Card (Stripe)", "কার্ড (Stripe)", "Stripe account"},
}

// railOf is the rail an account (provider) settles for ("" for an unknown provider).
func railOf(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	for _, rail := range rails {
		if slices.Contains(countrypack.BillingProvidersOf(rail), p) {
			return rail
		}
	}
	return ""
}

// holderOf is the holder entity id of a rail: contracts.HolderLumetrix for every rail (ADR-0028); an unknown rail is
// its own holder (a label the report shows as it is).
func holderOf(rail string) string {
	if slices.Contains(rails, rail) {
		return contracts.HolderLumetrix
	}
	return rail
}

// railProviders are a rail's providers, default first (never empty: an unknown rail is its own provider).
func railProviders(rail string) []string {
	if ps := countrypack.BillingProvidersOf(rail); len(ps) > 0 {
		return ps
	}
	return []string{rail}
}

// defaultProvider is the rail's default provider (bkash for the Bangladesh rail, stripe for the international one).
func defaultProvider(rail string) string { return railProviders(rail)[0] }

// accountOf is the settlement account of an invoice: the provider recorded on it when it is one of its rail's,
// else the rail's default provider.
func accountOf(inv Invoice) string { return settlementAccount(inv.Rail, inv.Provider) }

// settlementAccount is the account of a rail's payment recorded with provider (the rail's default provider when
// provider is empty or not one of the rail's).
func settlementAccount(rail, provider string) string {
	if p := strings.ToLower(strings.TrimSpace(provider)); p != "" && slices.Contains(railProviders(rail), p) {
		return p
	}
	return defaultProvider(rail)
}

// accountLabel names an account ("bKash merchant account"); the provider id for an unknown one.
func accountLabel(provider string) string {
	if l, ok := accountLabels[provider]; ok {
		return l[2]
	}
	return provider
}

// providerFlag is the kill switch of a Flow A provider.
func providerFlag(name string) string { return "billing.provider." + name + ".enabled" }

// killableProviders have a kill switch (the Owletly-managed wallets; Stripe collects its own subscriptions and is
// stopped with the module or the live-mode gate).
var killableProviders = []string{payment.NameBkash, payment.NameNagad}

// Flow A provider kill switches (manifest flags, default on).
var (
	FlagProviderBkash = providerFlag(payment.NameBkash)
	FlagProviderNagad = providerFlag(payment.NameNagad)
)

// PayProvider is one provider that can collect a workspace's invoices (GET /v1/billing/subscription,
// pay_providers): the console shows one pay button per usable provider.
type PayProvider struct {
	Name         string `json:"name" ts:"BillingProvider"` // bkash | nagad | stripe (= the settlement account)
	Label        string `json:"label"`
	LabelBN      string `json:"label_bn"`
	AccountLabel string `json:"account_label"` // "Nagad merchant account"
	// Holder is the internal holder entity (contracts.HolderLumetrix). Never serialised (review 2026-12-08, B-01): these
	// providers are served to merchants, and internal entity ids appear in no public text; the holder is reported to
	// operators by the revenue reports only.
	Holder       string               `json:"-"`
	HolderEntity string               `json:"holder_entity"` // the public issuer of the rail ("Lumetrix · Owletly team")
	Default      bool                 `json:"default"`
	Enabled      bool                 `json:"enabled"` // flag billing.provider.<name>.enabled
	Ready        bool                 `json:"ready"`   // platform credentials complete, or simulator mode
	Usable       bool                 `json:"usable"`  // Enabled && Ready: offered to the payer
	Mode         payment.ProviderMode `json:"mode"`    // simulator | test | live
	// Reason the provider is not usable: killed | credentials_missing.
	Reason payReason `json:"reason,omitempty"`
}

// payReason is one of the reasons a Flow A provider is not usable below.
type payReason = string

// Reasons a Flow A provider is not usable.
const (
	payReasonKilled       payReason = "killed"
	payReasonCredsMissing payReason = "credentials_missing"
)

// credentialsComplete reports whether the team's platform credentials of provider name are complete.
func (s Settings) credentialsComplete(name string) bool {
	full := func(vs ...string) bool {
		for _, v := range vs {
			if strings.TrimSpace(v) == "" {
				return false
			}
		}
		return true
	}
	switch name {
	case payment.NameBkash:
		b := s.Credentials.Bkash
		return full(b.AppKey, b.AppSecret, b.Username, b.Password)
	case payment.NameNagad:
		n := s.Credentials.Nagad
		return full(n.MerchantID, n.MerchantNumber, n.MerchantPrivateKey, n.PGPublicKey)
	case payment.NameStripe:
		return full(s.Stripe.SecretKey)
	}
	return false
}

// payProviders lists a rail's providers for a workspace (flags are read for the workspace, falling back to global).
func (s *service) payProviders(ctx context.Context, cfg Settings, tenantID uuid.UUID, rail string) []PayProvider {
	simulated := s.d.Integr.Simulated()
	mode := ModeTest
	if simulated {
		mode = payment.ModeSimulator
	} else if cfg.Mode == ModeLive && s.live(ctx) {
		mode = ModeLive
	}
	return buildPayProviders(cfg, rail, simulated, mode, func(flag string) bool { return s.d.Flags.Enabled(ctx, tenantID, flag) })
}

// buildPayProviders is payProviders without I/O: enabled answers a provider kill flag.
func buildPayProviders(cfg Settings, rail string, simulated bool, mode string, enabled func(flag string) bool) []PayProvider {
	is := cfg.issuer(rail)
	out := []PayProvider{}
	for i, n := range railProviders(rail) {
		l := accountLabels[n]
		p := PayProvider{Name: n, Label: orStr(l[0], n), LabelBN: orStr(l[1], n), AccountLabel: accountLabel(n), Holder: holderOf(rail),
			HolderEntity: is.Name, Default: i == 0, Mode: mode}
		p.Enabled = !slices.Contains(killableProviders, n) || enabled(providerFlag(n))
		p.Ready = simulated || cfg.credentialsComplete(n)
		p.Usable = p.Enabled && p.Ready
		switch {
		case !p.Enabled:
			p.Reason = payReasonKilled
		case !p.Ready:
			p.Reason = payReasonCredsMissing
		}
		out = append(out, p)
	}
	return out
}

// errNoPayProvider: no provider of the rail can take a payment now (503; the operator enables one or completes
// its credentials).
var errNoPayProvider = apperr.Unavailable("payment_provider_unavailable", "no payment provider can collect this invoice right now")

// pickPayProvider chooses the provider of a new payment for an invoice of rail: want when it is one of the rail's
// providers and usable (400 for another rail's provider, 503 provider_disabled when killed, 503
// provider_not_ready without credentials); "" = prefer (the invoice's last provider) when usable, else the first
// usable provider of the rail.
func (s *service) pickPayProvider(ctx context.Context, cfg Settings, tenantID uuid.UUID, rail, want, prefer string) (string, error) {
	ps := s.payProviders(ctx, cfg, tenantID, rail)
	want = strings.ToLower(strings.TrimSpace(want))
	if want != "" {
		for _, p := range ps {
			if p.Name != want {
				continue
			}
			switch {
			case !p.Enabled:
				return "", apperr.Unavailable("provider_disabled", fmt.Sprintf("paying Owletly by %s is switched off right now: choose another way to pay", p.Label)).
					WithMeta("provider", p.Name)
			case !p.Ready:
				return "", apperr.Unavailable("provider_not_ready", fmt.Sprintf("paying Owletly by %s is not set up yet: choose another way to pay", p.Label)).
					WithMeta("provider", p.Name)
			}
			return p.Name, nil
		}
		names := make([]string, len(ps))
		for i, p := range ps {
			names[i] = p.Name
		}
		return "", apperr.Invalid("invalid provider", apperr.Field("provider", "invalid", "choose one of "+strings.Join(names, ", ")))
	}
	for _, p := range ps {
		if p.Name == prefer && p.Usable {
			return p.Name, nil
		}
	}
	for _, p := range ps {
		if p.Usable {
			return p.Name, nil
		}
	}
	return "", errNoPayProvider
}
