package shield

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// ---------------------------------------------------------------------------------------------
// advance payments
// ---------------------------------------------------------------------------------------------

const advanceCols = `id, verification_id, order_id, attempt, provider, amount_minor, currency, mode, provider_payment_id, payment_url,
	link_url, link_jti, status, trx_id, failure_code, paid_amount_minor, unallocated, expires_at, paid_at, refunded_at, refund_ref,
	notified_at, reminded_at, return_url, refund_started_at, refunded_amount_minor, created_at, updated_at, rail, payment_attempt_id,
	refund_due_at, refund_due_reason`

func scanAdvance(row pgx.Row) (AdvancePayment, error) {
	var p AdvancePayment
	err := row.Scan(&p.ID, &p.VerificationID, &p.OrderID, &p.Attempt, &p.Provider, &p.AmountMinor, &p.Currency, &p.Mode,
		&p.ProviderPaymentID, &p.PaymentURL, &p.LinkURL, &p.LinkJTI, &p.Status, &p.TrxID, &p.FailureCode, &p.PaidAmountMinor,
		&p.Unallocated, &p.ExpiresAt, &p.PaidAt, &p.RefundedAt, &p.RefundRef, &p.NotifiedAt, &p.RemindedAt, &p.ReturnURL,
		&p.RefundStartedAt, &p.RefundedAmountMinor, &p.CreatedAt, &p.UpdatedAt, &p.Rail, &p.PaymentAttemptID, &p.RefundDueAt,
		&p.RefundDueReason)
	p.Currency = strings.TrimSpace(p.Currency)
	return p, err
}

func (store) insertAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p AdvancePayment) error {
	rail := p.Rail
	if rail == "" {
		rail = RailPayments
	}
	_, err := tx.Exec(ctx, `INSERT INTO shield.advance_payments (id, tenant_id, verification_id, order_id, attempt, provider,
		amount_minor, currency, mode, provider_payment_id, payment_url, link_url, link_jti, status, expires_at, created_at, updated_at,
		rail, payment_attempt_id, notified_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$16,$17,$18,$19)`,
		p.ID, tenantID, p.VerificationID, p.OrderID, p.Attempt, p.Provider, p.AmountMinor, p.Currency, p.Mode, p.ProviderPaymentID,
		p.PaymentURL, p.LinkURL, p.LinkJTI, p.Status, p.ExpiresAt, p.CreatedAt, rail, p.PaymentAttemptID, p.NotifiedAt)
	return err
}

func (store) advance(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (AdvancePayment, error) {
	q := `SELECT ` + advanceCols + ` FROM shield.advance_payments WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	p, err := scanAdvance(tx.QueryRow(ctx, q, id))
	return p, notFound(err, "advance payment", id)
}

func (store) advanceByProviderID(ctx context.Context, tx pgx.Tx, provider, paymentID string) (AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments
		WHERE provider=$1 AND provider_payment_id=$2 FOR UPDATE`, provider, paymentID))
	return p, notFound(err, "advance payment", paymentID)
}

