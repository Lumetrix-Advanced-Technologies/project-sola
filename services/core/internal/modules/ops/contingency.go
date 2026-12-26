package ops

// The Bangladesh contingency panel (founders 2026-12-03, D-585 / D-586): bKash and Nagad stay the Bangladesh rails; if
// either rejects Owletly, operators switch it off and turn on the DORMANT card contingency — shoppers pay the merchant by
// card through the merchant's own SSLCommerz store (payments, Flow B) and merchants may pay their Owletly subscription by
// card through Stripe on Lumetrix's account (billing, Flow A).
//
// GET /ops/v1/payments/contingency shows every switch involved, globally and (with ?tenant_id=) for one workspace, the
// counsel gate and readiness, so the console renders ONE "Bangladesh contingency" panel. It changes nothing: switching
// uses the existing audited flag endpoints (PUT /ops/v1/flags/{key}). Two guards sit on those generic endpoints:
//
//   - engaging billing.bd_card_contingency (true, global or per tenant) asks billing's counsel gate first (the optional
//     contracts.Billing extension CardContingencyGate): in live mode without counsel's clearance the write is refused
//     with 422 counsel_not_cleared, logged and audited (ops.flag.refused); an engagement in live mode is logged and its
//     audit record carries the counsel warning;
//   - billing's setting bd_card_contingency_counsel_cleared can only be turned on with a reason (audited with it).
//
// Owletly's role does not change under the contingency (founders 2026-12-03, binding): shoppers always pay the business
// owner's own provider account; only the business owners' own Owletly subscription is Owletly's revenue.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Keys owned by payments and billing that the panel reads (ops never imports another module).
const (
	flagBillingCardContingency = "billing.bd_card_contingency"
	settingCounselCleared      = "bd_card_contingency_counsel_cleared"
	billingModuleID            = "billing"
	contingencyRunbook         = "kb/runbooks/payments.md#33-operator-procedure-bkash-or-nagad-rejects-owletly"
)

// ContingencySwitchKind is one of the constants below.
type ContingencySwitchKind = string

// ContingencySide is one of the contingency switch sides and kinds below.
type ContingencySide = string

// Contingency switch sides and kinds.
const (
	SideShopper      ContingencySide = "shopper"      // Flow B: shoppers pay the merchant (payments)
	SideSubscription ContingencySide = "subscription" // Flow A: merchants pay Owletly (billing)

	SwitchKill        ContingencySwitchKind = "kill"        // a provider's kill flag (default on)
	SwitchContingency ContingencySwitchKind = "contingency" // a contingency switch (default off)
	SwitchLiveMode    ContingencySwitchKind = "live_mode"   // real money (default off)
	SwitchDunning     ContingencySwitchKind = "dunning"     // billing.suspend_on_nonpayment
)

// contingencySwitchDefs are the switches of the panel, in display order.
var contingencySwitchDefs = []struct {
	key, side, provider, kind, purpose string
}{
	{"payments.provider.bkash.enabled", SideShopper, countrypack.ProviderBkash, SwitchKill, "Shoppers pay merchants by bKash (the merchant's own bKash merchant account). Off when bKash rejects Owletly."},
	{"payments.provider.nagad.enabled", SideShopper, countrypack.ProviderNagad, SwitchKill, "Shoppers pay merchants by Nagad (the merchant's own Nagad merchant account). Off when Nagad rejects Owletly."},
	{"payments.bd_card_contingency", SideShopper, countrypack.ProviderSSLCommerz, SwitchContingency, "Bangladeshi merchants may connect their OWN SSLCommerz store; shoppers pay them by Visa / Mastercard (and the wallets SSLCommerz carries). Default off."},
	{"payments.provider.sslcommerz.enabled", SideShopper, countrypack.ProviderSSLCommerz, SwitchKill, "Kill switch of SSLCommerz card payments (keeps the merchants' setup)."},
	{"payments.provider.stripe.enabled", SideShopper, countrypack.ProviderStripe, SwitchKill, "Stripe Connect for international merchants (never offered to Bangladeshi workspaces)."},
	{"payments.live_mode", SideShopper, "", SwitchLiveMode, "Live (real-money) credentials for shopper payments."},
	{"billing.provider.bkash.enabled", SideSubscription, countrypack.ProviderBkash, SwitchKill, "Merchants pay Owletly invoices by bKash (Lumetrix's bKash merchant account, D-1675). Off when bKash rejects Owletly."},
	{"billing.provider.nagad.enabled", SideSubscription, countrypack.ProviderNagad, SwitchKill, "Merchants pay Owletly invoices by Nagad (Lumetrix's Nagad merchant account, D-1675). Off when Nagad rejects Owletly."},
	{flagBillingCardContingency, SideSubscription, countrypack.ProviderStripe, SwitchContingency, "Bangladeshi merchants may pay their Owletly subscription by Visa / Mastercard through Stripe on Lumetrix's account (the subscription moves to the card rail: issuer Lumetrix, USD). Default off; refused in live mode without counsel's clearance."},
	{"billing.live_mode", SideSubscription, "", SwitchLiveMode, "Live (real-money) credentials for Owletly's own subscriptions."},
	{"billing.suspend_on_nonpayment", SideSubscription, "", SwitchDunning, "Suspend workspaces whose Owletly invoice stays unpaid. Turn off while both wallets are off and merchants cannot pay yet."},
}

