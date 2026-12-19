package payments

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
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Every function here runs inside the caller's tenant transaction (RLS limits rows to that tenant), except the
// routing functions, which call the SECURITY DEFINER helpers from the routing scope.

// routingScope is the sentinel tenant for tenant-less calls (it owns no data).
var routingScope = uuid.MustParse("9a7e0000-0000-5000-8000-0000009a7e00")

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func jsonOrNil(v any) []byte {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}

// --- attempts --------------------------------------------------------------------------------------------------

const attemptCols = `id, number, purpose, ref_type, ref_id, provider, mode, provider_ref, provider_payment_id, provider_charge_id,
  status, amount_minor, currency, captured_minor, refunded_minor, dispute_lost_minor, fee_minor, application_fee_minor,
  settlement, next_action, payment_method, description, return_url, cancel_url, idempotency_key, request_hash,
  provider_idem_key, failure_code, failure_message, expires_at, authorised_at, captured_at, finished_at, last_synced_at,
  sync_failures, late_capture, created_by, created_at, updated_at, version, provider_api`

func scanAttempt(row pgx.Row) (Attempt, error) {
	var a Attempt
	var provRef, provPay, provCharge, cancelURL, failCode, failMsg, provAPI *string
	var amount, captured, refunded, lost, appFee int64
	var fee *int64
	var cur string
	var settlement, next, method []byte
	err := row.Scan(&a.ID, &a.Number, &a.Purpose, &a.RefType, &a.RefID, &a.Provider, &a.Mode, &provRef, &provPay, &provCharge,
		&a.Status, &amount, &cur, &captured, &refunded, &lost, &fee, &appFee,
		&settlement, &next, &method, &a.Description, &a.ReturnURL, &cancelURL, &a.idemKey, &a.requestHash,
		&a.providerIdemKey, &failCode, &failMsg, &a.ExpiresAt, &a.AuthorisedAt, &a.CapturedAt, &a.FinishedAt, &a.LastSyncedAt,
		&a.syncFailures, &a.LateCapture, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt, &a.Version, &provAPI)
	if err != nil {
		return Attempt{}, err
	}
	a.ProviderRef, a.ProviderPaymentID, a.ProviderChargeID, a.providerAPI = deref(provRef), deref(provPay), deref(provCharge), deref(provAPI)
	a.CancelURL, a.FailureCode, a.FailureMessage = deref(cancelURL), deref(failCode), deref(failMsg)
	a.Amount, a.AmountCaptured = money.New(amount, cur), money.New(captured, cur)
	a.AmountRefunded, a.AmountDisputeLost, a.ApplicationFee = money.New(refunded, cur), money.New(lost, cur), money.New(appFee, cur)
	if fee != nil {
		f := money.New(*fee, cur)
		a.Fee = &f
	}
	if len(settlement) > 0 {
		var st contracts.Settlement
		if json.Unmarshal(settlement, &st) == nil {
			a.Settlement = &st
		}
	}
	a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
	if len(next) > 0 {
		_ = json.Unmarshal(next, &a.NextAction)
	}
	if len(method) > 0 {
		var pm payment.PaymentMethod
		if json.Unmarshal(method, &pm) == nil {
			a.PaymentMethod = &pm
		}
	}
	a.recompute()
	return a, nil
}

func insertAttempt(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Attempt) error {
	_, err := tx.Exec(ctx, `INSERT INTO payments.attempts (id, tenant_id, number, purpose, ref_type, ref_id, provider, mode,
		status, amount_minor, currency, application_fee_minor, next_action, description, return_url, cancel_url,
		idempotency_key, request_hash, provider_idem_key, expires_at, created_by, created_at, updated_at, provider_api)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$22,$23)`,
		a.ID, tenantID, a.Number, a.Purpose, a.RefType, a.RefID, a.Provider, a.Mode, a.Status, a.Amount.Minor, a.Amount.Currency,
		a.ApplicationFee.Minor, jsonOrNil(a.NextAction), a.Description, a.ReturnURL, nullStr(a.CancelURL), a.idemKey, a.requestHash,
		a.providerIdemKey, a.ExpiresAt, a.CreatedBy, a.CreatedAt, nullStr(a.providerAPI))
	return err
}

