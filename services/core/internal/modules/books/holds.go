package books

// Advance holds (BUG-1009). A late, duplicate or mismatching advance payment (shield.advance_fee.paid with
// unallocated) is money shield holds to refund to the shopper (DCOG ৩.৫.১), not a payment of the order: its books
// payment stays a customer advance (2310), flagged held_for_refund, which never settles the order's invoice (at
// capture, at invoicing, after a refund) and which the advance policy never forfeits. When the merchant reinstates
// the order, shield.advance_fee.allocated releases it and it settles the open invoice like any advance. Its refund is
// posted as usual (payments.payment.refunded, or shield.advance_fee.refunded on the deprecated wallet rail).
//
// The hold and the money arrive on different events in any order (on rail payments the money is
// payments.payment.captured), so the hold is remembered in books.payment_holds under what links it to the payment,
// and both sides run under the order's lock: whichever comes second applies it. A released hold is final.

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/events"
)

// holdRefAttempt is the hold of an advance collected through payments (its capture is "attempt:<id>:captured…").
func holdRefAttempt(attemptID uuid.UUID) string { return "attempt:" + attemptID.String() }

// holdRef is the hold of the advance a shield.advance_fee.* event names: its payments attempt (rail payments), else
// the advance itself (deprecated wallet rail: the books payment keyed refAdvance).
func (p advancePaid) holdRef() string {
	if p.PaymentAttemptID != nil && *p.PaymentAttemptID != uuid.Nil {
		return holdRefAttempt(*p.PaymentAttemptID)
	}
	return refAdvance(p.AdvanceFeeID)
}

// paymentOfHold is the books payment a hold applies to, locked (false while the money is not booked yet).
func paymentOfHold(ctx context.Context, tx pgx.Tx, ref string) (Payment, bool, error) {
	if id, ok := strings.CutPrefix(ref, "attempt:"); ok {
		aid, err := uuid.Parse(id)
		if err != nil {
			return Payment{}, false, nil
		}
		return capturedPayment(ctx, tx, aid)
	}
	return paymentWhere(ctx, tx, true, `p.source_module = 'shield' AND p.source_ref = $1`, ref)
}

// isHeld reports whether shield holds the advance of ref (a hold seen and not released).
func isHeld(ctx context.Context, tx pgx.Tx, ref string) (bool, error) {
	var held bool
	err := tx.QueryRow(ctx, `SELECT held FROM books.payment_holds WHERE ref = $1`, ref).Scan(&held)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return held, err
}

// setHold records a hold (held) or its release (!held, final: a release seen first wins); it reports a change.
func (s *service) setHold(ctx context.Context, tx pgx.Tx, tid uuid.UUID, ref string, orderID *uuid.UUID, held bool) (bool, error) {
	q := `INSERT INTO books.payment_holds (tenant_id, ref, order_id, held, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$5)
		ON CONFLICT (tenant_id, ref) DO NOTHING`
	if !held {
		q = `INSERT INTO books.payment_holds (tenant_id, ref, order_id, held, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$5)
		ON CONFLICT (tenant_id, ref) DO UPDATE SET held = false, updated_at = EXCLUDED.updated_at WHERE books.payment_holds.held`
	}
	tag, err := tx.Exec(ctx, q, tid, ref, orderID, held, s.now())
	if err != nil {
		return false, mapPgErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

// holdTx holds the advance of ref: a payment already booked is flagged and un-applied from the documents it settled
// (dated date); one booked later is flagged when it is (paymentCaptured, onAdvancePaid).
func (s *service) holdTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, ref string, orderID *uuid.UUID, date Date) error {
	if orderID != nil {
		if err := lockOrder(ctx, tx, *orderID); err != nil {
			return err
		}
	}
	changed, err := s.setHold(ctx, tx, tid, ref, orderID, true)
	if err != nil || !changed {
		return err
	}
	p, ok, err := paymentOfHold(ctx, tx, ref)
	if err != nil || !ok || p.HeldForRefund || p.Direction != DirInbound {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE books.payments SET held_for_refund = true, updated_at = $2 WHERE id = $1`, p.ID, s.now()); err != nil {
		return mapPgErr(err)
	}
	allocs, err := allocationsOf(ctx, tx, p.ID, true)
	if err != nil {
		return err
	}
	for _, a := range allocs {
		if err := s.unallocateTx(ctx, tx, tid, a.ID, "advance held to refund", date); err != nil {
			return err
		}
	}
	return s.audit(ctx, tx, "books.payment.held_for_refund", "books.payment", p.ID.String(), nil,
		map[string]any{"number": p.Number, "hold": ref, "unapplied_minor": p.AmountAllocatedMinor})
}

// releaseTx releases the hold of ref (shield reinstated the advance): the payment settles the order's open invoice.
func (s *service) releaseTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, ref string, orderID *uuid.UUID) error {
	if orderID != nil {
		if err := lockOrder(ctx, tx, *orderID); err != nil {
			return err
		}
	}
	if _, err := s.setHold(ctx, tx, tid, ref, orderID, false); err != nil {
		return err
	}
	p, ok, err := paymentOfHold(ctx, tx, ref)
	if err != nil || !ok || !p.HeldForRefund {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE books.payments SET held_for_refund = false, updated_at = $2 WHERE id = $1`, p.ID, s.now()); err != nil {
		return mapPgErr(err)
	}
	if err := s.audit(ctx, tx, "books.payment.hold_released", "books.payment", p.ID.String(), nil,
		map[string]any{"number": p.Number, "hold": ref}); err != nil {
		return err
	}
	return s.reapply(ctx, tx, tid, p.ID)
}

// onAdvanceAllocated releases a held advance shield reinstated (shield.advance_fee.allocated).
func (s *service) onAdvanceAllocated(ctx context.Context, e events.Event) error {
	var p advancePaid
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.OrderID == nil || (p.AdvanceFeeID == uuid.Nil && p.PaymentAttemptID == nil) {
		return events.Permanent(errors.New("books: " + e.Type + " without order_id or advance"))
	}
	ref := p.holdRef()
	return s.handle(ctx, e, "release:"+ref, func(ctx context.Context, tx pgx.Tx) error {
		return s.releaseTx(ctx, tx, e.TenantID, ref, p.OrderID)
	})
}