func (store) latestAdvance(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE order_id=$1
		ORDER BY attempt DESC LIMIT 1`, orderID))
	return p, notFound(err, "advance payment for order", orderID)
}

func (store) paidAdvance(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE order_id=$1
		AND status IN ('paid','refunded') AND NOT unallocated LIMIT 1`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// heldAdvances is what the order's unallocated (late / duplicate / mismatching) advances still hold, net of
// refunds: money owed back to the shopper (or applied on reinstatement), not a payment of the order (BUG-0199).
func (store) heldAdvances(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (int64, error) {
	rows, err := tx.Query(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE order_id=$1
		AND status IN ('paid','refunded') AND unallocated`, orderID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var held int64
	for rows.Next() {
		p, err := scanAdvance(rows)
		if err != nil {
			return 0, err
		}
		held += p.NetPaid()
	}
	return held, rows.Err()
}

// latestUnallocatedAdvance returns (and locks) the order's most recent unallocated paid advance
// that was not refunded (a late payment), nil when there is none.
func (store) latestUnallocatedAdvance(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE order_id=$1
		AND status = 'paid' AND unallocated AND refund_started_at IS NULL ORDER BY paid_at DESC, attempt DESC LIMIT 1 FOR UPDATE`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

func (store) maxAdvanceAttempt(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(attempt),0) FROM shield.advance_payments WHERE order_id=$1`, orderID).Scan(&n)
	return n, err
}

func (store) updateAdvance(ctx context.Context, tx pgx.Tx, p *AdvancePayment, now time.Time) error {
	p.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET provider_payment_id=$2, payment_url=$3, link_url=$4, link_jti=$5,
		status=$6, trx_id=$7, failure_code=$8, paid_amount_minor=$9, unallocated=$10, expires_at=$11, paid_at=$12, refunded_at=$13,
		refund_ref=$14, notified_at=$15, reminded_at=$16, return_url=$17, provider=$18, updated_at=$19, refund_started_at=$20,
		refunded_amount_minor=$21, payment_attempt_id=$22, refund_due_at=$23, refund_due_reason=$24 WHERE id=$1`,
		p.ID, p.ProviderPaymentID, p.PaymentURL, p.LinkURL, p.LinkJTI, p.Status, p.TrxID, p.FailureCode, p.PaidAmountMinor,
		p.Unallocated, p.ExpiresAt, p.PaidAt, p.RefundedAt, p.RefundRef, p.NotifiedAt, p.RemindedAt, p.ReturnURL, p.Provider, now,
		p.RefundStartedAt, p.RefundedAmountMinor, p.PaymentAttemptID, p.RefundDueAt, p.RefundDueReason)
	return err
}

// NetPaid is what the customer still has on the advance: paid − refunded (0 when fully refunded).
func (p AdvancePayment) NetPaid() int64 {
	if p.PaidAmountMinor == nil {
		return 0
	}
	paid := *p.PaidAmountMinor
	switch {
	case p.RefundedAmountMinor != nil:
		paid -= *p.RefundedAmountMinor
	case p.Status == PayRefunded: // refunded before refunded_amount_minor existed: the whole amount
		paid = 0
	}
	return max(paid, 0)
}

// --- payments attempts (rail payments: every contracts.Payments attempt of an advance attempt) ---

// advanceAttempt is a row of shield.advance_payment_attempts.
type advanceAttempt struct {
	AdvanceID        uuid.UUID
	PaymentAttemptID uuid.UUID
	Seq              int
	Provider         string
}

// insertAdvanceAttempt records a payments attempt created for an advance (idempotent per attempt id).
func (store) insertAdvanceAttempt(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, a advanceAttempt, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.advance_payment_attempts (id, tenant_id, advance_id, order_id, payment_attempt_id, seq,
		provider, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (tenant_id, payment_attempt_id) DO NOTHING`,
		ids.New(), tenantID, adv.ID, adv.OrderID, a.PaymentAttemptID, a.Seq, a.Provider, now)
	return err
}

// advanceAttemptsOf lists the payments attempts of an advance attempt, oldest first.
func (store) advanceAttemptsOf(ctx context.Context, tx pgx.Tx, advanceID uuid.UUID) ([]advanceAttempt, error) {
	return db.All(ctx, tx, func(row pgx.Row) (a advanceAttempt, err error) {
		err = row.Scan(&a.AdvanceID, &a.PaymentAttemptID, &a.Seq, &a.Provider)
		return a, err
	}, `SELECT advance_id, payment_attempt_id, seq, provider FROM shield.advance_payment_attempts
		WHERE advance_id=$1 ORDER BY seq`, advanceID)
}

// nextAdvanceAttemptSeq is the next attempt number of an advance (1 for the first).
func (store) nextAdvanceAttemptSeq(ctx context.Context, tx pgx.Tx, advanceID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(seq),0)+1 FROM shield.advance_payment_attempts WHERE advance_id=$1`, advanceID).Scan(&n)
	return n, err
}

// advanceByPaymentAttempt finds (and locks) the advance a payments attempt belongs to: the row that holds it
// (a paid advance, or a duplicate payment kept as its own unallocated row) first, else the attempt it was created for.
func (store) advanceByPaymentAttempt(ctx context.Context, tx pgx.Tx, attemptID uuid.UUID) (AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE payment_attempt_id=$1 FOR UPDATE`, attemptID))
	if errors.Is(err, pgx.ErrNoRows) {
		p, err = scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE id = (
			SELECT advance_id FROM shield.advance_payment_attempts WHERE payment_attempt_id=$1) FOR UPDATE`, attemptID))
	}
	return p, notFound(err, "advance payment", attemptID)
}