// updateAttempt writes every mutable field and bumps the version (optimistic: the row was read FOR UPDATE).
func updateAttempt(ctx context.Context, tx pgx.Tx, a *Attempt, now time.Time) error {
	var fee *int64
	if a.Fee != nil {
		f := a.Fee.Minor
		fee = &f
	}
	var net *int64
	if a.Net != nil {
		n := a.Net.Minor
		net = &n
	}
	var method []byte
	if a.PaymentMethod != nil {
		method = jsonOrNil(a.PaymentMethod)
	}
	var settlement []byte
	if a.Settlement != nil {
		settlement = jsonOrNil(a.Settlement)
	}
	tag, err := tx.Exec(ctx, `UPDATE payments.attempts SET provider_ref=$2, provider_payment_id=$3, provider_charge_id=$4,
		status=$5, captured_minor=$6, refunded_minor=$7, dispute_lost_minor=$8, fee_minor=$9, net_minor=$10, settlement=$11,
		next_action=$12, payment_method=$13, failure_code=$14, failure_message=$15, expires_at=$16, authorised_at=$17,
		captured_at=$18, finished_at=$19, last_synced_at=$20, sync_failures=$21, late_capture=$22, mode=$23,
		updated_at=$24, version=version+1
		WHERE id=$1 AND version=$25`,
		a.ID, nullStr(a.ProviderRef), nullStr(a.ProviderPaymentID), nullStr(a.ProviderChargeID),
		a.Status, a.AmountCaptured.Minor, a.AmountRefunded.Minor, a.AmountDisputeLost.Minor, fee, net, settlement,
		jsonOrNil(a.NextAction), method, nullStr(a.FailureCode), nullStr(truncate(a.FailureMessage, 500)), a.ExpiresAt, a.AuthorisedAt,
		a.CapturedAt, a.FinishedAt, a.LastSyncedAt, a.syncFailures, a.LateCapture, a.Mode, now, a.Version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return apperr.Conflict("retry", "the payment attempt changed concurrently")
	}
	a.Version++
	a.UpdatedAt = now
	return nil
}

func getAttempt(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Attempt, error) {
	q := `SELECT ` + attemptCols + ` FROM payments.attempts WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	a, err := scanAttempt(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Attempt{}, contracts.ErrPaymentAttemptNotFound
	}
	return a, err
}

func getAttemptByIdem(ctx context.Context, tx pgx.Tx, key string) (Attempt, bool, error) {
	a, err := scanAttempt(tx.QueryRow(ctx, `SELECT `+attemptCols+` FROM payments.attempts WHERE idempotency_key=$1`, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Attempt{}, false, nil
	}
	return a, err == nil, err
}

// getAttemptByProviderRef finds the tenant's attempt for a provider id (attempt id, PaymentIntent id).
func getAttemptByProviderRef(ctx context.Context, tx pgx.Tx, provider string, refs ...string) (Attempt, bool, error) {
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		a, err := scanAttempt(tx.QueryRow(ctx, `SELECT `+attemptCols+` FROM payments.attempts
			WHERE provider=$1 AND (provider_ref=$2 OR provider_payment_id=$2) ORDER BY created_at LIMIT 1`, provider, ref))
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return Attempt{}, false, err
		}
		return a, true, nil
	}
	return Attempt{}, false, nil
}

func nextAttemptNumber(ctx context.Context, tx pgx.Tx, purpose, refType string, refID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM payments.attempts
		WHERE purpose=$1 AND ref_type=$2 AND ref_id=$3`, purpose, refType, refID).Scan(&n)
	return n, err
}

// paidForRef sums what is still held (captured − refunded − lost) on paid attempts of a ref, by currency.
func paidForRef(ctx context.Context, tx pgx.Tx, refType string, refID uuid.UUID) (map[string]int64, error) {
	rows, err := tx.Query(ctx, `SELECT currency, coalesce(sum(captured_minor - refunded_minor - dispute_lost_minor), 0)
		FROM payments.attempts WHERE ref_type=$1 AND ref_id=$2 AND status IN ('captured','partially_refunded','disputed')
		GROUP BY currency`, refType, refID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var c string
		var v int64
		if err := rows.Scan(&c, &v); err != nil {
			return nil, err
		}
		out[c] = v
	}
	return out, rows.Err()
}

