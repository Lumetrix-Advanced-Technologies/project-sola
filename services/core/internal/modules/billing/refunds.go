package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Money Owletly gives back (founders' P2-09, option 1, D-1060; BUG-0571). When a merchant pays an Owletly invoice twice
// — a wallet payment captured for an invoice that another payment already closed, or a second card subscription
// opened by a second checkout — the extra money is REFUNDED to the wallet or card it came from, unless the merchant
// asks in writing for a credit instead; every payment notice is recorded. Owletly never keeps money it was not owed
// (no stored value in Bangladesh) and never touches a buyer's money (D-587: this is Flow A, the merchant's own
// subscription).
//
//   - A refund is a row of billing.payment_refunds (one per captured payment; a redelivered webhook never refunds
//     twice), created in the transaction that notices the extra money, with an owner notice and an audit record.
//   - Job billing.refund executes it on the provider that took the money: bKash and Stripe refund through their API;
//     Nagad has no refund API, so the row becomes manual_required (an operator refunds in the Nagad merchant panel and
//     records it with billing.resolve_refund). A refund above refunds.max_auto_minor, or with flag
//     billing.auto_refund off, waits for an operator (manual_required).
//   - A refunded duplicate card payment also gets a credit note against its mirrored invoice (the invoice was revenue).
//     Money captured on a closed invoice was never revenue: no credit note.

// Refund reasons.
const (
	RefundDuplicateSubscription = "duplicate_subscription"
	RefundClosedInvoice         = "closed_invoice"
)

// Refund statuses.
const (
	RefundPending         = "pending"
	RefundDone            = "refunded"
	RefundManualRequired  = "manual_required"
	RefundCreditRequested = "credit_requested"
	RefundFailed          = "failed"
)

// FlagAutoRefund is the kill switch of automatic refunds.
const FlagAutoRefund = "billing.auto_refund"

// JobRefund executes one refund.
const JobRefund = "billing.refund"

// Actions.
const (
	ActionListRefunds   = "billing.list_refunds"
	ActionResolveRefund = "billing.resolve_refund"
)

// RefundSettings configure automatic refunds (setting refunds).
type RefundSettings struct {
	// MaxAutoMinor caps an automatic refund per currency (minor units); above it an operator refunds. A currency
	// without a cap is refunded automatically whatever the amount.
	MaxAutoMinor map[string]int64 `json:"max_auto_minor"`
}

func refundsSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Refunds of money paid twice (P2-09: back to the paying wallet or card unless the merchant asks in writing for a credit).",
		"properties": map[string]any{
			"max_auto_minor": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
				"additionalProperties": map[string]any{"type": "integer", "minimum": 0},
				"description":          "Largest automatic refund per currency (minor units); larger ones wait for an operator."},
		}}
}

func refundsDefaults() map[string]any {
	return map[string]any{"max_auto_minor": map[string]any{"BDT": 5_000_000, "USD": 50_000, "AUD": 75_000}}
}

