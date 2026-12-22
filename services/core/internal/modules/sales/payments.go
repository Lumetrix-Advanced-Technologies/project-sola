package sales

// Online payments (ADR-0021, Flow B): sales records on the order what payments captured and refunded, and pays
// return refunds of orders paid online back through contracts.Payments.
//
//   - payments.payment.captured (purpose order_prepayment / advance_fee, ref sales.order) → a prepaid / advance
//     payment row, dedupe "payments:<attempt id>" (the key checkout uses when it records the capture itself
//     before confirming a pay-first order, so whichever comes first counts it once);
//   - payments.payment.refunded → a refund row "payments:refund:<refund id>" (paid goes down);
//   - payments.dispute.closed with outcome lost → a refund row "payments:dispute:<dispute id>" (the chargeback took
//     the money back);
//   - books.payment.recorded with source_module "payments" is books' echo of the same money and is ignored.
//
// A return refunded on an order paid online enqueues sales.refund_online_payment, which refunds the return's
// amount (at most what is still held online) through contracts.Payments.Refund, newest captured attempt first.
// The refund's outcome comes back as payments.payment.refunded like any other refund.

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
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

const (
	srcPayments          = "payments"
	methodCODCourier     = "cod_courier" // books' method of the courier's COD collection (books.MethodCODCourier; BUG-1084)
	refTypeOrder         = "sales.order" // contracts.PaymentRequest.RefType of an order
	dedupeOnlinePrefix   = "payments:"
	JobRefundOnline      = "sales.refund_online_payment" // per return; refunds a return through contracts.Payments
	refundOnlineAttempts = 12
)

// payments events consumed by sales.
var paymentEvents = []string{contracts.EventPaymentCaptured, contracts.EventPaymentRefunded, contracts.EventDisputeClosed}

func onlineCaptureKey(attemptID uuid.UUID) string { return dedupeOnlinePrefix + attemptID.String() }

// onOnlinePayment records captures, refunds and lost chargebacks of online payments on the order.
func (s *service) onOnlinePayment(ctx context.Context, e events.Event) error {
	var row paymentRow
	var orderID uuid.UUID
	switch e.Type {
	case contracts.EventPaymentCaptured, contracts.EventPaymentRefunded:
		var p contracts.PaymentEvent
		if err := decodeOrPermanent(e, &p); err != nil {
			return err
		}
		if p.RefType != refTypeOrder || p.RefID == uuid.Nil || p.AttemptID == uuid.Nil {
			return nil // not an order payment (billing invoices, standalone references)
		}
		orderID = p.RefID
		row = paymentRow{OrderID: p.RefID, Method: strings.ToLower(p.Provider), Reference: p.AttemptID.String(), ReceivedAt: e.OccurredAt,
			HoldRef: holdRefAttempt(p.AttemptID)}
		if e.Type == contracts.EventPaymentCaptured {
			switch p.Purpose {
			case contracts.PaymentPurposeOrderPrepayment:
				row.Kind = contracts.OrderPaymentPrepaid
			case contracts.PaymentPurposeAdvanceFee:
				row.Kind = contracts.OrderPaymentAdvance
			default:
				return nil
			}
			amt := p.AmountCaptured
			if amt.Minor <= 0 {
				amt = p.Amount
			}
			row.DedupeKey, row.AmountMinor, row.Currency = onlineCaptureKey(p.AttemptID), amt.Minor, amt.Currency
		} else {
			if p.Refund == nil || p.Refund.ID == uuid.Nil || p.Refund.Amount.Minor <= 0 {
				return events.Permanent(fmt.Errorf("sales: %s without a refund", e.Type))
			}
			row.Kind, row.DedupeKey = contracts.OrderPaymentRefund, dedupeOnlinePrefix+"refund:"+p.Refund.ID.String()
			row.AmountMinor, row.Currency = p.Refund.Amount.Minor, p.Refund.Amount.Currency
		}
	case contracts.EventDisputeClosed:
		var p contracts.DisputeEvent
		if err := decodeOrPermanent(e, &p); err != nil {
			return err
		}
		if p.RefType != refTypeOrder || p.RefID == uuid.Nil || p.DisputeID == uuid.Nil || p.Outcome != "lost" || p.Amount.Minor <= 0 {
			return nil // won / withdrawn disputes leave the money where it was
		}
		orderID = p.RefID
		row = paymentRow{OrderID: p.RefID, Kind: contracts.OrderPaymentRefund, DedupeKey: dedupeOnlinePrefix + "dispute:" + p.DisputeID.String(),
			Method: strings.ToLower(p.Provider), Reference: p.AttemptID.String(), AmountMinor: p.Amount.Minor, Currency: p.Amount.Currency,
			ReceivedAt: e.OccurredAt, HoldRef: holdRefAttempt(p.AttemptID)}
	default:
		return nil
	}
	if row.AmountMinor <= 0 {
		return nil
	}
	row.Currency = strings.ToUpper(row.Currency)
	evID := e.ID
	row.SourceEventID = &evID
	if row.ReceivedAt.IsZero() {
		row.ReceivedAt = s.now()
	}
	return s.withOrder(ctx, e.TenantID, orderID, func(tctx context.Context, tx pgx.Tx, o *Order) (bool, error) {
		if row.Currency != "" && row.Currency != o.Currency {
			s.d.Log.Warn("sales: online payment currency differs from the order; ignored", "order", o.ID, "event", e.ID)
			return false, nil
		}
		row.Currency = o.Currency
		return s.applyPayment(tctx, tx, e.TenantID, o, row, audit.System("sales"))
	})
}

