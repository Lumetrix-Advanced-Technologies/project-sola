package shield

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- results (events, the return page, pulls) ------------------------------------------------------

// paymentResult is the state of one payments attempt as shield applies it (from an event or GetAttempt).
type paymentResult struct {
	AttemptID   uuid.UUID
	Status      string
	Provider    string
	Amount      money.Amount
	Captured    money.Amount
	Refunded    money.Amount
	FailureCode string
	CapturedAt  *time.Time
	RefundID    string
	LateCapture bool
}

func resultFromAttempt(a contracts.PaymentAttempt) paymentResult {
	return paymentResult{AttemptID: a.ID, Status: a.Status, Provider: a.Provider, Amount: a.Amount, Captured: a.AmountCaptured,
		Refunded: a.AmountRefunded, FailureCode: a.FailureCode, CapturedAt: a.CapturedAt}
}

func resultFromEvent(p contracts.PaymentEvent, at time.Time) paymentResult {
	r := paymentResult{AttemptID: p.AttemptID, Status: p.Status, Provider: p.Provider, Amount: p.Amount, Captured: p.AmountCaptured,
		Refunded: p.AmountRefunded, FailureCode: p.FailureCode, LateCapture: p.LateCapture}
	if p.Refund != nil {
		r.RefundID = p.Refund.ID.String()
	}
	if r.Captured.Minor > 0 && !at.IsZero() {
		t := at.UTC()
		r.CapturedAt = &t
	}
	return r
}

func (r paymentResult) paid() bool {
	return contracts.PaymentStatusPaid(r.Status) || r.Status == contracts.PaymentRefunded || r.Captured.Minor > 0
}

// onPaymentEvent applies payments.payment.* of the advance fees shield collects (purpose advance_fee, or
// order_prepayment for the legacy collect_prepayment mode; ref sales.order). Attempts shield did not create
// (checkout's pay-first orders, billing) are ignored. Idempotent and commutative: the attempt's state decides.
func (s *service) onPaymentEvent(ctx context.Context, e events.Event) error {
	var p contracts.PaymentEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("shield: %s: bad payload: %w", e.Type, err))
	}
	if p.RefType != refTypeOrder || p.AttemptID == uuid.Nil {
		return nil
	}
	if p.Purpose != contracts.PaymentPurposeAdvanceFee && p.Purpose != contracts.PaymentPurposeOrderPrepayment {
		return nil
	}
	_, err := s.applyPaymentResult(sysCtx(ctx), e.TenantID, resultFromEvent(p, e.OccurredAt))
	return err
}

