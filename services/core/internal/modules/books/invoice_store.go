package books

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- invoices -------------------------------------------------------------------------------------------------

const invoiceCols = `i.id, i.company_id, i.kind, i.number, i.state, i.contact_id, i.supplier_id, i.partner_name, i.order_id,
	i.order_number, i.origin_invoice_id, i.issue_date, i.due_date, i.currency, i.fx_rate::text, i.tax_inclusive, i.subtotal_minor,
	i.discount_minor, i.tax_minor, i.total_minor, i.amount_paid_minor, i.ref, i.notes, i.source_module, i.source_ref, i.entry_id,
	coalesce(e.number, ''), i.receivable_account_id, i.posted_at, i.cancelled_at, i.cancel_reason, i.created_by, i.created_at,
	i.updated_at, i.version, i.tax_regime, coalesce(i.tax_country, ''), i.buyer_tax_id, i.branch_id`

const invoiceFrom = ` FROM books.invoices i LEFT JOIN books.journal_entries e ON e.id = i.entry_id `

func scanInvoice(row pgx.Row) (Invoice, error) {
	var v Invoice
	err := row.Scan(&v.ID, &v.CompanyID, &v.Kind, &v.Number, &v.State, &v.ContactID, &v.SupplierID, &v.PartnerName, &v.OrderID,
		&v.OrderNumber, &v.OriginInvoiceID, &v.IssueDate, &v.DueDate, &v.Currency, &v.FXRate, &v.TaxInclusive, &v.SubtotalMinor,
		&v.DiscountMinor, &v.TaxMinor, &v.TotalMinor, &v.AmountPaidMinor, &v.Ref, &v.Notes, &v.SourceModule, &v.SourceRef, &v.EntryID,
		&v.EntryNumber, &v.ReceivableAccID, &v.PostedAt, &v.CancelledAt, &v.CancelReason, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt,
		&v.Version, &v.TaxRegime, &v.TaxCountry, &v.BuyerTaxID, &v.BranchID)
	if err == nil {
		v.AmountDueMinor = v.amountDue()
	}
	return v, err
}

// amountDue is what remains to be settled (0 for drafts and cancelled documents).
func (v Invoice) amountDue() int64 {
	switch v.State {
	case InvPosted, InvPartial:
		return v.TotalMinor - v.AmountPaidMinor
	}
	return 0
}

func invoiceByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Invoice, error) {
	q := `SELECT ` + invoiceCols + invoiceFrom + ` WHERE i.id = $1`
	if lock {
		q += ` FOR UPDATE OF i`
	}
	v, err := scanInvoice(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, apperr.NotFound("invoice", id)
	}
	return v, err
}

