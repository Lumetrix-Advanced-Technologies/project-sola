package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// SubscriptionView is GET /v1/billing/subscription.
type SubscriptionView struct {
	contracts.SubscriptionSummary
	ID                 uuid.UUID              `json:"id"`
	PlanName           string                 `json:"plan_name"`
	PlanNameBN         string                 `json:"plan_name_bn,omitempty"`
	PendingPlan        string                 `json:"pending_plan,omitempty"`
	CurrentPeriodStart time.Time              `json:"current_period_start"`
	Issuer             Issuer                 `json:"issuer"`
	NextInvoice        *NextInvoice           `json:"next_invoice,omitempty"`
	OpenInvoice        *Invoice               `json:"open_invoice,omitempty"`
	Banner             Banner                 `json:"banner"`
	Entitlements       contracts.Entitlements `json:"entitlements"`
	Notifications      []Notification         `json:"notifications"`
	SuspendAt          *time.Time             `json:"suspend_at,omitempty"`
	PortalAvailable    bool                   `json:"portal_available"`
	// HasProviderSubscription: a card plan is bought and the provider (Stripe Billing) renews it; during a trial the
	// card is charged when the trial ends, so the status stays trialing but no plan needs choosing (BUG-0462).
	HasProviderSubscription bool                 `json:"has_provider_subscription" ts:"?"`
	ProviderMode            payment.ProviderMode `json:"provider_mode"` // simulator | test | live (TEST badge)
	// CollectionNotice explains how the bKash rail collects (every payment authorised by the customer; VDS).
	CollectionNotice *CollectionNotice `json:"collection_notice,omitempty"`
	// TaxProfileMissing lists the tax details the workspace should add (Billing → Tax details).
	TaxProfileMissing []string `json:"tax_profile_missing" ts:"?"`
	// PayProviders are the providers (settlement accounts) of the workspace's rail with their readiness: the
	// console shows one pay button per usable one (Bangladesh: bKash and Nagad, the payer's choice). Added 2026-12-02.
	PayProviders []PayProvider `json:"pay_providers" ts:"?"`
	// CardContingency: paying Owletly by card under the Bangladesh card contingency (D-586; contingency.go) — present
	// only for a Bangladeshi workspace while the card is offered, or while its subscription is on the card rail.
	// Added 2026-12-03.
	CardContingency *CardContingencyView `json:"card_contingency,omitempty"`
	// Items are the workspace's modules on the modular plan (active, removing at the period end, or scheduled for the
	// next period); SwitchedOff the free modules the owner turned off; Pilot the pilot terms when enrolled. Added
	// 2026-12-07 (per-module billing).
	Items       []Item     `json:"items" ts:"?"`
	SwitchedOff []string   `json:"switched_off" ts:"?"`
	Pilot       *PilotView `json:"pilot,omitempty"`
}

// PilotView describes the real-merchant pilot terms of an enrolled workspace (Q-7, CF-24).
type PilotView struct {
	Until       time.Time `json:"until"`
	Charging    bool      `json:"charging"`
	DiscountBps int       `json:"discount_bps"`
}

// NextInvoice is what the next renewal will charge (owletly_managed) or what the provider will (provider_managed).
type NextInvoice struct {
	Date   time.Time    `json:"date"`
	Plan   string       `json:"plan"`
	Amount money.Amount `json:"amount"`
}

// PlanView is one plan priced in the tenant's billing currency (GET /v1/billing/plans).
type PlanView struct {
	Code         string                 `json:"code"`
	Name         string                 `json:"name"`
	NameBN       string                 `json:"name_bn,omitempty"`
	Description  string                 `json:"description,omitempty"`
	Amount       money.Amount           `json:"amount"`
	Interval     string                 `json:"interval"`
	TrialDays    int                    `json:"trial_days"`
	Placeholder  bool                   `json:"placeholder"`
	Current      bool                   `json:"current"`
	Pending      bool                   `json:"pending"`
	Entitlements contracts.Entitlements `json:"entitlements"`
	// TaxInclusive: the amount includes VAT / GST (tax.price_basis); TaxLabel describes it for this workspace
	// ("includes VAT 15%", "plus GST 10%", "GST-free export"; "" when no tax applies).
	TaxInclusive bool   `json:"tax_inclusive"`
	TaxLabel     string `json:"tax_label,omitempty"`
	// Card is the plan's price on the card rail while the Bangladesh card contingency is offered to this workspace
	// (USD by default, invoiced by the international issuer; contingency.go). Added 2026-12-03.
	Card *PlanCardPrice `json:"card,omitempty"`
}