// --- contracts.Orders additions ------------------------------------------------------------------------------

var orderPaymentKinds = map[string]bool{contracts.OrderPaymentPrepaid: true, contracts.OrderPaymentAdvance: true,
	contracts.OrderPaymentPayment: true, contracts.OrderPaymentRefund: true}

// recordPayment implements Orders.RecordPayment.
func (s *service) recordPayment(ctx context.Context, tenantID, orderID uuid.UUID, in contracts.OrderPayment) (Order, error) {
	key := cleanText(in.DedupeKey, 200)
	var fes []apperr.FieldError
	if key == "" {
		fes = append(fes, apperr.Field("dedupe_key", "required", "a dedupe key is required"))
	}
	if !orderPaymentKinds[in.Kind] {
		fes = append(fes, apperr.Field("kind", "invalid", "prepaid, advance, payment or refund"))
	}
	if in.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("amount", "invalid", "the amount must be positive"))
	}
	if len(fes) > 0 {
		return Order{}, apperr.Invalid("invalid payment", fes...)
	}
	at := in.ReceivedAt
	if at.IsZero() {
		at = s.now()
	}
	row := paymentRow{OrderID: orderID, Kind: in.Kind, DedupeKey: key, Method: strings.ToLower(cleanText(in.Method, 40)),
		Reference: cleanText(in.Reference, 200), AmountMinor: in.Amount.Minor, Currency: strings.ToUpper(in.Amount.Currency), ReceivedAt: at}
	if id, err := uuid.Parse(strings.TrimPrefix(key, dedupeOnlinePrefix)); err == nil && strings.HasPrefix(key, dedupeOnlinePrefix) {
		row.HoldRef = holdRefAttempt(id) // a capture recorded before payments.payment.captured (checkout's pay-first)
	}
	var o Order
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if o, err = s.st.getOrder(tctx, tx, orderID, true); err != nil {
			return err
		}
		if row.Currency == "" {
			row.Currency = o.Currency
		}
		if row.Currency != o.Currency {
			return apperr.Unprocessable("currency_mismatch", fmt.Sprintf("the order is in %s, the payment in %s", o.Currency, row.Currency))
		}
		changed, err := s.applyPayment(tctx, tx, tenantID, &o, row, audit.ActorFrom(ctx))
		if err != nil {
			return err
		}
		if changed {
			o.UpdatedAt = s.now()
			if err := s.st.updateOrder(tctx, tx, &o); err != nil {
				return err
			}
		}
		return s.loadDetails(tctx, tx, &o, false)
	})
	return o, err
}

