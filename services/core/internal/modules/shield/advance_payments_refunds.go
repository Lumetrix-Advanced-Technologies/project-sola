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
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- refunds -------------------------------------------------------------------------------------

// inLockedAdvance runs fn in a transaction of tenantID with advance id locked (FOR UPDATE) as cur.
func (s *service) inLockedAdvance(ctx context.Context, tenantID, id uuid.UUID, fn func(tx pgx.Tx, cur AdvancePayment) error) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, id, true)
		if err != nil {
			return err
		}
		return fn(tx, cur)
	})
}

// refundable is the advance, locked, when it can be refunded: paid (or partly refunded) with money left, 409
// not_refundable otherwise.
func (s *service) refundable(ctx context.Context, tx pgx.Tx, advanceID uuid.UUID) (AdvancePayment, error) {
	cur, err := s.st.advance(ctx, tx, advanceID, true)
	if err == nil && ((cur.Status != PayPaid && cur.Status != PayRefunded) || cur.NetPaid() <= 0) {
		return cur, apperr.Conflict("not_refundable", "only paid advances with money left can be refunded")
	}
	return cur, err
}

// refundViaPayments refunds (part of) a paid advance through contracts.Payments, to the original payment (never
// another channel, never store credit; legal §5 A7, A10). One refund in flight per advance (claim); the outcome
// also arrives as payments.payment.refunded, applied idempotently by applyRefundTx.
func (s *service) refundViaPayments(ctx context.Context, tenantID uuid.UUID, cfg Settings, advanceID uuid.UUID, reason string, amountMinor *int64) (AdvancePayment, error) {
	pay, ok := s.payments()
	rules := s.rulesFor(ctx, tenantID, cfg)
	var adv AdvancePayment
	var amount int64
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.refundable(ctx, tx, advanceID)
		if err != nil {
			return err
		}
		if cur.PaymentAttemptID == nil {
			// paid, but not through a payments attempt Owletly holds (the demo seed's historical advances, BUG-0523):
			// there is no payment to refund online, the merchant refunds from its own wallet account
			where := "your own merchant account"
			if contains(walletProviders, cur.Provider) {
				label, _ := providerLabel(cur.Provider)
				where = "your " + label + " merchant panel"
			}
			return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("this advance was not collected through Owletly's online "+
				"payments, so Owletly cannot refund it: refund the customer from %s, then record that refund here (Record a refund made "+
				"outside Owletly: POST /v1/shield/advance-payments/%s/record-refund) and in Books", where, cur.ID))
		}
		if !ok {
			return apperr.Unavailable("payments_unavailable", "online payments are not available to refund the advance")
		}
		now := s.now()
		if cur.RefundStartedAt != nil && now.Sub(*cur.RefundStartedAt) < refundClaimTTL {
			return apperr.Conflict("refund_in_progress", "a refund of this advance is already being processed")
		}
		if err := rules.refundWindowOpen(cur, now); err != nil {
			return err
		}
		amount = cur.NetPaid()
		if amountMinor != nil {
			if *amountMinor <= 0 || *amountMinor > amount {
				return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "invalid", "must be between 1 and the amount still held"))
			}
			amount = *amountMinor
		}
		cur.RefundStartedAt = &now
		adv = cur
		return s.st.updateAdvance(ctx, tx, &cur, now)
	}); err != nil {
		return AdvancePayment{}, err
	}
	release := func() {
		rctx := context.WithoutCancel(ctx)
		_ = s.d.DB.InTenantTx(rctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(rctx, `UPDATE shield.advance_payments SET refund_started_at=NULL WHERE id=$1`, advanceID)
			return err
		})
	}
	rf, err := pay.Refund(ctx, tenantID, *adv.PaymentAttemptID, money.New(amount, adv.Currency), reason)
	if err != nil {
		if errors.Is(err, contracts.ErrRefundInProgress) {
			// a refund of this payment is already pending at payments (e.g. a manual Nagad refund the merchant has not
			// confirmed yet): keep the claim, the outcome arrives as payments.payment.refunded
			return AdvancePayment{}, apperr.Conflict("refund_in_progress", "a refund of this advance is already pending under Payments "+
				"(for Nagad: refund it in the Nagad merchant panel, then confirm the pending manual refund)").Wrap(err)
		}
		release()
		if apperr.HasCode(err, "payment_operation_not_supported") {
			return AdvancePayment{}, apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("%s cannot refund through Owletly: refund the shopper "+
				"from the %s merchant panel and record it (kb/runbooks/payments.md, advance fee refunds)", adv.Provider, adv.Provider)).Wrap(err)
		}
		return AdvancePayment{}, err
	}
	switch rf.Status {
	case contracts.PaymentRefundFailed:
		release()
		return AdvancePayment{}, apperr.Unprocessable("refund_failed", "the payment provider did not complete the refund (for bKash: the merchant's "+
			"bKash collection balance may be too low; top it up and try again)")
	case contracts.PaymentRefundSucceeded:
		if a, err := pay.GetAttempt(ctx, tenantID, *adv.PaymentAttemptID); err == nil {
			r := resultFromAttempt(a)
			r.RefundID = rf.ID.String()
			if _, err := s.applyPaymentResult(context.WithoutCancel(ctx), tenantID, r); err != nil {
				return AdvancePayment{}, err
			}
		}
	}
	// pending: the claim stays until payments.payment.refunded settles it (or the claim TTL lets an operator retry).
	// A provider without a refund API (Nagad) answers a PENDING manual refund: the merchant refunds in the provider's
	// merchant panel and confirms it under Payments; the refund deadline and its overdue alert keep running meanwhile.
	// So does a refund whose answer payments lost (bKash, BUG-1002): the provider may have made it, and the merchant
	// looks in the panel before refunding (the answer's manual_refund_id tells the console).
	manual := rf.Origin == contracts.PaymentRefundOriginManual && rf.Status == contracts.PaymentRefundPending
	if manual {
		inc(s.met.advance, "refund_manual_required")
		if aerr := s.d.Audit.RecordStandalone(context.WithoutCancel(ctx), audit.Entry{TenantID: &tenantID, Action: "shield.advance_fee.manual_refund_required",
			Resource: "shield.advance_payment", ResourceID: advanceID.String(), At: s.now(), Actor: audit.ActorFrom(ctx),
			After: map[string]any{"provider": adv.Provider, "amount_minor": amount, "payment_refund_id": rf.ID, "payment_attempt_id": adv.PaymentAttemptID}}); aerr != nil {
			s.d.Log.Warn("shield: audit of a manual refund failed", "advance", advanceID, "err", aerr)
		}
	}
	if rf.Status == contracts.PaymentRefundPending {
		// payments publishes only a success: follow the pending refund so the owners hear at once when it fails or
		// waits for them, not only at the deadline (BUG-0503)
		s.followRefund(context.WithoutCancel(ctx), tenantID, adv, rf, manual)
	}
	err = s.d.DB.InTenantReadTx(context.WithoutCancel(ctx), tenantID, func(tx pgx.Tx) error {
		var err error
		adv, err = s.st.advance(ctx, tx, advanceID, false)
		return err
	})
	if err == nil && manual {
		id := rf.ID
		adv.RefundMode, adv.ManualRefundID = contracts.PaymentRefundModeManual, &id
	}
	return adv, err
}

