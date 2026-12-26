package payments

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- refunds --------------------------------------------------------------------------------------------------------

// Refund implements contracts.Payments: refunds amount of a captured attempt through its provider. One pending
// refund per attempt, and one provider call at a time for it (sendRefund claims it). A refund whose call never reached
// the provider is retried by the reconcile job; one whose answer was lost is sent again only to a provider that honours
// its key "…:refund-<seq>" (Capabilities.RefundIdempotent), and handed to the merchant otherwise (bKash, BUG-1002).
//
// A provider without a refund API (Capabilities.ManualRefunds: Nagad) is never called: the refund is recorded as a
// PENDING manual refund (origin manual) — the merchant refunds the payer in the provider's merchant panel, then
// confirms it here with the provider's reference (ConfirmManualRefund; payments.payment.refunded follows, so books,
// sales and shield record it like any refund) or cancels it (CancelManualRefund). Partial amounts are accepted (the
// merchant enters the amount in the panel; whether Nagad's panel allows partial refunds is not verified).
func (s *service) Refund(ctx context.Context, tenantID, attemptID uuid.UUID, amount money.Amount, reason, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagRefunds) {
		return Refund{}, contracts.ErrPaymentRefundsDisabled
	}
	amount.Currency = strings.ToUpper(strings.TrimSpace(amount.Currency))
	if amount.Minor <= 0 {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "must be > 0"))
	}
	reason = truncate(redactCards(strings.TrimSpace(reason)), 300)
	a, err := s.GetAttempt(ctx, tenantID, attemptID)
	if err != nil {
		return Refund{}, err
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return Refund{}, err
	}
	manual := client.Capabilities().ManualRefunds
	var r Refund
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err = getAttempt(ctx, tx, attemptID, true)
		if err != nil {
			return err
		}
		if !paidStatus(a.Status) || a.Status == stDisputed {
			return apperr.From(contracts.ErrPaymentNotRefundable).WithMessage("payment attempt is %s; only captured payments can be refunded", a.Status)
		}
		if !strings.EqualFold(amount.Currency, a.Amount.Currency) {
			return apperr.Invalid("invalid refund", apperr.Field("amount.currency", "currency_mismatch", "refund in the payment currency ("+a.Amount.Currency+")"))
		}
		pending, err := pendingRefundsOf(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			return contracts.ErrRefundInProgress
		}
		if amount.Minor > a.AmountRefundable.Minor {
			return apperr.From(contracts.ErrRefundExceedsCaptured).WithMessage("at most %s can still be refunded", a.AmountRefundable.Format()).
				WithMeta("refundable", a.AmountRefundable)
		}
		if amount.Minor < a.AmountRefundable.Minor && !client.Capabilities().RefundPartial && !manual {
			return apperr.From(payment.ErrNotSupported).WithMessage("%s does not support partial refunds", a.Provider)
		}
		seq, err := nextRefundSeq(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		now := s.now()
		r = Refund{ID: newID(), AttemptID: a.ID, Seq: seq, Amount: money.New(amount.Minor, a.Amount.Currency), Status: payment.RefundPending,
			Origin: originOwletly, Reason: reason, RequestedBy: truncate(actor, 200), CreatedAt: now, UpdatedAt: now}
		action := "payments.refund.requested"
		if manual {
			r.Origin, action = originManual, "payments.refund.manual_required"
		}
		if err := insertRefund(ctx, tx, tenantID, r); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, action, "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "seq": seq, "provider": a.Provider, "origin": r.Origin}))
	})
	if err != nil {
		return Refund{}, err
	}
	if manual {
		inc(s.met.refunds, a.Provider, "manual_required")
		return r, nil
	}
	return s.sendRefund(ctx, tenantID, a, r, client)
}

// errNotManualRefund: confirm / cancel of a refund that is not a pending manual refund (409).
var errNotManualRefund = apperr.Conflict("refund_not_manual_pending", "only a pending manual refund can be confirmed or cancelled")

// manualRefund reads a refund for confirm / cancel: it must be a manual refund; pending, or already in the state the
// caller asks for (idempotent replay → done true).
func (s *service) manualRefund(ctx context.Context, tenantID, refundID uuid.UUID, want string) (Refund, bool, error) {
	var r Refund
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = getRefund(ctx, tx, refundID, false)
		return err
	})
	if err != nil {
		return Refund{}, false, err
	}
	switch {
	case r.Origin != originManual:
		return r, false, errNotManualRefund
	case r.Status == want:
		return r, true, nil
	case r.Status != payment.RefundPending:
		return r, false, apperr.From(errNotManualRefund).WithMessage("this manual refund is already %s", r.Status)
	}
	return r, false, nil
}