// PaymentRefund is one refund Owletly owes.
type PaymentRefund struct {
	ID         uuid.UUID  `json:"id"`
	TenantID   uuid.UUID  `json:"tenant_id"`
	InvoiceID  *uuid.UUID `json:"invoice_id,omitempty"`
	Reason     string     `json:"reason"`
	Provider   string     `json:"provider"`
	PaymentRef string     `json:"payment_ref"`
	// ProviderPaymentID is the provider's id of the payment to refund when it differs from PaymentRef (bKash: the
	// paymentID, while PaymentRef is the trxID); "" = refund by PaymentRef.
	ProviderPaymentID      string     `json:"provider_payment_id,omitempty"`
	ProviderSubscriptionID string     `json:"provider_subscription_id,omitempty"`
	AmountMinor            int64      `json:"amount_minor"`
	Currency               string     `json:"currency"`
	Status                 string     `json:"status"`
	ProviderRefundID       string     `json:"provider_refund_id,omitempty"`
	WrittenRequestRef      string     `json:"written_request_ref,omitempty"`
	Failure                string     `json:"failure,omitempty"`
	Attempts               int        `json:"attempts"`
	ResolvedAt             *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy             string     `json:"resolved_by,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

// Amount is the refund as money.
func (r PaymentRefund) Amount() money.Amount { return money.New(r.AmountMinor, r.Currency) }

const refundCols = `id, tenant_id, invoice_id, reason, provider, payment_ref, coalesce(provider_subscription_id,''), amount_minor, currency,
	status, coalesce(provider_refund_id,''), coalesce(written_request_ref,''), coalesce(failure,''), attempts, resolved_at,
	coalesce(resolved_by,''), created_at, updated_at, coalesce(provider_payment_id,'')`

func scanRefund(row pgx.Row) (PaymentRefund, error) {
	var r PaymentRefund
	err := row.Scan(&r.ID, &r.TenantID, &r.InvoiceID, &r.Reason, &r.Provider, &r.PaymentRef, &r.ProviderSubscriptionID, &r.AmountMinor,
		&r.Currency, &r.Status, &r.ProviderRefundID, &r.WrittenRequestRef, &r.Failure, &r.Attempts, &r.ResolvedAt, &r.ResolvedBy,
		&r.CreatedAt, &r.UpdatedAt, &r.ProviderPaymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PaymentRefund{}, apperr.NotFound("refund", nil)
	}
	return r, err
}

// insertRefund records a refund once per (tenant, provider, payment); false when it already exists.
func (store) insertRefund(ctx context.Context, tx pgx.Tx, r PaymentRefund) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO billing.payment_refunds (id, tenant_id, invoice_id, reason, provider, payment_ref,
		provider_subscription_id, amount_minor, currency, status, created_at, updated_at, provider_payment_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12) ON CONFLICT (tenant_id, provider, payment_ref) DO NOTHING`,
		r.ID, r.TenantID, r.InvoiceID, r.Reason, r.Provider, r.PaymentRef, nullStr(r.ProviderSubscriptionID), r.AmountMinor, r.Currency,
		r.Status, r.CreatedAt, nullStr(truncate(r.ProviderPaymentID, 255)))
	return tag.RowsAffected() == 1, err
}

func (store) refund(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, lock bool) (PaymentRefund, error) {
	q := `SELECT ` + refundCols + ` FROM billing.payment_refunds WHERE tenant_id=$1 AND id=$2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanRefund(tx.QueryRow(ctx, q, tenantID, id))
}

// updateRefund writes a refund; an outcome (any status but pending) ends the claim of its provider call (sending_since,
// BUG-1002), while a write that keeps it pending (a placeholder completed, an operator's retry) leaves the claim as it is.
func (store) updateRefund(ctx context.Context, tx pgx.Tx, r PaymentRefund, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE billing.payment_refunds SET status=$3, provider_refund_id=$4, written_request_ref=$5, failure=$6,
		attempts=$7, resolved_at=$8, resolved_by=$9, invoice_id=$10, payment_ref=$11, amount_minor=$12, updated_at=$13,
		sending_since = CASE WHEN $3 = 'pending' THEN sending_since END
		WHERE tenant_id=$1 AND id=$2`,
		r.TenantID, r.ID, r.Status, nullStr(r.ProviderRefundID), nullStr(r.WrittenRequestRef), nullStr(truncate(r.Failure, 300)), r.Attempts,
		r.ResolvedAt, nullStr(r.ResolvedBy), r.InvoiceID, r.PaymentRef, r.AmountMinor, now)
	return err
}