// startRefundClock sets the refund deadline of an advance that must go back to the shopper (no-op when one is set
// or the workspace's country has no refund rule). forceMajeure uses the 72-hour clock (DCOG ৩.৪.৪).
func (s *service) startRefundClock(adv *AdvancePayment, rules advanceRules, from time.Time, why string, forceMajeure bool) {
	if adv.RefundDueAt != nil || !rules.Applies {
		return
	}
	due := from.Add(time.Duration(rules.RefundDueDays) * 24 * time.Hour)
	if forceMajeure {
		due = from.Add(time.Duration(rules.ForceMajeureHours) * time.Hour)
	}
	adv.RefundDueAt, adv.RefundDueReason = &due, &why
}

type refundDueEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	OrderNumber      string     `json:"order_number,omitempty"` // added 2026-12-12 for notify's owner alert (BUG-0503)
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	DueAt            *time.Time `json:"due_at"`
	Reason           string     `json:"reason"`
	Automatic        bool       `json:"automatic"` // a refund job was scheduled (advance_refund_on_cancel)
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"`
	// FailureCode: a refund was refused for good (refund_window_closed, refund_failed …) or waits for the merchant
	// (refund_manual_required: the provider has no refund API, or lost the refund's reference); the event is
	// published again with automatic false so the owners refund by hand before due_at. Added 2026-12-12 (BUG-0503).
	FailureCode string `json:"failure_code,omitempty"`
	// PaymentRefundID: the payments refund FailureCode is about, when payments made one. Added 2026-12-12 (BUG-0503).
	PaymentRefundID *uuid.UUID `json:"payment_refund_id,omitempty"`
	// RefundMode: with refund_manual_required, the provider's refund mode (contracts.PaymentRefundMode*). manual: it
	// has no refund API (Nagad), the merchant makes the refund in its panel. api: payments asked the provider and lost
	// the answer (bKash) or the refund's reference (SSLCommerz), so the provider may have made it already and the
	// merchant looks in the panel before refunding (BUG-1002). "" when payments could not say. Added 2026-12-19.
	RefundMode string `json:"refund_mode,omitempty"`
}