// CheckoutResult answers checkout / change-plan / cancel / resume.
type CheckoutResult struct {
	Subscription SubscriptionView `json:"subscription"`
	Invoice      *Invoice         `json:"invoice,omitempty"`
	NextAction   NextAction       `json:"next_action"`
	// Scheduled: the change takes effect with the next billing cycle (owletly_managed proration policy).
	Scheduled bool `json:"scheduled"`
}

// summary maps a subscription onto the contract view.
func (s *service) summary(cfg Settings, sub Subscription) contracts.SubscriptionSummary {
	sum := contracts.SubscriptionSummary{Plan: sub.PlanCode, Status: sub.Status, Rail: sub.Rail, Collection: sub.Collection,
		Currency: sub.Currency, Amount: sub.Amount(), Interval: sub.Interval, TrialEnd: sub.TrialEnd,
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd, PastDueSince: sub.PastDueSince, LegalIssuer: cfg.issuer(sub.Rail).Name,
		CheckoutPending: sub.checkoutPending()}
	end := sub.CurrentPeriodEnd
	sum.CurrentPeriodEnd = &end
	return sum
}

func (s *service) entitlements(cfg Settings, sub Subscription) contracts.Entitlements {
	p, ok := cfg.plan(sub.PlanCode)
	if !ok {
		p, _ = cfg.plan(cfg.FreePlan)
	}
	return entitlementsFor(p, sub.Status)
}

// view builds GET /v1/billing/subscription (starting the trial for a workspace without a subscription).
func (s *service) view(ctx context.Context, tenantID uuid.UUID) (SubscriptionView, error) {
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return SubscriptionView{}, err
	}
	return s.viewOf(ctx, sub)
}

func (s *service) viewOf(ctx context.Context, sub Subscription) (SubscriptionView, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return SubscriptionView{}, err
	}
	var open []Invoice
	var notes []Notification
	var items []Item
	err = s.d.DB.InTenantReadTx(ctx, sub.TenantID, func(tx pgx.Tx) error {
		var err error
		if open, err = s.st.openInvoices(ctx, tx, sub.TenantID, ""); err != nil {
			return err
		}
		if items, err = s.st.items(ctx, tx, sub.TenantID); err != nil {
			return err
		}
		notes, err = s.st.notifications(ctx, tx, sub.TenantID, false, 5)
		return err
	})
	if err != nil {
		return SubscriptionView{}, err
	}
	v := SubscriptionView{SubscriptionSummary: s.summary(cfg, sub), ID: sub.ID, PendingPlan: sub.PendingPlanCode,
		CurrentPeriodStart: sub.CurrentPeriodStart, Issuer: cfg.issuer(sub.Rail), Entitlements: s.entitlementsWith(cfg, sub, items),
		Notifications: notes, SuspendAt: suspendAt(sub, cfg), ProviderMode: payment.ModeSimulator, Items: items,
		SwitchedOff: append([]string{}, sub.optedOut()...), HasProviderSubscription: sub.hasProviderSubscription()}
	if sub.PilotUntil != nil {
		v.Pilot = &PilotView{Until: *sub.PilotUntil, Charging: cfg.Catalog.Pilot.Charging, DiscountBps: cfg.Catalog.Pilot.DiscountBps}
	}
	if p, ok := cfg.plan(sub.PlanCode); ok {
		v.PlanName, v.PlanNameBN = p.Name, p.NameBN
	}
	if p, err := s.provider(ctx, cfg, sub.Rail); err == nil {
		v.ProviderMode = p.Mode()
		v.PortalAvailable = sub.providerManaged() && sub.ProviderCustomerID != "" && p.Capabilities().Recurring
	}
	var oldest *Invoice
	if len(open) > 0 {
		o := s.decorate(cfg, open[0])[0]
		oldest = &o
		v.OpenInvoice = oldest
	}
	v.Banner = bannerFor(sub, oldest, cfg, s.now())
	v.NextInvoice = s.nextInvoice(cfg, sub)
	v.TaxProfileMissing = []string{}
	v.PayProviders = s.payProviders(ctx, cfg, sub.TenantID, sub.Rail)
	usable := []string{}
	for _, p := range v.PayProviders {
		if p.Usable {
			usable = append(usable, p.Name)
		}
	}
	var wallets []string // BUG-0993: the tax profile's withholding note names the same wallets as the collection notice
	if isWalletRail(sub.Rail) {
		wallets = usable
	}
	if tp, err := s.taxProfileView(ctx, sub.TenantID, wallets); err == nil {
		v.TaxProfileMissing = tp.Missing
		v.CollectionNotice = collectionNotice(cfg, sub, tp.WithholdingEntity && cfg.Tax.Rules[cfg.issuer(sub.Rail).Country].WithholdingAtSource, usable)
	}
	v.CardContingency = s.cardView(ctx, cfg, sub)
	return v, nil
}

