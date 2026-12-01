package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/contracts"
	"github.com/patihash/sola/core/internal/integrations/payment"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/money"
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
	ProviderMode       string                 `json:"provider_mode"` // simulator | test | live (TEST badge)
}

// NextInvoice is what the next renewal will charge (sola_managed) or what the provider will (provider_managed).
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
}

// CheckoutResult answers checkout / change-plan / cancel / resume.
type CheckoutResult struct {
	Subscription SubscriptionView `json:"subscription"`
	Invoice      *Invoice         `json:"invoice,omitempty"`
	NextAction   NextAction       `json:"next_action"`
	// Scheduled: the change takes effect with the next billing cycle (sola_managed proration policy).
	Scheduled bool `json:"scheduled"`
}

// summary maps a subscription onto the contract view.
func (s *service) summary(cfg Settings, sub Subscription) contracts.SubscriptionSummary {
	sum := contracts.SubscriptionSummary{Plan: sub.PlanCode, Status: sub.Status, Rail: sub.Rail, Collection: sub.Collection,
		Currency: sub.Currency, Amount: sub.Amount(), Interval: sub.Interval, TrialEnd: sub.TrialEnd,
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd, PastDueSince: sub.PastDueSince, LegalIssuer: cfg.issuer(sub.Rail).Name}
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
	err = s.d.DB.InTenantReadTx(ctx, sub.TenantID, func(tx pgx.Tx) error {
		var err error
		if open, err = s.st.openInvoices(ctx, tx, sub.TenantID, ""); err != nil {
			return err
		}
		notes, err = s.st.notifications(ctx, tx, sub.TenantID, false, 5)
		return err
	})
	if err != nil {
		return SubscriptionView{}, err
	}
	v := SubscriptionView{SubscriptionSummary: s.summary(cfg, sub), ID: sub.ID, PendingPlan: sub.PendingPlanCode,
		CurrentPeriodStart: sub.CurrentPeriodStart, Issuer: cfg.issuer(sub.Rail), Entitlements: s.entitlements(cfg, sub),
		Notifications: notes, SuspendAt: suspendAt(sub, cfg), ProviderMode: payment.ModeSimulator}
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
	return v, nil
}

