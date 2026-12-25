package billing

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// port implements contracts.Billing for ops, the console backend and other modules. It only reads: a workspace
// without a subscription row reports status none (it starts its trial on first use of /v1/billing or when
// identity.tenant.created is consumed) and the trial plan's entitlements, so a workspace that predates billing
// keeps every module it has.
type port struct{ s *service }

var (
	_ contracts.Billing          = port{}
	_ contracts.SuspendedPayLink = port{}
	_ contracts.BillingInvoices  = port{}
	_ contracts.ProductTiers     = port{}
)

// Subscription implements contracts.Billing.
func (p port) Subscription(ctx context.Context, tenantID uuid.UUID) (contracts.SubscriptionSummary, error) {
	cfg, err := p.s.settings(ctx)
	if err != nil {
		return contracts.SubscriptionSummary{}, err
	}
	sub, err := p.s.read(ctx, tenantID)
	if apperr.IsNotFound(err) {
		return contracts.SubscriptionSummary{Plan: cfg.TrialPlan, Status: contracts.SubscriptionNone}, nil
	}
	if err != nil {
		return contracts.SubscriptionSummary{}, err
	}
	return p.s.summary(cfg, sub), nil
}

// Entitlements implements contracts.Billing.
func (p port) Entitlements(ctx context.Context, tenantID uuid.UUID) (contracts.Entitlements, error) {
	cfg, err := p.s.settings(ctx)
	if err != nil {
		return contracts.Entitlements{}, err
	}
	sub, err := p.s.read(ctx, tenantID)
	if apperr.IsNotFound(err) {
		plan, _ := cfg.plan(cfg.TrialPlan)
		return entitlementsFor(plan, contracts.SubscriptionNone), nil
	}
	if err != nil {
		return contracts.Entitlements{}, err
	}
	return p.s.entitlementsOf(ctx, cfg, sub)
}

// ProductTiers implements contracts.ProductTiers (productTiers).
func (p port) ProductTiers(ctx context.Context, tenantID uuid.UUID) (map[string]string, error) {
	return p.s.productTiers(ctx, tenantID)
}

// Revenue implements contracts.Billing (platform-wide; callers authorise platform administrators).
func (p port) Revenue(ctx context.Context, q contracts.RevenueQuery) (contracts.RevenueReport, error) {
	return p.s.revenue(ctx, q)
}

// TaxSummary implements contracts.Billing (platform-wide; callers authorise platform administrators).
func (p port) TaxSummary(ctx context.Context, q contracts.TaxSummaryQuery) (contracts.TaxSummary, error) {
	return p.s.taxSummary(ctx, q)
}

// signInPayLinkTTL: the pay link a suspended workspace's owner gets at sign-in works at least this long.
const signInPayLinkTTL = 7 * 24 * time.Hour

// SuspendedPayment implements contracts.SuspendedPayLink (BUG-0438): while billing holds the workspace suspended for
// non-payment, the link of the suspension notice (sweep.go) — Owletly's pay link of the oldest unpaid renewal invoice
// (Owletly-collected; a fresh one to the same invoice when the notice's would end within signInPayLinkTTL), else the
// provider's page for a card payment waiting for 3-D Secure, else a fresh customer portal session (a card renewal
// failed). An operator suspension, or none, answers ok=false: paying would not lift it.
func (p port) SuspendedPayment(ctx context.Context, tenantID uuid.UUID) (contracts.SuspendedPayment, bool, error) {
	none := contracts.SuspendedPayment{}
	sub, err := p.s.read(ctx, tenantID)
	if apperr.IsNotFound(err) {
		return none, false, nil
	}
	if err != nil {
		return none, false, err
	}
	if sub.Status != StatusSuspended || !sub.SuspendedByBilling {
		return none, false, nil
	}
	cfg, err := p.s.settings(ctx)
	if err != nil {
		return none, false, err
	}
	kind := KindRenewal
	if !sub.owletlyCollected() {
		kind = KindProvider
	}
	var open []Invoice
	if err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		open, err = p.s.st.openInvoices(ctx, tx, tenantID, kind)
		return err
	}); err != nil {
		return none, false, err
	}
	of := func(inv Invoice, url, via string) (contracts.SuspendedPayment, bool, error) {
		due := inv.Due()
		return contracts.SuspendedPayment{URL: url, Via: via, InvoiceNumber: inv.Number, Amount: &due}, true, nil
	}
	if sub.owletlyCollected() {
		if len(open) > 0 {
			inv := open[0]
			url := p.s.payURL(cfg, inv)
			// the notice's link ends payLinkTTL after the due date, then only answers 404: an owner who signs in after
			// a long suspension gets a fresh link to the same invoice instead, so the link always works for a while
			if now := p.s.now(); url != "" && now.Add(signInPayLinkTTL).After(inv.DueAt.Add(payLinkTTL)) {
				url = p.s.payURLUntil(cfg, inv, now.Add(signInPayLinkTTL))
			}
			if url != "" {
				return of(inv, url, contracts.PayViaPayLink)
			}
		}
		return none, false, nil
	}
	for _, inv := range open {
		if inv.needsAction() {
			return of(inv, inv.ActionURL, contracts.PayViaConfirmCard)
		}
	}
	url, err := p.s.portalURL(ctx, cfg, sub)
	if err != nil {
		if apperr.HasCode(err, "portal_not_available") { // no card subscription to manage: nothing to offer
			return none, false, nil
		}
		return none, false, err
	}
	out := contracts.SuspendedPayment{URL: url, Via: contracts.PayViaCardPortal}
	if len(open) > 0 {
		due := open[0].Due()
		out.InvoiceNumber, out.Amount = open[0].Number, &due
	}
	return out, true, nil
}