// nextInvoice is the next charge, if any.
func (s *service) nextInvoice(cfg Settings, sub Subscription) *NextInvoice {
	if sub.CancelAtPeriodEnd || sub.Status == StatusCancelled || sub.unpaid() {
		return nil
	}
	code := orStr(sub.PendingPlanCode, sub.PlanCode)
	amount := sub.Amount()
	if p, ok := cfg.plan(code); ok && !p.Modular {
		if pr, ok := p.price(sub.Currency); ok {
			amount = pr.amount(sub.Currency)
		}
	}
	if sub.Status == StatusTrialing && sub.ProviderSubscriptionID == "" {
		if cfg.TrialEndAction != TrialEndRequirePayment {
			return nil // the trial ends on the free plan unless a plan is bought
		}
	}
	if amount.Minor == 0 {
		return nil
	}
	return &NextInvoice{Date: sub.CurrentPeriodEnd, Plan: code, Amount: amount}
}

// plans lists the catalog priced in the tenant's billing currency (plans not sold in it are left out).
func (s *service) plans(ctx context.Context, tenantID uuid.UUID) ([]PlanView, error) {
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	label, inclusive := "", cfg.Tax.inclusive(sub.Currency)
	if dec, err := s.checkoutDecision(ctx, cfg, tenantID, sub.Rail, sub.Currency, sub.Contingency != ""); err == nil {
		label = taxLabel(dec)
	}
	out := []PlanView{}
	for _, p := range cfg.Plans {
		pr, ok := p.price(sub.Currency)
		if !ok || (p.AdminOnly && p.Code != sub.PlanCode) { // an operator's plan is shown only to the workspace on it
			continue
		}
		if p.Code != sub.PlanCode && (p.Modular || (p.Legacy && !cfg.Catalog.OfferLegacyPlans)) {
			continue // modules are chosen on the configurator; the retired ladder only shows to workspaces on it
		}
		if p.Modular {
			pr.AmountMinor, pr.Interval = sub.AmountMinor, sub.Interval
		}
		pv := PlanView{Code: p.Code, Name: p.Name, NameBN: p.NameBN, Description: p.Description,
			Amount: pr.amount(sub.Currency), Interval: pr.Interval, TrialDays: p.TrialDays, Placeholder: pr.Placeholder || p.Placeholder,
			Current: p.Code == sub.PlanCode, Pending: p.Code == sub.PendingPlanCode, Entitlements: entitlementsFor(p, sub.Status),
			TaxInclusive: inclusive}
		if pr.AmountMinor > 0 { // a free plan carries no tax
			pv.TaxLabel = label
		}
		out = append(out, pv)
	}
	s.cardPrices(ctx, cfg, sub, out)
	return out, nil
}

// --- choose a plan (checkout and change-plan) ---------------------------------------------------------------------