// failureManualRefund is refund_due's failure_code for a refund payments handed to the merchant (a pending manual
// refund: made in the provider's merchant panel, then confirmed under Payments).
const failureManualRefund = "refund_manual_required"

func (s *service) publishRefundDue(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, automatic bool) error {
	return s.publishRefundDueAfter(ctx, tx, tenantID, adv, automatic, "", nil)
}

// publishRefundDueAfter publishes refund_due; failure is the code of a refund refused for good or handed to the
// merchant ("" when none), refundID the payments refund it is about (nil when none).
func (s *service) publishRefundDueAfter(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, automatic bool, failure string,
	refundID *uuid.UUID) error {
	ev := refundDueEvent{AdvanceFeeID: adv.ID, OrderID: adv.OrderID,
		OrderNumber: s.orderNumber(ctx, tx, tenantID, adv.OrderID), AmountMinor: adv.NetPaid(), Currency: adv.Currency, DueAt: adv.RefundDueAt,
		Reason: deref(adv.RefundDueReason), Automatic: automatic, FailureCode: failure, PaymentRefundID: refundID, Rail: adv.Rail,
		Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID}
	if failure == failureManualRefund {
		ev.RefundMode = adv.RefundMode // the provider's, filled by the refund check (BUG-1002)
	}
	return s.publish(ctx, tx, tenantID, EvAdvanceRefundDue, adv.OrderID.String(), ev)
}

// orderNumber is the order's human number for the owners' alerts ("" when sales cannot say), read through the
// orders port in the caller's transaction (a second transaction while one is held can exhaust the pool; db.Ambient).
func (s *service) orderNumber(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID) string {
	o, err := s.orders()
	if err != nil {
		return ""
	}
	if snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, orderID); err == nil {
		return snap.Number
	}
	return ""
}

// scheduleRefundJobs enqueues the overdue check at the deadline and, when refund is true, the refund itself.
func (s *service) scheduleRefundJobs(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, refund bool) error {
	tid := tenantID
	if adv.RefundDueAt != nil {
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdvanceRefundOverdue, TenantID: &tid, RunAt: *adv.RefundDueAt,
			Payload:   jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}),
			UniqueKey: fmt.Sprintf("shield:refover:%s:%d", adv.ID, adv.RefundDueAt.Unix())}); err != nil {
			return err
		}
	}
	if !refund {
		return nil
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdvanceRefund, TenantID: &tid, RunAt: s.now(),
		Payload: jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}), UniqueKey: "shield:advrefund:" + adv.ID.String()})
	return err
}