// applyPaymentResult records a verified payments attempt state on its advance (idempotent, commutative).
func (s *service) applyPaymentResult(ctx context.Context, tenantID uuid.UUID, r paymentResult) (walletOutcome, error) {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return walletOutcome{}, err
	}
	rules := s.rulesFor(ctx, tenantID, cfg)
	var out walletOutcome
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advanceByPaymentAttempt(ctx, tx, r.AttemptID)
		if apperr.IsNotFound(err) {
			out.Status = "ignored" // not an attempt shield created
			return nil
		}
		if err != nil {
			return err
		}
		out = walletOutcome{OrderID: adv.OrderID, Status: "ignored"}
		attemptsOf := adv.ID                                                    // the advance the attempt was created for (a duplicate gets its own row below)
		if adv.ReturnURL != nil && allowedReturnURL(*adv.ReturnURL, cfg, adv) { // re-checked: never an open redirect
			out.ReturnURL = *adv.ReturnURL
		} else if adv.LinkURL != nil {
			out.ReturnURL = *adv.LinkURL
		}
		now := s.now()
		holds := adv.PaymentAttemptID != nil && *adv.PaymentAttemptID == r.AttemptID
		switch {
		case contracts.PaymentStatusOpen(r.Status) && !r.paid():
			out.Status = "pending"
			return nil
		case !r.paid(): // failed / expired / cancelled / voided: this attempt closed; the advance stays open
			if holds && adv.Status == PayInitiated {
				code := orDefault(r.FailureCode, "payment_"+r.Status)
				adv.FailureCode = &code
				if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
					return err
				}
				inc(s.met.advance, "payment_failed")
			}
			out.Status = "failed"
			return nil
		}
		if holds && (adv.Status == PayPaid || adv.Status == PayRefunded) {
			out.Status = "paid"
			if adv.Unallocated {
				out.Status = "unallocated"
			}
			return s.applyRefundTx(ctx, tx, tenantID, &adv, r) // duplicate delivery; refunds may have grown
		}
		if adv.Status == PayPaid || adv.Status == PayRefunded {
			// the advance already holds another payment (the shopper paid twice, e.g. after switching provider):
			// this one is a second, unallocated advance — kept and owed back, never dropped
			n, err := s.st.maxAdvanceAttempt(ctx, tx, adv.OrderID)
			if err != nil {
				return err
			}
			aid := r.AttemptID
			dup := AdvancePayment{ID: ids.New(), VerificationID: adv.VerificationID, OrderID: adv.OrderID, Attempt: n + 1, Rail: RailPayments,
				Provider: r.Provider, AmountMinor: adv.AmountMinor, Currency: adv.Currency, Mode: adv.Mode, PaymentAttemptID: &aid,
				LinkURL: adv.LinkURL, Status: PayInitiated, ExpiresAt: now, CreatedAt: now}
			if err := s.st.insertAdvance(ctx, tx, tenantID, dup); err != nil {
				return err
			}
			adv = dup
		}
		v, err := s.st.verificationByID(ctx, tx, adv.VerificationID, true)
		if err != nil {
			return err
		}
		paidAt := now
		if r.CapturedAt != nil {
			paidAt = r.CapturedAt.UTC()
		}
		amt := r.Captured.Minor
		if amt <= 0 {
			amt = r.Amount.Minor
		}
		wasOpen := adv.Status == PayInitiated
		aid := r.AttemptID
		adv.Status, adv.PaidAt, adv.PaidAmountMinor, adv.FailureCode = PayPaid, &paidAt, &amt, nil
		adv.PaymentAttemptID, adv.Provider = &aid, orDefault(r.Provider, adv.Provider)
		mismatch := !strings.EqualFold(orDefault(r.Amount.Currency, adv.Currency), adv.Currency) || amt < adv.AmountMinor
		// a capture on an attempt the shopper switched away from (payments flags it late_capture) still pays an advance
		// that is open — like a switched-away wallet payment; once the advance closed it is unallocated, owed back
		open := wasOpen && (v.State == StAdvancePending || v.State == StAwaitingPayment) && v.Decision == contracts.DecisionAdvanceFee
		if existing, err := s.st.paidAdvance(ctx, tx, adv.OrderID); err != nil {
			return err
		} else if existing != nil && existing.ID != adv.ID {
			open = false // the order already has an allocated advance (paid twice)
		}
		latest, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
		if err != nil {
			return err
		}
		if latest.ID != adv.ID {
			open = false // an older attempt paid after a newer one was created
		}
		adv.Unallocated = mismatch || !open
		// a payment that lands after its order was cancelled (the shopper was on the provider's page when the merchant
		// cancelled, and shield saw the cancellation first) is money held for a cancelled order: with
		// advance_refund_on_cancel it is refunded automatically, like an advance paid just before the cancellation
		// (refundOnCancel). Adversarial review 2026-12-02: it used to wait for a manual refund.
		cancelled := adv.Unallocated && s.orderCancelled(ctx, tx, tenantID, adv.OrderID)
		autoRefund := cancelled && cfg.AdvanceRefundOnCancel
		if adv.Unallocated {
			// a late, duplicate or mismatching payment is owed back to the shopper (DCOG ৩.৫.১, ৩.১.১৯; legal §5 A11)
			why := "late or duplicate advance payment: reinstate the order or refund it"
			if cancelled {
				why = reasonOrderCancelled + ": the advance was paid after the cancellation"
			}
			s.startRefundClock(&adv, rules, paidAt, why, false)
			if cancelled && adv.RefundDueReason == nil {
				adv.RefundDueReason = &why // the cancellation is handled for it (cancelHandled), with or without a clock
			}
		}
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		// once paid, the advance's other open attempts are closed (a shopper who switched provider cannot pay twice;
		// a capture that still lands is kept and owed back)
		if err := s.enqueueCloseAttempts(ctx, tx, tenantID, attemptsOf, adv.OrderID); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAdvancePaid, adv.OrderID.String(), advancePaidEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, AmountMinor: amt, Currency: adv.Currency, WalletProvider: adv.Provider, PaidAt: paidAt,
			Unallocated: adv.Unallocated, Rail: RailPayments, Provider: adv.Provider, PaymentAttemptID: &aid}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.paid", Resource: "shield.advance_payment",
			ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": amt, "provider": adv.Provider, "payment_attempt_id": aid,
				"rail": RailPayments, "unallocated": adv.Unallocated, "late_capture": r.LateCapture}, At: now}); err != nil {
			return err
		}
		if adv.Unallocated {
			out.Status = "unallocated"
			inc(s.met.advance, "unallocated")
			if err := s.scheduleRefundJobs(ctx, tx, tenantID, adv, autoRefund); err != nil {
				return err
			}
			if err := s.publishRefundDue(ctx, tx, tenantID, adv, autoRefund); err != nil {
				return err
			}
			why := fmt.Sprintf("advance of %s received (%s) but not applied to the order", taka(amt, adv.Currency), adv.Provider)
			if mismatch {
				why = fmt.Sprintf("advance payment %s does not match the requested %s", taka(amt, orDefault(r.Amount.Currency, adv.Currency)),
					taka(adv.AmountMinor, adv.Currency))
			}
			why += ": reinstate the order (override) or refund it"
			if err := s.publish(ctx, tx, tenantID, EvReviewRequested, adv.OrderID.String(), reviewEvent{VerificationID: v.ID, OrderID: v.OrderID, Reason: why}); err != nil {
				return err
			}
			return s.applyRefundTx(ctx, tx, tenantID, &adv, r)
		}
		out.Status = "paid"
		inc(s.met.advance, "paid")
		v.State, v.AdvancePaidAt = StPaid, &paidAt
		if err := s.st.updateVerification(ctx, tx, &v, now); err != nil {
			return err
		}
		tid := tenantID
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobDispatchSLA, TenantID: &tid,
			RunAt: paidAt.Add(time.Duration(cfg.DispatchSLAHours) * time.Hour), Payload: jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}),
			UniqueKey: "shield:sla:" + adv.OrderID.String()}); err != nil {
			return err
		}
		if err := s.approve(ctx, tx, tenantID, &v, fmt.Sprintf("shield: advance fee %s paid (%s)", taka(amt, adv.Currency), adv.Provider)); err != nil {
			return err
		}
		return s.applyRefundTx(ctx, tx, tenantID, &adv, r)
	})
	return out, err
}