// ConfirmManualRefund records that the merchant made a pending manual refund in the provider's merchant panel
// (providers without a refund API: Nagad). externalRef is the provider's reference of that refund (required,
// e.g. the Nagad transaction id). The attempt's refunded amount moves and payments.payment.refunded is published
// (origin manual, external_ref) — books posts the refund, sales and shield apply it. Idempotent: confirming a
// confirmed refund returns it unchanged.
func (s *service) ConfirmManualRefund(ctx context.Context, tenantID, refundID uuid.UUID, externalRef, note, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	ref := strings.TrimSpace(externalRef)
	if ref == "" || len(ref) > 100 || containsCardNumber(ref) {
		return Refund{}, apperr.Invalid("invalid confirmation", apperr.Field("external_ref", "invalid",
			"the provider's reference of the refund made in its merchant panel (1–100 characters, never a card number)"))
	}
	note = truncate(redactCards(strings.TrimSpace(note)), 300)
	r, done, err := s.manualRefund(ctx, tenantID, refundID, payment.RefundSucceeded)
	if err != nil || done {
		return r, err
	}
	s.manualWindow(r.ID)
	settled, err := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{ID: ref, Status: payment.RefundSucceeded})
	if err != nil {
		return Refund{}, err
	}
	if !settled {
		return s.settledMeanwhile(ctx, tenantID, r.ID, payment.RefundSucceeded)
	}
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, "payments.refund.manual_confirmed", "payments.attempt", r.AttemptID.String(), nil,
		map[string]any{"refund_id": r.ID, "amount": r.Amount, "external_ref": ref, "note": note, "confirmed_by": truncate(actor, 200)})); err != nil {
		return Refund{}, err
	}
	inc(s.met.refunds, "manual", "confirmed")
	return s.refundByID(ctx, tenantID, r.ID)
}

// CancelManualRefund withdraws a pending manual refund the merchant will not make (the attempt can be refunded again
// later). Idempotent.
func (s *service) CancelManualRefund(ctx context.Context, tenantID, refundID uuid.UUID, reason, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	reason = truncate(redactCards(strings.TrimSpace(reason)), 300)
	r, done, err := s.manualRefund(ctx, tenantID, refundID, payment.RefundFailed)
	if err != nil || done {
		return r, err
	}
	s.manualWindow(r.ID)
	settled, err := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{Status: payment.RefundFailed, FailureCode: "manual_refund_cancelled"})
	if err != nil {
		return Refund{}, err
	}
	if !settled {
		return s.settledMeanwhile(ctx, tenantID, r.ID, payment.RefundFailed)
	}
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, "payments.refund.manual_cancelled", "payments.attempt", r.AttemptID.String(), nil,
		map[string]any{"refund_id": r.ID, "amount": r.Amount, "reason": reason, "cancelled_by": truncate(actor, 200)})); err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// manualWindow runs the test hook between a manual refund's read and its finishRefund (BUG-0547).
func (s *service) manualWindow(refundID uuid.UUID) {
	if s.beforeManualFinish != nil {
		s.beforeManualFinish(refundID)
	}
}

// settledMeanwhile answers a confirm or cancel whose manual refund another request (a concurrent confirm or cancel,
// or a provider pull settling pending refunds) settled between manualRefund's read and finishRefund's lock: this call
// changed nothing, so it records no audit entry and no metric (BUG-0547). The refund is returned unchanged when it ended
// as this call wanted (idempotent, like a replay); otherwise 409 refund_not_manual_pending, never a confirmation of a
// cancelled refund or the reverse.
func (s *service) settledMeanwhile(ctx context.Context, tenantID, refundID uuid.UUID, want string) (Refund, error) {
	r, err := s.refundByID(ctx, tenantID, refundID)
	if err != nil {
		return Refund{}, err
	}
	if r.Status != want {
		return Refund{}, apperr.From(errNotManualRefund).WithMessage("this manual refund was settled meanwhile and is %s", r.Status).
			WithMeta("status", r.Status)
	}
	return r, nil
}

func (s *service) refundByID(ctx context.Context, tenantID, id uuid.UUID) (Refund, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Refund, error) {
		return getRefund(ctx, tx, id, false)
	})
}

// refundInFlight is how long a refund's provider call may take, answer recorded, before its claim (sending_since) is
// taken for a call that ended without its answer recorded (a crash, a failed write). bKash's refund is three calls of
// at most 10 s each (verify, token, refund); Stripe's and SSLCommerz's are one. BUG-1002.
const refundInFlight = 5 * time.Minute

