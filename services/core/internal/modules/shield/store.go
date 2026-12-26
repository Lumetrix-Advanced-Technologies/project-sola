package shield

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// store is the SQL of shield's tenant tables. Every method runs inside a
// tenant transaction (db.InTenantTx / InTenantReadTx): RLS scopes the rows.
type store struct{}

func notFound(err error, what string, id any) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound(what, id)
	}
	return err
}

func jsonb(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("null")
	}
	return b
}

// ---------------------------------------------------------------------------------------------
// assessments
// ---------------------------------------------------------------------------------------------

const assessmentCols = `id, order_id, contact_id, trigger, model_version, score, decision, decision_basis, probability, confidence,
	reasons, advance_fee_minor, amount_minor, currency, inputs, coalesce(settings_hash,''), overridden_by, override_decision,
	override_reason, overridden_at, created_at, coalesce(phone_hmac,''), placed_at, branch_id`

func scanAssessment(row pgx.Row) (Assessment, error) {
	var a Assessment
	var reasons, inputs []byte
	var dec string
	err := row.Scan(&a.ID, &a.OrderID, &a.ContactID, &a.Trigger, &a.ModelVersion, &a.Score, &dec, &a.DecisionBasis,
		&a.Probability, &a.Confidence, &reasons, &a.AdvanceFeeMinor, &a.AmountMinor, &a.Currency, &inputs, &a.SettingsHash,
		&a.OverriddenBy, &a.OverrideDecision, &a.OverrideReason, &a.OverriddenAt, &a.CreatedAt, &a.phoneHMAC, &a.placedAt, &a.branchID)
	if err != nil {
		return a, err
	}
	a.Decision = contracts.Decision(dec)
	a.Currency = strings.TrimSpace(a.Currency)
	if err := json.Unmarshal(reasons, &a.Reasons); err != nil || a.Reasons == nil {
		a.Reasons = []contracts.Reason{}
	}
	a.Inputs = json.RawMessage(inputs)
	return a, nil
}

func (store) insertAssessment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Assessment) error {
	var phone, device *string
	var deviceSince *time.Time
	if a.phoneHMAC != "" {
		phone = &a.phoneHMAC
	}
	if a.deviceHMAC != "" {
		device, deviceSince = &a.deviceHMAC, &a.deviceSince
		if a.deviceSince.IsZero() || a.deviceSince.After(a.CreatedAt) {
			deviceSince = &a.CreatedAt // never later than this copy (the 30 days cannot start after it)
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO shield.assessments (id, tenant_id, order_id, contact_id, phone_hmac, pepper_version, trigger,
		model_version, score, decision, decision_basis, probability, confidence, reasons, inputs, amount_minor, currency,
		advance_fee_minor, placed_at, settings_hash, created_at, device_hmac, device_recorded_at, branch_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)`,
		a.ID, tenantID, a.OrderID, a.ContactID, phone, pepperVersion, a.Trigger, a.ModelVersion, a.Score, string(a.Decision),
		a.DecisionBasis, a.Probability, a.Confidence, jsonb(a.Reasons), []byte(a.Inputs), a.AmountMinor, a.Currency,
		a.AdvanceFeeMinor, a.placedAt, a.SettingsHash, a.CreatedAt, device, deviceSince, rowBranch(tenantID, a.branchID))
	return err
}

func (store) assessment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Assessment, error) {
	a, err := scanAssessment(tx.QueryRow(ctx, `SELECT `+assessmentCols+` FROM shield.assessments WHERE id=$1`, id))
	return a, notFound(err, "assessment", id)
}

func (store) latestAssessment(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (Assessment, error) {
	a, err := scanAssessment(tx.QueryRow(ctx, `SELECT `+assessmentCols+` FROM shield.assessments WHERE order_id=$1
		ORDER BY created_at DESC, id DESC LIMIT 1`, orderID))
	return a, notFound(err, "assessment for order", orderID)
}

type assessmentFilter struct {
	OrderID  *uuid.UUID
	Decision string
	Basis    string
	MinScore *int
	MaxScore *int
	From, To *time.Time
	AfterAt  *time.Time
	AfterID  uuid.UUID
	Limit    int
	// Branches narrows to rows of these branches (a branch-scoped caller's, httpx.BranchScope; nil = every row,
	// empty = none). A row without a branch is never in a narrowed list (BUG-1460).
	Branches []uuid.UUID
}

func (store) listAssessments(ctx context.Context, tx pgx.Tx, f assessmentFilter) ([]Assessment, error) {
	q := `SELECT ` + assessmentCols + ` FROM shield.assessments WHERE true`
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		q += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.OrderID != nil {
		add("order_id = $%d", *f.OrderID)
	}
	if f.Branches != nil {
		add("branch_id = ANY($%d)", f.Branches)
	}
	if f.Decision != "" {
		add("decision = $%d", f.Decision)
	}
	if f.Basis != "" {
		add("decision_basis = $%d", f.Basis)
	}
	if f.MinScore != nil {
		add("score >= $%d", *f.MinScore)
	}
	if f.MaxScore != nil {
		add("score <= $%d", *f.MaxScore)
	}
	if f.From != nil {
		add("created_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("created_at < $%d", *f.To)
	}
	if f.AfterAt != nil {
		args = append(args, *f.AfterAt, f.AfterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Assessment{}
	for rows.Next() {
		a, err := scanAssessment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (store) setOverride(ctx context.Context, tx pgx.Tx, id uuid.UUID, by, decision, reason string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE shield.assessments SET overridden_by=$2, override_decision=$3, override_reason=$4, overridden_at=$5
		WHERE id=$1`, id, by, decision, reason, at)
	return err
}

// ownOrdersInWindow counts this merchant's other orders for the phone placed in (from, to] (own velocity).
func (store) ownOrdersInWindow(ctx context.Context, tx pgx.Tx, phoneHMAC string, from, to time.Time, exclude uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(DISTINCT order_id) FROM shield.assessments
		WHERE phone_hmac=$1 AND placed_at > $2 AND placed_at <= $3 AND order_id <> $4`, phoneHMAC, from, to, exclude).Scan(&n)
	return n, err
}

// hasEarlierOrder reports whether the merchant has any other order for the phone (first_order).
func (store) hasEarlierOrder(ctx context.Context, tx pgx.Tx, phoneHMAC string, exclude uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM shield.assessments WHERE phone_hmac=$1 AND order_id <> $2)
		OR EXISTS (SELECT 1 FROM shield.local_outcomes WHERE phone_hmac=$1 AND order_id <> $2)`, phoneHMAC, exclude).Scan(&ok)
	return ok, err
}

