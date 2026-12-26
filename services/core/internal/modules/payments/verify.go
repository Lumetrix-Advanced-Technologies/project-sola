package payments

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- pull-to-verify: applying the provider's authoritative state ----------------------------------------------------

// applyRemote moves an attempt to the provider's record (a Retrieve / Capture / Void result). It is the only
// way an attempt becomes paid: never from a client redirect.
func (s *service) applyRemote(ctx context.Context, tenantID, attemptID uuid.UUID, remote payment.Attempt) (Attempt, error) {
	var out Attempt
	var refused error // transition refused the record (ErrAmountMismatch): returned once the hold is committed
	count := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := getAttempt(ctx, tx, attemptID, true)
		if err != nil {
			return err
		}
		now := s.now()
		evs, err := s.transition(ctx, tx, tenantID, &a, remote, now)
		if errors.Is(err, contracts.ErrAmountMismatch) {
			// transition refuses before changing anything, so a is still the row this transaction locked: the hold is
			// judged and written against the very state that refused the record (no capture can slip in between)
			refused = err
			var closed bool
			count, closed, err = s.holdForReview(ctx, tx, tenantID, &a, remote, now)
			out = a
			if err != nil || !closed {
				return err
			}
			refused = nil // the record ended the attempt (refunded in full at the provider): closed, not refused
			return s.emit(ctx, tx, tenantID, a, []pendingEvent{{contracts.EventPaymentFailed, a.ID.String(), contracts.PaymentEvent{}}})
		}
		if err != nil {
			return err
		}
		a.LastSyncedAt, a.syncFailures = &now, 0
		if err := updateAttempt(ctx, tx, &a, now); err != nil {
			return err
		}
		out = a
		return s.emit(ctx, tx, tenantID, a, evs)
	})
	if err != nil {
		return out, err
	}
	if count {
		s.noteMismatch(tenantID, out, remote)
	}
	return out, refused
}

// holdForReview runs in applyRemote's transaction (row a locked) when transition refused the provider's record of a
// (a different amount or currency, or a payment without its amount), and reports whether the record is to be counted
// and logged (noteMismatch, after the commit) and whether it closed the attempt (applyRemote then emits
// payments.payment.failed). BUG-1006: the refusal rolled everything back, so the expire and reconcile jobs pulled the
// same open attempt on every run (on bKash, Nagad and SSLCommerz, which cannot void, the expire job failed for the
// tenant every minute), health counted it as overdue and payments_amount_mismatch_total counted pulls.
//
// On an OPEN attempt the record decides, and every change is audited; nothing is applied or dropped:
//   - money taken and kept (keepsMoney: a paid status other than refunded in full; a paid record without its amount
//     too, unless the provider says nothing was charged): the attempt is held for review once (failure_code
//     amount_mismatch and its pull time; audit payments.attempt.needs_review; counted once). The jobs skip it
//     (dueOpenAttempts, staleOpenAttempts, payments.due_tenants), closeOpen pulls it first on every provider, and health
//     reports it under review_attempts. It stays open: a matching record (a webhook, the merchant's sync, ops'
//     payments.reconcile_provider) still applies as usual and ends the hold (transition), and an operator who has
//     settled it with the merchant closes it (payments.resolve_review, resolveReview);
//   - money taken and refunded in full (StatusRefunded): nothing is kept against the attempt and that provider payment
//     can no longer pay it, so it closes as failed with failure_code amount_mismatch kept (audit
//     payments.attempt.review_closed, resolution refunded_at_provider). A merchant who refunds a payment of the wrong
//     amount thereby ends its review;
//   - no money taken (an unpaid record of another amount, a Stripe session with nothing to charge: BUG-0473): nothing
//     is held and a hold ends (audit payments.attempt.review_released); the attempt keeps its expiry and closes at it
//     as usual (closeOpen does not apply such a record). It is counted each time it is reported.
//
// A record of a closed attempt changes nothing and is counted each time it is reported (the jobs never pull those).
func (s *service) holdForReview(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, remote payment.Attempt, now time.Time) (count, closed bool, err error) {
	if !openStatus(a.Status) {
		return true, false, nil
	}
	held := a.held()
	after := map[string]any{"reason": failureAmountMismatch, "provider": a.Provider, "status": a.Status, "amount": a.Amount,
		"remote_status": remote.Status, "remote_amount": remote.Amount, "remote_captured": remote.AmountCaptured,
		"remote_refunded": remote.AmountRefunded}
	var action string
	switch {
	case keepsMoney(remote):
		if held {
			return false, false, nil // held already: counted once
		}
		action = "payments.attempt.needs_review"
		a.FailureCode, a.FailureMessage = failureAmountMismatch, "the provider's record disagrees with this payment (amount or currency): needs review"
		if remote.Amount.Minor <= 0 && remote.AmountCaptured.Minor <= 0 {
			a.FailureMessage = "the provider reports this payment as paid but not its amount: needs review"
		}
	case movedMoney(remote): // refunded in full at the provider
		action, closed = "payments.attempt.review_closed", true
		after["resolution"], after["was_held"] = "refunded_at_provider", held
		a.Status, a.FinishedAt = stFailed, &now
		a.FailureCode = failureAmountMismatch
		a.FailureMessage = "the provider took another amount or currency for this payment and refunded it in full"
		a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		inc(s.met.finished, a.Provider, stFailed)
	case held: // the provider no longer says money was taken
		action = "payments.attempt.review_released"
		a.FailureCode, a.FailureMessage = "", ""
	default:
		return true, false, nil
	}
	a.LastSyncedAt, a.syncFailures = &now, 0
	if err := updateAttempt(ctx, tx, a, now); err != nil {
		return false, false, err
	}
	return !held, closed, s.d.Audit.Record(ctx, tx, auditEntry(tenantID, action, "payments.attempt", a.ID.String(), nil, after))
}