// reasonOrderCancelled opens the refund reason of an advance owed back because its order was cancelled, set by the
// cancellation (refundOnCancel) or by a payment that landed after it (applyPaymentResult).
const reasonOrderCancelled = "order cancelled"

// cancelHandled reports an advance whose order's cancellation was already handled: its refund reason is the
// cancellation's (cleared with the clock once nothing is owed back, or when a late payment is applied to the order).
func cancelHandled(adv AdvancePayment) bool {
	return adv.RefundDueReason != nil && strings.HasPrefix(*adv.RefundDueReason, reasonOrderCancelled)
}

// refundOnCancel starts the refund of every advance the cancelled order still holds: the refund clock (BD:
// advance_refund_due_days, 72 h for force majeure / out of stock), shield.advance_fee.refund_due and, with
// advance_refund_on_cancel (default on), an automatic full refund to the original payment.
//
// Once per advance: a cancellation delivered again (under a new event id, which the inbox cannot dedupe) finds it
// handled (cancelHandled) and starts nothing — no second refund_due, and no second automatic refund after one that is
// pending at the provider or was refused for good (the merchant refunds by hand then). Until 2026-12-13 every delivery
// published refund_due again and queued the refund again once the first job had finished (BUG-0546). An advance owed
// back since a late or duplicate payment keeps its clock and takes the cancellation's reason and automatic refund.
func (s *service) refundOnCancel(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, rules advanceRules, orderID uuid.UUID, reason string) error {
	advs, err := s.st.refundableAdvances(ctx, tx, orderID)
	if err != nil {
		return err
	}
	fm := forceMajeureReason(reason)
	why := reasonOrderCancelled
	if strings.TrimSpace(reason) != "" {
		why += ": " + strings.TrimSpace(reason)
	}
	now := s.now()
	for i := range advs {
		adv := advs[i]
		if cancelHandled(adv) {
			continue
		}
		s.startRefundClock(&adv, rules, now, why, fm) // no-op when a late payment's clock already runs
		adv.RefundDueReason = &why
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		if err := s.scheduleRefundJobs(ctx, tx, tenantID, adv, cfg.AdvanceRefundOnCancel); err != nil {
			return err
		}
		if err := s.publishRefundDue(ctx, tx, tenantID, adv, cfg.AdvanceRefundOnCancel); err != nil {
			return err
		}
		inc(s.met.advance, "refund_due")
	}
	return nil
}

// forceMajeureReason reports a cancellation the seller could not avoid after payment (DCOG ৩.৪.৪: refund within 72 h).
func forceMajeureReason(reason string) bool {
	r := strings.ToLower(reason)
	return strings.Contains(r, "force_majeure") || strings.Contains(r, "force majeure") || strings.Contains(r, "out_of_stock") ||
		strings.Contains(r, "out of stock")
}

// runAdvanceRefund refunds a cancelled order's advance in full (job shield.advance_refund).
func (s *service) runAdvanceRefund(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad refund job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	adv, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (AdvancePayment, error) {
		return s.st.advance(ctx, tx, p.AdvanceID, false)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.NetPaid() <= 0 {
		return nil
	}
	_, err = s.refundAdvance(ctx, tenantID, adv.ID, RefundInput{Reason: orDefault(deref(adv.RefundDueReason), "order cancelled") + " (automatic refund)"})
	switch {
	case err == nil, apperr.HasCode(err, "refund_in_progress"), apperr.HasCode(err, "not_refundable"):
		return nil
	case apperr.HasCode(err, walletRefundOutcomeUnknown):
		// the wallet may have made it: refundAdvance kept the claim, marked the advance and published refund_due for
		// the owners to look in the panel first; never sent again (BUG-1108)
		return nil
	case transient(err) && !j.IsLastAttempt():
		return err
	}
	// refused for good (window closed, provider cannot refund, balance too low): refund_due again, no longer
	// automatic and with the refusal, so notify tells the owners to refund by hand before the deadline rather than
	// only at it (BUG-0503: this used to be a log line)
	code := orDefault(apperr.From(err).Code, "refund_failed")
	inc(s.met.advance, "refund_failed")
	s.d.Log.Warn("shield: automatic advance refund failed; refund it by hand", "advance", adv.ID, "order", adv.OrderID, "code", code)
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, false)
		if err != nil || cur.NetPaid() <= 0 {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		return s.publishRefundDueAfter(ctx, tx, tenantID, cur, false, code, nil)
	})
}

