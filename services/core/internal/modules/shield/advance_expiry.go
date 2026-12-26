package shield

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// --- expiry ----------------------------------------------------------------------------------

// runAdvanceExpire applies advance_fee_expired_action when the TTL elapsed unpaid (job shield.advance_expire).
func (s *service) runAdvanceExpire(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad expire job payload: %v", err))
	}
	_, err := s.expireAdvance(ctx, *j.TenantID, p.OrderID, s.now(), j.IsLastAttempt())
	return err
}

// expireAdvance applies advance_fee_expired_action to an order's unpaid advance whose deadline has passed at `at`
// (now for the job; the dev/test as_of of the ops action shield.expire_advances). last = no retry follows (an
// unreachable provider no longer delays the expiry). It reports whether the advance expired.
func (s *service) expireAdvance(ctx context.Context, tenantID, orderID uuid.UUID, at time.Time, last bool) (bool, error) {
	p := advanceJob{OrderID: orderID}
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return false, err
	}
	var adv AdvancePayment
	var v Verification
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if v, err = s.st.verification(ctx, tx, p.OrderID, false); err != nil {
			return err
		}
		adv, err = s.st.latestAdvance(ctx, tx, p.OrderID)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if v.State != StAdvancePending && v.State != StAwaitingPayment {
		return false, nil
	}
	if v.AdvanceDueAt != nil && at.Before(*v.AdvanceDueAt) {
		return false, nil // a newer attempt extended the deadline (its own job handles it)
	}
	// last look at the payments attempts: a capture wins; open attempts are cancelled
	if adv.Status == PayInitiated && adv.Rail != RailWallet {
		if paid, err := s.expirePaymentsAttempts(ctx, tenantID, adv, last); err != nil || paid {
			return false, err
		}
	}
	// DEPRECATED wallet kind: last pull-to-verify — the customer may have paid without the callback reaching us,
	// on the current wallet or on one they switched away from (shield.wallet_payments)
	if adv.Status == PayInitiated && adv.Rail == RailWallet {
		pulls := []walletPaymentRef{}
		if adv.ProviderPaymentID != nil {
			pulls = append(pulls, walletPaymentRef{Provider: adv.Provider, PaymentID: *adv.ProviderPaymentID})
		}
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			more, err := s.st.walletPaymentsOf(ctx, tx, adv)
			pulls = append(pulls, more...)
			return err
		}); err != nil {
			return false, err
		}
		for _, wp := range pulls {
			if out, err := s.confirmWalletPayment(ctx, tenantID, wp.Provider, wp.PaymentID, false); err == nil && (out.Status == "paid" || out.Status == "unallocated") {
				return false, nil
			} else if err != nil && !last && errors.Is(err, ikit.ErrUnavailable) {
				return false, err // wallet down: retry before expiring
			}
		}
	}
	expired := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		lv, err := s.st.verification(ctx, tx, p.OrderID, true)
		if err != nil {
			return err
		}
		if lv.State != StAdvancePending && lv.State != StAwaitingPayment {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET status='expired', updated_at=$2 WHERE order_id=$1 AND status='initiated'`,
			p.OrderID, s.now()); err != nil {
			return err
		}
		if adv.Rail != RailWallet && adv.Status == PayInitiated && adv.PaymentAttemptID != nil {
			// a payments attempt the last look could not close (outage): closed by a job so nothing is taken later
			if err := s.enqueueCloseAttempts(ctx, tx, tenantID, adv.ID, adv.OrderID); err != nil {
				return err
			}
		}
		inc(s.met.advance, "expired")
		lv.State = StExpired
		expired = true
		action := cfg.AdvanceFeeExpiredAction
		if err := s.publish(ctx, tx, tenantID, EvAdvanceExpired, p.OrderID.String(), advanceExpiredEvent{AdvanceFeeID: adv.ID,
			OrderID: p.OrderID, Action: action}); err != nil {
			return err
		}
		if action == ActionCancel {
			return s.reject(ctx, tx, tenantID, &lv, "shield: advance fee not paid in time (advance_fee_expired_action = cancel)")
		}
		return s.manualReview(ctx, tx, tenantID, &lv, fmt.Sprintf("advance fee of %s not paid within %d h: approve, request again or cancel",
			taka(adv.AmountMinor, adv.Currency), cfg.AdvanceFeeTTLHours))
	})
	return expired && err == nil, err
}

// expireAdvancesNow is the ops action shield.expire_advances: it applies advance_fee_expired_action to the
// workspace's unpaid advances whose deadline has passed at `at` — now, or the dev/test as_of (refused in
// production) — like the job shield.advance_expire does at each deadline. orderID (optional) restricts it to one
// order. A capture found by the last look wins, as in the job.
func (s *service) expireAdvancesNow(ctx context.Context, tenantID, orderID uuid.UUID, asOf *time.Time) (map[string]any, error) {
	at := s.now()
	if asOf != nil {
		if !s.d.Config.Disposable() { // dev, test, or a disposable copy of the production stack (never the alpha, never live)
			return nil, apperr.BadRequest("as_of_not_allowed", "as_of is for development and tests only")
		}
		at = asOf.UTC()
	}
	var due []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT order_id FROM shield.verifications
			WHERE state IN ('advance_pending','awaiting_payment') AND advance_due_at IS NOT NULL AND advance_due_at <= $1
			  AND ($2::uuid IS NULL OR order_id = $2)
			ORDER BY advance_due_at LIMIT 200`, at, nullUUID(orderID))
		if err != nil {
			return err
		}
		due, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return nil, err
	}
	expired := []uuid.UUID{}
	for _, id := range due {
		ok, err := s.expireAdvance(ctx, tenantID, id, at, false)
		if err != nil {
			return nil, err
		}
		if ok {
			expired = append(expired, id)
		}
	}
	return map[string]any{"as_of": at, "due": len(due), "expired": len(expired), "order_ids": expired}, nil
}

func nullUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// --- dispatch SLA ----------------------------------------------------------------------------

// runDispatchSLA alerts when an advance-paid order is still not dispatched (job shield.dispatch_sla).
func (s *service) runDispatchSLA(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad sla job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	o, err := s.orderOf(ctx, tenantID, p.OrderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if o.Status != contracts.StatusReadyForDispatch {
		return nil // dispatched (or cancelled) in time
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		paid, err := s.st.paidAdvance(ctx, tx, p.OrderID)
		if err != nil || paid == nil || paid.PaidAt == nil || paid.NetPaid() == 0 {
			return err // nothing (left) to protect: no advance, or it was refunded
		}
		inc(s.met.advance, "sla_breached")
		s.d.Log.Warn("shield: advance-paid order not dispatched within the SLA", "order", p.OrderID, "sla_hours", cfg.DispatchSLAHours)
		return s.publish(ctx, tx, tenantID, EvDispatchSLABreached, p.OrderID.String(), slaBreachedEvent{OrderID: p.OrderID,
			PaidAt: *paid.PaidAt, SLAHours: cfg.DispatchSLAHours})
	})
}