// orderCancelled reports whether the order is cancelled (read through the orders port in the caller's transaction).
// Unknown (no orders port, a read error) is false: the payment is then only owed back, never refunded blindly.
func (s *service) orderCancelled(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID) bool {
	o, err := s.orders()
	if err != nil {
		return false
	}
	snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, orderID)
	if err != nil {
		s.d.Log.Warn("shield: order unreadable while applying a late advance payment", "order", orderID, "err", err)
		return false
	}
	return snap.Status == contracts.StatusCancelled
}

// applyRefundTx records what payments refunded of the advance's attempt (cumulative, so a redelivered or older
// event never counts twice) and publishes shield.advance_fee.refunded for the new part.
func (s *service) applyRefundTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv *AdvancePayment, r paymentResult) error {
	if r.Refunded.Minor <= 0 || adv.PaidAmountMinor == nil {
		return nil
	}
	cur := int64(0)
	switch {
	case adv.RefundedAmountMinor != nil:
		cur = *adv.RefundedAmountMinor
	case adv.Status == PayRefunded:
		cur = *adv.PaidAmountMinor
	}
	total := min(r.Refunded.Minor, *adv.PaidAmountMinor)
	if total <= cur {
		return nil
	}
	now := s.now()
	delta := total - cur
	ref := r.RefundID
	if ref == "" && adv.RefundRef != nil {
		ref = *adv.RefundRef
	}
	adv.Status, adv.RefundedAt, adv.RefundedAmountMinor, adv.RefundStartedAt = PayRefunded, &now, &total, nil
	if ref != "" {
		adv.RefundRef = &ref
	}
	if adv.NetPaid() == 0 {
		adv.RefundDueAt, adv.RefundDueReason = nil, nil
	}
	if err := s.st.updateAdvance(ctx, tx, adv, now); err != nil {
		return err
	}
	inc(s.met.advance, "refunded")
	if err := s.publish(ctx, tx, tenantID, EvAdvanceRefunded, adv.OrderID.String(), advanceRefundedEvent{AdvanceFeeID: adv.ID,
		OrderID: adv.OrderID, AmountMinor: delta, Currency: adv.Currency, WalletProvider: adv.Provider, RefundRef: ref,
		Rail: RailPayments, Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID, RefundedTotalMinor: total}); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.refunded", Resource: "shield.advance_payment",
		ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": delta, "refunded_total_minor": total, "refund_ref": ref,
			"rail": RailPayments}, At: now})
}