// choosePlan is POST subscription/checkout and POST subscription/change-plan.
//
// owletly_managed (bKash): a workspace that is trialing, on the free plan or cancelled buys the plan now — a
// "subscribe" invoice and its pay link (the plan starts when it is paid; an unpaid one is voided, no dunning).
// A paying workspace's change applies at the next cycle (proration policy: next cycle): the renewal invoice
// is for the new plan. Choosing the free plan while paying schedules the downgrade.
//
// provider_managed (Stripe): a Stripe Checkout Session in subscription mode (Stripe-hosted, SAQ A). A
// workspace that already has a Stripe subscription gets a checkout for the new plan whose trial runs to the end
// of the paid period, and the old subscription is cancelled when the new one is verified (the payment port has
// no subscription update yet — reported to the payments owner; with it, Stripe would prorate). Choosing the
// free plan cancels at the period end.
//
// provider is the payer's choice of provider for a purchase invoice on the Bangladesh rail (bkash | nagad; ""
// = the rail's first usable one); an unusable choice is refused before anything changes.
func (s *service) choosePlan(ctx context.Context, tenantID uuid.UUID, code, provider string) (CheckoutResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return CheckoutResult{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	plan, ok := cfg.plan(strings.TrimSpace(code))
	if !ok {
		return CheckoutResult{}, apperr.Invalid("unknown plan", apperr.Field("plan_code", "unknown", "no plan "+code))
	}
	if plan.AdminOnly && plan.Code != sub.PlanCode {
		return CheckoutResult{}, apperr.Forbidden("plan_not_offered", "the "+plan.Name+" plan is assigned by the Owletly team only")
	}
	if plan.Modular {
		return CheckoutResult{}, apperr.Unprocessable("choose_modules", "modules are chosen with POST /v1/billing/subscription/modules")
	}
	if plan.Legacy && !cfg.Catalog.OfferLegacyPlans && plan.Code != sub.PlanCode {
		return CheckoutResult{}, apperr.Forbidden("plan_not_offered", "the "+plan.Name+" plan is no longer sold: choose your modules instead")
	}
	// the Bangladesh card contingency (contingency.go): a Bangladeshi workspace on its own rail asking to pay a paid
	// plan by card moves to the card rail while the contingency is offered — also while an invoice is unpaid (the card
	// subscription supersedes it; that is what the contingency is for). While it is not offered nothing changes: the
	// request takes the usual path below (D-508).
	if isWalletRail(sub.Rail) && isCardChoice(provider) {
		if cardPrice, ok := plan.price(cfg.cardCurrency()); ok && cardPrice.AmountMinor > 0 {
			prof, err := s.profile(ctx, tenantID)
			if err != nil {
				return CheckoutResult{}, err
			}
			st := s.cardState(ctx, cfg, tenantID, prof.Pack)
			switch {
			case st.Offered:
				return s.cardChoose(ctx, cfg, sub, plan, cardPrice, st)
			case st.Switch && st.Gate.Blocked:
				s.d.Log.Warn("billing: Bangladesh card contingency refused in live mode: counsel not cleared", "tenant_id", tenantID,
					"setting", "bd_card_contingency_counsel_cleared", "warning", CounselWarning)
				return CheckoutResult{}, apperr.Unavailable("provider_disabled", "paying Owletly by card is not available right now: choose another way to pay").
					WithMeta("provider", payment.NameStripe).WithMeta("reason", cardReasonCounsel)
			}
		}
	}
	price, ok := plan.price(sub.Currency)
	if !ok {
		return CheckoutResult{}, apperr.Unprocessable("plan_not_available", fmt.Sprintf("plan %s is not sold in %s", plan.Code, sub.Currency))
	}
	if sub.unpaid() {
		return CheckoutResult{}, apperr.Conflict("subscription_unpaid", "pay the open invoice before changing the plan")
	}
	// An explicit choice must be one of the rail's providers on every rail (400 otherwise). Found by the E2E suite
	// (2026-12-02): an Australian workspace asking to pay by Nagad was silently sent to a Stripe checkout instead —
	// the choice was only checked on the Bangladesh rail.
	if strings.TrimSpace(provider) != "" && sub.providerManaged() {
		if _, err := s.pickPayProvider(ctx, cfg, tenantID, sub.Rail, provider, ""); err != nil {
			return CheckoutResult{}, err
		}
	}
	if sub.providerManaged() {
		return s.stripeChoose(ctx, cfg, sub, plan, price)
	}
	switch classifyChange(sub, plan.Code, cfg.FreePlan) {
	case changeNone:
		if sub.PendingPlanCode != "" || sub.CancelAtPeriodEnd {
			return s.schedule(ctx, cfg, sub, "")
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
	case changeScheduled:
		return s.schedule(ctx, cfg, sub, plan.Code)
	}
	if price.AmountMinor == 0 {
		return s.switchFree(ctx, cfg, sub, plan, "plan_change")
	}
	// refuse an unusable provider choice (or no usable provider at all) before issuing the purchase invoice
	if _, err := s.pickPayProvider(ctx, cfg, tenantID, sub.Rail, provider, ""); err != nil {
		return CheckoutResult{}, err
	}
	inv, err := s.subscribeInvoice(ctx, cfg, sub, plan, price)
	if err != nil {
		return CheckoutResult{}, err
	}
	pay, err := s.payInvoice(ctx, tenantID, inv.ID, provider)
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, &pay.Invoice, pay.NextAction, false)
}

func (s *service) result(ctx context.Context, sub Subscription, inv *Invoice, next NextAction, scheduled bool) (CheckoutResult, error) {
	cur, err := s.read(ctx, sub.TenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	v, err := s.viewOf(ctx, cur)
	if err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{Subscription: v, Invoice: inv, NextAction: next, Scheduled: scheduled}, nil
}

// schedule sets (or clears, code "") the next-cycle plan of a paying owletly_managed subscription, and clears a
// scheduled cancellation.
func (s *service) schedule(ctx context.Context, cfg Settings, sub Subscription, code string) (CheckoutResult, error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.PendingPlanCode, next.CancelAtPeriodEnd = code, false
		if code == prev.PlanCode {
			next.PendingPlanCode = ""
		}
		if next == prev {
			return nil
		}
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "plan_change_scheduled")); err != nil {
			return err
		}
		return t.audit("billing.subscription.plan_scheduled", "billing.subscription", saved.ID.String(),
			map[string]any{"pending_plan": prev.PendingPlanCode, "cancel_at_period_end": prev.CancelAtPeriodEnd},
			map[string]any{"pending_plan": saved.PendingPlanCode, "cancel_at_period_end": saved.CancelAtPeriodEnd})
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextNone}, true)
}