// refundClaim is what claimRefund found.
type refundClaim int

const (
	claimSend    refundClaim = iota // claimed by this caller: call the provider
	claimBusy                       // another caller's provider call is under way: leave it to that caller
	claimSettled                    // settled or handed to the merchant meanwhile: nothing to send
	claimLost                       // a call ended without its answer recorded, on a provider without refund idempotency
)

// claimRefund claims a pending refund for one provider call: sending_since is set under the row's lock, so two callers
// (Refund and the ops reconcile action, a slow call and the reconcile job) never send one refund at once. A claim older
// than refundInFlight belongs to a call that ended without its answer recorded: a provider that honours the refund's
// idempotency key gets it again (claimSend), any other may have made the refund (claimLost). BUG-1002.
func (s *service) claimRefund(ctx context.Context, tenantID, id uuid.UUID, idempotent bool) (refundClaim, time.Time, error) {
	how, now := claimSend, s.now().Truncate(time.Microsecond) // as stored, so releaseRefund matches it
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var status, origin string
		var since *time.Time
		err := tx.QueryRow(ctx, `SELECT status, origin, sending_since FROM payments.refunds WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &origin, &since)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("refund", id)
		}
		switch {
		case err != nil:
			return err
		case status != payment.RefundPending || origin == originManual:
			how = claimSettled
		case since != nil && since.After(now.Add(-refundInFlight)):
			how = claimBusy
		case since != nil && !idempotent:
			how = claimLost
		default:
			_, err = tx.Exec(ctx, `UPDATE payments.refunds SET sending_since = $2, updated_at = $2 WHERE id = $1`, id, now)
		}
		return err
	})
	return how, now, err
}

// releaseRefund ends this caller's claim on a refund whose call did not reach the provider (or reached one that honours
// its key), so the reconcile job sends it again; a claim taken since by another caller is left alone.
func (s *service) releaseRefund(ctx context.Context, tenantID, id uuid.UUID, since time.Time) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.refunds SET sending_since = NULL WHERE id = $1 AND sending_since = $2`, id, since)
		return err
	})
}

// sendRefund calls the provider for a pending refund and records the outcome. A refund the provider already accepted
// (it has the provider's refund id) on a provider that reports refunds asynchronously (payment.RefundQuerier:
// SSLCommerz) is polled for its status instead of being sent again.
//
// Sending never refunds twice (BUG-1002). The refund is claimed first (claimRefund): a refund another caller is sending
// is left to it, and only one call is ever under way. A retryable error releases the claim and the refund stays pending
// for the reconcile job, which sends it again with the same key: safe because an adapter answers a retryable error only
// when the call did not reach the provider, or reached one that honours the key (Stripe's idempotency key, SSLCommerz's
// refund_trans_id). bKash takes no key: its adapter answers a call that may have reached bKash as
// payment.RefundOutcomeUnknown, and the refund goes to the merchant (refundToMerchant). An answer that could not be
// recorded (a failed write, a crash before it) leaves the claim: once refundInFlight has passed, the reconcile job sends
// the refund again to an idempotent provider and hands it to the merchant otherwise.
func (s *service) sendRefund(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, client payment.Provider) (Refund, error) {
	if q, ok := payment.AsRefundQuerier(client); ok && r.ProviderRefundID != "" && r.Status == payment.RefundPending {
		return s.pollRefund(ctx, tenantID, a, r, q)
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, fmt.Sprintf("refund-%d", r.Seq))
	if err != nil {
		return Refund{}, err
	}
	ref := a.ProviderPaymentID
	if ref == "" || a.Provider == countrypack.ProviderBkash {
		ref = a.ProviderRef
	}
	how, since, err := s.claimRefund(ctx, tenantID, r.ID, client.Capabilities().RefundIdempotent)
	switch {
	case err != nil:
		return Refund{}, err
	case how == claimLost:
		// an earlier call may have made it (its answer was never recorded) and this provider takes no idempotency key
		return s.refundToMerchant(ctx, tenantID, a, r, payment.RefundOutcomeUnknown)
	case how != claimSend:
		return s.refundByID(ctx, tenantID, r.ID) // another caller is sending it, or it was settled meanwhile
	}
	pr, err := client.Refund(ctx, payment.RefundRequest{PaymentID: ref, Amount: r.Amount, Reason: r.Reason, IdempotencyKey: key,
		Metadata: map[string]string{"owletly_refund": r.ID.String()}})
	// the provider may have acted on it: its answer is recorded even when the caller has gone away meanwhile, or a bKash
	// refund whose answer was lost (the caller's own timeout) would wait for the claim to expire instead of going to the
	// merchant at once (BUG-1002)
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		inc(s.met.errors, a.Provider, "refund")
		if payment.IsRetryable(err) {
			if rerr := s.releaseRefund(ctx, tenantID, r.ID, since); rerr != nil { // the claim then expires by itself
				s.d.Log.Error("payments: releasing a refund's claim", "tenant_id", tenantID, "refund_id", r.ID, "err", rerr)
			}
			return r, nil // stays pending: the reconcile job retries with the same key
		}
		e := apperr.From(err)
		if _, ferr := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{Status: payment.RefundFailed, FailureCode: orDefault(e.Code, "refund_failed")}); ferr != nil {
			return Refund{}, ferr
		}
		return Refund{}, err
	}
	if pr.Status == payment.RefundPending && pr.ID == "" &&
		(pr.FailureCode == payment.RefundReferenceLost || pr.FailureCode == payment.RefundOutcomeUnknown) {
		return s.refundToMerchant(ctx, tenantID, a, r, pr.FailureCode)
	}
	if _, err := s.finishRefund(ctx, tenantID, r.ID, pr); err != nil {
		// the claim stays: the reconcile job decides once refundInFlight has passed (see above). The provider's reference
		// is logged for the merchant or an operator who looks for the refund in the provider's panel
		s.d.Log.Error("payments: the provider answered a refund but its answer could not be recorded", "tenant_id", tenantID,
			"attempt_id", a.ID, "refund_id", r.ID, "provider", a.Provider, "provider_refund_id", pr.ID, "status", pr.Status, "err", err)
		return Refund{}, err
	}
	var out Refund
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		out, err = getRefund(ctx, tx, r.ID, false)
		return err
	})
	if out.Status == payment.RefundFailed {
		return out, apperr.Unprocessable("refund_failed", "the payment provider declined the refund").WithMeta("failure_code", out.FailureCode)
	}
	return out, err
}

