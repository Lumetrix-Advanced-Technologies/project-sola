package billing

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// port implements contracts.Billing for ops, the console backend and other modules. It only reads: a workspace
// without a subscription row reports status none (it starts its trial on first use of /v1/billing or when
// identity.tenant.created is consumed) and the trial plan's entitlements, so a workspace that predates billing
// keeps every module it has.
type port struct{ s *service }

var _ contracts.Billing = port{}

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

// Revenue implements contracts.Billing (platform-wide; callers authorise platform administrators).
func (p port) Revenue(ctx context.Context, q contracts.RevenueQuery) (contracts.RevenueReport, error) {
	return p.s.revenue(ctx, q)
}

// TaxSummary implements contracts.Billing (platform-wide; callers authorise platform administrators).
func (p port) TaxSummary(ctx context.Context, q contracts.TaxSummaryQuery) (contracts.TaxSummary, error) {
	return p.s.taxSummary(ctx, q)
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