// switchFree moves a trialing / cancelled owletly_managed workspace to a free plan now.
func (s *service) switchFree(ctx context.Context, cfg Settings, sub Subscription, plan Plan, reason string) (CheckoutResult, error) {
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		_, err = t.downgrade(prev, plan, StatusActive, reason)
		return err
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
}

// downgrade puts the subscription on a free plan (status active, or cancelled when a paid plan ended) for a
// new period from now.
func (t *txn) downgrade(prev Subscription, plan Plan, status, reason string) (Subscription, error) {
	return t.downgradeFrom(prev, prev, plan, status, reason)
}

// downgradeFrom is downgrade starting from base (prev, the row read FOR UPDATE, with changes to keep — the card
// contingency's return to the workspace's own rail).
func (t *txn) downgradeFrom(prev, base Subscription, plan Plan, status, reason string) (Subscription, error) {
	if _, err := t.s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil { // a plan, not modules, from now on
		return Subscription{}, err
	}
	next := base
	pr, _ := plan.price(base.Currency)
	next.PlanCode, next.AmountMinor, next.Interval = plan.Code, 0, orStr(pr.Interval, IntervalMonth)
	next.Status, next.TrialEnd, next.PendingPlanCode, next.CancelAtPeriodEnd = status, nil, "", false
	next.CurrentPeriodStart, next.CurrentPeriodEnd = t.now, addInterval(t.now, next.Interval)
	next.PastDueSince, next.GraceUntil = nil, nil
	if status == StatusCancelled {
		now := t.now
		next.CancelledAt = &now
	}
	saved, err := t.save(prev, next)
	if err != nil {
		return Subscription{}, err
	}
	if err := t.s.announce(t, prev, saved, reason); err != nil {
		return Subscription{}, err
	}
	return saved, t.audit("billing.subscription."+reason, "billing.subscription", saved.ID.String(),
		map[string]any{"plan": prev.PlanCode, "status": prev.Status}, map[string]any{"plan": saved.PlanCode, "status": saved.Status})
}

// subscribeInvoice returns the open plan-purchase invoice for plan (reusing one for the same plan and price,
// voiding superseded ones).
func (s *service) subscribeInvoice(ctx context.Context, cfg Settings, sub Subscription, plan Plan, price PlanPrice) (Invoice, error) {
	var out Invoice
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		cur, err := t.sub()
		if err != nil {
			return err
		}
		open, err := s.st.openInvoices(t.ctx, t.tx, t.tid, KindSubscribe)
		if err != nil {
			return err
		}
		// an open purchase invoice is reused only for the same plan, catalog price and tax treatment (a changed
		// declaration or rate issues a fresh one)
		dec, derr := t.decision(cur.Rail, cur.Currency, cur.Contingency != "")
		same := func(inv Invoice) bool {
			if derr != nil || len(inv.Lines) == 0 || inv.Lines[0].AmountMinor != price.AmountMinor || inv.TaxStatus != dec.Snap.Status {
				return false
			}
			return inv.Tax.Code == dec.Code && inv.Tax.RateBps == dec.Snap.RateBps && inv.Tax.Inclusive == dec.Snap.Inclusive &&
				(inv.VDSWithheldMinor > 0) == dec.Withhold
		}
		for _, inv := range open {
			if out.ID == uuid.Nil && inv.PlanCode == plan.Code && inv.Currency == cur.Currency && same(inv) {
				out = inv
				continue
			}
			if err := t.voidInvoice(inv, "superseded"); err != nil {
				return err
			}
		}
		if out.ID != uuid.Nil {
			return nil
		}
		out, err = t.issueInvoice(cur, KindSubscribe, plan, price, t.now, addInterval(t.now, price.Interval), t.now)
		return err
	})
	return out, err
}