// refundableAdvances returns (and locks) the order's advances that still hold the shopper's money (paid, net of
// refunds, allocated or not).
func (store) refundableAdvances(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]AdvancePayment, error) {
	rows, err := tx.Query(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE order_id=$1 AND status IN ('paid','refunded')
		ORDER BY attempt FOR UPDATE`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AdvancePayment
	for rows.Next() {
		p, err := scanAdvance(rows)
		if err != nil {
			return nil, err
		}
		if p.NetPaid() > 0 {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// --- wallet payments (every payment created for an advance attempt) ---------------------------

// insertWalletPayment records a wallet payment of an advance attempt (idempotent).
func (store) insertWalletPayment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, provider, paymentID string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.wallet_payments (id, tenant_id, advance_id, order_id, provider, provider_payment_id,
		amount_minor, currency, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (tenant_id, provider, provider_payment_id) DO NOTHING`,
		ids.New(), tenantID, adv.ID, adv.OrderID, provider, paymentID, adv.AmountMinor, adv.Currency, now)
	return err
}

// advanceByWalletPayment finds (and locks) the advance attempt a wallet payment was created for.
func (store) advanceByWalletPayment(ctx context.Context, tx pgx.Tx, provider, paymentID string) (AdvancePayment, error) {
	p, err := scanAdvance(tx.QueryRow(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE id = (
		SELECT advance_id FROM shield.wallet_payments WHERE provider=$1 AND provider_payment_id=$2) FOR UPDATE`, provider, paymentID))
	return p, notFound(err, "advance payment", paymentID)
}

type walletPaymentRef struct {
	Provider  string
	PaymentID string
}

// walletPaymentsOf lists the wallet payments of an advance attempt other than its current one.
func (store) walletPaymentsOf(ctx context.Context, tx pgx.Tx, adv AdvancePayment) ([]walletPaymentRef, error) {
	cur := ""
	if adv.ProviderPaymentID != nil {
		cur = *adv.ProviderPaymentID
	}
	return db.All(ctx, tx, func(row pgx.Row) (r walletPaymentRef, err error) {
		err = row.Scan(&r.Provider, &r.PaymentID)
		return r, err
	}, `SELECT provider, provider_payment_id FROM shield.wallet_payments
		WHERE advance_id=$1 AND NOT (provider=$2 AND provider_payment_id=$3) ORDER BY created_at, id`, adv.ID, adv.Provider, cur)
}

// listAdvances lists advance payments (newest first); branches narrows to those of verifications of those branches
// (nil = every payment; BUG-1460).
func (store) listAdvances(ctx context.Context, tx pgx.Tx, orderID *uuid.UUID, status string, branches []uuid.UUID, afterAt *time.Time, afterID uuid.UUID, limit int) ([]AdvancePayment, error) {
	q, args := filteredList(advanceCols, "shield.advance_payments", orderID, status, branches, afterAt, afterID, limit)
	return db.AllOrEmpty(ctx, tx, scanAdvance, q, args...)
}
