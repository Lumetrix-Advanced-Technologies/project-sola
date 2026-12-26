package payments

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// --- sync, capture, cancel, expire ----------------------------------------------------------------------------------

// syncAttempt pulls the provider's record of an attempt and applies it.
func (s *service) syncAttempt(ctx context.Context, tenantID uuid.UUID, a Attempt) (Attempt, error) {
	if a.ProviderRef == "" {
		return a, nil
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return a, err
	}
	remote, err := client.Retrieve(ctx, a.ProviderRef)
	if err != nil {
		inc(s.met.errors, a.Provider, "retrieve")
		s.noteSyncFailure(ctx, tenantID, a.ID)
		return a, err
	}
	return s.applyRemote(ctx, tenantID, a.ID, remote)
}

func (s *service) noteSyncFailure(ctx context.Context, tenantID, id uuid.UUID) {
	_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.attempts SET sync_failures = sync_failures + 1, last_synced_at = $2 WHERE id = $1`, id, s.now())
		return err
	})
}

// captureApproved completes an attempt the payer approved on a confirm-required provider (bKash execute),
// promptly as bKash requires. A closed attempt is never executed: it is only pulled, so no money moves after
// Owletly gave up on it.
func (s *service) captureApproved(ctx context.Context, tenantID uuid.UUID, a Attempt) (Attempt, error) {
	if !openStatus(a.Status) || a.ProviderRef == "" {
		return s.syncAttempt(ctx, tenantID, a)
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return a, err
	}
	if !client.Capabilities().ConfirmRequired && !client.Capabilities().AuthCapture {
		return s.syncAttempt(ctx, tenantID, a)
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, "capture")
	if err != nil {
		return a, err
	}
	// ConfirmOnly: this is the payer's approval (the callback hint or the payer's return; the reconcile job only pulls).
	// It executes an approved payment and stops there: a hold (bKash v2 Auth & Capture, Stripe manual capture) is never
	// taken by it however often the approval comes (BUG-0501)
	remote, err := client.Capture(ctx, payment.CaptureRequest{ID: a.ProviderRef, IdempotencyKey: key, ConfirmOnly: true})
	if err != nil {
		inc(s.met.errors, a.Provider, "capture")
		if payment.IsRetryable(err) {
			return a, err
		}
		return s.syncAttempt(ctx, tenantID, a) // rejected / invalid state: the provider's record decides
	}
	return s.applyRemote(ctx, tenantID, a.ID, remote)
}

// closeOpen closes an open attempt as `as` (cancelled or expired). Providers that cannot void (bKash v1.2.0-beta), and
// confirm-required ones whose Void releases only a hold (bKash v2: a payment the payer may still approve cannot be
// cancelled; BUG-0501), are pulled first: if the money was taken meanwhile, the capture wins. So is an attempt held for
// review on any provider (BUG-1006): its provider said money was taken, so it closes only once a pull says otherwise.
// Otherwise Owletly closes the attempt FIRST (so its own decision is not overtaken by the provider's resulting
// "expired" webhook) and then voids the hosted session (on bKash v2 only a hold); a capture the provider still reports
// afterwards is recorded as a late capture, never dropped. Only a record that took money is applied here (movedMoney),
// and one of another amount holds the attempt open for review, or closes it as failed when the money was refunded in
// full (holdForReview). A paid record without its amount holds it too, unless the provider says nothing was charged (a
// Stripe session no_payment_required: BUG-0473), which does not keep the attempt open.
func (s *service) closeOpen(ctx context.Context, tenantID uuid.UUID, a Attempt, as, reason string) (Attempt, error) {
	if !openStatus(a.Status) {
		return a, nil
	}
	var client payment.Provider
	voidable := false
	if a.ProviderRef != "" {
		var err error
		if client, err = s.clientForAttempt(ctx, tenantID, a); err != nil {
			return a, err
		}
		caps := client.Capabilities()
		voidable = caps.Void && !caps.ConfirmRequired
		if !voidable || a.held() {
			remote, err := client.Retrieve(ctx, a.ProviderRef)
			switch {
			case err != nil && apperr.IsNotFound(err):
				// the provider does not know the payment (never created there, purged, or a simulator that
				// restarted): nothing can be captured on it, so it closes like any abandoned attempt instead of
				// staying open — and the expire job failing on it — forever
				s.d.Log.Warn("payments: provider does not know the payment; closing it", "tenant_id", tenantID, "attempt_id", a.ID,
					"provider", a.Provider, "as", as)
			case err != nil:
				inc(s.met.errors, a.Provider, "retrieve")
				return a, err
			case movedMoney(remote):
				// the money moved: record it, hold it for review, or close the attempt as failed (refunded in full)
				return s.applyRemote(ctx, tenantID, a.ID, remote)
			case caps.Void && remote.Status == payment.StatusAuthorised:
				voidable = true // a hold (bKash v2): released after the attempt is closed
			}
		}
	}
	var out Attempt
	closed := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getAttempt(ctx, tx, a.ID, true)
		if err != nil {
			return err
		}
		// held for review since a was read (a concurrent pull said money was taken; this one did not pull it): left open
		if !openStatus(cur.Status) || (cur.held() && !a.held()) {
			out = cur
			return nil
		}
		now := s.now()
		if cur.held() { // pulled first: its provider no longer says money was taken, or does not know it (BUG-1006)
			cur.FailureCode, cur.FailureMessage = "", ""
			if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.attempt.review_released", "payments.attempt", cur.ID.String(), nil,
				map[string]any{"reason": failureAmountMismatch, "provider": cur.Provider, "status": cur.Status, "amount": cur.Amount, "closed_as": as})); err != nil {
				return err
			}
		}
		evType := contracts.EventPaymentExpired
		if as == stCancelled {
			evType = contracts.EventPaymentCancelled
			cur.FailureCode = "cancelled"
			cur.FailureMessage = truncate(redactCards(reason), 300)
		}
		cur.Status, cur.FinishedAt = as, &now
		cur.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		if err := updateAttempt(ctx, tx, &cur, now); err != nil {
			return err
		}
		inc(s.met.finished, cur.Provider, as)
		out, closed = cur, true
		return s.emit(ctx, tx, tenantID, cur, []pendingEvent{{evType, cur.ID.String(), contracts.PaymentEvent{}}})
	})
	if err != nil || !closed || client == nil || !voidable {
		return out, err
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, "void")
	if err != nil {
		return out, err
	}
	remote, verr := client.Void(ctx, payment.VoidRequest{ID: a.ProviderRef, Reason: "abandoned", IdempotencyKey: key})
	if verr != nil && !payment.IsRetryable(verr) {
		remote, verr = client.Retrieve(ctx, a.ProviderRef) // already paid or already closed: pull
	}
	if verr != nil {
		inc(s.met.errors, a.Provider, "void")
		s.d.Log.Warn("payments: could not void the hosted session; it expires at the provider", "tenant_id", tenantID,
			"attempt_id", a.ID, "code", apperr.From(verr).Code)
		return out, nil
	}
	if movedMoney(remote) {
		return s.applyRemote(ctx, tenantID, a.ID, remote)
	}
	return out, nil
}

func paidRemote(status string) bool {
	switch status {
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
		return true
	}
	return false
}

// movedMoney reports whether the provider's record says money was taken: a paid status, with a positive amount or
// with none at all, unless the provider says nothing was charged (payment.Attempt.NothingCharged: a Stripe Checkout
// Session no_payment_required, amount_total 0; BUG-0473). A bKash, Nagad or SSLCommerz query that answers paid without
// a usable amount says the money was taken, only not how much: it is never closed over (BUG-1006 review). An unpaid
// record is not (an authorisation is released by closeOpen's void).
func movedMoney(r payment.Attempt) bool {
	return paidRemote(r.Status) && (r.Amount.Minor > 0 || r.AmountCaptured.Minor > 0 || !r.NothingCharged)
}

// keepsMoney reports whether the provider's record says money was taken and not all given back: movedMoney, except a
// payment refunded in full (StatusRefunded). A disagreeing record that keeps money holds its attempt for review
// (holdForReview, BUG-1006).
func keepsMoney(r payment.Attempt) bool {
	return movedMoney(r) && r.Status != payment.StatusRefunded
}

// CancelAttempt implements contracts.Payments.
func (s *service) CancelAttempt(ctx context.Context, tenantID, id uuid.UUID, reason string) (Attempt, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Attempt{}, err
	}
	a, err := s.GetAttempt(ctx, tenantID, id)
	if err != nil {
		return Attempt{}, err
	}
	if paidStatus(a.Status) || a.Status == stRefunded {
		return a, contracts.ErrPaymentNotCancellable
	}
	out, err := s.closeOpen(ctx, tenantID, a, stCancelled, orDefault(reason, "cancelled"))
	if err != nil {
		return Attempt{}, err
	}
	if paidStatus(out.Status) {
		return out, contracts.ErrPaymentNotCancellable
	}
	return out, nil
}

// expireDue closes every open attempt of the tenant past its expiry.
func (s *service) expireDue(ctx context.Context, tenantID uuid.UUID) (int, error) {
	return s.expireDueAt(ctx, tenantID, s.now())
}

// expireDueAt closes every open attempt of the tenant that is past its expiry at `at` (now, or the dev/test as_of
// of the ops action payments.expire_attempts).
func (s *service) expireDueAt(ctx context.Context, tenantID uuid.UUID, at time.Time) (int, error) {
	due, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Attempt, error) {
		return dueOpenAttempts(ctx, tx, at, 200)
	})
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, a := range due {
		out, err := s.closeOpen(ctx, tenantID, a, stExpired, "expired")
		// the provider's record disagrees (BUG-1006): not a failure of the job. An attempt it holds for review stays open
		// and is not expired over it; one closed before a later pull disagreed (a provider that voids), or closed as
		// failed because the provider refunded the other amount in full, is counted
		if err != nil && !errors.Is(err, contracts.ErrAmountMismatch) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !openStatus(out.Status) {
			n++
		}
	}
	return n, firstErr
}