// AttemptFilter selects attempts for the list API.
type AttemptFilter struct {
	Status   []string
	Provider string
	Purpose  string
	RefType  string
	RefID    *uuid.UUID
	From, To *time.Time
}

func listAttempts(ctx context.Context, tx pgx.Tx, f AttemptFilter, after *pageCursor, limit int) ([]Attempt, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if len(f.Status) > 0 {
		add("status = ANY($%d)", f.Status)
	}
	if f.Provider != "" {
		add("provider = $%d", f.Provider)
	}
	if f.Purpose != "" {
		add("purpose = $%d", f.Purpose)
	}
	if f.RefType != "" {
		add("ref_type = $%d", f.RefType)
	}
	if f.RefID != nil {
		add("ref_id = $%d", *f.RefID)
	}
	if f.From != nil {
		add("created_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("created_at < $%d", *f.To)
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		conds = append(conds, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT ` + attemptCols + ` FROM payments.attempts`
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, " AND ")
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d`, len(args))
	return queryAttempts(ctx, tx, q, args...)
}

func queryAttempts(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]Attempt, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func attemptsForRef(ctx context.Context, tx pgx.Tx, refType string, refID uuid.UUID) ([]Attempt, error) {
	return queryAttempts(ctx, tx, `SELECT `+attemptCols+` FROM payments.attempts WHERE ref_type=$1 AND ref_id=$2
		ORDER BY created_at DESC, id DESC LIMIT 200`, refType, refID)
}

// dueOpenAttempts lists open attempts past their expiry, except those held for review (failure_code amount_mismatch:
// the provider's record disagrees, BUG-1006; payments.due_tenants excludes them the same way).
func dueOpenAttempts(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]Attempt, error) {
	return queryAttempts(ctx, tx, `SELECT `+attemptCols+` FROM payments.attempts
		WHERE status IN ('created','requires_action','authorised') AND expires_at <= $1
		  AND coalesce(failure_code, '') <> '`+failureAmountMismatch+`'
		ORDER BY expires_at LIMIT $2`, now, limit)
}

// staleOpenAttempts lists open attempts not pulled since cutoff, except those held for review (BUG-1006).
func staleOpenAttempts(ctx context.Context, tx pgx.Tx, provider string, cutoff, since time.Time, limit int) ([]Attempt, error) {
	return queryAttempts(ctx, tx, `SELECT `+attemptCols+` FROM payments.attempts
		WHERE status IN ('created','requires_action','authorised') AND ($1 = '' OR provider = $1)
		  AND created_at >= $3 AND coalesce(last_synced_at, created_at) <= $2
		  AND coalesce(failure_code, '') <> '`+failureAmountMismatch+`'
		ORDER BY coalesce(last_synced_at, created_at) LIMIT $4`, provider, cutoff, since, limit)
}

func attemptsForReconcile(ctx context.Context, tx pgx.Tx, provider string, since time.Time, limit int) ([]Attempt, error) {
	return queryAttempts(ctx, tx, `SELECT `+attemptCols+` FROM payments.attempts
		WHERE provider = $1 AND created_at >= $2 AND provider_ref IS NOT NULL
		  AND status NOT IN ('failed','expired','voided','cancelled')
		ORDER BY created_at LIMIT $3`, provider, since, limit)
}

// --- refunds ---------------------------------------------------------------------------------------------------

const refundCols = `id, attempt_id, seq, provider_refund_id, amount_minor, currency, status, origin, reason, failure_code,
  requested_by, created_at, updated_at, completed_at`

func scanRefund(row pgx.Row) (Refund, error) {
	var r Refund
	var provID, fail *string
	var amt int64
	var cur string
	if err := row.Scan(&r.ID, &r.AttemptID, &r.Seq, &provID, &amt, &cur, &r.Status, &r.Origin, &r.Reason, &fail,
		&r.RequestedBy, &r.CreatedAt, &r.UpdatedAt, &r.CompletedAt); err != nil {
		return Refund{}, err
	}
	r.ProviderRefundID, r.FailureCode, r.Amount = deref(provID), deref(fail), money.New(amt, cur)
	r.ExternalRef = r.externalRef()
	return r, nil
}

func insertRefund(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Refund) error {
	_, err := tx.Exec(ctx, `INSERT INTO payments.refunds (id, tenant_id, attempt_id, seq, provider_refund_id, amount_minor, currency,
		status, origin, reason, failure_code, requested_by, created_at, updated_at, completed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13,$14)`,
		r.ID, tenantID, r.AttemptID, r.Seq, nullStr(r.ProviderRefundID), r.Amount.Minor, r.Amount.Currency, r.Status, r.Origin,
		r.Reason, nullStr(r.FailureCode), r.RequestedBy, r.CreatedAt, r.CompletedAt)
	return err
}

// updateRefund records an answer for a refund (the provider's, a pull's, the merchant's): it ends any claim on it
// (sending_since, BUG-1002).
func updateRefund(ctx context.Context, tx pgx.Tx, r Refund) error {
	_, err := tx.Exec(ctx, `UPDATE payments.refunds SET provider_refund_id=$2, status=$3, failure_code=$4, updated_at=$5,
		completed_at=$6, sending_since=NULL WHERE id=$1`, r.ID, nullStr(r.ProviderRefundID), r.Status, nullStr(r.FailureCode), r.UpdatedAt,
		r.CompletedAt)
	return err
}

func getRefund(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Refund, error) {
	q := `SELECT ` + refundCols + ` FROM payments.refunds WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	r, err := scanRefund(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Refund{}, apperr.NotFound("refund", id)
	}
	return r, err
}

func refundsOf(ctx context.Context, tx pgx.Tx, attemptID uuid.UUID) ([]Refund, error) {
	return queryRefunds(ctx, tx, `SELECT `+refundCols+` FROM payments.refunds WHERE attempt_id=$1 ORDER BY seq`, attemptID)
}

func pendingRefundsOf(ctx context.Context, tx pgx.Tx, attemptID uuid.UUID) ([]Refund, error) {
	return queryRefunds(ctx, tx, `SELECT `+refundCols+` FROM payments.refunds WHERE attempt_id=$1 AND status='pending'
		ORDER BY seq FOR UPDATE`, attemptID)
}

// stalePendingRefunds lists pending refunds not touched since cutoff whose provider call, if one was claimed, began
// before inFlightBefore (an older claim is a call that ended without its answer recorded; BUG-1002).
func stalePendingRefunds(ctx context.Context, tx pgx.Tx, cutoff, inFlightBefore time.Time, limit int) ([]Refund, error) {
	// manual refunds wait for the merchant (made in the provider's panel): never re-sent to the provider
	return queryRefunds(ctx, tx, `SELECT `+refundCols+` FROM payments.refunds WHERE status='pending' AND origin <> 'manual'
		AND updated_at <= $1 AND (sending_since IS NULL OR sending_since <= $2) ORDER BY updated_at LIMIT $3`, cutoff, inFlightBefore, limit)
}

func queryRefunds(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]Refund, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Refund
	for rows.Next() {
		r, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func nextRefundSeq(ctx context.Context, tx pgx.Tx, attemptID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM payments.refunds WHERE attempt_id=$1`, attemptID).Scan(&n)
	return n, err
}