// confirmAttempt reads a payments attempt that belongs to the order and applies it (the public return page and
// the expiry's last look). payments pulled the provider before; GetAttempt is its verified record.
func (s *service) confirmAttempt(ctx context.Context, tenantID, orderID, attemptID uuid.UUID) (walletOutcome, error) {
	pay, ok := s.payments()
	if !ok {
		return walletOutcome{}, apperr.Unavailable("payments_unavailable", "online payments are not available")
	}
	a, err := pay.GetAttempt(ctx, tenantID, attemptID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return walletOutcome{}, apperr.NotFound("payment", nil)
		}
		return walletOutcome{}, err
	}
	if a.RefType != refTypeOrder || a.RefID != orderID {
		return walletOutcome{}, apperr.NotFound("payment", nil)
	}
	out, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a))
	if err == nil && out.Status == "ignored" {
		return out, apperr.NotFound("payment", nil)
	}
	return out, err
}

// expirePaymentsAttempts is the last look before an advance on the payments rail expires: every attempt is read
// (a capture wins and is applied), open ones are cancelled so nothing is taken after the deadline — a capture
// that still happens is recorded as a late, unallocated payment owed back to the shopper.
func (s *service) expirePaymentsAttempts(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, last bool) (bool, error) {
	pay, ok := s.payments()
	if !ok {
		return false, nil
	}
	atts, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]advanceAttempt, error) {
		return s.st.advanceAttemptsOf(ctx, tx, adv.ID)
	})
	if err != nil {
		return false, err
	}
	for _, at := range atts {
		a, err := pay.GetAttempt(ctx, tenantID, at.PaymentAttemptID)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			if !last {
				return false, err
			}
			continue
		}
		if contracts.PaymentStatusOpen(a.Status) {
			closed, cerr := pay.CancelAttempt(ctx, tenantID, a.ID, "advance fee expired")
			switch {
			case errors.Is(cerr, contracts.ErrPaymentNotCancellable):
				a = closed
			case cerr != nil && transient(cerr) && !last:
				return false, cerr
			case cerr == nil:
				a = closed
			}
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded {
			out, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a))
			if err != nil {
				return false, err
			}
			if out.Status == "paid" || out.Status == "unallocated" {
				return true, nil
			}
		}
	}
	return false, nil
}

// runCloseAttempts cancels the open payments attempts of an advance that closed (superseded, approved another way,
// order cancelled): the shopper cannot pay a closed advance; a capture that happened anyway is applied (unallocated,
// owed back). Job shield.advance_close_attempts.
func (s *service) runCloseAttempts(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad close-attempts job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	pay, ok := s.payments()
	if !ok {
		return nil
	}
	atts, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]advanceAttempt, error) {
		return s.st.advanceAttemptsOf(ctx, tx, p.AdvanceID)
	})
	if err != nil {
		return err
	}
	for _, at := range atts {
		a, err := pay.GetAttempt(ctx, tenantID, at.PaymentAttemptID)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return err
		}
		if contracts.PaymentStatusOpen(a.Status) {
			closed, cerr := pay.CancelAttempt(ctx, tenantID, a.ID, "advance fee no longer requested")
			if cerr != nil && !errors.Is(cerr, contracts.ErrPaymentNotCancellable) {
				if transient(cerr) {
					return cerr
				}
				s.d.Log.Warn("shield: could not close a payments attempt of a closed advance", "advance", p.AdvanceID, "attempt", a.ID, "err", cerr)
				continue
			}
			a = closed
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded {
			if _, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a)); err != nil {
				return err
			}
		}
	}
	return nil
}