// voidInvoice voids an open invoice (its number stays used: the sequence has no gaps).
func (t *txn) voidInvoice(inv Invoice, reason string) error {
	if inv.Status != InvoiceOpen {
		return nil
	}
	now := t.now
	inv.Status, inv.VoidedAt, inv.VoidReason, inv.ProviderPayURL, inv.ProviderPayExpires = InvoiceVoid, &now, reason, "", nil
	if err := t.s.st.updateInvoice(t.ctx, t.tx, inv, now); err != nil {
		return err
	}
	return t.event(EventInvoiceVoided, inv.ID.String(), invEvent(inv, reason))
}

// --- Stripe (provider_managed) -------------------------------------------------------------------------------------

// ensureCustomer creates the workspace's customer on the team's Stripe account once (meta: extra customer metadata,
// e.g. the card contingency's marker). An existing customer gets the current legal line when the issuer setting changed
// since it was last sent (refreshLegalFooter, beta E15), so the invoice this checkout leads to prints it.
func (s *service) ensureCustomer(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider, meta map[string]string) (Subscription, error) {
	if sub.ProviderCustomerID != "" {
		return s.refreshLegalFooter(ctx, cfg, sub, p)
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return Subscription{}, err
	}
	email := ""
	if ws, err := s.workspace(); err == nil {
		if owners, err := ws.Owners(ctx, sub.TenantID); err == nil && len(owners) > 0 {
			email = owners[0].Email // receipts go to the oldest owner (the merchant's business contact)
		}
	}
	key, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeCustomer, sub.TenantID.String(), 1, "")
	if err != nil {
		return Subscription{}, err
	}
	footer := cfg.legalFooter()
	c, err := p.CreateCustomer(ctx, payment.CustomerRequest{IdempotencyKey: key, TenantID: sub.TenantID,
		Reference: sub.TenantID.String(), Name: prof.Name, Email: email, Metadata: meta, InvoiceFooter: footer})
	if err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.ProviderCustomerID != "" {
			out = prev
			return nil
		}
		next := prev
		next.ProviderCustomerID, next.ProviderInvoiceFooter = c.ID, footer
		out, err = t.save(prev, next)
		return err
	})
	return out, err
}

// remainingDays rounds the time until t up to whole days (0 when t is not in the future).
func remainingDays(now, t time.Time) int {
	d := t.Sub(now)
	if d <= 0 {
		return 0
	}
	return int((d + 24*time.Hour - 1) / (24 * time.Hour))
}

func (s *service) stripeChoose(ctx context.Context, cfg Settings, sub Subscription, plan Plan, price PlanPrice) (CheckoutResult, error) {
	p, err := s.provider(ctx, cfg, sub.Rail)
	if err != nil {
		return CheckoutResult{}, err
	}
	if !p.Capabilities().Recurring {
		return CheckoutResult{}, apperr.Unprocessable("recurring_not_supported", "the billing provider cannot run subscriptions")
	}
	hasProviderSub := sub.ProviderSubscriptionID != "" && sub.Status != StatusCancelled
	if hasProviderSub && plan.Code == sub.PlanCode {
		if sub.CancelAtPeriodEnd {
			return s.resume(ctx, sub.TenantID)
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
	}
	if price.AmountMinor == 0 {
		if hasProviderSub {
			return s.cancel(ctx, sub.TenantID)
		}
		return s.switchFree(ctx, cfg, sub, plan, "plan_change")
	}
	// a Bangladeshi workspace on the card rail: new card purchases and plan changes only while the contingency is
	// offered (switch on, counsel gate passed); its running card subscription is not touched
	if sub.Contingency != "" {
		prof, err := s.profile(ctx, sub.TenantID)
		if err != nil {
			return CheckoutResult{}, err
		}
		if st := s.cardState(ctx, cfg, sub.TenantID, prof.Pack); !st.Offered {
			reason := cardReasonOff
			if st.Switch && st.Gate.Blocked {
				reason = cardReasonCounsel
			}
			return CheckoutResult{}, errCardOff(reason)
		}
	}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, sub.Rail, sub.Currency, sub.Contingency != "")
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := strictCheckout(&dec, price.AmountMinor, sub.Currency); err != nil {
		return CheckoutResult{}, err
	}
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p, nil); err != nil {
		return CheckoutResult{}, err
	}
	var taxRates []string
	if id, err := s.providerTaxRate(ctx, p, sub.TenantID, dec); err != nil {
		return CheckoutResult{}, err
	} else if id != "" {
		taxRates = []string{id}
	}
	trial := 0
	switch {
	case hasProviderSub:
		trial = remainingDays(s.now(), sub.CurrentPeriodEnd) // the new plan bills from the end of the paid period
	case sub.Status == StatusTrialing && sub.TrialEnd != nil:
		trial = remainingDays(s.now(), *sub.TrialEnd) // keep the rest of the Owletly trial
	}
	meta := map[string]string{"owletly_plan": plan.Code}
	if hasProviderSub {
		meta["owletly_replaces"] = sub.ProviderSubscriptionID
	}
	if sub.Contingency != "" {
		meta[metaContingency], meta[metaCountry] = sub.Contingency, countrypack.CodeBD
	}
	url, err := s.openSubscriptionCheckout(ctx, cfg, sub, p, payment.Price{Code: plan.Code, Name: plan.Name,
		Amount: price.amount(sub.Currency), Interval: price.Interval, IntervalCount: 1}, plan.Code, trial, meta, taxRates)
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: url}, false)
}

