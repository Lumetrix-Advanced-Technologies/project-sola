package shield

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// --- re-checking an open advance (BUG-1011) ---------------------------------------------------

// advanceWant is what an advance of feeMinor may still ask of the order as it is now: never more than the amount
// still due (BUG-0198) nor, goods not ready to ship, the country's cap (BUG-0502). startAdvance applies the same rules
// when it creates an attempt.
func advanceWant(rules advanceRules, o contracts.OrderSnapshot, feeMinor int64) int64 {
	return rules.capFee(min(feeMinor, max(o.Totals.Due.Minor, 0)), o)
}

// recapOpenAdvance re-checks the open advance adv against the order o as it is now. Sales does not tell shield about
// payments, so a link sent before the merchant recorded one (a bank transfer of most of the order) kept asking the
// original amount for advance_fee_ttl_hours and the shopper could overpay (BUG-1011). When adv asks too much,
// startAdvance supersedes it: a new attempt at the lower amount (adv's payments attempts are closed), or manual review
// when nothing is left to collect or a prepayment is above the not-ready cap. The new attempt's link is issued here,
// in tx: with checkout it is a new advance_fee link, which supersedes (revokes) the one adv's payer holds, so the payer
// is sent to it (errAdvanceRecapped) and its request job messages it instead of issuing another. It returns the
// advance that replaced adv (nil when the order went to review) and whether adv was replaced. tx holds the locks of adv
// and of its verification v.
func (s *service) recapOpenAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot,
	v *Verification, adv AdvancePayment) (*AdvancePayment, bool, error) {
	if adv.Status != PayInitiated || o.Status != contracts.StatusAdvanceRequired || (v.State != StAdvancePending && v.State != StAwaitingPayment) {
		return nil, false, nil
	}
	if advanceWant(s.rulesFor(ctx, tenantID, cfg), o, adv.AmountMinor) >= adv.AmountMinor {
		return nil, false, nil
	}
	if err := s.startAdvance(ctx, tx, tenantID, cfg, o, v, adv.AmountMinor, adv.Mode); err != nil {
		return nil, false, err
	}
	inc(s.met.advance, "recapped")
	next, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
	if err != nil {
		return nil, false, err
	}
	after := map[string]any{"order_id": adv.OrderID, "due_minor": o.Totals.Due.Minor,
		"reason": "the advance asked more than the order still owes (paid since it was requested) or than the not-ready cap"}
	var replaced *AdvancePayment
	if next.ID != adv.ID && next.Status == PayInitiated {
		if next.LinkURL == nil {
			url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, next)
			next.LinkURL, next.LinkJTI = &url, jti
			if err := s.st.updateAdvance(ctx, tx, &next, s.now()); err != nil {
				return nil, false, err
			}
		}
		replaced = &next
		after["new_advance_id"], after["new_amount_minor"] = next.ID, next.AmountMinor
	} else {
		after["review_reason"] = deref(v.ReviewReason)
	}
	return replaced, true, s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.recapped", Resource: "shield.advance_payment",
		ResourceID: adv.ID.String(), Before: map[string]any{"amount_minor": adv.AmountMinor}, After: after, At: s.now()})
}