// ContingencySwitch is one switch of the panel: the flag's global state and, when a tenant was asked, its state there.
type ContingencySwitch struct {
	Key        string                `json:"key"`
	Module     string                `json:"module"`
	Side       ContingencySide       `json:"side"`               // shopper | subscription
	Provider   countrypack.Provider  `json:"provider,omitempty"` // bkash | nagad | sslcommerz | stripe
	Kind       ContingencySwitchKind `json:"kind"`               // kill | contingency | live_mode | dunning
	Purpose    string                `json:"purpose"`
	Registered bool                  `json:"registered"` // declared by a registered module (false: the module is not deployed)
	Default    bool                  `json:"default"`
	// Global is the global override (null = none) and GlobalEffective the value every workspace without its own
	// override gets.
	Global          *bool `json:"global"`
	GlobalEffective bool  `json:"global_effective"`
	// Tenant / TenantEffective: the asked workspace's override and resolved value (only with ?tenant_id=).
	Tenant          *bool `json:"tenant,omitempty" ts:"null"`
	TenantEffective *bool `json:"tenant_effective,omitempty"`
	// Overrides are the per-workspace overrides (tenant id, slug, value, who, when).
	Overrides []FlagOverride `json:"overrides"`
}

// ContingencyCounsel is the counsel gate of the subscription side (billing's CardContingencyGate).
type ContingencyCounsel struct {
	Available      bool   `json:"available"`       // billing offers the gate (false: billing not deployed)
	Live           bool   `json:"live"`            // billing takes real money now (live integrations, mode live, billing.live_mode)
	CounselCleared bool   `json:"counsel_cleared"` // billing setting bd_card_contingency_counsel_cleared
	Blocked        bool   `json:"blocked"`         // live and not cleared: engaging billing.bd_card_contingency is refused
	Setting        string `json:"setting"`         // where the clearance is recorded (billing global settings, with a reason)
	Warning        string `json:"warning,omitempty"`
}

// ContingencyEngaged summarises what is in force globally.
type ContingencyEngaged struct {
	Shopper      bool     `json:"shopper"`      // payments.bd_card_contingency (global)
	Subscription bool     `json:"subscription"` // billing.bd_card_contingency (global)
	KilledGlobal []string `json:"killed_global"`
	// PerTenant counts the workspaces with their own contingency override switched on (pilots).
	ShopperTenants      int `json:"shopper_tenants"`
	SubscriptionTenants int `json:"subscription_tenants"`
}

// ContingencyTenant is the asked workspace's side of the panel.
type ContingencyTenant struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	Name       string    `json:"name"`
	Country    string    `json:"country"`
	Bangladesh bool      `json:"bangladesh"` // the contingency exists only for Bangladeshi workspaces
	// Subscription is the workspace's Owletly subscription (contracts.Billing) and OnCardRail whether it moved to the card
	// rail through the contingency (a Bangladeshi workspace on the stripe rail).
	Subscription *contracts.SubscriptionSummary `json:"subscription,omitempty"`
	OnCardRail   bool                           `json:"on_card_rail"`
	// PaymentProviders are the workspace's Flow B providers (contracts.Payments): availability, enablement and the
	// readiness of the MERCHANT's own credentials (SSLCommerz store, wallets), with the reason when not usable.
	PaymentProviders []contracts.PaymentProviderStatus `json:"payment_providers"`
}

// ContingencyPanel is GET /ops/v1/payments/contingency.
type ContingencyPanel struct {
	GeneratedAt time.Time           `json:"generated_at"`
	Engaged     ContingencyEngaged  `json:"engaged"`
	Switches    []ContingencySwitch `json:"switches"`
	Counsel     ContingencyCounsel  `json:"counsel"`
	// Billing is billing's side (CardContingencyDetail): card currency, issuer, holder and account, the readiness of the
	// team's platform accounts (bKash, Nagad, Stripe), and the workspaces on the card rail. Null without billing.
	Billing map[string]any     `json:"billing" ts:"null"`
	Tenant  *ContingencyTenant `json:"tenant,omitempty" ts:"ContingencyTenant"`
	// Runbook is the operator procedure (kb path).
	Runbook string `json:"runbook"`
}

