package billing

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/contracts"
	"github.com/patihash/sola/core/internal/platform/apperr"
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
	return p.s.entitlements(cfg, sub), nil
}
