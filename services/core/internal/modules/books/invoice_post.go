package books

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// PostInvoice posts a draft.
func (s *service) PostInvoice(ctx context.Context, tid, id uuid.UUID) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.postInvoiceTx(ctx, tx, tid, id, false)
		return err
	})
	return out, err
}

// invoiceEntryLines builds the journal lines of a document: receivable/payable against income/expense per
// account and tax, and the tax per tax account. Refund kinds mirror their invoice kind.
func invoiceEntryLines(v Invoice, receivable Account, taxAccounts map[uuid.UUID]uuid.UUID) ([]PostLine, error) {
	type key struct {
		acc uuid.UUID
		tax uuid.UUID
	}
	base := map[key]int64{}
	var order []key
	taxes := map[uuid.UUID]int64{}
	var taxOrder []uuid.UUID
	for _, l := range v.Lines {
		k := key{acc: l.AccountID}
		if l.TaxID != nil {
			k.tax = *l.TaxID
		}
		if _, ok := base[k]; !ok {
			order = append(order, k)
		}
		base[k] += l.NetMinor
		if l.TaxMinor > 0 {
			if l.TaxID == nil {
				return nil, apperr.Unprocessable("tax_missing", fmt.Sprintf("line %d has tax but no tax code", l.LineNo))
			}
			if _, ok := taxes[*l.TaxID]; !ok {
				taxOrder = append(taxOrder, *l.TaxID)
			}
			taxes[*l.TaxID] += l.TaxMinor
		}
	}
	// "natural" side of income/expense lines: invoices credit income (debit expense); refunds mirror.
	creditIncome := v.Kind == KindOutInvoice || v.Kind == KindInRefund
	side := func(amount int64, credit bool) (int64, int64) {
		if credit {
			return 0, amount
		}
		return amount, 0
	}
	var out []PostLine
	dr, cr := side(v.TotalMinor, !creditIncome)
	partner := v.ContactID
	if partner == nil {
		partner = v.SupplierID
	}
	label := orDefault(deref(v.Number), "draft")
	out = append(out, PostLine{AccountID: receivable.ID, Debit: dr, Credit: cr, ContactID: partner, PartnerName: v.PartnerName,
		Description: label})
	for _, k := range order {
		amt := base[k]
		if amt == 0 {
			continue
		}
		d, c := side(amt, creditIncome)
		pl := PostLine{AccountID: k.acc, Debit: d, Credit: c, ContactID: partner, PartnerName: v.PartnerName, Description: label}
		if k.tax != uuid.Nil {
			t := k.tax
			pl.TaxID, pl.TaxRole = &t, "base"
		}
		out = append(out, pl)
	}
	for _, t := range taxOrder {
		acc, ok := taxAccounts[t]
		if !ok || acc == uuid.Nil {
			return nil, apperr.Unprocessable("tax_missing", "a tax with an amount has no tax account")
		}
		d, c := side(taxes[t], creditIncome)
		tt := t
		out = append(out, PostLine{AccountID: acc, Debit: d, Credit: c, ContactID: partner, PartnerName: v.PartnerName,
			TaxID: &tt, TaxRole: "tax", Description: label})
	}
	return out, nil
}