// billingContingencyGate is the optional extension of contracts.Billing (billing, 2026-12-03) for the counsel gate.
type billingContingencyGate interface {
	CardContingencyGate(ctx context.Context) (live, counselCleared bool, warning string, err error)
}

// billingContingencyDetail is the optional extension of contracts.Billing for billing's side of the panel.
type billingContingencyDetail interface {
	CardContingencyDetail(ctx context.Context) (map[string]any, error)
}

// counselGate reads billing's gate (Available false without billing or the extension).
func (s *service) counselGate(ctx context.Context) (ContingencyCounsel, error) {
	out := ContingencyCounsel{Setting: billingModuleID + "." + settingCounselCleared}
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return out, nil
	}
	g, ok := b.(billingContingencyGate)
	if !ok {
		return out, nil
	}
	live, cleared, warning, err := g.CardContingencyGate(ctx)
	out.Available, out.Live, out.CounselCleared, out.Warning = true, live, cleared, warning
	out.Blocked = live && !cleared
	return out, err
}

// contingencyPanel builds the panel (tenantID nil: global only).
func (s *service) contingencyPanel(ctx context.Context, tenantID *uuid.UUID, reason string) (ContingencyPanel, error) {
	out := ContingencyPanel{GeneratedAt: s.now(), Switches: []ContingencySwitch{}, Runbook: contingencyRunbook,
		Engaged: ContingencyEngaged{KilledGlobal: []string{}}}
	if tenantID != nil {
		if err := s.inReadTx(ctx, func(tx pgx.Tx) error { return s.requireTenant(ctx, tx, tenantID) }); err != nil {
			return ContingencyPanel{}, err
		}
	}
	global, err := s.flagStates(ctx, nil)
	if err != nil {
		return ContingencyPanel{}, err
	}
	var local map[string]flags.State
	if tenantID != nil {
		if local, err = s.flagStates(ctx, tenantID); err != nil {
			return ContingencyPanel{}, err
		}
	}
	overrides := map[string][]FlagOverride{}
	if err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		for _, d := range contingencySwitchDefs {
			os, err := s.st.flagOverrides(ctx, tx, d.key)
			if err != nil {
				return err
			}
			overrides[d.key] = slices.DeleteFunc(os, func(o FlagOverride) bool { return o.TenantID == nil })
		}
		return nil
	}); err != nil {
		return ContingencyPanel{}, err
	}
	for _, d := range contingencySwitchDefs {
		sw := ContingencySwitch{Key: d.key, Module: strings.SplitN(d.key, ".", 2)[0], Side: d.side, Provider: d.provider, Kind: d.kind,
			Purpose: d.purpose, Overrides: overrides[d.key]}
		if g, ok := global[d.key]; ok {
			sw.Registered, sw.Default, sw.Global, sw.GlobalEffective = true, g.Default, g.Global, g.Effective
		}
		if l, ok := local[d.key]; ok {
			eff := l.Effective
			sw.Tenant, sw.TenantEffective = l.Tenant, &eff
		}
		on := 0
		for _, o := range sw.Overrides {
			if o.Enabled {
				on++
			}
		}
		switch {
		case !sw.Registered:
		case d.kind == SwitchKill && !sw.GlobalEffective:
			out.Engaged.KilledGlobal = append(out.Engaged.KilledGlobal, d.key)
		case d.key == flagBillingCardContingency:
			out.Engaged.Subscription, out.Engaged.SubscriptionTenants = sw.GlobalEffective, on
		case d.kind == SwitchContingency && d.side == SideShopper:
			out.Engaged.Shopper, out.Engaged.ShopperTenants = sw.GlobalEffective, on
		}
		out.Switches = append(out.Switches, sw)
	}
	if out.Counsel, err = s.counselGate(ctx); err != nil {
		return ContingencyPanel{}, err
	}
	if b, err := ports.Get[contracts.Billing](s.d.Ports); err == nil {
		if d, ok := b.(billingContingencyDetail); ok {
			if out.Billing, err = d.CardContingencyDetail(ctx); err != nil {
				return ContingencyPanel{}, err
			}
		}
	}
	if tenantID != nil {
		t, err := s.contingencyTenant(ctx, *tenantID)
		if err != nil {
			return ContingencyPanel{}, err
		}
		out.Tenant = &t
		if err := s.viewedTenantData(ctx, *tenantID, "payments.contingency", "", reason); err != nil {
			return ContingencyPanel{}, err
		}
	}
	return out, nil
}