// A refund payments answered as pending is followed (job shield.advance_refund_check) until it settles: first at
// once when it waits for the merchant, else after refundCheckFirst, then at doubling intervals up to refundCheckMax,
// for refundCheckFor after it was made (payments' reconcile job keeps sending or polling it meanwhile).
const (
	refundCheckFirst = 15 * time.Minute
	refundCheckMax   = 6 * time.Hour
	refundCheckFor   = 7 * 24 * time.Hour
)

// refundCheckJob is the payload of shield.advance_refund_check.
type refundCheckJob struct {
	OrderID   uuid.UUID `json:"order_id"`
	AdvanceID uuid.UUID `json:"advance_id"`
	RefundID  uuid.UUID `json:"refund_id"` // the payments refund
	Check     int       `json:"check,omitempty"`
}

// refundCheckDelay is the wait before check n (n ≥ 1) of a pending refund; check 0 runs refundCheckFirst after it.
func refundCheckDelay(n int) time.Duration {
	d := refundCheckFirst
	for i := 0; i < n && d < refundCheckMax; i++ {
		d *= 2
	}
	return min(d, refundCheckMax)
}

// followRefund schedules the first check of a refund payments answered as pending. A failure to schedule is logged:
// the refund itself was made, and the overdue alert at the deadline still follows.
func (s *service) followRefund(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, rf contracts.PaymentRefund, manual bool) {
	at := s.now().Add(refundCheckFirst)
	if manual {
		at = s.now()
	}
	if err := s.enqueueRefundCheck(ctx, tenantID, refundCheckJob{OrderID: adv.OrderID, AdvanceID: adv.ID, RefundID: rf.ID}, at); err != nil {
		s.d.Log.Warn("shield: could not schedule the check of a pending advance refund", "advance", adv.ID, "refund", rf.ID, "err", err)
	}
}

func (s *service) enqueueRefundCheck(ctx context.Context, tenantID uuid.UUID, p refundCheckJob, at time.Time) error {
	tid := tenantID
	_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobAdvanceRefundCheck, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(p),
		UniqueKey: fmt.Sprintf("shield:refcheck:%s:%d", p.RefundID, p.Check)})
	return err
}