// postInvoiceTx posts a draft: number (gapless per series and fiscal year), journal entry, event.
func (s *service) postInvoiceTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, automated bool) (Invoice, error) {
	v, err := invoiceByID(ctx, tx, id, true)
	if err != nil {
		return v, err
	}
	if v.State != InvDraft {
		return v, ErrInvoiceState.WithMessage("invoice %s is already %s", orDefault(deref(v.Number), v.ID.String()), v.State)
	}
	if v.Lines, err = invoiceLines(ctx, tx, id); err != nil {
		return v, err
	}
	if len(v.Lines) == 0 || v.TotalMinor <= 0 {
		return v, apperr.Unprocessable("empty_invoice", "an invoice needs at least one line and a positive total")
	}
	if v.OriginInvoiceID != nil { // credit notes never credit more than their invoice
		var originTotal, credited int64
		if err := tx.QueryRow(ctx, `SELECT o.total_minor, coalesce((SELECT sum(c.total_minor) FROM books.invoices c
				WHERE c.origin_invoice_id = o.id AND c.id <> $2 AND c.state NOT IN ('draft','cancelled')), 0)
			FROM books.invoices o WHERE o.id = $1 FOR UPDATE OF o`, *v.OriginInvoiceID, v.ID).Scan(&originTotal, &credited); err != nil {
			return v, err
		}
		if credited+v.TotalMinor > originTotal {
			return v, apperr.Unprocessable("over_credit", fmt.Sprintf("credit note total %d exceeds what is left to credit on the invoice (%d of %d)",
				v.TotalMinor, max(originTotal-credited, 0), originTotal))
		}
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return v, err
	}
	c, err := companyByID(ctx, tx, v.CompanyID)
	if err != nil {
		return v, err
	}
	recvCode := st.Accounts.Receivable
	if !IsSales(v.Kind) {
		recvCode = st.Accounts.Payable
	}
	accs, err := accountsFor(ctx, tx, c.ID, recvCode)
	if err != nil {
		return v, err
	}
	receivable := accs[recvCode]
	taxAccounts := map[uuid.UUID]uuid.UUID{}
	for _, l := range v.Lines {
		if l.TaxID != nil && l.TaxMinor > 0 {
			if _, ok := taxAccounts[*l.TaxID]; ok {
				continue
			}
			t, err := taxByID(ctx, tx, *l.TaxID)
			if err != nil {
				return v, err
			}
			if t.AccountID != nil {
				taxAccounts[t.ID] = *t.AccountID
			}
		}
	}
	date, err := s.resolveDate(ctx, tx, c, st, v.IssueDate, automated)
	if err != nil {
		return v, err
	}
	fy := FiscalYear(date, c.FiscalYearStartMonth)
	n, err := nextNumber(ctx, tx, tid, c.ID, st.prefix(v.Kind), fy, s.now())
	if err != nil {
		return v, err
	}
	number := FormatNumber(st.prefix(v.Kind), fy, n, clampPad(st.SequencePadding))
	v.Number = &number
	lines, err := invoiceEntryLines(v, receivable, taxAccounts)
	if err != nil {
		return v, err
	}
	memo := sourceTypeLabel(v.Kind) + " " + number
	if v.OrderNumber != "" {
		memo += " · order " + v.OrderNumber
	}
	if v.PartnerName != "" {
		memo += " · " + v.PartnerName
	}
	rate := v.FXRate
	if v.Currency == c.BaseCurrency {
		rate = 0
	}
	res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: journalForKind(v.Kind), Date: date, Ref: number,
		Memo: memo, SourceModule: sourceBooks, SourceType: sourceTypeForKind(v.Kind), SourceID: &v.ID,
		SourceRef: "invoice:" + v.ID.String(), Currency: v.Currency, FXRate: rate, Lines: lines, Automated: automated, BranchID: &v.BranchID})
	if err != nil {
		return v, err
	}
	due := v.DueDate
	if due.Before(date) {
		due = date.AddDays(v.IssueDate.DaysUntil(v.DueDate))
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE books.invoices SET state='posted', number=$2, entry_id=$3, posted_at=$4, issue_date=$5, due_date=$6,
		receivable_account_id=$7, fx_rate=$8::text::numeric, updated_at=$4, version=version+1 WHERE id=$1`,
		id, number, res.Entry.ID, now, date, due, receivable.ID, res.Entry.FXRate.String()); err != nil {
		return v, mapPgErr(err)
	}
	out, _, err := s.loadInvoice(ctx, tx, id)
	if err != nil {
		return out, err
	}
	switch v.Kind {
	case KindOutInvoice:
		err = s.publish(ctx, tx, tid, EventInvoiceIssued, out.ID.String(), map[string]any{
			"invoice_id": out.ID, "number": number, "order_id": out.OrderID, "order_number": out.OrderNumber, "contact_id": out.ContactID,
			"currency": out.Currency, "subtotal_minor": out.SubtotalMinor, "tax_minor": out.TaxMinor, "total_minor": out.TotalMinor,
			"issued_at": now, "issue_date": out.IssueDate.String(), "due_date": out.DueDate.String(), "journal_entry_id": res.Entry.ID})
	case KindOutRefund:
		err = s.publish(ctx, tx, tid, EventCreditNoteIssued, out.ID.String(), map[string]any{
			"credit_note_id": out.ID, "number": number, "invoice_id": out.OriginInvoiceID, "order_id": out.OrderID,
			"contact_id": out.ContactID, "reason": out.Notes, "subtotal_minor": out.SubtotalMinor, "tax_minor": out.TaxMinor,
			"total_minor": out.TotalMinor, "currency": out.Currency, "journal_entry_id": res.Entry.ID})
	}
	if err != nil {
		return out, err
	}
	if s.invoices != nil {
		s.invoices.WithLabelValues(v.Kind).Inc()
	}
	if !automated {
		if err := s.audit(ctx, tx, "books.invoice.posted", "books.invoice", id.String(), nil,
			map[string]any{"number": number, "total_minor": out.TotalMinor, "entry": res.Entry.Number}); err != nil {
			return out, err
		}
	}
	// credit notes settle their origin invoice right away (as much as is still due)
	if out.Kind == KindOutRefund || out.Kind == KindInRefund {
		if out.OriginInvoiceID != nil {
			origin, err := invoiceByID(ctx, tx, *out.OriginInvoiceID, true)
			if err != nil {
				return out, err
			}
			if amt := min(origin.amountDue(), out.TotalMinor); amt > 0 {
				if err := s.allocateCreditTx(ctx, tx, tid, out, origin, amt); err != nil {
					return out, err
				}
			}
			out, _, err = s.loadInvoice(ctx, tx, id)
			return out, err
		}
	}
	return out, err
}

func sourceTypeLabel(kind string) string {
	switch kind {
	case KindOutRefund:
		return "Credit note"
	case KindInInvoice:
		return "Vendor bill"
	case KindInRefund:
		return "Vendor refund"
	}
	return "Invoice"
}

// allocateCreditTx settles amount of invoice with credit note cn (both on the same receivable account).
func (s *service) allocateCreditTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cn, inv Invoice, amount int64) error {
	if amount <= 0 || amount > inv.amountDue() || amount > cn.TotalMinor-cn.AmountPaidMinor {
		return ErrOverAllocation.WithMessage("cannot allocate %d from credit note %s to invoice %s", amount, deref(cn.Number), deref(inv.Number))
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `INSERT INTO books.payment_allocations (id, tenant_id, invoice_id, credit_note_id, amount_minor, allocated_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)`, ids.New(), tid, inv.ID, cn.ID, amount, now); err != nil {
		return mapPgErr(err)
	}
	if _, _, err := recomputeInvoice(ctx, tx, cn.ID, now); err != nil {
		return err
	}
	_, _, err := recomputeInvoice(ctx, tx, inv.ID, now)
	return err
}

// CancelInvoice cancels a draft, or a posted document without settlements (its entry is reversed; the number
// stays used — gapless series).
func (s *service) CancelInvoice(ctx context.Context, tid, id uuid.UUID, reason string) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.cancelInvoiceTx(ctx, tx, tid, id, reason, false)
		return err
	})
	return out, err
}

func (s *service) cancelInvoiceTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, reason string, automated bool) (Invoice, error) {
	v, err := invoiceByID(ctx, tx, id, true)
	if err != nil {
		return v, err
	}
	switch v.State {
	case InvCancelled:
		return v, nil
	case InvDraft:
	case InvPosted:
		allocs, err := allocationsOf(ctx, tx, id, true)
		if err != nil {
			return v, err
		}
		if len(allocs) > 0 {
			return v, apperr.Conflict("invoice_has_settlements", "unallocate its payments/credit notes first, or issue a credit note")
		}
		if v.EntryID != nil {
			if _, err := s.reverseTx(ctx, tx, tid, *v.EntryID, ReverseInput{Reason: "cancelled: " + reason, allowDocuments: true,
				sourceRef: "invoice:" + id.String() + ":cancel"}); err != nil {
				return v, err
			}
		}
	default:
		return v, ErrInvoiceState.WithMessage("invoice %s is %s; issue a credit note instead", deref(v.Number), v.State)
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE books.invoices SET state='cancelled', cancelled_at=$2, cancel_reason=$3, updated_at=$2,
		version=version+1 WHERE id=$1`, id, now, truncate(reason, 500)); err != nil {
		return v, mapPgErr(err)
	}
	if !automated {
		if err := s.audit(ctx, tx, "books.invoice.cancelled", "books.invoice", id.String(), map[string]any{"state": v.State},
			map[string]any{"reason": reason}); err != nil {
			return v, err
		}
	}
	out, _, err := s.loadInvoice(ctx, tx, id)
	return out, err
}