// flagStates lists every flag for a scope, keyed.
func (s *service) flagStates(ctx context.Context, tenantID *uuid.UUID) (map[string]flags.State, error) {
	all, err := s.d.Flags.List(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]flags.State, len(all))
	for _, f := range all {
		out[f.Key] = f
	}
	return out, nil
}

// contingencyTenant is one workspace's side: its country, its subscription (and whether it is on the card rail) and its
// Flow B providers.
func (s *service) contingencyTenant(ctx context.Context, id uuid.UUID) (ContingencyTenant, error) {
	var out ContingencyTenant
	err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		t, err := s.st.tenant(ctx, tx, id)
		if err != nil {
			return err
		}
		out = ContingencyTenant{TenantID: t.ID, Name: t.Name, Country: t.Country, PaymentProviders: []contracts.PaymentProviderStatus{}}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Bangladesh = strings.EqualFold(out.Country, countrypack.CodeBD)
	if b, err := ports.Get[contracts.Billing](s.d.Ports); err == nil {
		sub, err := b.Subscription(ctx, id)
		if err != nil {
			s.d.Log.Warn("ops: subscription unavailable for the contingency panel", "tenant", id, "err", err)
		} else {
			out.Subscription = &sub
			out.OnCardRail = out.Bangladesh && sub.Rail == countrypack.RailStripe
		}
	}
	if pay, err := ports.Get[contracts.Payments](s.d.Ports); err == nil {
		ps, err := pay.ListProviders(ctx, id)
		if err != nil {
			s.d.Log.Warn("ops: payment providers unavailable for the contingency panel", "tenant", id, "err", err)
		} else {
			out.PaymentProviders = ps
		}
	}
	return out, nil
}

// --- guards on the generic flag and settings writes --------------------------------------------------------------

// contingencyFlagGuard runs before a flag write. Engaging billing.bd_card_contingency (true, global or per workspace)
// in live mode is refused unless counsel cleared it (422 counsel_not_cleared, logged, audited as ops.flag.refused); an
// allowed engagement returns the counsel state to add to the flag's audit record (with the warning in live mode).
func (s *service) contingencyFlagGuard(ctx context.Context, in PutFlagInput) (map[string]any, error) {
	if in.Key != flagBillingCardContingency || in.Value == nil || !*in.Value {
		return nil, nil
	}
	g, err := s.counselGate(ctx)
	if err != nil {
		return nil, err // billing cannot say whether real money moves: fail closed
	}
	if !g.Available {
		return nil, nil
	}
	if g.Blocked {
		s.d.Log.Warn("ops: Bangladesh card contingency refused in live mode: counsel not cleared", "actor", actorString(ctx),
			"tenant_id", in.TenantID, "setting", g.Setting, "warning", g.Warning)
		if err := s.inTx(ctx, func(tx pgx.Tx) error {
			return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: in.TenantID, Action: "ops.flag.refused", Resource: "platform.feature_flags",
				ResourceID: in.Key, After: map[string]any{"value": true, "reason": in.Reason, "refused": "counsel_not_cleared",
					"live": true, "counsel_cleared": false, "counsel_warning": g.Warning}})
		}); err != nil {
			return nil, err
		}
		return nil, apperr.Unprocessable("counsel_not_cleared", g.Warning).WithMeta("flag", in.Key).WithMeta("setting", g.Setting)
	}
	extra := map[string]any{"live": g.Live, "counsel_cleared": g.CounselCleared}
	if g.Live {
		extra["counsel_warning"] = g.Warning
		s.d.Log.Warn("ops: Bangladesh card contingency engaged in live mode (counsel cleared)", "actor", actorString(ctx),
			"tenant_id", in.TenantID, "warning", g.Warning)
	}
	return extra, nil
}

// contingencySettingsGuard refuses turning billing's bd_card_contingency_counsel_cleared on without a reason (the reason
// is audited with the settings write: it should name counsel's written advice).
func contingencySettingsGuard(moduleID string, old, incoming map[string]any, reason string) error {
	if moduleID != billingModuleID {
		return nil
	}
	on := func(m map[string]any) bool { v, _ := m[settingCounselCleared].(bool); return v }
	if on(incoming) && !on(old) && strings.TrimSpace(reason) == "" {
		return apperr.Invalid("reason required", apperr.Field("reason", "required",
			"recording counsel's clearance of the Bangladesh card contingency needs a reason naming counsel's written advice"))
	}
	return nil
}

// --- HTTP ------------------------------------------------------------------------------------------------------------

func (m *Module) paymentsContingency(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.QueryUUID(r, "tenant_id")
	if err != nil {
		return err
	}
	out, err := m.svc.contingencyPanel(r.Context(), tid, readReason(r))
	return httpx.Reply(w, out, err)
}
