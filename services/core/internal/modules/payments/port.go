package payments

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// paymentsPort implements contracts.Payments for checkout, sales and shield (in-process callers).
type paymentsPort struct{ s *service }

var _ contracts.Payments = paymentsPort{}

func callerOf(ctx context.Context) string {
	if a := audit.ActorFrom(ctx); a.Type != "" {
		return a.String()
	}
	return "module"
}

// ListProviders implements contracts.Payments.
func (p paymentsPort) ListProviders(ctx context.Context, tenantID uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	return p.s.ListProviders(ctx, tenantID)
}

// CreatePayment implements contracts.Payments.
func (p paymentsPort) CreatePayment(ctx context.Context, tenantID uuid.UUID, in contracts.PaymentRequest) (contracts.PaymentAttempt, error) {
	a, err := p.s.CreatePayment(ctx, tenantID, in, callerOf(ctx))
	if err != nil {
		return contracts.PaymentAttempt{}, err
	}
	return a.toContract(), nil
}

// GetAttempt implements contracts.Payments.
func (p paymentsPort) GetAttempt(ctx context.Context, tenantID, attemptID uuid.UUID) (contracts.PaymentAttempt, error) {
	a, err := p.s.GetAttempt(ctx, tenantID, attemptID)
	if err != nil {
		return contracts.PaymentAttempt{}, err
	}
	return a.toContract(), nil
}

// Refund implements contracts.Payments.
func (p paymentsPort) Refund(ctx context.Context, tenantID, attemptID uuid.UUID, amount money.Amount, reason string) (contracts.PaymentRefund, error) {
	r, err := p.s.Refund(ctx, tenantID, attemptID, amount, reason, callerOf(ctx))
	if err != nil {
		return contracts.PaymentRefund{}, err
	}
	return r.toContract(), nil
}

// GetRefund implements contracts.Payments (shield follows a refund answered as pending; BUG-0503).
func (p paymentsPort) GetRefund(ctx context.Context, tenantID, refundID uuid.UUID) (contracts.PaymentRefund, error) {
	r, err := p.s.refundByID(ctx, tenantID, refundID)
	if err != nil {
		return contracts.PaymentRefund{}, err
	}
	return r.toContract(), nil
}

// AttemptsFor implements contracts.Payments.
func (p paymentsPort) AttemptsFor(ctx context.Context, tenantID uuid.UUID, refType string, refID uuid.UUID) ([]contracts.PaymentAttempt, error) {
	list, err := p.s.AttemptsFor(ctx, tenantID, refType, refID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.PaymentAttempt, len(list))
	for i, a := range list {
		out[i] = a.toContract()
	}
	return out, nil
}

// CancelAttempt implements contracts.Payments.
func (p paymentsPort) CancelAttempt(ctx context.Context, tenantID, attemptID uuid.UUID, reason string) (contracts.PaymentAttempt, error) {
	a, err := p.s.CancelAttempt(ctx, tenantID, attemptID, reason)
	if err != nil {
		if a.ID != uuid.Nil {
			return a.toContract(), err
		}
		return contracts.PaymentAttempt{}, err
	}
	return a.toContract(), nil
}

var _ contracts.PaymentProviderOverrides = paymentsPort{}

// ProviderOverride implements contracts.PaymentProviderOverrides (the ops tenant page, BUG-0481).
func (p paymentsPort) ProviderOverride(ctx context.Context, tenantID uuid.UUID) (contracts.PaymentProviderOverride, error) {
	return p.s.ProviderOverride(ctx, tenantID)
}