// refundToMerchant hands a pending refund whose state only the provider's merchant panel can tell to the merchant: one
// the provider accepted WITHOUT its refund reference (payment.RefundReferenceLost: SSLCommerz answers a retry of a refund
// whose first answer was lost with "processing" and no refund_ref_id), so its status can never be asked; or one whose
// call failed after it may have reached a provider without refund idempotency, or ended without its answer recorded
// (payment.RefundOutcomeUnknown: bKash, BUG-1002), so sending it again could refund twice. It becomes a pending MANUAL
// refund, its claim ended — never re-sent (the reconcile job skips manual refunds), shown with Confirm / Cancel. The
// merchant checks the refund in the provider's merchant panel and confirms it with the provider's reference
// (ConfirmManualRefund: payments.payment.refunded follows) or cancels it when the provider shows none. Audited as
// payments.refund.manual_required with why as its reason. Review 2026-12-03.
func (s *service) refundToMerchant(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, why string) (Refund, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getRefund(ctx, tx, r.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != payment.RefundPending || cur.Origin == originManual || cur.ProviderRefundID != "" {
			return nil // settled, handed over or polled meanwhile
		}
		if _, err := tx.Exec(ctx, `UPDATE payments.refunds SET origin = $2, sending_since = NULL, updated_at = $3
			WHERE id = $1 AND status = 'pending'`, r.ID, originManual, s.now()); err != nil {
			return err
		}
		inc(s.met.refunds, a.Provider, "manual_required")
		s.d.Log.Warn("payments: the provider's answer to a refund was lost; the merchant confirms it from the provider's panel",
			"tenant_id", tenantID, "attempt_id", a.ID, "refund_id", r.ID, "provider", a.Provider, "reason", why)
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.refund.manual_required", "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "seq": r.Seq, "provider": a.Provider, "origin": originManual,
				"reason": why}))
	})
	if err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// pollRefund asks the provider for the status of an accepted, still pending refund and records a final answer.
func (s *service) pollRefund(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, q payment.RefundQuerier) (Refund, error) {
	pr, err := q.RefundStatus(ctx, r.ProviderRefundID)
	if err != nil {
		inc(s.met.errors, a.Provider, "refund_status")
		if payment.IsRetryable(err) {
			return r, nil // stays pending: the reconcile job asks again
		}
		return r, err
	}
	if pr.Status == payment.RefundPending {
		_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { // touch it so the reconcile job asks again later, not at once
			_, err := tx.Exec(ctx, `UPDATE payments.refunds SET updated_at = $2 WHERE id = $1 AND status = 'pending'`, r.ID, s.now())
			return err
		})
		return r, nil
	}
	pr.ID = ""
	if _, err := s.finishRefund(ctx, tenantID, r.ID, pr); err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// finishRefund records the provider's answer for a refund (a webhook may have settled it already). settled is true only