func (p ordersPort) RecordPayment(ctx context.Context, tenantID, orderID uuid.UUID, in contracts.OrderPayment) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	o, err := p.s.recordPayment(ctx, tenantID, orderID, in)
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

func (p ordersPort) SetPaymentMethod(ctx context.Context, tenantID, orderID uuid.UUID, method, reason string) (contracts.OrderSnapshot, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderSnapshot{}, err
	}
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" || len(m) > 40 {
		return contracts.OrderSnapshot{}, fieldErr("payment_method", "invalid", "a payment method is required")
	}
	o, err := p.s.update(ctx, tenantID, orderID, orderPatch{PaymentMethod: &m, Reason: orDefault(reason, "payment method changed")})
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return toSnapshot(&o, false, 0), nil
}

// --- return refunds through payments ---------------------------------------------------------------------------

type refundOnlineJob struct {
	ReturnID uuid.UUID `json:"return_id"`
}

// scheduleOnlineRefund enqueues the online refund of a refunded return when its order holds money paid online
// (inside the refund's transaction: the job exists iff the return is refunded).
func (s *service) scheduleOnlineRefund(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r *Return) error {
	if r.RefundMinor <= 0 {
		return nil
	}
	held, err := s.st.onlineHeld(ctx, tx, r.OrderID)
	if err != nil || held <= 0 {
		return err
	}
	tid := tenantID
	_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobRefundOnline, TenantID: &tid, RunAt: s.now(),
		UniqueKey: JobRefundOnline + ":" + r.ID.String(), Payload: jobs.MustJSON(refundOnlineJob{ReturnID: r.ID})})
	return err
}

// onlineRefundRow is one refund sales asked payments for (sales.online_refunds).
type onlineRefundRow struct {
	ID             uuid.UUID
	ReturnID       uuid.UUID
	AttemptID      uuid.UUID
	AmountMinor    int64
	Currency       string
	RefundedBefore int64 // the attempt's amount_refunded when the refund was requested
	RefundID       *uuid.UUID
	Status         string // requested | pending | succeeded | failed
	Error          string
}

// runRefundOnlineJob refunds a return through contracts.Payments. Idempotent: every refund is recorded (status
// requested) before payments is called; a retry first settles rows whose outcome is unknown by reading the
// attempt (its refunded amount grew by the row's amount → it happened), then refunds only what is left.
func (s *service) runRefundOnlineJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("sales: refund job without tenant"))
	}
	tenantID := *j.TenantID
	var p refundOnlineJob
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.ReturnID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("sales: bad refund job payload: %v", err))
	}
	_, err := s.refundReturnOnline(ctx, tenantID, p.ReturnID)
	return err
}

// OnlineRefundResult reports one run of the online refund of a return.
type OnlineRefundResult struct {
	RequestedMinor int64 `json:"requested_minor"`
	RefundedMinor  int64 `json:"refunded_minor"` // asked of payments over every run (requested, pending or succeeded)
	Remaining      int64 `json:"remaining_minor"`
}