// RecentInvoices implements contracts.BillingInvoices for the control plane's tenant billing view (BUG-0453): the
// tenant's latest invoices, newest first (limit clamped to 1..50); more reports that older ones exist.
func (p port) RecentInvoices(ctx context.Context, tenantID uuid.UUID, limit int) ([]contracts.InvoiceSummary, bool, error) {
	limit = min(max(limit, 1), 50)
	var rows []Invoice
	if err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		rows, err = p.s.st.listInvoices(ctx, tx, tenantID, false, time.Time{}, uuid.Nil, limit+1)
		return err
	}); err != nil {
		return nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	out := make([]contracts.InvoiceSummary, 0, len(rows))
	for _, inv := range rows {
		out = append(out, contracts.InvoiceSummary{ID: inv.ID, Number: inv.Number, Kind: inv.Kind, Plan: inv.PlanCode, Rail: inv.Rail,
			Status: inv.Status, Currency: inv.Currency, AmountMinor: inv.AmountMinor, AmountDueMinor: inv.Due().Minor,
			Account: accountOf(inv), PeriodStart: inv.PeriodStart, PeriodEnd: inv.PeriodEnd,
			DueAt: inv.DueAt, PaidAt: inv.PaidAt, PaymentRef: inv.PaymentRef, VoidedAt: inv.VoidedAt, Reason: inv.VoidReason,
			IssuedAt: inv.IssuedAt, UpdatedAt: inv.UpdatedAt})
	}
	return out, more, nil
}

// Stats is the optional platform-wide statistics extension ops uses for its overview (counts and MRR per currency).
func (p port) Stats(ctx context.Context) (map[string]int, map[string]int64, error) {
	return p.s.stats(ctx)
}

// CardContingencyGate is the optional extension ops uses before an operator switches the Bangladesh card contingency
// on (flag billing.bd_card_contingency): live reports that billing takes real money now (live integrations, settings
// mode live and flag billing.live_mode), counselCleared the global setting bd_card_contingency_counsel_cleared, and
// warning the counsel warning to show and log. In live mode without clearance the switch must be refused.
func (p port) CardContingencyGate(ctx context.Context) (live, counselCleared bool, warning string, err error) {
	cfg, err := p.s.settings(ctx)
	if err != nil {
		return false, false, CounselWarning, err
	}
	g := p.s.cardGate(ctx, cfg)
	return g.Live, g.CounselCleared, CounselWarning, nil
}

// CardContingencyDetail is billing's side of ops' Bangladesh contingency panel (JSON-able; platform-wide, callers
// authorise platform administrators): currency, issuer and holder of the card rail, the counsel gate, the readiness of
// the team's platform accounts and the workspaces on the card rail.
func (p port) CardContingencyDetail(ctx context.Context) (map[string]any, error) {
	return p.s.contingencyDetail(ctx)
}