// runRefundCheck reads a refund payments answered as pending (job shield.advance_refund_check). Settled: a success
// reaches shield as payments.payment.refunded, nothing to do; a failure, or a refund handed to the merchant (a pending
// manual refund), publishes refund_due again with automatic false, the failure code and the payments refund (and for
// a manual refund the provider's refund mode: api means the provider may have made it already, BUG-1002), so
// notify tells the owners to refund by hand before the deadline (BUG-0503). Still being sent or polled by payments:
// checked again later. Only money owed back to the shopper is announced (owedBack: a cancelled order's advance, a late,
// duplicate or mismatching one, or one under a refund clock), with or without a deadline: outside Bangladesh there is
// no refund clock, and a failed refund of such money was only logged while a refusal at once was announced (BUG-1016).
// A refund the merchant chose to make of an advance applied to its order, and a manual refund the merchant withdrew,
// were made knowingly and stay silent (the overdue alert still follows at a deadline).
func (s *service) runRefundCheck(ctx context.Context, j jobs.Job) error {
	var p refundCheckJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil || p.RefundID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad refund check job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	pay, ok := s.payments()
	if !ok {
		return nil
	}
	rf, err := pay.GetRefund(ctx, tenantID, p.RefundID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	var failure string
	switch {
	case rf.Status == contracts.PaymentRefundSucceeded:
		return nil
	case rf.Status == contracts.PaymentRefundFailed:
		if rf.FailureCode == "manual_refund_cancelled" {
			return nil
		}
		failure = orDefault(rf.FailureCode, "refund_failed")
	case rf.Origin == contracts.PaymentRefundOriginManual:
		failure = failureManualRefund
	default:
		if s.now().Sub(rf.CreatedAt) >= refundCheckFor {
			s.d.Log.Warn("shield: advance refund still pending at payments; no longer followed", "advance", p.AdvanceID, "refund", p.RefundID)
			return nil
		}
		next := p
		next.Check++
		return s.enqueueRefundCheck(ctx, tenantID, next, s.now().Add(refundCheckDelay(next.Check)))
	}
	var modes map[string]string
	if failure == failureManualRefund {
		// why it waits for the merchant: a provider without a refund API, or one payments asked and lost the answer of
		// (it may have refunded already: the owners must look before refunding, BUG-1002). Read before the
		// transaction: payments' own read must not wait for a second connection while this one is held
		modes = s.refundModes(ctx, tenantID)
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advance(ctx, tx, p.AdvanceID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		if !owedBack(adv) { // refunded meanwhile, or a refund the merchant chose to make
			return nil
		}
		if failure == failureManualRefund {
			inc(s.met.advance, "refund_manual_notice")
			adv.RefundMode = modes[adv.Provider]
		} else {
			inc(s.met.advance, "refund_failed")
			s.d.Log.Warn("shield: advance refund failed at payments; refund it by hand", "advance", adv.ID, "order", adv.OrderID, "code", failure)
		}
		id := rf.ID
		return s.publishRefundDueAfter(ctx, tx, tenantID, adv, false, failure, &id)
	})
}

// owedBack reports an advance still holding money that must go back to the shopper: its order was cancelled
// (RefundDueReason, set with or without a refund clock), it was paid late, twice or for the wrong amount (Unallocated),
// or a refund clock runs (refund_due_at, Bangladesh). Such money is owed back in every country; only the deadline is
// Bangladesh's (BUG-1016). Reinstating a late payment clears all three (applied to its order: no longer owed back).
func owedBack(adv AdvancePayment) bool {
	return adv.NetPaid() > 0 && (adv.RefundDueAt != nil || adv.RefundDueReason != nil || adv.Unallocated)
}

type refundOverdueEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	OrderNumber      string     `json:"order_number,omitempty"` // added 2026-12-12 for notify's owner alert (BUG-0503)
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	DueAt            time.Time  `json:"due_at"`
	Reason           string     `json:"reason"`
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"`
}

// runRefundOverdue alerts when an advance owed back to the shopper is still held at its deadline.
func (s *service) runRefundOverdue(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad overdue job payload: %v", err))
	}
	tenantID := *j.TenantID
	return s.d.DB.InTenantTx(sysCtx(ctx), tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advance(ctx, tx, p.AdvanceID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		// the clock is set only for money owed back (a cancelled order, a late or duplicate payment) and cleared
		// when it is refunded in full or a late payment is applied to the order
		if adv.RefundDueAt == nil || adv.NetPaid() <= 0 || s.now().Before(*adv.RefundDueAt) {
			return nil
		}
		inc(s.met.advance, "refund_overdue")
		s.d.Log.Warn("shield: advance refund overdue", "advance", adv.ID, "order", adv.OrderID, "due_at", adv.RefundDueAt)
		return s.publish(ctx, tx, tenantID, EvAdvanceRefundOverdue, adv.OrderID.String(), refundOverdueEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, OrderNumber: s.orderNumber(ctx, tx, tenantID, adv.OrderID), AmountMinor: adv.NetPaid(), Currency: adv.Currency,
			DueAt: *adv.RefundDueAt, Reason: deref(adv.RefundDueReason), Rail: adv.Rail, Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID})
	})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