func (store) tenantRefunds(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]PaymentRefund, error) {
	rows, err := tx.Query(ctx, `SELECT `+refundCols+` FROM billing.payment_refunds WHERE tenant_id=$1 ORDER BY created_at DESC, id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PaymentRefund{}
	for rows.Next() {
		r, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// refundForSubscription finds the duplicate-subscription refund placeholder of a provider subscription.
func (store) refundForSubscription(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, provider, subID string) (PaymentRefund, error) {
	return scanRefund(tx.QueryRow(ctx, `SELECT `+refundCols+` FROM billing.payment_refunds
		WHERE tenant_id=$1 AND provider=$2 AND provider_subscription_id=$3 ORDER BY created_at LIMIT 1`, tenantID, provider, subID))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// placeholderRef marks a duplicate subscription whose payment has not been seen yet.
func placeholderRef(subID string) string { return "subscription:" + subID }

// owe records a refund Owletly owes inside a transition (deduplicated per payment), tells the owner and schedules the
// refund after commit. A known placeholder (duplicate subscription seen before its payment) is completed instead.
func (t *txn) owe(r PaymentRefund) error {
	r.ID, r.TenantID, r.Status, r.CreatedAt, r.UpdatedAt = ids.New(), t.tid, RefundPending, t.now, t.now
	if r.ProviderSubscriptionID != "" && !strings.HasPrefix(r.PaymentRef, "subscription:") {
		if ph, err := t.s.st.refundForSubscription(t.ctx, t.tx, t.tid, r.Provider, r.ProviderSubscriptionID); err == nil {
			if !strings.HasPrefix(ph.PaymentRef, "subscription:") {
				return nil // already complete
			}
			ph.PaymentRef, ph.AmountMinor, ph.InvoiceID = r.PaymentRef, r.AmountMinor, r.InvoiceID
			if err := t.s.st.updateRefund(t.ctx, t.tx, ph, t.now); err != nil {
				return err
			}
			return t.refundDue(ph, false)
		} else if !apperr.IsNotFound(err) {
			return err
		}
	}
	isNew, err := t.s.st.insertRefund(t.ctx, t.tx, r)
	if err != nil || !isNew {
		return err
	}
	if strings.HasPrefix(r.PaymentRef, "subscription:") {
		return t.audit("billing.refund.awaiting_payment", "billing.payment_refund", r.ID.String(), nil,
			map[string]any{"reason": r.Reason, "provider": r.Provider, "provider_subscription_id": r.ProviderSubscriptionID})
	}
	return t.refundDue(r, true)
}

// payerText names what paid, for an owner's notice ("refunded to the bKash wallet that paid"): the wallet with its
// display name, or the card. Never the provider id (N-04: "the bkash that paid").
func payerText(provider string) string {
	switch p := strings.ToLower(strings.TrimSpace(provider)); p {
	case payment.NameBkash, payment.NameNagad:
		return accountLabels[p][0] + " wallet"
	case payment.NameStripe, payment.NameSSLCommerz, "card":
		return "card"
	}
	return "account"
}

// refundNotice is the owner's refund_due notice: a duplicate payment, or a token pack refunded on request.
func refundNotice(r PaymentRefund) (title, body string) {
	payer := payerText(r.Provider)
	if r.Reason == RefundPackUnused {
		return "We will refund your token pack", fmt.Sprintf("You asked for a refund of a token pack you had not used. Its tokens left your balance and %s will be refunded to the %s that paid.",
			r.Amount().Format(), payer)
	}
	return "We will refund a duplicate payment", fmt.Sprintf("We received %s twice. The extra %s will be refunded to the %s it came from. If you would rather have it credited to your next invoice, write to Owletly support.",
		r.Amount().Format(), r.Amount().Format(), payer)
}

// refundDue tells the owner and schedules the refund.
func (t *txn) refundDue(r PaymentRefund, fresh bool) error {
	title, body := refundNotice(r)
	if _, err := t.s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{ID: ids.New(), Kind: "refund_due", Severity: SeverityInfo,
		Title: title, Body: body, InvoiceID: r.InvoiceID, Recipients: t.owners, CreatedAt: t.now,
		dedupe: "refund_due:" + r.ID.String()}); err != nil {
		return err
	}
	tid, id := t.tid, r.ID
	t.later(func(ctx context.Context) { t.s.enqueueRefund(ctx, tid, id) })
	return t.audit("billing.refund.due", "billing.payment_refund", r.ID.String(), nil,
		map[string]any{"reason": r.Reason, "provider": r.Provider, "payment_ref": r.PaymentRef, "amount_minor": r.AmountMinor,
			"currency": r.Currency, "new": fresh})
}

type refundJob struct {
	TenantID uuid.UUID `json:"tenant_id"`
	RefundID uuid.UUID `json:"refund_id"`
}

// enqueueRefund schedules job billing.refund (best effort: an operator can retry with billing.resolve_refund).
func (s *service) enqueueRefund(ctx context.Context, tenantID, id uuid.UUID) {
	if s.d.Jobs == nil {
		return
	}
	payload, _ := json.Marshal(refundJob{TenantID: tenantID, RefundID: id})
	tid := tenantID
	if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobRefund, TenantID: &tid, Payload: payload, UniqueKey: "billing.refund:" + id.String()}); err != nil {
		s.d.Log.Error("billing: enqueue refund", "tenant_id", tenantID, "refund", id, "err", err)
	}
}

func (s *service) runRefundJob(ctx context.Context, j jobs.Job) error {
	var in refundJob
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return jobs.Permanent(err)
	}
	_, err := s.executeRefund(ctx, in.TenantID, in.RefundID)
	if apperr.HasCode(err, codeRefundInFlight) {
		return jobs.RetryAfter(err, refundInFlight) // by then that call is recorded, or it ended unrecorded
	}
	return err
}

// refundInFlight is how long a refund's provider call may take, outcome recorded, before its claim (sending_since) is
// taken for a call that ended without its outcome recorded (a crash, a failed write). The job's timeout is 1 minute;
// bKash's refund is three calls of at most 10 s each. BUG-1002.
const refundInFlight = 5 * time.Minute

// codeRefundInFlight: another provider call for this refund is under way (409; the job tries again later).
const codeRefundInFlight = "refund_in_flight"

// refundClaim is what claimRefund found.
type refundClaim int

const (
	claimSend    refundClaim = iota // claimed by this caller: call the provider
	claimBusy                       // another caller's provider call is under way
	claimSettled                    // settled meanwhile: nothing to send
	claimLost                       // a call ended without its outcome recorded, on a provider without refund idempotency
)

// claimRefund claims a refund for one provider call (sending_since, under the row's lock): the job, its retry after a
// crash and an operator's retry never call the provider for one refund at once. A claim older than refundInFlight
// belongs to a call that ended without its outcome recorded: a provider that honours the idempotency key gets the
// refund again (claimSend), any other may have made it (claimLost). BUG-1002.
func (s *service) claimRefund(ctx context.Context, tenantID, id uuid.UUID, idempotent bool) (refundClaim, PaymentRefund, time.Time, error) {
	how, now := claimSend, s.now().Truncate(time.Microsecond) // as stored, so releaseRefund matches it
	var cur PaymentRefund
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if cur, err = s.st.refund(ctx, tx, tenantID, id, true); err != nil {
			return err
		}
		var since *time.Time
		if err := tx.QueryRow(ctx, `SELECT sending_since FROM billing.payment_refunds WHERE tenant_id=$1 AND id=$2`, tenantID, id).
			Scan(&since); err != nil {
			return err
		}
		switch {
		case cur.Status != RefundPending && cur.Status != RefundFailed:
			how = claimSettled
		case since != nil && since.After(now.Add(-refundInFlight)):
			how = claimBusy
		case since != nil && !idempotent:
			how = claimLost
		default:
			_, err = tx.Exec(ctx, `UPDATE billing.payment_refunds SET sending_since=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, id, now)
		}
		return err
	})
	return how, cur, now, err
}