func (s *service) refundReturnOnline(ctx context.Context, tenantID, returnID uuid.UUID) (OnlineRefundResult, error) {
	var res OnlineRefundResult
	pay, err := ports.Get[contracts.Payments](s.d.Ports)
	if err != nil {
		return res, apperr.Unavailable("payments_unavailable", "online payments are not available to refund the return")
	}
	ctx = audit.WithActor(ctx, audit.System("sales"))
	var r Return
	var cur string
	var rows []onlineRefundRow
	var held map[uuid.UUID]bool
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if r, err = s.st.getReturn(ctx, tx, returnID, false); err != nil {
			return err
		}
		o, err := s.st.getOrder(ctx, tx, r.OrderID, false)
		if err != nil {
			return err
		}
		cur = o.Currency
		if held, err = s.st.heldAttempts(ctx, tx, r.OrderID); err != nil {
			return err
		}
		rows, err = s.st.onlineRefundsOf(ctx, tx, returnID)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return res, jobs.Permanent(err)
		}
		return res, err
	}
	if r.State != ReturnRefunded {
		return res, nil
	}
	res.RequestedMinor = r.RefundMinor
	// settle refunds whose outcome is unknown (the process stopped between asking payments and recording it)
	for i := range rows {
		if rows[i].Status != "requested" || rows[i].RefundID != nil {
			continue
		}
		a, err := pay.GetAttempt(ctx, tenantID, rows[i].AttemptID)
		if err != nil {
			return res, err
		}
		if a.AmountRefunded.Minor >= rows[i].RefundedBefore+rows[i].AmountMinor {
			rows[i].Status = contracts.PaymentRefundSucceeded
		} else {
			rows[i].Status = "retry"
		}
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if rows[i].Status == "retry" {
				return s.st.deleteOnlineRefund(ctx, tx, rows[i].ID)
			}
			return s.st.updateOnlineRefund(ctx, tx, rows[i], s.now())
		}); err != nil {
			return res, err
		}
	}
	done := map[uuid.UUID]bool{}
	for _, row := range rows {
		if row.Status == "retry" {
			continue // asked again below
		}
		done[row.AttemptID] = true // one refund per attempt and return; a refused one is not asked again
		if row.Status != contracts.PaymentRefundFailed {
			res.RefundedMinor += row.AmountMinor
		}
	}
	remaining := r.RefundMinor - res.RefundedMinor
	if remaining <= 0 {
		return res, nil
	}
	attempts, err := pay.AttemptsFor(ctx, tenantID, refTypeOrder, r.OrderID)
	if err != nil {
		return res, err
	}
	var retryErr error
	for _, a := range attempts { // newest first
		if remaining <= 0 {
			break
		}
		if done[a.ID] || held[a.ID] || !contracts.PaymentStatusPaid(a.Status) || !strings.EqualFold(a.Amount.Currency, cur) {
			continue // a held advance is the shopper's money shield refunds itself, never the return's (BUG-1009)
		}
		refundable := a.AmountCaptured.Minor - a.AmountRefunded.Minor
		if a.AmountCaptured.Minor == 0 {
			refundable = a.Amount.Minor - a.AmountRefunded.Minor
		}
		amt := min(remaining, refundable)
		if amt <= 0 {
			continue
		}
		row := onlineRefundRow{ID: ids.New(), ReturnID: r.ID, AttemptID: a.ID, AmountMinor: amt, Currency: strings.ToUpper(a.Amount.Currency),
			RefundedBefore: a.AmountRefunded.Minor, Status: "requested"}
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			return s.st.insertOnlineRefund(ctx, tx, tenantID, row, s.now())
		}); err != nil {
			return res, err
		}
		ref, err := pay.Refund(ctx, tenantID, a.ID, money.New(amt, row.Currency), "return "+r.Number)
		switch {
		case err == nil:
			id := ref.ID
			row.RefundID, row.Status = &id, orDefault(ref.Status, contracts.PaymentRefundPending)
		case errors.Is(err, contracts.ErrRefundInProgress), errors.Is(err, contracts.ErrPaymentRefundsDisabled), !isClientError(err):
			// unknown or temporary: the row stays "requested" and counts as asked (it may have happened: asking another
			// attempt for the same money would refund twice); the retry reads the attempt to see whether it happened
			retryErr = err
			remaining -= amt
			continue
		default: // refused for good (exceeds, not refundable): recorded, the rest is refunded elsewhere
			row.Status, row.Error = contracts.PaymentRefundFailed, truncate(err.Error(), 300)
			s.d.Log.Warn("sales: online refund refused", "return", r.Number, "attempt", a.ID, "err", err)
		}
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			if err := s.st.updateOnlineRefund(ctx, tx, row, s.now()); err != nil {
				return err
			}
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "sales.return.online_refund", Resource: "sales.return", ResourceID: r.ID.String(),
				After: map[string]any{"attempt_id": a.ID, "amount_minor": amt, "status": row.Status, "refund_id": row.RefundID}})
		}); err != nil {
			return res, err
		}
		if row.Status != contracts.PaymentRefundFailed {
			res.RefundedMinor += amt
			remaining -= amt
		}
	}
	res.Remaining = max(remaining, 0)
	if retryErr != nil {
		return res, retryErr
	}
	if res.Remaining > 0 {
		s.d.Log.Info("sales: return refund exceeds the money held online; the rest is refunded outside payments",
			"return", r.Number, "remaining_minor", res.Remaining)
	}
	return res, nil
}