// held reports whether a is an open attempt held for review (holdForReview, BUG-1006).
func (a Attempt) held() bool { return openStatus(a.Status) && a.FailureCode == failureAmountMismatch }

// noteMismatch counts and logs a provider record that disagrees with attempt a (not applied).
func (s *service) noteMismatch(tenantID uuid.UUID, a Attempt, remote payment.Attempt) {
	inc(s.met.mismatch, a.Provider)
	s.d.Log.Error("payments: provider record disagrees with the attempt; not applied", "tenant_id", tenantID, "attempt_id", a.ID,
		"provider", a.Provider, "status", a.Status, "remote_status", remote.Status, "amount", a.Amount.Minor,
		"remote_amount", remote.Amount.Minor, "remote_currency", remote.Amount.Currency, "remote_captured", remote.AmountCaptured.Minor)
}

func sanitizeMethod(pm *payment.PaymentMethod) *payment.PaymentMethod {
	if pm == nil {
		return nil
	}
	last4 := pm.Last4
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	return &payment.PaymentMethod{Type: truncate(pm.Type, 30), Brand: truncate(pm.Brand, 30), Last4: last4, ExpMonth: pm.ExpMonth, ExpYear: pm.ExpYear}
}

// statusFromAmounts is the paid status implied by the amounts (the caller handles disputes).
func statusFromAmounts(a *Attempt) string {
	switch {
	case a.AmountCaptured.Minor > 0 && a.AmountRefunded.Minor+a.AmountDisputeLost.Minor >= a.AmountCaptured.Minor:
		return stRefunded
	case a.AmountRefunded.Minor > 0:
		return stPartiallyRefunded
	}
	return stCaptured
}