// releaseRefund ends this caller's claim (taken at since) of a refund whose provider call did not reach the provider (or
// reached one that honours the idempotency key): it may be sent again. A claim taken since by another caller stays.
func (s *service) releaseRefund(ctx context.Context, tenantID, id uuid.UUID, since time.Time) {
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE billing.payment_refunds SET sending_since=NULL WHERE tenant_id=$1 AND id=$2 AND sending_since=$3`,
			tenantID, id, since)
		return err
	}); err != nil { // the claim then expires by itself (refundInFlight)
		s.d.Log.Error("billing: releasing a refund's claim", "tenant_id", tenantID, "refund", id, "err", err)
	}
}

// answerLost is the operator's instruction for a refund a provider without refund idempotency (bKash) may have made
// without Owletly knowing it (BUG-1002).
func answerLost(provider string) string {
	return provider + " may have made this refund, but its answer was lost: look for it in the " + provider +
		" merchant panel; if it is there, record it with its reference (billing.resolve_refund refunded), else retry it"
}

// executeRefund refunds on the provider that took the money (outside any transaction), then records the outcome.
//
// It never refunds twice (BUG-1002): the refund is claimed for one provider call (claimRefund), so a second caller gets
// 409 refund_in_flight while a call is under way. A retryable error releases the claim (the job retries): an adapter
// answers one only when the call did not reach the provider, or reached one that honours the idempotency key (Stripe).
// bKash takes no key: a call that may have reached it comes back as payment.RefundOutcomeUnknown, and a call that ended
// without its outcome recorded (a crash, a failed write) leaves its claim, which the next run finds stale; both wait
// for an operator (manual_required) instead of being sent again.
func (s *service) executeRefund(ctx context.Context, tenantID, id uuid.UUID) (PaymentRefund, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return PaymentRefund{}, err
	}
	var r PaymentRefund
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = s.st.refund(ctx, tx, tenantID, id, false)
		return err
	}); err != nil {
		return PaymentRefund{}, err
	}
	if (r.Status != RefundPending && r.Status != RefundFailed) || strings.HasPrefix(r.PaymentRef, "subscription:") {
		return r, nil
	}
	// claimed before anything else, so no path (a policy below sending it to an operator) hides that an earlier call may
	// have made it; the provider's static capabilities (an unknown name counts as not idempotent)
	caps, known := payment.CapabilitiesOf(r.Provider)
	how, cur, since, err := s.claimRefund(ctx, tenantID, r.ID, known && caps.RefundIdempotent)
	switch {
	case err != nil:
		return PaymentRefund{}, err
	case how == claimSettled:
		return cur, nil
	case how == claimBusy:
		return PaymentRefund{}, apperr.Conflict(codeRefundInFlight, "this refund is being sent to "+r.Provider+"; try again in a few minutes")
	}
	manual := func(why string) (PaymentRefund, error) {
		return s.settleRefund(ctx, cfg, r, RefundManualRequired, "", why, "")
	}
	switch {
	case how == claimLost:
		// an earlier call may have made it: it ended without its outcome recorded, and the provider takes no key
		return manual(answerLost(r.Provider))
	case !s.d.Flags.Enabled(ctx, tenantID, FlagAutoRefund):
		return manual("automatic refunds are switched off (flag billing.auto_refund)")
	case cfg.Refunds.MaxAutoMinor[r.Currency] > 0 && r.AmountMinor > cfg.Refunds.MaxAutoMinor[r.Currency]:
		return manual("above the automatic refund limit (refunds.max_auto_minor)")
	}
	p, err := s.resolve(r.Provider, cfg.credentials(r.Provider, s.live(ctx)))
	if err != nil {
		return manual("provider unavailable: " + apperr.From(err).Message)
	}
	key, err := payment.IdempotencyKey(tenantID, payment.PurposeInvoice, r.ID.String(), 1, "refund")
	if err != nil {
		s.releaseRefund(ctx, tenantID, r.ID, since)
		return PaymentRefund{}, err
	}
	// the provider's payment id (bKash refunds by paymentID; payment_ref is its trxID)
	why := "duplicate"
	if r.Reason == RefundPackUnused {
		why = "requested_by_customer"
	}
	out, err := p.Refund(ctx, payment.RefundRequest{PaymentID: orStr(r.ProviderPaymentID, r.PaymentRef), Amount: r.Amount(), Reason: why,
		IdempotencyKey: key, Metadata: map[string]string{"owletly_refund": r.ID.String(), "owletly_reason": r.Reason}})
	// the provider may have acted on it: its answer is recorded even when the caller (the job's deadline, an operator's
	// request) has given up meanwhile, or a bKash refund whose answer was lost would wait for its claim to expire (BUG-1002)
	ctx = context.WithoutCancel(ctx)
	switch {
	case errors.Is(err, payment.ErrNotSupported):
		return manual(r.Provider + " has no refund API: refund it in the merchant panel and record it (billing.resolve_refund)")
	case err != nil:
		if payment.IsRetryable(err) {
			s.releaseRefund(ctx, tenantID, r.ID, since)
			return PaymentRefund{}, err // the job retries
		}
		return s.settleRefund(ctx, cfg, r, RefundFailed, "", apperr.From(err).Message, "")
	case out.Status == payment.RefundFailed:
		return s.settleRefund(ctx, cfg, r, RefundFailed, out.ID, orStr(out.FailureCode, "refund failed at the provider"), "")
	case out.Status == payment.RefundPending && out.FailureCode == payment.RefundOutcomeUnknown:
		// the refund call failed after it may have reached the provider, which takes no idempotency key (bKash): neither
		// done nor safe to send again, or the payer could be refunded twice (BUG-1002); an operator looks in the panel
		return manual(answerLost(r.Provider))
	}
	done, err := s.settleRefund(ctx, cfg, r, RefundDone, out.ID, "", "system")
	if err != nil {
		// the claim stays: the next run sends it again to an idempotent provider, or hands it to an operator once
		// refundInFlight has passed; the provider's reference is logged for the operator who looks for it in the panel
		s.d.Log.Error("billing: the provider made a refund but it could not be recorded", "tenant_id", tenantID, "refund", r.ID,
			"provider", r.Provider, "provider_refund_id", out.ID, "err", err)
	}
	return done, err
}

// settleRefund records a refund's outcome (and, for a refunded duplicate card payment, its credit note).
func (s *service) settleRefund(ctx context.Context, cfg Settings, r PaymentRefund, status, providerRefundID, failure, by string) (PaymentRefund, error) {
	var out PaymentRefund
	err := s.transition(ctx, r.TenantID, cfg, func(t *txn) error {
		cur, err := s.st.refund(t.ctx, t.tx, t.tid, r.ID, true)
		if err != nil {
			return err
		}
		if cur.Status == RefundDone || cur.Status == RefundCreditRequested {
			out = cur
			return nil
		}
		before := cur.Status
		cur.Status, cur.ProviderRefundID, cur.Failure = status, providerRefundID, failure
		cur.Attempts++
		if status == RefundDone {
			now := t.now
			cur.ResolvedAt, cur.ResolvedBy = &now, orStr(by, "system")
		}
		if err := s.st.updateRefund(t.ctx, t.tx, cur, t.now); err != nil {
			return err
		}
		out = cur
		if status == RefundDone {
			title := "Duplicate payment refunded"
			if cur.Reason == RefundPackUnused {
				title = "Token pack refunded"
			}
			if _, err := t.s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{ID: ids.New(), Kind: "refund_done", Severity: SeverityInfo,
				Title: title, Body: fmt.Sprintf("We refunded %s (reference %s).", cur.Amount().Format(), orStr(providerRefundID, "manual")),
				InvoiceID: cur.InvoiceID, Recipients: t.owners, CreatedAt: t.now, dedupe: "refund_done:" + cur.ID.String()}); err != nil {
				return err
			}
		}
		return t.audit("billing.refund."+status, "billing.payment_refund", cur.ID.String(), map[string]any{"status": before},
			map[string]any{"status": status, "provider_refund_id": providerRefundID, "failure": failure})
	})
	if err != nil {
		return PaymentRefund{}, err
	}
	if status == RefundDone && out.Reason == RefundPackUnused && out.InvoiceID != nil {
		// the pack invoice was revenue: the refund is a credit note (tax credit); the pack's tokens left at the request
		if _, err := s.recordRefund(ctx, cfg, out.TenantID, RefundInput{InvoiceID: *out.InvoiceID, AmountMinor: out.AmountMinor,
			Reference: orStr(providerRefundID, "refund:"+out.ID.String()), Reason: "Unused token pack refunded on request (D-1133)"}); err != nil && !apperr.IsConflict(err) {
			s.d.Log.Error("billing: credit note for a refunded token pack", "tenant_id", out.TenantID, "refund", out.ID, "err", err)
		}
	}
	if status == RefundDone && out.Reason == RefundDuplicateSubscription && out.InvoiceID != nil {
		// the duplicate card payment was revenue on its mirrored invoice: record the refund as a credit note
		if _, err := s.recordRefund(ctx, cfg, out.TenantID, RefundInput{InvoiceID: *out.InvoiceID, AmountMinor: out.AmountMinor,
			Reference: orStr(providerRefundID, "refund:"+out.ID.String()), Reason: "Duplicate subscription payment refunded (P2-09)"}); err != nil && !apperr.IsConflict(err) {
			s.d.Log.Error("billing: credit note for a refunded duplicate payment", "tenant_id", out.TenantID, "refund", out.ID, "err", err)
		}
	}
	return out, nil
}

// RefundResolution is ops action billing.resolve_refund.
type RefundResolution struct {
	RefundID uuid.UUID `json:"refund_id"`
	// Resolution: retry (refund again automatically) | refunded (an operator refunded it in the provider's panel;
	// reference required) | credit (the merchant asked in writing for a credit; written_request_ref required).
	Resolution        string `json:"resolution"`
	Reference         string `json:"reference"`
	WrittenRequestRef string `json:"written_request_ref"`
}

// resolveRefund is ops action billing.resolve_refund (tenant-scoped).
func (s *service) resolveRefund(ctx context.Context, tenantID uuid.UUID, in RefundResolution, by string) (PaymentRefund, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return PaymentRefund{}, err
	}
	var r PaymentRefund
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = s.st.refund(ctx, tx, tenantID, in.RefundID, false)
		return err
	}); err != nil {
		return PaymentRefund{}, err
	}
	if r.Status == RefundDone || r.Status == RefundCreditRequested {
		return PaymentRefund{}, apperr.Conflict("refund_settled", "this refund is already "+r.Status)
	}
	switch in.Resolution {
	case "retry":
		// under the row's lock: a refund the job settled since it was read is never set pending to be sent again (BUG-1002)
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			cur, err := s.st.refund(ctx, tx, tenantID, r.ID, true)
			if err != nil {
				return err
			}
			if cur.Status == RefundDone || cur.Status == RefundCreditRequested {
				return apperr.Conflict("refund_settled", "this refund is already "+cur.Status)
			}
			cur.Status = RefundPending
			return s.st.updateRefund(ctx, tx, cur, s.now())
		}); err != nil {
			return PaymentRefund{}, err
		}
		return s.executeRefund(ctx, tenantID, r.ID)
	case "refunded":
		if len(strings.TrimSpace(in.Reference)) < 3 {
			return PaymentRefund{}, apperr.Invalid("reference required", apperr.Field("reference", "required", "the provider's refund reference"))
		}
		return s.settleRefund(ctx, cfg, r, RefundDone, strings.TrimSpace(in.Reference), "", by)
	case "credit":
		ref := strings.TrimSpace(in.WrittenRequestRef)
		if len(ref) < 3 {
			return PaymentRefund{}, apperr.Invalid("written request required", apperr.Field("written_request_ref", "required",
				"a credit instead of a refund needs the merchant's written request (P2-09): its reference"))
		}
		var out PaymentRefund
		err := s.transition(ctx, tenantID, cfg, func(t *txn) error {
			cur, err := s.st.refund(t.ctx, t.tx, t.tid, r.ID, true)
			if err != nil {
				return err
			}
			now := t.now
			before := cur.Status
			cur.Status, cur.WrittenRequestRef, cur.ResolvedAt, cur.ResolvedBy = RefundCreditRequested, ref, &now, by
			if err := s.st.updateRefund(t.ctx, t.tx, cur, t.now); err != nil {
				return err
			}
			out = cur
			return t.audit("billing.refund.credit_requested", "billing.payment_refund", cur.ID.String(), map[string]any{"status": before},
				map[string]any{"status": cur.Status, "written_request_ref": ref})
		})
		return out, err
	}
	return PaymentRefund{}, apperr.Invalid("invalid resolution", apperr.Field("resolution", "invalid", "retry | refunded | credit"))
}

// listRefunds is ops action billing.list_refunds (global): refunds by status across workspaces (platform read).
func (s *service) listRefunds(ctx context.Context, status string, limit int) ([]PaymentRefund, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := []PaymentRefund{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		q := `SELECT ` + refundCols + ` FROM billing.payment_refunds`
		args := []any{}
		if status != "" {
			q += ` WHERE status = $1`
			args = append(args, status)
		}
		q += fmt.Sprintf(` ORDER BY created_at DESC, id LIMIT %d`, limit)
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRefund(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// workspaceRefunds is GET /v1/billing/refunds.
func (s *service) workspaceRefunds(ctx context.Context, tenantID uuid.UUID) ([]PaymentRefund, error) {
	var out []PaymentRefund
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.tenantRefunds(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// auditEntry is an audit record for a tenant (used outside transitions).
func auditEntry(tenantID uuid.UUID, action, resource, id string, before, after any) audit.Entry {
	tid := tenantID
	return audit.Entry{TenantID: &tid, Action: action, Resource: resource, ResourceID: id, Before: before, After: after}
}