// nextInvoice is the next charge, if any.
func (s *service) nextInvoice(cfg Settings, sub Subscription) *NextInvoice {
	if sub.CancelAtPeriodEnd || sub.Status == StatusCancelled || sub.unpaid() {
		return nil
	}
	code := orStr(sub.PendingPlanCode, sub.PlanCode)
	amount := sub.Amount()
	if p, ok := cfg.plan(code); ok {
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
	out := []PlanView{}
	for _, p := range cfg.Plans {
		pr, ok := p.price(sub.Currency)
		if !ok {
			continue
		}
		out = append(out, PlanView{Code: p.Code, Name: p.Name, NameBN: p.NameBN, Description: p.Description,
			Amount: pr.amount(sub.Currency), Interval: pr.Interval, TrialDays: p.TrialDays, Placeholder: pr.Placeholder || p.Placeholder,
			Current: p.Code == sub.PlanCode, Pending: p.Code == sub.PendingPlanCode, Entitlements: entitlementsFor(p, sub.Status)})
	}
	return out, nil
}

// --- choose a plan (checkout and change-plan) ---------------------------------------------------------------------

// choosePlan is POST subscription/checkout and POST subscription/change-plan.
//
// sola_managed (bKash): a workspace that is trialing, on the free plan or cancelled buys the plan now — a
// "subscribe" invoice and its pay link (the plan starts when it is paid; an unpaid one is voided, no dunning).
// A paying workspace's change applies at the next cycle (proration policy: next cycle): the renewal invoice
// is for the new plan. Choosing the free plan while paying schedules the downgrade.
//
// provider_managed (Stripe): a Stripe Checkout Session in subscription mode (Stripe-hosted, SAQ A). A
// workspace that already has a Stripe subscription gets a checkout for the new plan whose trial runs to the end
// of the paid period, and the old subscription is cancelled when the new one is verified (the payment port has
// no subscription update yet — reported to the payments owner; with it, Stripe would prorate). Choosing the
// free plan cancels at the period end.
func (s *service) choosePlan(ctx context.Context, tenantID uuid.UUID, code string) (CheckoutResult, error) {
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
	price, ok := plan.price(sub.Currency)
	if !ok {
		return CheckoutResult{}, apperr.Unprocessable("plan_not_available", fmt.Sprintf("plan %s is not sold in %s", plan.Code, sub.Currency))
	}
	if sub.unpaid() {
		return CheckoutResult{}, apperr.Conflict("subscription_unpaid", "pay the open invoice before changing the plan")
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
	inv, err := s.subscribeInvoice(ctx, cfg, sub, plan, price)
	if err != nil {
		return CheckoutResult{}, err
	}
	pay, err := s.payInvoice(ctx, tenantID, inv.ID)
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

// schedule sets (or clears, code "") the next-cycle plan of a paying sola_managed subscription, and clears a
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

// switchFree moves a trialing / cancelled sola_managed workspace to a free plan now.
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
	next := prev
	pr, _ := plan.price(prev.Currency)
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
		for _, inv := range open {
			if out.ID == uuid.Nil && inv.PlanCode == plan.Code && inv.AmountMinor == price.AmountMinor && inv.Currency == cur.Currency {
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

// ensureCustomer creates the workspace's customer on the team's Stripe account once.
func (s *service) ensureCustomer(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider) (Subscription, error) {
	if sub.ProviderCustomerID != "" {
		return sub, nil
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
	c, err := p.CreateCustomer(ctx, payment.CustomerRequest{IdempotencyKey: key, TenantID: sub.TenantID,
		Reference: sub.TenantID.String(), Name: prof.Name, Email: email})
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
		next.ProviderCustomerID = c.ID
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
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p); err != nil {
		return CheckoutResult{}, err
	}
	trial := 0
	switch {
	case hasProviderSub:
		trial = remainingDays(s.now(), sub.CurrentPeriodEnd) // the new plan bills from the end of the paid period
	case sub.Status == StatusTrialing && sub.TrialEnd != nil:
		trial = remainingDays(s.now(), *sub.TrialEnd) // keep the rest of the Sola trial
	}
	ref := "chk_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CheckoutRef, next.CheckoutPlanCode = ref, plan.Code
		_, err = t.save(prev, next)
		return err
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	key, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeSubscription, ref, 1, "")
	if err != nil {
		return CheckoutResult{}, err
	}
	ret := s.returnURL(cfg, sub.TenantID, targetSubscription, sub.ID, ref)
	meta := map[string]string{"sola_plan": plan.Code}
	if hasProviderSub {
		meta["sola_replaces"] = sub.ProviderSubscriptionID
	}
	a, err := p.CreateSubscriptionCheckout(ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: key, TenantID: sub.TenantID,
		Owner: payment.OwnerBilling, Reference: ref, CustomerID: sub.ProviderCustomerID,
		Price:     payment.Price{Code: plan.Code, Name: plan.Name, Amount: price.amount(sub.Currency), Interval: price.Interval, IntervalCount: 1},
		TrialDays: trial, SuccessURL: ret + "?session_id={CHECKOUT_SESSION_ID}", CancelURL: ret + "?cancelled=1", Metadata: meta})
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: a.NextAction.URL}, false)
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
	if sub.Status == StatusCancelled || (sub.AmountMinor == 0 && sub.Status != StatusTrialing) || sub.PlanCode == cfg.FreePlan {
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
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeSubscription, sub.ProviderSubscriptionID, 1, "cancel")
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

// resume undoes a scheduled cancellation. A Stripe subscription is resumed in Stripe's customer portal (the
// payment port cannot clear cancel_at_period_end yet); its verified webhook then mirrors the change.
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
		url, err := s.portalURL(ctx, cfg, sub)
		if err != nil {
			return CheckoutResult{}, err
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: url}, false)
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