// recapAdvance runs recapOpenAdvance for the open advance adv in its own transaction, with the order read in it
// (BUG-1011). It returns changed with the open advance that replaced adv (nil when none is open) both when it replaces
// adv now and when adv is found closed under its lock (paid, expired, or replaced meanwhile by a concurrent recap of
// the request or reminder job): the caller's copy of adv is stale then, and the pay page must not go on to resume its
// still-open payments attempt before shield.advance_close_attempts closes it. An advance with any payments attempt
// already paid (the current one or one the shopper switched away from) is left alone: sales may count that capture
// before shield applies it (both follow payments.payment.captured), which must not read as "paid meanwhile" and turn the
// shopper's own advance into a late payment.
func (s *service) recapAdvance(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment) (*AdvancePayment, bool, error) {
	if adv.Status != PayInitiated {
		return nil, false, nil
	}
	if paid, err := s.advanceCaptured(ctx, tenantID, adv); err != nil || paid {
		return nil, false, err
	}
	op, err := s.orders()
	if err != nil {
		return nil, false, err
	}
	var next *AdvancePayment
	var changed bool
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		// the verification first, then the advance: the order of the expiry and of the overrides (startAdvance)
		v, err := s.st.verification(ctx, tx, adv.OrderID, true)
		if err != nil {
			return err
		}
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated || (v.State != StAdvancePending && v.State != StAwaitingPayment) {
			// closed meanwhile: point the payer at the advance open now, if any
			changed = true
			latest, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
			if err != nil {
				return err
			}
			if latest.ID != adv.ID && latest.Status == PayInitiated && (v.State == StAdvancePending || v.State == StAwaitingPayment) {
				next = &latest
			}
			return nil
		}
		o, err := op.GetOrder(sysCtx(db.WithTx(ctx, tx)), tenantID, adv.OrderID)
		if err != nil {
			return err
		}
		next, changed, err = s.recapOpenAdvance(ctx, tx, tenantID, cfg, o, &v, cur)
		return err
	})
	return next, changed, err
}

// advanceCaptured reports whether any payments attempt of the advance adv (payments rail) is already paid at payments:
// the current one, or one the shopper switched away from (BUG-1011 review).
func (s *service) advanceCaptured(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment) (bool, error) {
	pay, ok := s.payments()
	if adv.Rail == RailWallet || !ok {
		return false, nil
	}
	var attempts []uuid.UUID
	if adv.PaymentAttemptID != nil {
		attempts = append(attempts, *adv.PaymentAttemptID)
	}
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		atts, err := s.st.advanceAttemptsOf(ctx, tx, adv.ID)
		for _, at := range atts {
			if adv.PaymentAttemptID == nil || at.PaymentAttemptID != *adv.PaymentAttemptID {
				attempts = append(attempts, at.PaymentAttemptID)
			}
		}
		return err
	}); err != nil {
		return false, err
	}
	for _, id := range attempts {
		a, err := pay.GetAttempt(ctx, tenantID, id)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded || a.AmountCaptured.Minor > 0 {
			return true, nil
		}
	}
	return false, nil
}

// errAdvanceRecapped answers the payer of an advance that recapAdvance found replaced or closed (409). The amount
// changed (next, the open advance that replaced it): advance_amount_changed with its amount and payment_url, its link,
// where the page sends the payer (with checkout, the link they hold was superseded by it and no longer opens). Nothing
// is left to pay in advance (next nil: the order went to manual review, or the advance was paid or closed meanwhile):
// payment_closed, and the page shows the advance's state.
func errAdvanceRecapped(next *AdvancePayment) error {
	if next == nil {
		return apperr.Conflict("payment_closed", "this advance is no longer open: it was paid, or it is no longer asked and the shop will "+
			"contact you about this order")
	}
	e := apperr.Conflict("advance_amount_changed", fmt.Sprintf("the advance for this order changed (a payment was recorded, or the order "+
		"changed): it is now %s. Pay it on its new link", taka(next.AmountMinor, next.Currency))).
		WithMeta("amount_minor", next.AmountMinor).WithMeta("currency", next.Currency)
	if next.LinkURL != nil {
		e = e.WithMeta("payment_url", *next.LinkURL)
	}
	return e
}

// --- re-checking an open advance after a change (BUG-1014) ------------------------------------