// isClientError reports a deterministic refusal (4xx apperr) as opposed to an outage.
func isClientError(err error) bool {
	ae, ok := apperr.As(err)
	if !ok {
		return false
	}
	switch ae.Kind {
	case apperr.KindInvalid, apperr.KindUnprocessable, apperr.KindNotFound, apperr.KindConflict, apperr.KindForbidden:
		return true
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- store ----------------------------------------------------------------------------------------------------

// onlineHeld is the money an order holds from online payments (captures − online refunds − lost chargebacks). An
// advance shield holds to refund is not the order's money: shield pays it back itself (BUG-1009).
func (store) onlineHeld(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT
		coalesce(sum(amount_minor) FILTER (WHERE kind <> 'refund'), 0)::bigint - coalesce(sum(amount_minor) FILTER (WHERE kind = 'refund'), 0)::bigint
		FROM sales.order_payments p WHERE p.order_id = $1 AND p.dedupe_key LIKE 'payments:%' AND NOT `+heldPayment, orderID).Scan(&n)
	return n, err
}

// heldAttempts are the payments attempts of an order whose money shield holds to refund (BUG-1009).
func (store) heldAttempts(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT ref FROM sales.payment_holds WHERE order_id = $1 AND held AND ref LIKE 'attempt:%'`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]bool{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		if id, err := uuid.Parse(strings.TrimPrefix(ref, "attempt:")); err == nil {
			out[id] = true
		}
	}
	return out, rows.Err()
}

func (store) onlineRefundsOf(ctx context.Context, tx pgx.Tx, returnID uuid.UUID) ([]onlineRefundRow, error) {
	rows, err := tx.Query(ctx, `SELECT id, return_id, attempt_id, amount_minor, currency, refunded_before_minor, refund_id, status, error
		FROM sales.online_refunds WHERE return_id = $1 ORDER BY created_at, id`, returnID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []onlineRefundRow
	for rows.Next() {
		var r onlineRefundRow
		if err := rows.Scan(&r.ID, &r.ReturnID, &r.AttemptID, &r.AmountMinor, &r.Currency, &r.RefundedBefore, &r.RefundID, &r.Status, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) insertOnlineRefund(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r onlineRefundRow, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO sales.online_refunds (id, tenant_id, return_id, attempt_id, amount_minor, currency,
		refunded_before_minor, refund_id, status, error, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)`,
		r.ID, tenantID, r.ReturnID, r.AttemptID, r.AmountMinor, r.Currency, r.RefundedBefore, r.RefundID, r.Status, r.Error, now)
	return err
}

func (store) updateOnlineRefund(ctx context.Context, tx pgx.Tx, r onlineRefundRow, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE sales.online_refunds SET refund_id = $2, status = $3, error = $4, updated_at = $5 WHERE id = $1`,
		r.ID, r.RefundID, r.Status, r.Error, now)
	return err
}

func (store) deleteOnlineRefund(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM sales.online_refunds WHERE id = $1`, id)
	return err
}