func invoiceBySource(ctx context.Context, tx pgx.Tx, module, ref string) (Invoice, bool, error) {
	v, err := scanInvoice(tx.QueryRow(ctx, `SELECT `+invoiceCols+invoiceFrom+` WHERE i.source_module = $1 AND i.source_ref = $2`, module, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, false, nil
	}
	return v, err == nil, err
}

// orderInvoice returns the live (not cancelled) customer invoice of an order.
func orderInvoice(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, lock bool) (Invoice, bool, error) {
	q := `SELECT ` + invoiceCols + invoiceFrom + ` WHERE i.order_id = $1 AND i.kind = 'out_invoice' AND i.state <> 'cancelled'
		ORDER BY i.created_at LIMIT 1`
	if lock {
		q += ` FOR UPDATE OF i`
	}
	v, err := scanInvoice(tx.QueryRow(ctx, q, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return v, false, nil
	}
	return v, err == nil, err
}

func invoiceLines(ctx context.Context, tx pgx.Tx, invoiceID uuid.UUID) ([]InvoiceLine, error) {
	rows, err := tx.Query(ctx, `SELECT l.id, l.line_no, l.kind, l.product_id, l.sku, l.description, l.qty::text, l.unit_price_minor,
		l.discount_minor, l.tax_id, coalesce(t.code, ''), l.tax_rate_bps, l.account_id, a.code, l.net_minor, l.tax_minor, l.total_minor,
		l.unit_cost_minor
		FROM books.invoice_lines l JOIN books.accounts a ON a.id = l.account_id LEFT JOIN books.taxes t ON t.id = l.tax_id
		WHERE l.invoice_id = $1 ORDER BY l.line_no`, invoiceID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (InvoiceLine, error) {
		var l InvoiceLine
		err := r.Scan(&l.ID, &l.LineNo, &l.Kind, &l.ProductID, &l.SKU, &l.Description, qtyText{&l.Qty}, &l.UnitPriceMinor,
			&l.DiscountMinor, &l.TaxID, &l.TaxCode, &l.TaxRateBps, &l.AccountID, &l.AccountCode, &l.NetMinor, &l.TaxMinor, &l.TotalMinor,
			&l.UnitCostMinor)
		return l, err
	})
}

func insertInvoice(ctx context.Context, tx pgx.Tx, tid uuid.UUID, v Invoice, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO books.invoices (id, tenant_id, company_id, kind, state, contact_id, supplier_id, partner_name,
		order_id, order_number, origin_invoice_id, issue_date, due_date, currency, fx_rate, tax_inclusive, subtotal_minor, discount_minor,
		tax_minor, total_minor, ref, notes, source_module, source_ref, created_by, created_at, updated_at, tax_regime, tax_country,
		buyer_tax_id, branch_id)
		VALUES ($1,$2,$3,$4,'draft',$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::text::numeric,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$25,
		$26,nullif($27,''),$28,$29)`,
		v.ID, tid, v.CompanyID, v.Kind, v.ContactID, v.SupplierID, v.PartnerName, v.OrderID, v.OrderNumber, v.OriginInvoiceID,
		v.IssueDate, v.DueDate, v.Currency, v.FXRate.String(), v.TaxInclusive, v.SubtotalMinor, v.DiscountMinor, v.TaxMinor, v.TotalMinor,
		v.Ref, v.Notes, v.SourceModule, v.SourceRef, v.CreatedBy, now, v.TaxRegime, v.TaxCountry, v.BuyerTaxID, v.BranchID)
	return mapPgErr(err)
}

func insertInvoiceLines(ctx context.Context, tx pgx.Tx, tid, invoiceID uuid.UUID, lines []InvoiceLine, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM books.invoice_lines WHERE invoice_id = $1`, invoiceID); err != nil {
		return mapPgErr(err)
	}
	batch := &pgx.Batch{}
	for _, l := range lines {
		batch.Queue(`INSERT INTO books.invoice_lines (id, tenant_id, invoice_id, line_no, kind, product_id, sku, description, qty,
			unit_price_minor, discount_minor, tax_id, tax_rate_bps, account_id, net_minor, tax_minor, total_minor, unit_cost_minor, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::text::numeric,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
			l.ID, tid, invoiceID, l.LineNo, l.Kind, l.ProductID, l.SKU, l.Description, l.Qty.String(), l.UnitPriceMinor, l.DiscountMinor,
			l.TaxID, l.TaxRateBps, l.AccountID, l.NetMinor, l.TaxMinor, l.TotalMinor, l.UnitCostMinor, now)
	}
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return mapPgErr(err)
		}
	}
	return mapPgErr(br.Close())
}

// InvoiceFilter filters invoice listings.
type InvoiceFilter struct {
	CompanyID uuid.UUID
	Kind      string
	State     string
	ContactID *uuid.UUID
	OrderID   *uuid.UUID
	From, To  Date
	Q         string
	Open      bool // posted or partial only
	AfterDate Date
	AfterID   uuid.UUID
	Limit     int
}

func listInvoices(ctx context.Context, tx pgx.Tx, f InvoiceFilter) ([]Invoice, error) {
	var from, to, after *Date
	if !f.From.IsZero() {
		from = &f.From
	}
	if !f.To.IsZero() {
		to = &f.To
	}
	if !f.AfterDate.IsZero() {
		after = &f.AfterDate
	}
	rows, err := tx.Query(ctx, `SELECT `+invoiceCols+invoiceFrom+`
		WHERE i.company_id = $1
		  AND ($2 = '' OR i.kind = $2)
		  AND ($3 = '' OR i.state = $3)
		  AND ($4::uuid IS NULL OR i.contact_id = $4 OR i.supplier_id = $4)
		  AND ($5::uuid IS NULL OR i.order_id = $5)
		  AND ($6::date IS NULL OR i.issue_date >= $6)
		  AND ($7::date IS NULL OR i.issue_date <= $7)
		  AND ($8 = '' OR i.number ILIKE '%' || $8 || '%' OR i.partner_name ILIKE '%' || $8 || '%' OR i.order_number ILIKE '%' || $8 || '%'
		       OR i.ref ILIKE '%' || $8 || '%')
		  AND (NOT $9 OR i.state IN ('posted','partial'))
		  AND ($10::date IS NULL OR (i.issue_date, i.id) < ($10, $11))
		ORDER BY i.issue_date DESC, i.id DESC LIMIT $12`,
		f.CompanyID, f.Kind, f.State, f.ContactID, f.OrderID, from, to, f.Q, f.Open, after, f.AfterID, f.Limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanInvoice)
}

// --- allocations ------------------------------------------------------------------------------------------------

const allocationCols = `a.id, a.invoice_id, a.payment_id, a.credit_note_id, a.amount_minor, a.entry_id, a.allocated_at, a.reversed_at,
	coalesce(i.number, ''), coalesce(p.number, ''), coalesce(c.number, '')`

const allocationFrom = ` FROM books.payment_allocations a JOIN books.invoices i ON i.id = a.invoice_id
	LEFT JOIN books.payments p ON p.id = a.payment_id LEFT JOIN books.invoices c ON c.id = a.credit_note_id `

func scanAllocation(r pgx.Row) (Allocation, error) {
	var a Allocation
	return a, r.Scan(&a.ID, &a.InvoiceID, &a.PaymentID, &a.CreditNoteID, &a.AmountMinor, &a.EntryID, &a.AllocatedAt, &a.ReversedAt,
		&a.InvoiceNumber, &a.PaymentNumber, &a.CreditNoteNumber)
}

// allocationsOf lists allocations touching a document (as invoice, payment or credit note).
func allocationsOf(ctx context.Context, tx pgx.Tx, docID uuid.UUID, activeOnly bool) ([]Allocation, error) {
	rows, err := tx.Query(ctx, `SELECT `+allocationCols+allocationFrom+`
		WHERE (a.invoice_id = $1 OR a.payment_id = $1 OR a.credit_note_id = $1) AND (NOT $2 OR a.reversed_at IS NULL)
		ORDER BY a.allocated_at, a.id`, docID, activeOnly)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAllocation)
}

// recomputeInvoice refreshes amount_paid and the state of a posted invoice / credit note from its active
// allocations. Returns the refreshed document and whether it just became fully settled.
func recomputeInvoice(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (Invoice, bool, error) {
	v, err := invoiceByID(ctx, tx, id, true)
	if err != nil {
		return v, false, err
	}
	if v.State == InvDraft || v.State == InvCancelled {
		return v, false, nil
	}
	var paid, credited int64
	// an invoice is settled by payments and credit notes allocated to it (invoice_id); a credit note by what it
	// was applied to (credit_note_id) plus the refunds paid out against it (invoice_id + payment_id).
	where := `invoice_id = $1`
	if IsRefund(v.Kind) {
		where = `(credit_note_id = $1 OR (invoice_id = $1 AND payment_id IS NOT NULL))`
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(amount_minor), 0), coalesce(sum(amount_minor) FILTER (WHERE credit_note_id IS NOT NULL), 0)
		FROM books.payment_allocations WHERE `+where+` AND reversed_at IS NULL`, id).Scan(&paid, &credited); err != nil {
		return v, false, err
	}
	if IsRefund(v.Kind) {
		credited = 0
	}
	state := InvPosted
	switch {
	case paid >= v.TotalMinor && credited >= v.TotalMinor:
		state = InvCredited
	case paid >= v.TotalMinor:
		state = InvPaid
	case paid > 0:
		state = InvPartial
	}
	wasSettled := v.State == InvPaid || v.State == InvCredited
	if paid == v.AmountPaidMinor && state == v.State {
		return v, false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE books.invoices SET amount_paid_minor = $2, state = $3, updated_at = $4, version = version + 1
		WHERE id = $1`, id, paid, state, now); err != nil {
		return v, false, mapPgErr(err)
	}
	v.AmountPaidMinor, v.State = paid, state
	v.AmountDueMinor = v.amountDue()
	return v, !wasSettled && state == InvPaid, nil
}

// --- order marks ------------------------------------------------------------------------------------------------

// markOrder records that books processed an order status (idempotent). Returns false when already marked.
func markOrder(ctx context.Context, tx pgx.Tx, tid, orderID uuid.UUID, status string, eventID *uuid.UUID, at, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO books.order_marks (tenant_id, order_id, status, event_id, occurred_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, tid, orderID, status, eventID, at, now)
	return tag.RowsAffected() == 1, err
}

// orderClosedWithoutSale reports whether the order was refused, returned or cancelled (a late dispatch/delivery
// event must not invoice it).
func orderClosedWithoutSale(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (string, bool, error) {
	var st string
	err := tx.QueryRow(ctx, `SELECT status FROM books.order_marks WHERE order_id = $1 AND status IN ('refused','returned','cancelled')
		ORDER BY created_at LIMIT 1`, orderID).Scan(&st)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return st, err == nil, err
}