// ---------------------------------------------------------------------------------------------
// verifications
// ---------------------------------------------------------------------------------------------

const verificationCols = `id, order_id, contact_id, assessment_id, decision, state, voice_attempts, voice_attempt_base, next_attempt_at, review_reason,
	advance_due_at, advance_paid_at, outcome_reason, last_voice_outcome, version, created_at, updated_at, branch_id`

func scanVerification(row pgx.Row) (Verification, error) {
	var v Verification
	var dec string
	err := row.Scan(&v.ID, &v.OrderID, &v.ContactID, &v.AssessmentID, &dec, &v.State, &v.VoiceAttempts, &v.VoiceAttemptBase, &v.NextAttemptAt,
		&v.ReviewReason, &v.AdvanceDueAt, &v.AdvancePaidAt, &v.OutcomeReason, &v.LastVoiceResult, &v.Version, &v.CreatedAt, &v.UpdatedAt, &v.branchID)
	v.Decision = contracts.Decision(dec)
	return v, err
}

func (store) verification(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, lock bool) (Verification, error) {
	q := `SELECT ` + verificationCols + ` FROM shield.verifications WHERE order_id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	v, err := scanVerification(tx.QueryRow(ctx, q, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, errVerificationNotFound.WithMessage("no verification for order %s", orderID)
	}
	return v, err
}

func (store) verificationByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Verification, error) {
	q := `SELECT ` + verificationCols + ` FROM shield.verifications WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	v, err := scanVerification(tx.QueryRow(ctx, q, id))
	return v, notFound(err, "verification", id)
}

func (store) insertVerification(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v Verification) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.verifications (id, tenant_id, order_id, contact_id, assessment_id, decision, state,
		voice_attempts, voice_attempt_base, next_attempt_at, review_reason, advance_due_at, advance_paid_at, outcome_reason,
		last_voice_outcome, version, created_at, updated_at, branch_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,1,$16,$16,$17)`,
		v.ID, tenantID, v.OrderID, v.ContactID, v.AssessmentID, string(v.Decision), v.State, v.VoiceAttempts, v.VoiceAttemptBase,
		v.NextAttemptAt, v.ReviewReason, v.AdvanceDueAt, v.AdvancePaidAt, v.OutcomeReason, v.LastVoiceResult, v.CreatedAt, rowBranch(tenantID, v.branchID))
	return err
}

func (store) updateVerification(ctx context.Context, tx pgx.Tx, v *Verification, now time.Time) error {
	v.Version++
	v.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.verifications SET assessment_id=$2, decision=$3, state=$4, voice_attempts=$5,
		voice_attempt_base=$6, next_attempt_at=$7, review_reason=$8, advance_due_at=$9, advance_paid_at=$10, outcome_reason=$11,
		last_voice_outcome=$12, version=$13, updated_at=$14 WHERE id=$1`,
		v.ID, v.AssessmentID, string(v.Decision), v.State, v.VoiceAttempts, v.VoiceAttemptBase, v.NextAttemptAt, v.ReviewReason,
		v.AdvanceDueAt, v.AdvancePaidAt, v.OutcomeReason, v.LastVoiceResult, v.Version, now)
	return err
}

