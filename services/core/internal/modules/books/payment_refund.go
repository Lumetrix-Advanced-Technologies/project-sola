package books

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// CancelPayment un-applies a payment, reverses its entry and marks it cancelled.
func (s *service) CancelPayment(ctx context.Context, tid, id uuid.UUID, reason string) (Payment, error) {
	var out Payment
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.cancelPaymentTx(ctx, tx, tid, id, reason, Date{}); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "books.payment.cancelled", "books.payment", id.String(), nil, map[string]any{"reason": reason}); err != nil {
			return err
		}
		var err error
		out, err = s.paymentDetail(ctx, tx, id)
		return err
	})
	return out, err
}

// cancelPaymentTx un-applies a payment and reverses its entry; at is the business date of the cancellation (zero =
// the payment's own date, i.e. the payment never happened).
func (s *service) cancelPaymentTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, reason string, at Date) error {
	p, err := paymentByID(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if p.State == "cancelled" {
		return nil
	}
	if p.AmountRefundedMinor > 0 || p.AmountForfeitedMinor > 0 {
		return apperr.Conflict("payment_refunded", "the payment was partly refunded or forfeited; reverse those first")
	}
	allocs, err := allocationsOf(ctx, tx, id, true)
	if err != nil {
		return err
	}
	for _, a := range allocs {
		if err := s.unallocateTx(ctx, tx, tid, a.ID, reason, at); err != nil {
			return err
		}
	}
	rev, err := s.reverseTx(ctx, tx, tid, p.EntryID, ReverseInput{Reason: "payment cancelled: " + reason, allowDocuments: true,
		sourceRef: "payment:" + id.String() + ":cancel", Date: at, automated: !at.IsZero()})
	if err != nil {
		return err
	}
	if err := dateUnapplied(ctx, tx, allocs, rev.Date); err != nil {
		return err
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE books.payments SET state = 'cancelled', updated_at = $2 WHERE id = $1`, id, now); err != nil {
		return mapPgErr(err)
	}
	if p.RefundOf != nil {
		_, err = tx.Exec(ctx, `UPDATE books.payments SET amount_refunded_minor = amount_refunded_minor - $2, updated_at = $3 WHERE id = $1`,
			*p.RefundOf, p.AmountMinor, now)
	}
	return mapPgErr(err)
}

// forfeitTx moves an unapplied customer advance to other income (D-051 "retain" policy).
func (s *service) forfeitTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p Payment, amount int64, reason string, date Date) error {
	if amount <= 0 || amount > p.unapplied() {
		return ErrOverAllocation.WithMessage("cannot forfeit %d of %s (unapplied %d)", amount, p.Number, p.unapplied())
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	accs, err := accountsFor(ctx, tx, p.CompanyID, st.Accounts.ForfeitedAdvances)
	if err != nil {
		return err
	}
	if date.IsZero() || date.Before(p.Date) {
		date = maxDate(p.Date, orDate(date, s.today()))
	}
	if _, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: p.CompanyID, JournalCode: defaultJournalMisc, Date: date, Ref: p.Number,
		Memo: "Forfeited customer advance " + p.Number + ": " + reason, SourceModule: sourceBooks, SourceType: "advance_forfeit",
		SourceID: &p.ID, SourceRef: "payment:" + p.ID.String() + ":forfeit", Currency: p.Currency, Automated: true,
		Lines: []PostLine{
			{AccountID: p.CounterpartAccountID, Debit: amount, ContactID: p.ContactID, PartnerName: p.PartnerName, Description: p.Ref},
			{AccountID: accs[st.Accounts.ForfeitedAdvances].ID, Credit: amount, ContactID: p.ContactID, PartnerName: p.PartnerName},
		}}); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE books.payments SET amount_forfeited_minor = amount_forfeited_minor + $2, updated_at = $3 WHERE id = $1`,
		p.ID, amount, s.now())
	return mapPgErr(err)
}

// refundTx pays back (part of) an inbound payment from the same money account: an outbound payment linked by
// refund_of (Dr counterpart / Cr money). Applied amounts are un-applied first when needed (newest allocations first,
// each one whole); what they un-applied beyond the refund is applied to the same documents again (reallocate).
func (s *service) refundTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, paymentID uuid.UUID, amount int64, ref string, date Date,
	sourceRef, reason string, automated bool) (Payment, error) {
	return s.refund(ctx, tx, tid, paymentID, amount, ref, date, sourceBooks, sourceRef, reason, automated, "")
}

// refundTxFrom is refundTx for automated refunds owned by another source module (payments) whose money leaves from
// moneyCode instead of the original payment's money account when set (a lost chargeback is paid from the dispute
// hold).
func (s *service) refundTxFrom(ctx context.Context, tx pgx.Tx, tid uuid.UUID, paymentID uuid.UUID, amount int64, ref string, date Date,
	sourceModule, sourceRef, reason, moneyCode string) (Payment, error) {
	return s.refund(ctx, tx, tid, paymentID, amount, ref, date, sourceModule, sourceRef, reason, true, moneyCode)
}

