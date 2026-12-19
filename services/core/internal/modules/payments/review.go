package payments

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Review reason bounds (payments.resolve_review): the reason is audited and kept in the closed attempt's
// failure_message, after reviewResolvedPrefix.
const (
	reviewReasonMin      = 3
	reviewReasonMax      = 280
	reviewResolvedPrefix = "closed after review: "
)

// checkReviewReason validates the reason an operator gives for closing a held attempt: 3–280 characters, never a
// card-like number (it is stored on the attempt and audited).
func checkReviewReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	switch n := utf8.RuneCountInString(reason); {
	case n < reviewReasonMin:
		return "", apperr.Invalid("a reason is required", apperr.Field("reason", "required",
			"say how the payment of the other amount was settled with the merchant (at least 3 characters)"))
	case n > reviewReasonMax:
		return "", apperr.Invalid("reason too long", apperr.Field("reason", "too_long", "at most 280 characters"))
	case containsCardNumber(reason):
		return "", apperr.Invalid("invalid reason", apperr.Field("reason", "card_data", "must not contain a card-like number"))
	}
	return reason, nil
}

// resolveReview is the ops action payments.resolve_review (BUG-1006 review): it closes an attempt held for review
// (holdForReview: its provider says money was taken for another amount or currency, or without its amount) once an
// operator has settled that money with the merchant outside Owletly (refunded in the provider's panel, accepted
// against the order, ...). A hold otherwise ends only when the provider's record agrees, is refunded in full or no
// longer says money was taken, and a wallet's record of another amount is never corrected: without this the attempt
// stayed open and payments health degraded for good.
//
// The provider is pulled first, so a record that agrees now is applied instead (and one refunded in full or no longer
// taking money ends the hold as holdForReview says); a pull that fails (the provider unreachable, the merchant's
// credentials gone) does not stop the operator, whose decision is the point. A still-held attempt closes as failed,
// failure_code amount_mismatch kept and the reason in failure_message, payments.payment.failed is published and
// payments.attempt.review_closed audited (resolution operator, the operator from ctx). Nothing is applied, refunded or
// voided: a capture the provider reports later is recorded as a late capture, never dropped.
func (s *service) resolveReview(ctx context.Context, tenantID, id uuid.UUID, reason string) (map[string]any, error) {
	reason, err := checkReviewReason(reason)
	if err != nil {
		return nil, err
	}
	a, err := s.GetAttempt(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if !a.held() {
		return nil, apperr.Conflict("not_held_for_review", "the payment is not held for review").WithMeta("status", a.Status).
			WithMeta("failure_code", a.FailureCode)
	}
	res := map[string]any{"attempt_id": a.ID, "pulled": true}
	if _, err := s.syncAttempt(ctx, tenantID, a); err != nil && !errors.Is(err, contracts.ErrAmountMismatch) {
		res["pulled"], res["pull_error"] = false, orDefault(apperr.From(err).Code, "provider_error")
	}
	closed := false
	var out Attempt
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getAttempt(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !cur.held() { // the pull settled it: applied, closed (refunded in full) or released
			out = cur
			return nil
		}
		now := s.now()
		before := map[string]any{"status": cur.Status, "failure_code": cur.FailureCode, "failure_message": cur.FailureMessage}
		cur.Status, cur.FinishedAt = stFailed, &now
		cur.FailureMessage = truncate(reviewResolvedPrefix+redactCards(reason), 300)
		cur.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		if err := updateAttempt(ctx, tx, &cur, now); err != nil {
			return err
		}
		inc(s.met.finished, cur.Provider, stFailed)
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.attempt.review_closed", "payments.attempt", cur.ID.String(), before,
			map[string]any{"reason": failureAmountMismatch, "resolution": "operator", "note": reason, "provider": cur.Provider,
				"status": cur.Status, "amount": cur.Amount, "pulled": res["pulled"]})); err != nil {
			return err
		}
		out, closed = cur, true
		return s.emit(ctx, tx, tenantID, cur, []pendingEvent{{contracts.EventPaymentFailed, cur.ID.String(), contracts.PaymentEvent{}}})
	})
	if err != nil {
		return nil, err
	}
	// closed: by the operator's decision; otherwise the pull settled it (resolution provider_record) and status says how
	res["closed"], res["status"], res["failure_code"] = closed, out.Status, out.FailureCode
	res["resolution"] = map[bool]string{true: "operator", false: "provider_record"}[closed]
	return res, nil
}