// listVerifications lists verifications (newest change first); branches narrows to rows of those branches (nil =
// every row; BUG-1460).
func (store) listVerifications(ctx context.Context, tx pgx.Tx, states []string, branches []uuid.UUID, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Verification, error) {
	q := `SELECT ` + verificationCols + ` FROM shield.verifications WHERE true`
	var args []any
	if len(states) > 0 {
		args = append(args, states)
		q += fmt.Sprintf(" AND state = ANY($%d)", len(args))
	}
	if branches != nil {
		args = append(args, branches)
		q += fmt.Sprintf(" AND branch_id = ANY($%d)", len(args))
	}
	if afterAt != nil {
		args = append(args, *afterAt, afterID)
		q += fmt.Sprintf(" AND (updated_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY updated_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Verification{}
	for rows.Next() {
		v, err := scanVerification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// orderBranch is the branch shield lists an order's rows under (BUG-1460): its verification's, else its newest
// labelled assessment's; nil when none is labelled yet.
func (store) orderBranch(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*uuid.UUID, error) {
	var b *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT branch_id FROM shield.verifications WHERE order_id = $1),
		(SELECT branch_id FROM shield.assessments WHERE order_id = $1 AND branch_id IS NOT NULL ORDER BY created_at DESC, id DESC LIMIT 1))`,
		orderID).Scan(&b)
	return b, err
}

// ---------------------------------------------------------------------------------------------
// voice calls
// ---------------------------------------------------------------------------------------------

const callCols = `id, verification_id, order_id, attempt, provider, provider_call_id, status, outcome, script, dtmf, transcript,
	new_address, duration_s, polls, started_at, ended_at, created_at, updated_at`

func scanCall(row pgx.Row) (VoiceCall, error) {
	var c VoiceCall
	var script []byte
	err := row.Scan(&c.ID, &c.VerificationID, &c.OrderID, &c.Attempt, &c.Provider, &c.ProviderCallID, &c.Status, &c.Outcome,
		&script, &c.DTMF, &c.Transcript, &c.NewAddress, &c.DurationS, &c.Polls, &c.StartedAt, &c.EndedAt, &c.CreatedAt, &c.UpdatedAt)
	c.Script = json.RawMessage(script)
	return c, err
}

func (store) insertCall(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c VoiceCall) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.voice_calls (id, tenant_id, verification_id, order_id, attempt, provider,
		provider_call_id, status, outcome, script, dtmf, transcript, new_address, duration_s, polls, started_at, ended_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18)`,
		c.ID, tenantID, c.VerificationID, c.OrderID, c.Attempt, c.Provider, c.ProviderCallID, c.Status, c.Outcome, []byte(c.Script),
		c.DTMF, c.Transcript, c.NewAddress, c.DurationS, c.Polls, c.StartedAt, c.EndedAt, c.CreatedAt)
	return err
}

func (store) call(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (VoiceCall, error) {
	q := `SELECT ` + callCols + ` FROM shield.voice_calls WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	c, err := scanCall(tx.QueryRow(ctx, q, id))
	return c, notFound(err, "voice call", id)
}

func (store) callByProviderID(ctx context.Context, tx pgx.Tx, provider, callID string) (VoiceCall, error) {
	c, err := scanCall(tx.QueryRow(ctx, `SELECT `+callCols+` FROM shield.voice_calls WHERE provider=$1 AND provider_call_id=$2 FOR UPDATE`,
		provider, callID))
	return c, notFound(err, "voice call", callID)
}

func (store) callByProviderIDRead(ctx context.Context, tx pgx.Tx, provider, callID string) (VoiceCall, error) {
	c, err := scanCall(tx.QueryRow(ctx, `SELECT `+callCols+` FROM shield.voice_calls WHERE provider=$1 AND provider_call_id=$2`,
		provider, callID))
	return c, notFound(err, "voice call", callID)
}

func (store) updateCall(ctx context.Context, tx pgx.Tx, c *VoiceCall, now time.Time) error {
	c.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.voice_calls SET provider_call_id=$2, status=$3, outcome=$4, dtmf=$5, transcript=$6,
		new_address=$7, duration_s=$8, polls=$9, started_at=$10, ended_at=$11, updated_at=$12 WHERE id=$1`,
		c.ID, c.ProviderCallID, c.Status, c.Outcome, c.DTMF, c.Transcript, c.NewAddress, c.DurationS, c.Polls, c.StartedAt, c.EndedAt, now)
	return err
}

// listCalls lists voice calls (newest first); branches narrows to calls of verifications of those branches (nil =
// every call; BUG-1460).
func (store) listCalls(ctx context.Context, tx pgx.Tx, orderID *uuid.UUID, status string, branches []uuid.UUID, afterAt *time.Time, afterID uuid.UUID, limit int) ([]VoiceCall, error) {
	q := `SELECT ` + callCols + ` FROM shield.voice_calls WHERE true`
	var args []any
	if orderID != nil {
		args = append(args, *orderID)
		q += fmt.Sprintf(" AND order_id = $%d", len(args))
	}
	if branches != nil {
		args = append(args, branches)
		q += fmt.Sprintf(" AND verification_id IN (SELECT id FROM shield.verifications WHERE branch_id = ANY($%d))", len(args))
	}
	if status != "" {
		args = append(args, status)
		q += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if afterAt != nil {
		args = append(args, *afterAt, afterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VoiceCall{}
	for rows.Next() {
		c, err := scanCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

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
	rows, err := tx.Query(ctx, `SELECT advance_id, payment_attempt_id, seq, provider FROM shield.advance_payment_attempts
		WHERE advance_id=$1 ORDER BY seq`, advanceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []advanceAttempt
	for rows.Next() {
		var a advanceAttempt
		if err := rows.Scan(&a.AdvanceID, &a.PaymentAttemptID, &a.Seq, &a.Provider); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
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
	rows, err := tx.Query(ctx, `SELECT provider, provider_payment_id FROM shield.wallet_payments
		WHERE advance_id=$1 AND NOT (provider=$2 AND provider_payment_id=$3) ORDER BY created_at, id`, adv.ID, adv.Provider, cur)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []walletPaymentRef
	for rows.Next() {
		var r walletPaymentRef
		if err := rows.Scan(&r.Provider, &r.PaymentID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// listAdvances lists advance payments (newest first); branches narrows to those of verifications of those branches
// (nil = every payment; BUG-1460).
func (store) listAdvances(ctx context.Context, tx pgx.Tx, orderID *uuid.UUID, status string, branches []uuid.UUID, afterAt *time.Time, afterID uuid.UUID, limit int) ([]AdvancePayment, error) {
	q := `SELECT ` + advanceCols + ` FROM shield.advance_payments WHERE true`
	var args []any
	if orderID != nil {
		args = append(args, *orderID)
		q += fmt.Sprintf(" AND order_id = $%d", len(args))
	}
	if branches != nil {
		args = append(args, branches)
		q += fmt.Sprintf(" AND verification_id IN (SELECT id FROM shield.verifications WHERE branch_id = ANY($%d))", len(args))
	}
	if status != "" {
		args = append(args, status)
		q += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if afterAt != nil {
		args = append(args, *afterAt, afterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdvancePayment{}
	for rows.Next() {
		p, err := scanAdvance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------------------------
// shipments
// ---------------------------------------------------------------------------------------------

const shipmentCols = `id, order_id, attempt, courier, merchant_ref, consignment_id, tracking_code, status, courier_status,
	cod_amount_minor, delivery_fee_minor, return_fee_minor, cod_collected_minor, currency, events, source, booked_by, track_failures,
	needs_attention, last_tracked_at, booked_at, picked_up_at, delivered_at, returned_at, cancelled_at, created_at, updated_at,
	cod_fee_minor, return_reason, settlement_id, settled_at`

func scanShipment(row pgx.Row) (Shipment, error) {
	var s Shipment
	var ev []byte
	err := row.Scan(&s.ID, &s.OrderID, &s.Attempt, &s.Courier, &s.MerchantRef, &s.ConsignmentID, &s.TrackingCode, &s.Status,
		&s.CourierStatus, &s.CODAmountMinor, &s.DeliveryFeeMinor, &s.ReturnFeeMinor, &s.CODCollectedMinor, &s.Currency, &ev,
		&s.Source, &s.BookedBy, &s.TrackFailures, &s.NeedsAttention, &s.LastTrackedAt, &s.BookedAt, &s.PickedUpAt, &s.DeliveredAt,
		&s.ReturnedAt, &s.CancelledAt, &s.CreatedAt, &s.UpdatedAt, &s.CODFeeMinor, &s.ReturnReason, &s.SettlementID, &s.SettledAt)
	s.Currency = strings.TrimSpace(s.Currency)
	if err == nil {
		if jerr := json.Unmarshal(ev, &s.Events); jerr != nil || s.Events == nil {
			s.Events = []ShipmentEvent{}
		}
	}
	return s, err
}

func (store) insertShipment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Shipment) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.shipments (id, tenant_id, order_id, attempt, courier, merchant_ref, consignment_id,
		tracking_code, status, courier_status, cod_amount_minor, delivery_fee_minor, return_fee_minor, cod_collected_minor, currency,
		events, source, booked_by, booked_at, picked_up_at, delivered_at, returned_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$23)`,
		s.ID, tenantID, s.OrderID, s.Attempt, s.Courier, s.MerchantRef, s.ConsignmentID, s.TrackingCode, s.Status, s.CourierStatus,
		s.CODAmountMinor, s.DeliveryFeeMinor, s.ReturnFeeMinor, s.CODCollectedMinor, s.Currency, jsonb(s.Events), s.Source, s.BookedBy,
		s.BookedAt, s.PickedUpAt, s.DeliveredAt, s.ReturnedAt, s.CreatedAt)
	return err
}

func (store) shipment(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Shipment, error) {
	q := `SELECT ` + shipmentCols + ` FROM shield.shipments WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	s, err := scanShipment(tx.QueryRow(ctx, q, id))
	return s, notFound(err, "shipment", id)
}

func (store) shipmentByTracking(ctx context.Context, tx pgx.Tx, courier, code string) (Shipment, error) {
	s, err := scanShipment(tx.QueryRow(ctx, `SELECT `+shipmentCols+` FROM shield.shipments
		WHERE courier=$1 AND (tracking_code=$2 OR consignment_id=$2) ORDER BY attempt DESC LIMIT 1 FOR UPDATE`, courier, code))
	return s, notFound(err, "shipment", code)
}

// shipmentByRef finds a parcel by any courier reference (tracking code, consignment id or merchant ref).
func (store) shipmentByRef(ctx context.Context, tx pgx.Tx, courier string, refs ...string) (Shipment, error) {
	for _, code := range refs {
		if strings.TrimSpace(code) == "" {
			continue
		}
		s, err := scanShipment(tx.QueryRow(ctx, `SELECT `+shipmentCols+` FROM shield.shipments
			WHERE courier=$1 AND (tracking_code=$2 OR consignment_id=$2 OR merchant_ref=$2) ORDER BY attempt DESC LIMIT 1`, courier, code))
		if err == nil || !errors.Is(err, pgx.ErrNoRows) {
			return s, err
		}
	}
	return Shipment{}, apperr.NotFound("shipment", strings.Join(refs, "/"))
}

func (store) activeShipment(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*Shipment, error) {
	s, err := scanShipment(tx.QueryRow(ctx, `SELECT `+shipmentCols+` FROM shield.shipments WHERE order_id=$1 AND status <> 'cancelled'
		ORDER BY attempt DESC LIMIT 1`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

func (store) maxShipmentAttempt(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(attempt),0) FROM shield.shipments WHERE order_id=$1`, orderID).Scan(&n)
	return n, err
}

func (store) updateShipment(ctx context.Context, tx pgx.Tx, s *Shipment, now time.Time) error {
	s.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.shipments SET consignment_id=$2, tracking_code=$3, status=$4, courier_status=$5,
		delivery_fee_minor=$6, return_fee_minor=$7, cod_collected_minor=$8, events=$9, track_failures=$10, needs_attention=$11,
		last_tracked_at=$12, picked_up_at=$13, delivered_at=$14, returned_at=$15, cancelled_at=$16, updated_at=$17,
		cod_fee_minor=$18, return_reason=$19, settlement_id=$20, settled_at=$21 WHERE id=$1`,
		s.ID, s.ConsignmentID, s.TrackingCode, s.Status, s.CourierStatus, s.DeliveryFeeMinor, s.ReturnFeeMinor, s.CODCollectedMinor,
		jsonb(s.Events), s.TrackFailures, s.NeedsAttention, s.LastTrackedAt, s.PickedUpAt, s.DeliveredAt, s.ReturnedAt, s.CancelledAt, now,
		s.CODFeeMinor, s.ReturnReason, s.SettlementID, s.SettledAt)
	return err
}

type shipmentFilter struct {
	OrderID        *uuid.UUID
	Status         string
	Courier        string
	NeedsAttention *bool
	AfterAt        *time.Time
	AfterID        uuid.UUID
	Limit          int
}

func (store) listShipments(ctx context.Context, tx pgx.Tx, f shipmentFilter) ([]Shipment, error) {
	q := `SELECT ` + shipmentCols + ` FROM shield.shipments WHERE true`
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		q += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.OrderID != nil {
		add("order_id = $%d", *f.OrderID)
	}
	if f.Status != "" {
		add("status = $%d", f.Status)
	}
	if f.Courier != "" {
		add("courier = $%d", f.Courier)
	}
	if f.NeedsAttention != nil {
		add("needs_attention = $%d", *f.NeedsAttention)
	}
	if f.AfterAt != nil {
		args = append(args, *f.AfterAt, f.AfterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Shipment{}
	for rows.Next() {
		s, err := scanShipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------------------------
// courier history cache
// ---------------------------------------------------------------------------------------------

type cachedHistory struct {
	Provider  string
	Delivered int
	Returned  int
	Cancelled int
	FetchedAt time.Time
}

func (store) cachedHistories(ctx context.Context, tx pgx.Tx, phoneHMAC string) (map[string]cachedHistory, error) {
	rows, err := tx.Query(ctx, `SELECT provider, delivered, returned, cancelled, fetched_at FROM shield.courier_history_cache
		WHERE phone_hmac=$1`, phoneHMAC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]cachedHistory{}
	for rows.Next() {
		var h cachedHistory
		if err := rows.Scan(&h.Provider, &h.Delivered, &h.Returned, &h.Cancelled, &h.FetchedAt); err != nil {
			return nil, err
		}
		out[h.Provider] = h
	}
	return out, rows.Err()
}

func (store) putHistory(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, id uuid.UUID, phoneHMAC string, h cachedHistory) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.courier_history_cache (id, tenant_id, phone_hmac, provider, delivered, returned, cancelled, fetched_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant_id, phone_hmac, provider) DO UPDATE SET delivered=EXCLUDED.delivered, returned=EXCLUDED.returned,
		  cancelled=EXCLUDED.cancelled, fetched_at=EXCLUDED.fetched_at`,
		id, tenantID, phoneHMAC, h.Provider, h.Delivered, h.Returned, h.Cancelled, h.FetchedAt)
	return err
}

func (store) flushHistory(ctx context.Context, tx pgx.Tx, phoneHMAC string) (int64, error) {
	var tag interface{ RowsAffected() int64 }
	var err error
	if phoneHMAC == "" {
		tag, err = tx.Exec(ctx, `DELETE FROM shield.courier_history_cache`)
	} else {
		tag, err = tx.Exec(ctx, `DELETE FROM shield.courier_history_cache WHERE phone_hmac=$1`, phoneHMAC)
	}
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ---------------------------------------------------------------------------------------------
// local outcomes
// ---------------------------------------------------------------------------------------------

func (store) insertLocalOutcome(ctx context.Context, tx pgx.Tx, tenantID, id, orderID uuid.UUID, contactID *uuid.UUID,
	phoneHMAC, outcome string, at time.Time, source string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO shield.local_outcomes (id, tenant_id, order_id, contact_id, phone_hmac, pepper_version,
		outcome, occurred_at, source, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (tenant_id, order_id) DO NOTHING`, id, tenantID, orderID, contactID, phoneHMAC, pepperVersion, outcome, at, source, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (store) localCounts(ctx context.Context, tx pgx.Tx, phoneHMAC string) (dl, rl int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE outcome='delivered'), count(*) FILTER (WHERE outcome IN ('refused','returned'))
		FROM shield.local_outcomes WHERE phone_hmac=$1`, phoneHMAC).Scan(&dl, &rl)
	return dl, rl, err
}

type localOutcome struct {
	OrderID    uuid.UUID
	PhoneHMAC  string
	Outcome    string
	OccurredAt time.Time
}

func (store) localOutcome(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*localOutcome, error) {
	var o localOutcome
	err := tx.QueryRow(ctx, `SELECT order_id, phone_hmac, outcome, occurred_at FROM shield.local_outcomes WHERE order_id=$1`, orderID).
		Scan(&o.OrderID, &o.PhoneHMAC, &o.Outcome, &o.OccurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &o, err
}

func (store) allLocalOutcomes(ctx context.Context, tx pgx.Tx, since time.Time) ([]localOutcome, error) {
	rows, err := tx.Query(ctx, `SELECT order_id, phone_hmac, outcome, occurred_at FROM shield.local_outcomes WHERE occurred_at >= $1
		ORDER BY occurred_at`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []localOutcome
	for rows.Next() {
		var o localOutcome
		if err := rows.Scan(&o.OrderID, &o.PhoneHMAC, &o.Outcome, &o.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------------------------
// blacklist reports (tenant view)
// ---------------------------------------------------------------------------------------------

const reportCols = `id, order_id, contact_id, reason_code, note, status, verified, verified_at, verified_by, created_by, expires_at,
	withdrawn_at, created_at, updated_at`

func scanReport(row pgx.Row) (BlacklistReport, error) {
	var r BlacklistReport
	err := row.Scan(&r.ID, &r.OrderID, &r.ContactID, &r.ReasonCode, &r.Note, &r.Status, &r.Verified, &r.VerifiedAt, &r.VerifiedBy,
		&r.CreatedBy, &r.ExpiresAt, &r.WithdrawnAt, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (store) insertReport(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r BlacklistReport, phoneHMAC string) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.blacklist_reports (id, tenant_id, order_id, contact_id, phone_hmac, reason_code, note,
		status, verified, verified_at, verified_by, created_by, expires_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$14)`,
		r.ID, tenantID, r.OrderID, r.ContactID, phoneHMAC, r.ReasonCode, r.Note, r.Status, r.Verified, r.VerifiedAt, r.VerifiedBy,
		r.CreatedBy, r.ExpiresAt, r.CreatedAt)
	return err
}

func (store) report(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (BlacklistReport, string, error) {
	q := `SELECT ` + reportCols + `, phone_hmac FROM shield.blacklist_reports WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	var r BlacklistReport
	var phone string
	err := tx.QueryRow(ctx, q, id).Scan(&r.ID, &r.OrderID, &r.ContactID, &r.ReasonCode, &r.Note, &r.Status, &r.Verified, &r.VerifiedAt,
		&r.VerifiedBy, &r.CreatedBy, &r.ExpiresAt, &r.WithdrawnAt, &r.CreatedAt, &r.UpdatedAt, &phone)
	return r, phone, notFound(err, "blacklist report", id)
}

func (store) activeReport(ctx context.Context, tx pgx.Tx, phoneHMAC string) (*BlacklistReport, error) {
	r, err := scanReport(tx.QueryRow(ctx, `SELECT `+reportCols+` FROM shield.blacklist_reports WHERE phone_hmac=$1 AND status='active'`, phoneHMAC))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (store) reportsForOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]BlacklistReport, error) {
	rows, err := tx.Query(ctx, `SELECT `+reportCols+` FROM shield.blacklist_reports WHERE order_id=$1 AND status='active' AND NOT verified FOR UPDATE`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlacklistReport
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) updateReport(ctx context.Context, tx pgx.Tx, r *BlacklistReport, now time.Time) error {
	r.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.blacklist_reports SET status=$2, verified=$3, verified_at=$4, verified_by=$5, withdrawn_at=$6,
		updated_at=$7 WHERE id=$1`, r.ID, r.Status, r.Verified, r.VerifiedAt, r.VerifiedBy, r.WithdrawnAt, now)
	return err
}

// listReports lists the merchant's reports; an active report past its expiry is shown (and
// filtered) as "expired" — it no longer counts, and is stored as expired on the next report.
func (store) listReports(ctx context.Context, tx pgx.Tx, status string, now time.Time, afterAt *time.Time, afterID uuid.UUID, limit int) ([]BlacklistReport, error) {
	args := []any{now}
	cols := strings.Replace(reportCols, "status,", "CASE WHEN status = 'active' AND expires_at <= $1 THEN 'expired' ELSE status END,", 1)
	q := `SELECT ` + cols + ` FROM shield.blacklist_reports WHERE true`
	switch status {
	case "":
	case "active":
		q += " AND status = 'active' AND expires_at > $1"
	case reportExpired:
		q += " AND (status = 'expired' OR (status = 'active' AND expires_at <= $1))"
	default:
		args = append(args, status)
		q += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if afterAt != nil {
		args = append(args, *afterAt, afterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BlacklistReport{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// repointContact moves rows of merged contacts to the winner (crm.contact.merged).
func (store) repointContact(ctx context.Context, tx pgx.Tx, winner uuid.UUID, merged []uuid.UUID) (int64, error) {
	var total int64
	for _, t := range []string{"assessments", "verifications", "local_outcomes", "blacklist_reports"} {
		tag, err := tx.Exec(ctx, `UPDATE shield.`+t+` SET contact_id=$1 WHERE contact_id = ANY($2)`, winner, merged)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// eraseContact removes the contact's personal traces from shield's tenant tables (crm.contact.archived, reason erasure).
func (store) eraseContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) (int64, error) {
	var total int64
	stmts := []string{
		`DELETE FROM shield.courier_history_cache WHERE phone_hmac IN (
		   SELECT phone_hmac FROM shield.assessments WHERE contact_id=$1 AND phone_hmac IS NOT NULL
		   UNION SELECT phone_hmac FROM shield.local_outcomes WHERE contact_id=$1)`,
		`UPDATE shield.voice_calls SET transcript=NULL, new_address=NULL, script='{}'::jsonb
		   WHERE order_id IN (SELECT order_id FROM shield.verifications WHERE contact_id=$1)`,
		`UPDATE shield.assessments SET contact_id=NULL, device_hmac=NULL, device_recorded_at=NULL WHERE contact_id=$1`,
		`UPDATE shield.verifications SET contact_id=NULL WHERE contact_id=$1`,
		`UPDATE shield.local_outcomes SET contact_id=NULL WHERE contact_id=$1`,
		`UPDATE shield.blacklist_reports SET contact_id=NULL, note=NULL WHERE contact_id=$1`,
	}
	for _, q := range stmts {
		tag, err := tx.Exec(ctx, q, contactID)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// ---------------------------------------------------------------------------------------------
// network (SECURITY DEFINER functions only — never a raw SELECT on shield.network_*)
// ---------------------------------------------------------------------------------------------

type networkSignals struct {
	DnetW      float64 `json:"dnet_w"`
	RnetW      float64 `json:"rnet_w"`
	KOther     int     `json:"k_other_merchants"`
	Suppressed bool    `json:"suppressed"`
	VOther     int     `json:"-"`
	KVelocity  int     `json:"-"`
	BTotal     int     `json:"-"`
	BOwn       int     `json:"-"`
}

type signalQuery struct {
	PhoneHMAC     string
	Requester     string
	AsOf          time.Time
	ExcludeOrder  string
	Participation bool
}

func (store) netSignals(ctx context.Context, tx pgx.Tx, q signalQuery, cfg Settings) (networkSignals, error) {
	var n networkSignals
	err := tx.QueryRow(ctx, `SELECT dnet_w, rnet_w, k_other, suppressed, v_other, k_velocity, b_total, b_own
		FROM shield.net_signals($1, $2::smallint, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		q.PhoneHMAC, pepperVersion, q.Requester, q.AsOf, cfg.HalfLifeDays, cfg.NetworkMaxAgeDays, cfg.MinMerchants,
		cfg.VelocityWindowHours, q.ExcludeOrder, q.Participation, cfg.BlacklistReportTTLDays).
		Scan(&n.DnetW, &n.RnetW, &n.KOther, &n.Suppressed, &n.VOther, &n.KVelocity, &n.BTotal, &n.BOwn)
	return n, err
}

func (store) netRecordOutcome(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderKey, phoneHMAC, contributor, outcome string, at time.Time) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT shield.net_record_outcome($1, $2, $3, $4::smallint, $5, $6, $7)`,
		id, orderKey, phoneHMAC, pepperVersion, contributor, outcome, at).Scan(&ok)
	return ok, err
}

func (store) netRecordOrder(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderKey, phoneHMAC, contributor string, at time.Time) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT shield.net_record_order($1, $2, $3, $4::smallint, $5, $6)`,
		id, orderKey, phoneHMAC, pepperVersion, contributor, at).Scan(&ok)
	return ok, err
}

func (store) netBlacklistAdd(ctx context.Context, tx pgx.Tx, id uuid.UUID, phoneHMAC, contributor, orderKey, reason string,
	verified bool, verifiedBy string, at, expires time.Time, shared bool) (uuid.UUID, error) {
	var out uuid.UUID
	var ok *string
	if orderKey != "" {
		ok = &orderKey
	}
	var vb *string
	if verifiedBy != "" {
		vb = &verifiedBy
	}
	err := tx.QueryRow(ctx, `SELECT shield.net_blacklist_add($1, $2, $3::smallint, $4, $5, $6, $7, $8, $9, $10, $11)`,
		id, phoneHMAC, pepperVersion, contributor, ok, reason, verified, vb, at, expires, shared).Scan(&out)
	return out, err
}

func (store) netBlacklistUpdate(ctx context.Context, tx pgx.Tx, id uuid.UUID, contributor, status string, verified bool, verifiedBy string, at time.Time) (bool, error) {
	var ok bool
	var vb *string
	if verifiedBy != "" {
		vb = &verifiedBy
	}
	err := tx.QueryRow(ctx, `SELECT shield.net_blacklist_update($1, $2, $3, $4, $5, $6)`, id, contributor, status, verified, vb, at).Scan(&ok)
	return ok, err
}

func (store) netEraseContribution(ctx context.Context, tx pgx.Tx, phoneHMAC, contributor string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT shield.net_erase_contribution($1, $2)`, phoneHMAC, contributor).Scan(&n)
	return n, err
}

func (store) routePut(ctx context.Context, tx pgx.Tx, kind, provider, ref string, tenantID uuid.UUID) error {
	if strings.TrimSpace(ref) == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `SELECT shield.route_put($1, $2, $3, $4)`, kind, provider, ref, tenantID)
	return err
}

// phonesOfContact lists the phone keys shield holds for a contact (erasure).
func (store) phonesOfContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT phone_hmac FROM shield.assessments WHERE contact_id=$1 AND phone_hmac IS NOT NULL
		UNION SELECT phone_hmac FROM shield.local_outcomes WHERE contact_id=$1
		UNION SELECT phone_hmac FROM shield.blacklist_reports WHERE contact_id=$1`, contactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