// transition applies remote onto a (row locked by the caller) and returns the events it implies. Rules:
//   - amount or currency disagreeing with the attempt → ErrAmountMismatch, nothing changes (applyRemote then holds an
//     open attempt the record says money was taken on for review, in the same transaction: holdForReview); a record
//     that agrees ends such a hold;
//   - regressions are ignored (a captured attempt never goes back to requires_action);
//   - money the provider reports captured is always recorded, even after Owletly closed the attempt
//     (late capture: flagged, never silently dropped);
//   - disputes are driven by dispute events only (Stripe keeps a charge "disputed" after the dispute closes);
//   - refunded amounts beyond Owletly's record settle pending refunds first, then become provider-made refunds; the
//     provider's refunded amount never includes a lost dispute (payment.Attempt, BUG-0442), so it is compared with
//     Owletly's refunds alone.
func (s *service) transition(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, r payment.Attempt, now time.Time) ([]pendingEvent, error) {
	cur := a.Amount.Currency
	// a mismatch is counted and logged by the caller (noteMismatch, holdForReview: BUG-1006); nothing below runs
	if (r.Amount.Currency != "" && !strings.EqualFold(r.Amount.Currency, cur)) || (r.Amount.Minor > 0 && r.Amount.Minor != a.Amount.Minor) ||
		r.AmountCaptured.Minor > a.Amount.Minor {
		return nil, apperr.From(contracts.ErrAmountMismatch).WithMessage("the provider reports a different amount or currency for this payment")
	}
	// a first capture must carry its amount: a paid record with no positive amount (a Stripe Checkout Session
	// no_payment_required with amount_total 0, a wallet query without the amount) is never recorded as the full
	// attempt amount (BUG-0473)
	if paidRemote(r.Status) && a.AmountCaptured.Minor == 0 && r.Amount.Minor <= 0 && r.AmountCaptured.Minor <= 0 {
		return nil, apperr.From(contracts.ErrAmountMismatch).WithMessage("the provider reports a payment with no amount")
	}
	// the provider's record agrees again, whatever its status (an authorisation too): a review hold ends, so the jobs
	// expire, void or pull the attempt as usual (BUG-1006); the branches below may set a failure code of their own
	if a.FailureCode == failureAmountMismatch {
		a.FailureCode, a.FailureMessage = "", ""
	}
	if r.PaymentID != "" && r.PaymentID != a.ProviderRef {
		a.ProviderPaymentID = r.PaymentID
	}
	if r.ChargeID != "" {
		a.ProviderChargeID = r.ChargeID
	}
	if pm := sanitizeMethod(r.PaymentMethod); pm != nil {
		a.PaymentMethod = pm
	}
	if r.Fee != nil && strings.EqualFold(r.Fee.Currency, cur) {
		f := money.New(r.Fee.Minor, cur)
		a.Fee = &f
	}
	if r.Settlement != nil {
		a.Settlement = &contracts.Settlement{Gross: r.Settlement.Gross, Fee: r.Settlement.Fee, Net: r.Settlement.Net, ExchangeRate: r.Settlement.ExchangeRate}
	}
	var evs []pendingEvent
	finish := func(status, evType string) {
		a.Status = status
		a.FinishedAt = &now
		a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		inc(s.met.finished, a.Provider, status)
		evs = append(evs, pendingEvent{evType, a.ID.String(), contracts.PaymentEvent{}})
	}
	switch r.Status {
	case payment.StatusCreated, payment.StatusRequiresAction:
		if openStatus(a.Status) {
			if a.Status == stCreated {
				a.Status = stRequiresAction
			}
			a.FailureCode, a.FailureMessage = r.FailureCode, redactCards(r.FailureMessage) // informational: the payer may retry
		}
	case payment.StatusAuthorised:
		if a.Status == stCreated || a.Status == stRequiresAction {
			a.Status, a.AuthorisedAt = stAuthorised, &now
		}
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
		if a.AmountCaptured.Minor == 0 {
			if !openStatus(a.Status) {
				a.LateCapture = true
				inc(s.met.lateCapts, a.Provider)
				s.d.Log.Warn("payments: capture reported after the attempt was closed; recording the money", "tenant_id", tenantID,
					"attempt_id", a.ID, "provider", a.Provider, "closed_as", a.Status)
			}
			captured := r.AmountCaptured.Minor
			if captured <= 0 {
				captured = r.Amount.Minor // the provider's own amount (positive and equal to the attempt's: checked above)
			}
			a.AmountCaptured = money.New(captured, cur)
			a.CapturedAt = r.CapturedAt
			if a.CapturedAt == nil {
				a.CapturedAt = &now
			}
			a.Status, a.FinishedAt, a.FailureCode, a.FailureMessage = stCaptured, nil, "", ""
			a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
			inc(s.met.finished, a.Provider, stCaptured)
			evs = append(evs, pendingEvent{contracts.EventPaymentCaptured, a.ID.String(), contracts.PaymentEvent{}})
		} else if r.AmountCaptured.Minor > a.AmountCaptured.Minor {
			a.AmountCaptured = money.New(r.AmountCaptured.Minor, cur)
		}
		if a.Status != stDisputed {
			delta := r.AmountRefunded.Minor - a.AmountRefunded.Minor
			if delta > 0 {
				revs, err := s.settleRefunds(ctx, tx, tenantID, a, delta, now)
				if err != nil {
					return nil, err
				}
				evs = append(evs, revs...)
			}
			a.Status = statusFromAmounts(a)
			if a.Status == stRefunded && a.FinishedAt == nil {
				a.FinishedAt = &now
			}
		}
	case payment.StatusFailed:
		if openStatus(a.Status) {
			a.FailureCode, a.FailureMessage = orDefault(r.FailureCode, "failed"), redactCards(r.FailureMessage)
			if r.FailureCode == "customer_cancelled" {
				finish(stCancelled, contracts.EventPaymentCancelled)
			} else {
				finish(stFailed, contracts.EventPaymentFailed)
			}
		}
	case payment.StatusExpired:
		if openStatus(a.Status) {
			finish(stExpired, contracts.EventPaymentExpired)
		}
	case payment.StatusVoided:
		if openStatus(a.Status) {
			finish(stVoided, contracts.EventPaymentCancelled)
		}
	}
	a.recompute()
	return evs, nil
}

