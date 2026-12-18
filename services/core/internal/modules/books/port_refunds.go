package books

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

var _ contracts.PaymentRefunds = (*portImpl)(nil)

// sourceConnect is the source module of the refunds connect records (a channel paid the buyer back).
const sourceConnect = "connect"

// RefundRecordedPayment implements contracts.PaymentRefunds: the channel paid back money it had collected for an
// order (recorded as a payment against the connection's clearing account): an outbound payment refund_of it leaves
// the same money account (Dr counterpart / Cr clearing). Idempotent per RefundReference.
func (p *portImpl) RefundRecordedPayment(ctx context.Context, tid uuid.UUID, in contracts.RecordedRefundInput) (contracts.PaymentRef, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.PaymentRef{}, err
	}
	method, ref, rref := strings.TrimSpace(in.Method), strings.TrimSpace(in.Reference), strings.TrimSpace(in.RefundReference)
	var fes []apperr.FieldError
	if method == "" || ref == "" {
		fes = append(fes, apperr.Field("reference", "required", "the recorded payment's method and reference"))
	}
	if rref == "" || len(rref) > 200 {
		fes = append(fes, apperr.Field("refund_reference", "invalid", "1 to 200 characters"))
	}
	if in.Amount.Minor < 0 {
		fes = append(fes, apperr.Field("amount", "negative", "zero = everything still refundable"))
	}
	if len(fes) > 0 {
		return contracts.PaymentRef{}, apperr.Invalid("invalid refund", fes...)
	}
	date := p.s.today()
	if !in.RefundedAt.IsZero() {
		date = DateOf(in.RefundedAt)
	}
	var out Payment
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		// a replay returns the refund already recorded under this reference
		if done, ok, err := paymentWhere(ctx, tx, false, `p.source_module = $1 AND p.source_ref = $2`, sourceConnect, rref); err != nil || ok {
			out = done
			return err
		}
		m := NormalizeMethod(method)
		if m == "" {
			m = strings.ToLower(method)
		}
		orig, ok, err := paymentWhere(ctx, tx, true, `p.method = $1 AND p.ref = $2 AND p.direction = 'inbound' AND p.state = 'posted'
			AND p.refund_of IS NULL`, m, ref)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.NotFound("payment", ref)
		}
		if in.Amount.Currency != "" && !strings.EqualFold(in.Amount.Currency, orig.Currency) {
			return apperr.Unprocessable("currency_mismatch", "the refund is in "+in.Amount.Currency+", the payment in "+orig.Currency)
		}
		amount := in.Amount.Minor
		if amount == 0 {
			amount = orig.AmountMinor - orig.AmountRefundedMinor - orig.AmountForfeitedMinor
		}
		if amount <= 0 {
			out = orig // nothing left to refund (refunded by hand already)
			return nil
		}
		if out, err = p.s.refund(ctx, tx, tid, orig.ID, amount, rref, date, sourceConnect, rref, strings.TrimSpace(in.Reason), true, ""); err != nil {
			return err
		}
		// what is left of the payment settles the order's invoice (2026-12-05 review: after a channel's partial
		// refund the rest of the money sat as a customer advance while the invoice showed the whole sale as due);
		// refund re-applies what it un-applied itself (BUG-0449), this applies anything else still unapplied,
		// never dated before the payment's last un-apply (allocatePaymentTx)
		if orig.OrderID == nil {
			return nil
		}
		left, err := paymentByID(ctx, tx, orig.ID, true)
		if err != nil || left.unapplied() <= 0 {
			return err
		}
		inv, ok, err := orderInvoice(ctx, tx, *orig.OrderID, true)
		if err != nil || !ok || inv.State == InvDraft || inv.Currency != left.Currency {
			return err
		}
		if amt := min(left.unapplied(), inv.amountDue()); amt > 0 {
			return p.s.allocatePaymentTx(ctx, tx, tid, left.ID, inv.ID, amt)
		}
		return nil
	})
	if err != nil {
		return contracts.PaymentRef{}, err
	}
	return contracts.PaymentRef{ID: out.ID, Amount: money.New(out.AmountMinor, out.Currency), Number: out.Number,
		Unapplied: money.New(out.AmountUnappliedMinor, out.Currency)}, nil
}