// --- webhook events ----------------------------------------------------------------------------------------------

const webhookCols = `id, provider, event_id, type, provider_type, verified, account, object_ref, attempt_id, payload_digest,
  status, error, process_count, received_at, processed_at`

func scanWebhook(row pgx.Row) (WebhookEvent, error) {
	var w WebhookEvent
	var account, obj, errS *string
	if err := row.Scan(&w.ID, &w.Provider, &w.EventID, &w.Type, &w.ProviderType, &w.Verified, &account, &obj, &w.AttemptID,
		&w.PayloadDigest, &w.Status, &errS, &w.ProcessCount, &w.ReceivedAt, &w.ProcessedAt); err != nil {
		return WebhookEvent{}, err
	}
	w.Account, w.ObjectRef, w.Error = deref(account), deref(obj), deref(errS)
	return w, nil
}

// insertWebhookEvent records an event; false when the (provider, event id) pair was already recorded (by any
// tenant: the unique index is global).
func insertWebhookEvent(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, w WebhookEvent) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO payments.webhook_events (id, tenant_id, provider, event_id, type, provider_type, verified,
		account, object_ref, attempt_id, payload_digest, status, received_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) ON CONFLICT (provider, event_id) DO NOTHING`,
		w.ID, tenantID, w.Provider, w.EventID, w.Type, w.ProviderType, w.Verified, nullStr(w.Account), nullStr(w.ObjectRef),
		w.AttemptID, w.PayloadDigest, w.Status, w.ReceivedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// reclaimWebhookEvent takes over an already recorded event for re-processing when the provider delivers it
// again after its processing failed (status failed) or was interrupted (still received, not touched since
// staleBefore). processed_at doubles as the claim time, so a concurrent copy of the same delivery stays a
// duplicate. It returns the row id (uuid.Nil when the event is processed, ignored or being processed now).
func reclaimWebhookEvent(ctx context.Context, tx pgx.Tx, provider, eventID string, now, staleBefore time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `UPDATE payments.webhook_events SET status = 'received', error = NULL, processed_at = $3
		WHERE provider = $1 AND event_id = $2
		  AND (status = 'failed' OR (status = 'received' AND coalesce(processed_at, received_at) < $4))
		RETURNING id`, provider, eventID, now, staleBefore).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

func finishWebhookEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, errMsg string, attemptID *uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE payments.webhook_events SET status=$2, error=$3, attempt_id=coalesce($4, attempt_id),
		processed_at=$5, process_count=process_count+1 WHERE id=$1`, id, status, nullStr(truncate(errMsg, 500)), attemptID, at)
	return err
}