// openSubscriptionCheckout returns the URL of a Stripe subscription checkout for price. The open checkout of the same
// selection (key) and amount is REUSED while the provider still shows it open, so a second click or a second tab never
// creates a second paid subscription (BUG-0571); otherwise a new one is created with a new reference (the latest
// reference is the one billing adopts) and remembered on the subscription.
func (s *service) openSubscriptionCheckout(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider, price payment.Price,
	key string, trial int, meta map[string]string, taxRates []string) (string, error) {
	now := s.now()
	if sub.CheckoutSessionID != "" && sub.CheckoutURL != "" && sub.CheckoutPlanCode == key && sub.CheckoutAmountMinor == price.Amount.Minor &&
		sub.CheckoutExpiresAt != nil && sub.CheckoutExpiresAt.After(now.Add(time.Minute)) {
		if a, err := p.Retrieve(ctx, sub.CheckoutSessionID); err == nil && a.SubscriptionID == "" &&
			(a.Status == payment.StatusRequiresAction || a.Status == payment.StatusCreated) {
			return sub.CheckoutURL, nil
		}
	}
	ref := "chk_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CheckoutRef, next.CheckoutPlanCode = ref, key
		next.CheckoutSessionID, next.CheckoutURL, next.CheckoutExpiresAt, next.CheckoutAmountMinor = "", "", nil, 0
		_, err = t.save(prev, next)
		return err
	})
	if err != nil {
		return "", err
	}
	idem, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeSubscription, ref, 1, "")
	if err != nil {
		return "", err
	}
	ret := s.returnURL(cfg, sub.TenantID, targetSubscription, sub.ID, ref)
	a, err := p.CreateSubscriptionCheckout(ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: idem, TenantID: sub.TenantID,
		Owner: payment.OwnerBilling, Reference: ref, CustomerID: sub.ProviderCustomerID, Price: price,
		TrialDays: trial, SuccessURL: ret + "?session_id={CHECKOUT_SESSION_ID}", CancelURL: ret + "?cancelled=1", Metadata: meta,
		TaxRateIDs: taxRates, BillingAddressRequired: sub.Contingency != "" || meta[metaContingency] != ""})
	if err != nil {
		return "", err
	}
	if a.NextAction.URL != "" && a.ExpiresAt != nil && validCheckoutURL(a.NextAction.URL) {
		err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
			prev, err := t.sub()
			if err != nil || prev.CheckoutRef != ref {
				return err // a newer checkout was opened meanwhile
			}
			next := prev
			next.CheckoutSessionID, next.CheckoutURL, next.CheckoutExpiresAt, next.CheckoutAmountMinor = a.ID, a.NextAction.URL, a.ExpiresAt, price.Amount.Minor
			_, err = t.save(prev, next)
			return err
		})
		if err != nil {
			s.d.Log.Warn("billing: remember the open checkout", "tenant_id", sub.TenantID, "err", err)
		}
	}
	return a.NextAction.URL, nil
}

// keyVersion is a subscription row version as an idempotency-key attempt (1..9999): it wraps rather than failing a
// long-lived row, since a provider keeps a key's stored response for a day only.
func keyVersion(v int) int { return (max(v, 1)-1)%9999 + 1 }

// validCheckoutURL fits the subscriptions.checkout_url constraint.
func validCheckoutURL(u string) bool {
	return len(u) <= 2000 && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) && !strings.ContainsAny(u, " \t\n")
}

// --- cancel / resume / portal ----------------------------------------------------------------------------------------