// when this call moved the refund out of pending; a refund settled meanwhile (by a webhook, a pull, or a concurrent
// manual confirm or cancel) is left as it is (BUG-0547).
func (s *service) finishRefund(ctx context.Context, tenantID, refundID uuid.UUID, pr payment.Refund) (settled bool, err error) {
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		settled = false
		r, err := getRefund(ctx, tx, refundID, false)
		if err != nil {
			return err
		}
		a, err := getAttempt(ctx, tx, r.AttemptID, true)
		if err != nil {
			return err
		}
		if r, err = getRefund(ctx, tx, refundID, true); err != nil {
			return err
		}
		now := s.now()
		if r.Status != payment.RefundPending { // settled already (a webhook, a pull, a concurrent manual confirm or cancel)
			// only a reference it lacks is recorded, from an answer that agrees with how it ended. A MANUAL refund never
			// takes the reference of a confirm that lost the race (to a cancel, another confirm or a provider pull
			// settling pending refunds): that call changed nothing and is not audited, like a confirm of a refund
			// already settled when it was read (BUG-0547)
			if pr.ID == "" || r.ProviderRefundID != "" || r.Origin == originManual ||
				(pr.Status != r.Status && pr.Status != payment.RefundPending) {
				return nil
			}
			r.ProviderRefundID, r.UpdatedAt = truncate(pr.ID, 200), now
			return updateRefund(ctx, tx, r)
		}
		if pr.ID != "" && r.ProviderRefundID == "" {
			r.ProviderRefundID = truncate(pr.ID, 200)
		}
		var evs []pendingEvent
		switch pr.Status {
		case payment.RefundSucceeded:
			room := a.AmountCaptured.Minor - a.AmountRefunded.Minor - a.AmountDisputeLost.Minor
			if r.Amount.Minor > room {
				return apperr.From(contracts.ErrRefundExceedsCaptured).WithMessage("refund exceeds what remains captured")
			}
			r.Status, r.CompletedAt = payment.RefundSucceeded, &now
			a.AmountRefunded = money.New(a.AmountRefunded.Minor+r.Amount.Minor, a.Amount.Currency)
			if a.Status != stDisputed {
				a.Status = statusFromAmounts(&a)
				if a.Status == stRefunded {
					a.FinishedAt = &now
				}
			}
			a.recompute()
			if err := updateAttempt(ctx, tx, &a, now); err != nil {
				return err
			}
			rc := r.toContract()
			rc.Status = r.Status
			evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
		case payment.RefundFailed:
			r.Status, r.FailureCode, r.CompletedAt = payment.RefundFailed, orDefault(pr.FailureCode, "refund_failed"), &now
		}
		r.UpdatedAt = now
		if err := updateRefund(ctx, tx, r); err != nil {
			return err
		}
		inc(s.met.refunds, a.Provider, r.Status)
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.refund."+r.Status, "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "status": r.Status, "failure_code": r.FailureCode})); err != nil {
			return err
		}
		settled = r.Status != payment.RefundPending
		return s.emit(ctx, tx, tenantID, a, evs)
	})
	if err != nil {
		return false, err
	}
	return settled, nil
}

// retryPendingRefunds sends stale pending refunds again through sendRefund, with the same idempotency key. Manual
// refunds and refunds whose provider call is still under way (claimed less than refundInFlight ago, even with cutoff
// now: the ops action) are left alone. A refund whose call ended without its answer recorded is sent again only to a
// provider that honours the key; on bKash sendRefund hands it to the merchant instead (BUG-1002).
func (s *service) retryPendingRefunds(ctx context.Context, tenantID uuid.UUID, cutoff time.Time) (int, error) {
	pending, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Refund, error) {
		return stalePendingRefunds(ctx, tx, cutoff, s.now().Add(-refundInFlight), 50)
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range pending {
		a, err := s.GetAttempt(ctx, tenantID, r.AttemptID)
		if err != nil {
			continue
		}
		client, err := s.clientForAttempt(ctx, tenantID, a)
		if err != nil {
			continue
		}
		if _, err := s.sendRefund(ctx, tenantID, a, r, client); err == nil {
			n++
		}
	}
	return n, nil
}