// settleRefunds books delta minor units refunded at the provider: Owletly's pending refunds first (oldest first),
// then the rest as a refund made outside Owletly (e.g. in the provider's dashboard).
func (s *service) settleRefunds(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, delta int64, now time.Time) ([]pendingEvent, error) {
	cur := a.Amount.Currency
	room := a.AmountCaptured.Minor - a.AmountRefunded.Minor - a.AmountDisputeLost.Minor
	if delta > room {
		delta = room
	}
	pending, err := pendingRefundsOf(ctx, tx, a.ID)
	if err != nil {
		return nil, err
	}
	var evs []pendingEvent
	for _, r := range pending {
		if delta <= 0 || r.Amount.Minor > delta {
			break
		}
		r.Status, r.UpdatedAt, r.CompletedAt = payment.RefundSucceeded, now, &now
		if err := updateRefund(ctx, tx, r); err != nil {
			return nil, err
		}
		a.AmountRefunded = money.New(a.AmountRefunded.Minor+r.Amount.Minor, cur)
		delta -= r.Amount.Minor
		inc(s.met.refunds, a.Provider, r.Status)
		rc := r.toContract()
		evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
	}
	if delta > 0 {
		seq, err := nextRefundSeq(ctx, tx, a.ID)
		if err != nil {
			return nil, err
		}
		r := Refund{ID: newID(), AttemptID: a.ID, Seq: seq, Amount: money.New(delta, cur), Status: payment.RefundSucceeded,
			Origin: originProvider, Reason: "refunded at the provider", CreatedAt: now, UpdatedAt: now, CompletedAt: &now}
		if err := insertRefund(ctx, tx, tenantID, r); err != nil {
			return nil, err
		}
		a.AmountRefunded = money.New(a.AmountRefunded.Minor+delta, cur)
		inc(s.met.refunds, a.Provider, "external")
		rc := r.toContract()
		evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
	}
	return evs, nil
}