// cancel schedules the end of the paid plan (or of the trial) at the period end; the workspace then moves to
// the free plan. Idempotent.
func (s *service) cancel(ctx context.Context, tenantID uuid.UUID) (CheckoutResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return CheckoutResult{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	if sub.Status == StatusCancelled || (sub.AmountMinor == 0 && sub.Status != StatusTrialing && !sub.modular()) || sub.PlanCode == cfg.FreePlan {
		return CheckoutResult{}, apperr.Conflict("nothing_to_cancel", "the workspace has no paid plan to cancel")
	}
	if sub.CancelAtPeriodEnd {
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, true)
	}
	if sub.providerManaged() && sub.ProviderSubscriptionID != "" {
		p, err := s.provider(ctx, cfg, sub.Rail)
		if err != nil {
			return CheckoutResult{}, err
		}
		// the key names this cancellation at this row version (BUG-0440): a retry reuses it, while a cancel after a
		// resume gets a new one (Stripe replays a key's stored response for 24 h without applying it again)
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeSubscription, sub.ProviderSubscriptionID, keyVersion(sub.Version), "cancel")
		if err != nil {
			return CheckoutResult{}, err
		}
		ps, err := p.CancelSubscription(ctx, payment.CancelSubscriptionRequest{ID: sub.ProviderSubscriptionID, AtPeriodEnd: true, IdempotencyKey: key})
		if err != nil {
			return CheckoutResult{}, err
		}
		if _, err := s.mirror(ctx, cfg, tenantID, ps, "cancel_scheduled"); err != nil {
			return CheckoutResult{}, err
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, true)
	}
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CancelAtPeriodEnd, next.PendingPlanCode = true, ""
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "cancel_scheduled")); err != nil {
			return err
		}
		return t.audit("billing.subscription.cancel_scheduled", "billing.subscription", saved.ID.String(), nil,
			map[string]any{"cancel_at_period_end": true, "period_end": saved.CurrentPeriodEnd})
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextNone}, true)
}

// resume undoes a scheduled cancellation. A provider-managed subscription is resumed at the provider
// (payment.SubscriptionResumer clears cancel_at_period_end, BUG-0440) and the result mirrored at once; only a provider
// without it sends the owner to its customer portal, whose verified webhook then mirrors the change.
func (s *service) resume(ctx context.Context, tenantID uuid.UUID) (CheckoutResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return CheckoutResult{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	if !sub.CancelAtPeriodEnd {
		if sub.Status == StatusCancelled {
			return CheckoutResult{}, apperr.Conflict("subscription_ended", "the plan has ended; choose a plan to subscribe again")
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
	}
	if sub.providerManaged() && sub.ProviderSubscriptionID != "" {
		p, err := s.provider(ctx, cfg, sub.Rail)
		if err != nil {
			return CheckoutResult{}, err
		}
		res, ok := payment.AsSubscriptionResumer(p)
		if !ok {
			url, err := s.portalURL(ctx, cfg, sub)
			if err != nil {
				return CheckoutResult{}, err
			}
			return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: url}, false)
		}
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeSubscription, sub.ProviderSubscriptionID, keyVersion(sub.Version), "resume")
		if err != nil {
			return CheckoutResult{}, err
		}
		ps, err := res.ResumeSubscription(ctx, payment.ResumeSubscriptionRequest{ID: sub.ProviderSubscriptionID, IdempotencyKey: key})
		if err != nil {
			return CheckoutResult{}, err
		}
		if _, err := s.mirror(ctx, cfg, tenantID, ps, "resumed"); err != nil {
			return CheckoutResult{}, err
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
	}
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CancelAtPeriodEnd = false
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "resumed")); err != nil {
			return err
		}
		return t.audit("billing.subscription.resumed", "billing.subscription", saved.ID.String(), nil,
			map[string]any{"cancel_at_period_end": false})
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
}

// portalURL opens the provider's customer portal (card updates, invoices, cancellation).
func (s *service) portalURL(ctx context.Context, cfg Settings, sub Subscription) (string, error) {
	p, err := s.provider(ctx, cfg, sub.Rail)
	if err != nil {
		return "", err
	}
	if !sub.providerManaged() || !p.Capabilities().Recurring {
		return "", apperr.Unprocessable("portal_not_available", "the customer portal exists only for card subscriptions")
	}
	if sub.ProviderCustomerID == "" {
		return "", apperr.Unprocessable("portal_not_available", "subscribe to a plan first")
	}
	ps, err := p.CustomerPortal(ctx, payment.PortalRequest{CustomerID: sub.ProviderCustomerID, ReturnURL: cfg.ConsoleBillingURL})
	if err != nil {
		return "", err
	}
	return ps.URL, nil
}

func (s *service) portal(ctx context.Context, tenantID uuid.UUID) (NextAction, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return NextAction{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return NextAction{}, err
	}
	url, err := s.portalURL(ctx, cfg, sub)
	if err != nil {
		return NextAction{}, err
	}
	return NextAction{Type: NextRedirect, URL: url}, nil
}