// recheckOpenAdvance re-checks the order's open advance, if any, against the order and the settings as they are now.
// The due cap (BUG-0198) and the not-ready cap (BUG-0502) were applied only when an attempt was created, so an advance
// requested before an amendment (sales.order.amended: a pre-order line swapped in, a lower total) or before the
// merchant tightened the cap (advance_fee_goods_ready_to_ship switched off, a lower advance_fee_cap_percent_not_ready)
// kept asking its old amount until it expired. recapAdvance supersedes an advance asking too much (a new attempt at the
// capped amount with its own link and message, the old payments attempt closed) or sends the order to manual review
// (a prepayment above the cap, nothing left to collect); an advance the shopper already paid at payments is left alone.
// An advance past its expiry is left to shield.advance_expire: a new attempt would restart its clock.
func (s *service) recheckOpenAdvance(ctx context.Context, tenantID uuid.UUID, cfg Settings, orderID uuid.UUID) error {
	adv, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (AdvancePayment, error) {
		return s.st.latestAdvance(ctx, tx, orderID)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.Status != PayInitiated || !s.now().Before(adv.ExpiresAt) {
		return nil
	}
	_, _, err = s.recapAdvance(ctx, tenantID, cfg, adv)
	return err
}

// tightensNotReadyCap reports whether next lets less be taken in advance for goods not ready to ship than prev did:
// the open advances are then re-checked (job shield.advance_recheck; BUG-1014).
func tightensNotReadyCap(prev, next Settings) bool {
	return (prev.AdvanceFeeGoodsReadyToShip && !next.AdvanceFeeGoodsReadyToShip) ||
		next.AdvanceFeeCapPercentNotReady < prev.AdvanceFeeCapPercentNotReady
}

// enqueueAdvanceRecheck schedules the re-check of the tenant's open advances (one run at a time; a request while one
// runs makes one follow-up run).
func (s *service) enqueueAdvanceRecheck(ctx context.Context, tenantID uuid.UUID) error {
	tid := tenantID
	_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobAdvanceRecheck, TenantID: &tid, RunAt: s.now(),
		UniqueKey: "shield:advrecheck:" + tenantID.String(), Coalesce: true})
	return err
}

// runAdvanceRecheck re-checks every open advance of the tenant (job shield.advance_recheck, enqueued when the merchant
// tightens the not-ready cap; BUG-1014). One order failing does not stop the others; the job is retried for it.
func (s *service) runAdvanceRecheck(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("shield: advance recheck job without a tenant"))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var orderIDs []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT order_id FROM shield.advance_payments WHERE status='initiated'`)
		if err != nil {
			return err
		}
		orderIDs, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return err
	}
	var errs []error
	for _, id := range orderIDs {
		if err := s.recheckOpenAdvance(ctx, tenantID, cfg, id); err != nil && !apperr.IsNotFound(err) {
			s.d.Log.Warn("shield: re-checking an open advance failed", "order", id, "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// escalateOnReassess applies a re-assessment while a voice confirmation is still pending:
// only escalation to advance_fee is automatic (a lower score never relaxes a running verification).
func (s *service) escalateOnReassess(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, a Assessment) error {
	v, err := s.st.verification(ctx, tx, o.ID, true)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if a.Decision != contracts.DecisionAdvanceFee || (v.State != StVoicePending && v.State != StRetryWait) {
		return nil
	}
	v.AssessmentID = a.ID
	fee := int64(0)
	if a.AdvanceFeeMinor != nil {
		fee = *a.AdvanceFeeMinor
	}
	return s.enterAdvance(ctx, tx, tenantID, cfg, o, &v, fee, cfg.AdvanceFeeMode, fmt.Sprintf("shield: re-assessed risk %d after the order changed", a.Score))
}

// exhausted applies voice_exhausted_action after the last inconclusive call.
func (s *service) exhausted(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, v *Verification) error {
	v.State = StExhausted
	switch cfg.VoiceExhaustedAction {
	case ActionCancel:
		return s.reject(ctx, tx, tenantID, v, "shield: voice confirmation unanswered after the last attempt (voice_exhausted_action = cancel)")
	case ActionManualReview:
		return s.manualReview(ctx, tx, tenantID, v, fmt.Sprintf("no conclusive answer after %d calls", v.VoiceAttempts-v.VoiceAttemptBase))
	}
	o, err := s.orders()
	if err != nil {
		return err
	}
	snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, v.OrderID)
	if err != nil {
		return err
	}
	return s.enterAdvance(ctx, tx, tenantID, cfg, snap, v, 0, cfg.AdvanceFeeMode,
		fmt.Sprintf("shield: no answer after %d calls, advance fee required", v.VoiceAttempts-v.VoiceAttemptBase))
}