func getWebhookEvent(ctx context.Context, tx pgx.Tx, id uuid.UUID) (WebhookEvent, error) {
	w, err := scanWebhook(tx.QueryRow(ctx, `SELECT `+webhookCols+` FROM payments.webhook_events WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEvent{}, apperr.NotFound("webhook event", id)
	}
	return w, err
}

func getWebhookByEventID(ctx context.Context, tx pgx.Tx, eventID string) (WebhookEvent, error) {
	w, err := scanWebhook(tx.QueryRow(ctx, `SELECT `+webhookCols+` FROM payments.webhook_events WHERE event_id=$1
		ORDER BY received_at DESC LIMIT 1`, eventID))
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookEvent{}, apperr.NotFound("webhook event", eventID)
	}
	return w, err
}

func listWebhookEvents(ctx context.Context, tx pgx.Tx, attemptID *uuid.UUID, limit int) ([]WebhookEvent, error) {
	rows, err := tx.Query(ctx, `SELECT `+webhookCols+` FROM payments.webhook_events
		WHERE ($1::uuid IS NULL OR attempt_id = $1) ORDER BY received_at DESC, id DESC LIMIT $2`, attemptID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookEvent
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// --- provider accounts --------------------------------------------------------------------------------------------

const accountCols = `id, provider, mode, status, external_account_id, charges_enabled, payouts_enabled, details_submitted,
  capabilities, requirements, country, default_currency, connected_at, disconnected_at, last_synced_at, last_error,
  created_at, updated_at, version`

func scanAccount(row pgx.Row) (ProviderAccount, error) {
	var p ProviderAccount
	var ext, country, cur, lastErr *string
	var caps, reqs []byte
	if err := row.Scan(&p.ID, &p.Provider, &p.Mode, &p.Status, &ext, &p.ChargesEnabled, &p.PayoutsEnabled, &p.DetailsSubmitted,
		&caps, &reqs, &country, &cur, &p.ConnectedAt, &p.DisconnectedAt, &p.LastSyncedAt, &lastErr,
		&p.CreatedAt, &p.UpdatedAt, &p.Version); err != nil {
		return ProviderAccount{}, err
	}
	p.ExternalAccountID, p.Country, p.DefaultCurrency, p.LastError = deref(ext), deref(country), deref(cur), deref(lastErr)
	p.Capabilities = json.RawMessage(caps)
	if len(p.Capabilities) == 0 {
		p.Capabilities = json.RawMessage(`{}`)
	}
	p.Requirements = []string{}
	_ = json.Unmarshal(reqs, &p.Requirements)
	return p, nil
}

func getAccount(ctx context.Context, tx pgx.Tx, provider string, forUpdate bool) (ProviderAccount, bool, error) {
	q := `SELECT ` + accountCols + ` FROM payments.provider_accounts WHERE provider=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	p, err := scanAccount(tx.QueryRow(ctx, q, provider))
	if errors.Is(err, pgx.ErrNoRows) {
		return ProviderAccount{}, false, nil
	}
	return p, err == nil, err
}

func listAccounts(ctx context.Context, tx pgx.Tx) (map[string]ProviderAccount, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountCols+` FROM payments.provider_accounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ProviderAccount{}
	for rows.Next() {
		p, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out[p.Provider] = p
	}
	return out, rows.Err()
}

// upsertAccount inserts or replaces the tenant's account row for p.Provider.
func upsertAccount(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p ProviderAccount) error {
	caps := []byte(p.Capabilities)
	if len(caps) == 0 {
		caps = []byte(`{}`)
	}
	reqs := jsonOrNil(p.Requirements)
	if reqs == nil {
		reqs = []byte(`[]`)
	}
	_, err := tx.Exec(ctx, `INSERT INTO payments.provider_accounts (id, tenant_id, provider, mode, status, external_account_id,
		charges_enabled, payouts_enabled, details_submitted, capabilities, requirements, country, default_currency,
		connected_at, disconnected_at, last_synced_at, last_error, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18)
		ON CONFLICT (tenant_id, provider) DO UPDATE SET mode=EXCLUDED.mode, status=EXCLUDED.status,
		  external_account_id=EXCLUDED.external_account_id, charges_enabled=EXCLUDED.charges_enabled,
		  payouts_enabled=EXCLUDED.payouts_enabled, details_submitted=EXCLUDED.details_submitted,
		  capabilities=EXCLUDED.capabilities, requirements=EXCLUDED.requirements, country=EXCLUDED.country,
		  default_currency=EXCLUDED.default_currency, connected_at=EXCLUDED.connected_at,
		  disconnected_at=EXCLUDED.disconnected_at, last_synced_at=EXCLUDED.last_synced_at, last_error=EXCLUDED.last_error,
		  updated_at=EXCLUDED.updated_at, version=payments.provider_accounts.version+1`,
		p.ID, tenantID, p.Provider, p.Mode, p.Status, nullStr(p.ExternalAccountID), p.ChargesEnabled, p.PayoutsEnabled,
		p.DetailsSubmitted, caps, reqs, nullStr(p.Country), nullStr(p.DefaultCurrency), p.ConnectedAt, p.DisconnectedAt,
		p.LastSyncedAt, nullStr(truncate(p.LastError, 500)), p.UpdatedAt)
	return err
}

// --- settlements and disputes ---------------------------------------------------------------------------------------

const settlementCols = `id, provider, provider_settlement_id, status, currency, gross_minor, fee_minor, net_minor, arrival_date,
  provider_created_at, line_count, recorded_at`

func scanSettlement(row pgx.Row) (Settlement, error) {
	var s Settlement
	var cur string
	var g, f, n int64
	if err := row.Scan(&s.ID, &s.Provider, &s.ProviderSettlementID, &s.Status, &cur, &g, &f, &n, &s.ArrivalDate,
		&s.ProviderCreatedAt, &s.LineCount, &s.RecordedAt); err != nil {
		return Settlement{}, err
	}
	s.Gross, s.Fees, s.Net = money.New(g, cur), money.New(f, cur), money.New(n, cur)
	return s, nil
}

// upsertSettlement records a payout; inserted is false when it was already known (its status is refreshed).
func upsertSettlement(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, provider string, st payment.Settlement, now time.Time) (uuid.UUID, bool, string, error) {
	status := orDefault(st.Status, "paid")
	var id uuid.UUID
	var prev string
	err := tx.QueryRow(ctx, `SELECT id, status FROM payments.settlements WHERE tenant_id=$1 AND provider=$2 AND provider_settlement_id=$3
		FOR UPDATE`, tenantID, provider, st.ID).Scan(&id, &prev)
	switch {
	case err == nil:
		if prev != status {
			_, err = tx.Exec(ctx, `UPDATE payments.settlements SET status=$2, updated_at=$3 WHERE id=$1`, id, status, now)
		}
		return id, false, prev, err
	case !errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, false, "", err
	}
	var inserted bool
	var arrival, created *time.Time
	if !st.ArrivalDate.IsZero() {
		a := st.ArrivalDate
		arrival = &a
	}
	if !st.CreatedAt.IsZero() {
		c := st.CreatedAt
		created = &c
	}
	err = tx.QueryRow(ctx, `INSERT INTO payments.settlements (id, tenant_id, provider, provider_settlement_id, status, currency,
		gross_minor, fee_minor, net_minor, arrival_date, provider_created_at, line_count, recorded_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)
		ON CONFLICT (tenant_id, provider, provider_settlement_id) DO UPDATE SET status=EXCLUDED.status, updated_at=EXCLUDED.updated_at
		RETURNING id, (xmax = 0)`,
		newID(), tenantID, provider, st.ID, status, strings.ToUpper(st.Net.Currency), st.Gross.Minor,
		st.Fees.Minor, st.Net.Minor, arrival, created, len(st.Lines), now).Scan(&id, &inserted)
	if err == nil && !inserted {
		prev = status // a concurrent sync recorded it first and acted on this status
	}
	return id, inserted, prev, err
}

func insertSettlementLine(ctx context.Context, tx pgx.Tx, tenantID, settlementID uuid.UUID, l SettlementLine, cur string) error {
	_, err := tx.Exec(ctx, `INSERT INTO payments.settlement_lines (id, tenant_id, settlement_id, line_no, type, attempt_id,
		payment_ref, source_ref, gross_minor, fee_minor, net_minor, currency) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (settlement_id, line_no) DO NOTHING`,
		newID(), tenantID, settlementID, l.LineNo, l.Type, l.AttemptID, nullStr(l.PaymentRef), nullStr(l.SourceRef),
		l.Gross.Minor, l.Fee.Minor, l.Net.Minor, cur)
	return err
}

func settlementLines(ctx context.Context, tx pgx.Tx, settlementID uuid.UUID) ([]SettlementLine, error) {
	rows, err := tx.Query(ctx, `SELECT line_no, type, attempt_id, payment_ref, source_ref, gross_minor, fee_minor, net_minor, currency
		FROM payments.settlement_lines WHERE settlement_id=$1 ORDER BY line_no`, settlementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SettlementLine
	for rows.Next() {
		var l SettlementLine
		var pr, sr *string
		var g, f, n int64
		var cur string
		if err := rows.Scan(&l.LineNo, &l.Type, &l.AttemptID, &pr, &sr, &g, &f, &n, &cur); err != nil {
			return nil, err
		}
		l.PaymentRef, l.SourceRef = deref(pr), deref(sr)
		l.Gross, l.Fee, l.Net = money.New(g, cur), money.New(f, cur), money.New(n, cur)
		out = append(out, l)
	}
	return out, rows.Err()
}

// lastSettlementAt is where the next payout sync starts: the oldest payout still on its way (pending /
// in_transit: it is published once it is paid), else the newest one recorded.
func lastSettlementAt(ctx context.Context, tx pgx.Tx, provider string) (*time.Time, error) {
	var t *time.Time
	err := tx.QueryRow(ctx, `SELECT coalesce(min(provider_created_at) FILTER (WHERE status IN ('pending', 'in_transit')),
		max(provider_created_at)) FROM payments.settlements WHERE provider=$1`, provider).Scan(&t)
	return t, err
}

const disputeCols = `id, attempt_id, provider, provider_dispute_id, status, provider_status, reason, amount_minor, currency,
  opened_at, closed_at, updated_at`

func scanDispute(row pgx.Row) (Dispute, error) {
	var d Dispute
	var amt int64
	var cur string
	if err := row.Scan(&d.ID, &d.AttemptID, &d.Provider, &d.ProviderDisputeID, &d.Status, &d.ProviderStatus, &d.Reason, &amt, &cur,
		&d.OpenedAt, &d.ClosedAt, &d.UpdatedAt); err != nil {
		return Dispute{}, err
	}
	d.Amount = money.New(amt, cur)
	return d, nil
}

func getDisputeByProviderID(ctx context.Context, tx pgx.Tx, provider, id string) (Dispute, bool, error) {
	d, err := scanDispute(tx.QueryRow(ctx, `SELECT `+disputeCols+` FROM payments.disputes WHERE provider=$1 AND provider_dispute_id=$2
		FOR UPDATE`, provider, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Dispute{}, false, nil
	}
	return d, err == nil, err
}

func saveDispute(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, d Dispute, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO payments.disputes (id, tenant_id, attempt_id, provider, provider_dispute_id, status,
		provider_status, reason, amount_minor, currency, opened_at, closed_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)
		ON CONFLICT (tenant_id, provider, provider_dispute_id) DO UPDATE SET status=EXCLUDED.status,
		  provider_status=EXCLUDED.provider_status, reason=EXCLUDED.reason, amount_minor=EXCLUDED.amount_minor,
		  closed_at=EXCLUDED.closed_at, updated_at=EXCLUDED.updated_at`,
		d.ID, tenantID, d.AttemptID, d.Provider, d.ProviderDisputeID, d.Status, d.ProviderStatus, d.Reason, d.Amount.Minor,
		d.Amount.Currency, d.OpenedAt, d.ClosedAt, now)
	return err
}

func disputesOf(ctx context.Context, tx pgx.Tx, attemptID *uuid.UUID, status string, limit int) ([]Dispute, error) {
	rows, err := tx.Query(ctx, `SELECT `+disputeCols+` FROM payments.disputes
		WHERE ($1::uuid IS NULL OR attempt_id=$1) AND ($2 = '' OR status=$2) ORDER BY opened_at DESC, id DESC LIMIT $3`,
		attemptID, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dispute
	for rows.Next() {
		d, err := scanDispute(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// --- routing (SECURITY DEFINER, routing scope) -----------------------------------------------------------------------

func (s *service) routeAttempt(ctx context.Context, provider string, refs ...string) (uuid.UUID, error) {
	var tenant uuid.UUID
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		for _, ref := range refs {
			if ref == "" || len(ref) > 255 {
				continue
			}
			var t *uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT payments.route_attempt($1, $2)`, provider, ref).Scan(&t); err != nil {
				return err
			}
			if t != nil {
				tenant = *t
				return nil
			}
		}
		return nil
	})
	return tenant, err
}

func (s *service) routeAccount(ctx context.Context, provider, account string) (uuid.UUID, error) {
	if account == "" || len(account) > 100 {
		return uuid.Nil, nil
	}
	var t *uuid.UUID
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT payments.route_account($1, $2)`, provider, account).Scan(&t)
	})
	if err != nil || t == nil {
		return uuid.Nil, err
	}
	return *t, nil
}

func (s *service) dueTenants(ctx context.Context, kind string, now, cutoff time.Time) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM payments.due_tenants($1, $2, $3, 500)`, kind, now, cutoff)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t uuid.UUID
			if err := rows.Scan(&t); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

type healthCounts struct {
	OpenAttempts int64 `json:"open_attempts"`
	// OverdueAttempts: open attempts more than 15 minutes past their expiry that the expire job still closes (not those
	// held for review).
	OverdueAttempts int64 `json:"overdue_attempts"`
	// ReviewAttempts: open attempts held for review because the provider's record disagrees (failure_code
	// amount_mismatch, BUG-1006); the jobs leave them to an operator.
	ReviewAttempts int64 `json:"review_attempts"`
	PendingRefunds int64 `json:"pending_refunds"`
	FailedWebhooks int64 `json:"failed_webhooks"`
	OpenDisputes   int64 `json:"open_disputes"`
}

func (s *service) healthCounts(ctx context.Context) (healthCounts, error) {
	var h healthCounts
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT open_attempts, overdue_attempts, review_attempts, pending_refunds, failed_webhooks, open_disputes
			FROM payments.health_counts($1)`, s.now()).Scan(&h.OpenAttempts, &h.OverdueAttempts, &h.ReviewAttempts, &h.PendingRefunds,
			&h.FailedWebhooks, &h.OpenDisputes)
	})
	return h, err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