func (s *service) refund(ctx context.Context, tx pgx.Tx, tid uuid.UUID, paymentID uuid.UUID, amount int64, ref string, date Date,
	sourceModule, sourceRef, reason string, automated bool, moneyCode string) (Payment, error) {
	if sourceRef != "" {
		if out, ok, err := paymentWhere(ctx, tx, false, `p.source_module = $1 AND p.source_ref = $2`, sourceModule, sourceRef); err != nil || ok {
			return out, err
		}
	}
	p, err := paymentByID(ctx, tx, paymentID, true)
	if err != nil {
		return p, err
	}
	if p.Direction != DirInbound || p.State != "posted" || p.RefundOf != nil {
		return p, apperr.Conflict("not_refundable", "only posted inbound payments can be refunded")
	}
	if amount <= 0 || amount > p.AmountMinor-p.AmountRefundedMinor-p.AmountForfeitedMinor {
		return p, ErrOverAllocation.WithMessage("refund %d exceeds what remains of %s", amount, p.Number)
	}
	// the allocations un-applied for this refund, newest first
	var undone []Allocation
	if amount > p.unapplied() { // un-apply newest allocations first
		allocs, err := allocationsOf(ctx, tx, p.ID, true)
		if err != nil {
			return p, err
		}
		need := amount - p.unapplied()
		for i := len(allocs) - 1; i >= 0 && need > 0; i-- {
			if err := s.unallocateTx(ctx, tx, tid, allocs[i].ID, "refund", date); err != nil {
				return p, err
			}
			need -= allocs[i].AmountMinor
			undone = append(undone, allocs[i])
		}
	}
	acc, err := accountByID(ctx, tx, p.AccountID)
	if err != nil {
		return p, err
	}
	if moneyCode == "" {
		moneyCode = acc.Code
	}
	cp, err := accountByID(ctx, tx, p.CounterpartAccountID)
	if err != nil {
		return p, err
	}
	out, _, err := s.recordPaymentTx(ctx, tx, tid, PaymentInput{Direction: DirOutbound, Method: p.Method, AmountMinor: amount,
		Currency: p.Currency, Date: date, ContactID: p.ContactID, PartnerName: p.PartnerName, OrderID: p.OrderID, Ref: ref,
		Memo: strings.TrimSpace("Refund of " + p.Number + " " + reason), AccountCode: moneyCode, CounterpartCode: cp.Code,
		sourceModule: sourceModule, sourceRef: sourceRef, refundOf: &p.ID, automated: automated, noAllocate: true})
	if err != nil {
		return out, err
	}
	if err := dateUnapplied(ctx, tx, undone, out.Date); err != nil {
		return out, err
	}
	if _, err := tx.Exec(ctx, `UPDATE books.payments SET amount_refunded_minor = amount_refunded_minor + $2, updated_at = $3 WHERE id = $1`,
		p.ID, amount, s.now()); err != nil {
		return out, mapPgErr(err)
	}
	return out, s.reallocate(ctx, tx, tid, p.ID, undone)
}

// reallocate applies what a refund un-applied but did not pay back to the documents it un-applied it from again,
// the last one un-applied (the oldest allocation) first. An allocation is un-applied whole, so without this a
// partial refund of an applied payment left the rest in customer advances while the invoice showed its whole total
// due again (BUG-0449). The new allocations are dated no earlier than the reversals of the old ones
// (allocatePaymentTx, paymentFreedOn): on the refund's date, or the old allocations' own dates for an undated
// refund. A document that cannot take it (no longer open) is skipped and the rest stays unapplied on the payment.
func (s *service) reallocate(ctx context.Context, tx pgx.Tx, tid, paymentID uuid.UUID, undone []Allocation) error {
	for i := len(undone) - 1; i >= 0; i-- {
		p, err := paymentByID(ctx, tx, paymentID, true)
		if err != nil || p.unapplied() <= 0 {
			return err
		}
		inv, err := invoiceByID(ctx, tx, undone[i].InvoiceID, true)
		if err != nil {
			return err
		}
		if (inv.State != InvPosted && inv.State != InvPartial) || inv.Currency != p.Currency {
			continue
		}
		if amt := min(p.unapplied(), inv.amountDue()); amt > 0 {
			if err := s.allocatePaymentTx(ctx, tx, tid, p.ID, inv.ID, amt); err != nil {
				return err
			}
		}
	}
	return nil
}

// RefundPayment refunds an inbound payment (POST /payments/{id}/refund).
func (s *service) RefundPayment(ctx context.Context, tid, id uuid.UUID, amount int64, ref, reason string, date Date) (Payment, error) {
	var out Payment
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if amount == 0 {
			p, err := paymentByID(ctx, tx, id, false)
			if err != nil {
				return err
			}
			amount = p.AmountMinor - p.AmountRefundedMinor - p.AmountForfeitedMinor
		}
		var err error
		if out, err = s.refundTx(ctx, tx, tid, id, amount, ref, date, "", reason, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.payment.refunded", "books.payment", id.String(), nil,
			map[string]any{"refund": out.Number, "amount_minor": amount, "reason": reason})
	})
	return out, err
}