// CreditNote issues a full credit note for a posted invoice (or vendor refund for a bill).
func (s *service) CreditNote(ctx context.Context, tid, id uuid.UUID, reason string) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.creditNoteTx(ctx, tx, tid, id, reason, "", Date{}, false)
		return err
	})
	return out, err
}

// creditNoteTx mirrors the remaining (not yet credited) amount of an invoice as a posted credit note and
// allocates it against what is still due. Idempotent on sourceRef when given. date is the credit note's issue
// date (zero = today); event-driven credit notes pass the business date of the refusal/return.
func (s *service) creditNoteTx(ctx context.Context, tx pgx.Tx, tid, invoiceID uuid.UUID, reason, sourceRef string, date Date, automated bool) (Invoice, error) {
	inv, err := invoiceByID(ctx, tx, invoiceID, true)
	if err != nil {
		return inv, err
	}
	if IsRefund(inv.Kind) {
		return inv, apperr.Conflict("not_an_invoice", "credit notes are issued for invoices and bills")
	}
	if inv.State == InvDraft || inv.State == InvCancelled {
		return inv, ErrInvoiceState.WithMessage("invoice is %s", inv.State)
	}
	var credited int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(total_minor), 0) FROM books.invoices WHERE origin_invoice_id = $1 AND state <> 'cancelled'`,
		invoiceID).Scan(&credited); err != nil {
		return inv, err
	}
	if credited >= inv.TotalMinor {
		return inv, apperr.Conflict("already_credited", fmt.Sprintf("invoice %s is already fully credited", deref(inv.Number)))
	}
	lines, err := invoiceLines(ctx, tx, invoiceID)
	if err != nil {
		return inv, err
	}
	in := InvoiceInput{Kind: KindOutRefund, OriginInvoiceID: &inv.ID, Notes: reason, Post: true, Currency: inv.Currency,
		FXRate: inv.FXRate, Ref: deref(inv.Number), sourceModule: sourceBooks, sourceRef: sourceRef, automated: automated,
		IssueDate: date}
	if inv.Kind == KindInInvoice {
		in.Kind = KindInRefund
	}
	inc := inv.TaxInclusive
	in.TaxInclusive = &inc
	if credited > 0 { // partly credited already (a return, a manual credit note): credit exactly what is left per line
		if in.Lines, err = creditLines(ctx, tx, inv, inv.TotalMinor-credited, nil); err != nil {
			return inv, err
		}
		cn, _, err := s.createInvoiceTx(ctx, tx, tid, in)
		return cn, err
	}
	for _, l := range lines {
		net, tax := l.NetMinor, l.TaxMinor
		lid := l.AccountID
		in.Lines = append(in.Lines, InvoiceLineInput{Kind: l.Kind, ProductID: l.ProductID, SKU: l.SKU, Description: l.Description,
			Qty: l.Qty, UnitPriceMinor: l.UnitPriceMinor, DiscountMinor: l.DiscountMinor, AccountID: &lid, UnitCostMinor: l.UnitCostMinor,
			fixed: &LineCalc{NetMinor: net, TaxMinor: tax}, fixedBp: l.TaxRateBps, fixedTax: l.TaxID, fixedTaxSet: true})
	}
	cn, _, err := s.createInvoiceTx(ctx, tx, tid, in)
	return cn, err
}

// ListInvoices lists documents.
func (s *service) ListInvoices(ctx context.Context, tid uuid.UUID, f InvoiceFilter) ([]Invoice, error) {
	var out []Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, f.CompanyID)
		if err != nil {
			return err
		}
		f.CompanyID = c.ID
		out, err = listInvoices(ctx, tx, f)
		return err
	})
	return out, err
}

// GetInvoice returns a document with lines and allocations.
func (s *service) GetInvoice(ctx context.Context, tid, id uuid.UUID) (Invoice, error) {
	var out Invoice
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = s.loadInvoice(ctx, tx, id)
		return err
	})
	return out, err
}
