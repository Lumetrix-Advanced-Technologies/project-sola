package books

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// PaymentDirection is one of the payment directions below.
type PaymentDirection = string

// Payment directions.
const (
	DirInbound  PaymentDirection = "inbound"
	DirOutbound PaymentDirection = "outbound"
)

// PaymentInput records money received or paid (POST /payments, POST /invoices/{id}/payments).
type PaymentInput struct {
	Direction       string     `json:"direction" ts:"'inbound' | 'outbound'"` // inbound (default) | outbound
	Method          string     `json:"method" ts:"! PaymentMethod"`
	AmountMinor     int64      `json:"amount_minor" ts:"!"`
	Currency        string     `json:"currency"`
	FXRate          Rate       `json:"fx_rate"`
	Date            Date       `json:"date"`
	ContactID       *uuid.UUID `json:"contact_id" ts:"null"`
	PartnerName     string     `json:"partner_name"`
	OrderID         *uuid.UUID `json:"order_id" ts:"null"`
	InvoiceID       *uuid.UUID `json:"invoice_id" ts:"null"`
	Ref             string     `json:"ref"`
	Memo            string     `json:"memo"`
	AccountCode     string     `json:"account_code"`             // money account override (default per method)
	CounterpartCode string     `json:"counterpart_account_code"` // AR / AP / advances override
	// StatementRef is the reference the merchant's statement shows for the money (a bKash TrxID, a card approval code:
	// what a cashier recorded at the counter, pos B5); the statement matcher matches a line naming it (§3.10).
	StatementRef string `json:"statement_ref" ts:"-"`

	sourceModule string
	sourceRef    string
	refundOf     *uuid.UUID
	automated    bool
	noAllocate   bool
	// heldForRefund: an advance shield holds to refund (BUG-1009): it stays a customer advance, never settling the
	// order's invoice
	heldForRefund bool
}

// --- store ------------------------------------------------------------------------------------------------------

const paymentCols = `p.id, p.company_id, p.number, p.direction, p.method, p.journal_id, p.account_id, p.counterpart_account_id,
	p.amount_minor, p.currency, p.payment_date, p.contact_id, p.partner_name, p.order_id, p.ref, p.memo, p.state, p.entry_id,
	p.amount_allocated_minor, p.amount_refunded_minor, p.amount_forfeited_minor, p.source_module, p.source_ref, p.refund_of, p.created_at,
	p.fx_rate::text, p.held_for_refund, p.statement_ref`

func scanPayment(r pgx.Row) (Payment, error) {
	var p Payment
	err := r.Scan(&p.ID, &p.CompanyID, &p.Number, &p.Direction, &p.Method, &p.JournalID, &p.AccountID, &p.CounterpartAccountID,
		&p.AmountMinor, &p.Currency, &p.Date, &p.ContactID, &p.PartnerName, &p.OrderID, &p.Ref, &p.Memo, &p.State, &p.EntryID,
		&p.AmountAllocatedMinor, &p.AmountRefundedMinor, &p.AmountForfeitedMinor, &p.SourceModule, &p.SourceRef, &p.RefundOf, &p.CreatedAt,
		&p.FXRate, &p.HeldForRefund, &p.StatementRef)
	if err == nil {
		p.AmountUnappliedMinor = p.unapplied()
	}
	return p, err
}

func (p Payment) unapplied() int64 {
	if p.State != "posted" || p.RefundOf != nil {
		return 0
	}
	return p.AmountMinor - p.AmountAllocatedMinor - p.AmountRefundedMinor - p.AmountForfeitedMinor
}

func paymentWhere(ctx context.Context, tx pgx.Tx, lock bool, where string, args ...any) (Payment, bool, error) {
	q := `SELECT ` + paymentCols + ` FROM books.payments p WHERE ` + where
	if lock {
		q += ` FOR UPDATE OF p`
	}
	p, err := scanPayment(tx.QueryRow(ctx, q, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

func paymentByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Payment, error) {
	p, ok, err := paymentWhere(ctx, tx, lock, `p.id = $1`, id)
	if err == nil && !ok {
		return p, apperr.NotFound("payment", id)
	}
	return p, err
}

// orderPayments lists the posted inbound payments recorded for an order (advances, prepayments, COD) that may settle
// its invoice or be forfeited: an advance shield holds to refund is the shopper's money (BUG-1009).
func orderPayments(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]Payment, error) {
	rows, err := tx.Query(ctx, `SELECT `+paymentCols+` FROM books.payments p WHERE p.order_id = $1 AND p.state = 'posted'
		AND p.direction = 'inbound' AND p.refund_of IS NULL AND NOT p.held_for_refund ORDER BY p.payment_date, p.created_at
		FOR UPDATE OF p`, orderID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPayment)
}

// PaymentFilter filters payment listings.
type PaymentFilter struct {
	CompanyID uuid.UUID
	Method    string
	Direction string
	ContactID *uuid.UUID
	OrderID   *uuid.UUID
	From, To  Date
	Q         string
	AfterDate Date
	AfterID   uuid.UUID
	Limit     int
}

func listPayments(ctx context.Context, tx pgx.Tx, f PaymentFilter) ([]Payment, error) {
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
	rows, err := tx.Query(ctx, `SELECT `+paymentCols+` FROM books.payments p
		WHERE p.company_id = $1 AND ($2 = '' OR p.method = $2) AND ($3 = '' OR p.direction = $3)
		  AND ($4::uuid IS NULL OR p.contact_id = $4) AND ($5::uuid IS NULL OR p.order_id = $5)
		  AND ($6::date IS NULL OR p.payment_date >= $6) AND ($7::date IS NULL OR p.payment_date <= $7)
		  AND ($8 = '' OR p.number ILIKE '%' || $8 || '%' OR p.ref ILIKE '%' || $8 || '%' OR p.partner_name ILIKE '%' || $8 || '%')
		  AND ($9::date IS NULL OR (p.payment_date, p.id) < ($9, $10))
		ORDER BY p.payment_date DESC, p.id DESC LIMIT $11`,
		f.CompanyID, f.Method, f.Direction, f.ContactID, f.OrderID, from, to, f.Q, after, f.AfterID, f.Limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPayment)
}

// --- record ---------------------------------------------------------------------------------------------------

// compatible reports whether a payment direction settles a document kind.
func compatible(direction, kind string) bool {
	if direction == DirInbound {
		return kind == KindOutInvoice || kind == KindInRefund
	}
	return kind == KindInInvoice || kind == KindOutRefund
}

// RecordPayment records a payment (and allocates it to its invoice).
func (s *service) RecordPayment(ctx context.Context, tid uuid.UUID, in PaymentInput) (Payment, error) {
	var out Payment
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = s.recordPaymentTx(ctx, tx, tid, in)
		return err
	})
	return out, err
}

// recordPaymentTx posts a payment entry (Dr money / Cr counterpart, or the reverse for outbound) and allocates
// it to the target invoice. Idempotent on (sourceModule, sourceRef) and, for inbound money with a reference, on
// (method, ref) — a wallet trx id is recorded once.
func (s *service) recordPaymentTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, in PaymentInput) (Payment, bool, error) {
	in.Method = NormalizeMethod(in.Method)
	in.Direction = orDefault(strings.TrimSpace(in.Direction), DirInbound)
	in.Ref = truncate(in.Ref, 200)
	in.StatementRef = truncate(strings.TrimSpace(in.StatementRef), 100)
	if in.sourceModule == "" {
		in.sourceModule = sourceBooks
	}
	var fes []apperr.FieldError
	if in.Method == "" {
		fes = append(fes, apperr.Field("method", "invalid", "cash, bank, bkash, nagad, cod_courier or card"))
	}
	if in.Direction != DirInbound && in.Direction != DirOutbound {
		fes = append(fes, apperr.Field("direction", "invalid", "inbound or outbound"))
	}
	if in.AmountMinor <= 0 {
		fes = append(fes, apperr.Field("amount_minor", "invalid", "amount must be positive"))
	}
	if len(fes) > 0 {
		return Payment{}, false, apperr.Invalid("invalid payment", fes...)
	}
	if in.OrderID != nil && in.Direction == DirInbound { // order money (advances, COD) races the order's invoice
		if err := lockOrder(ctx, tx, *in.OrderID); err != nil {
			return Payment{}, false, err
		}
	}
	if in.sourceRef != "" {
		if p, ok, err := paymentWhere(ctx, tx, false, `p.source_module = $1 AND p.source_ref = $2`, in.sourceModule, in.sourceRef); err != nil || ok {
			return p, ok, err
		}
	}
	if in.Ref != "" && in.Direction == DirInbound {
		// a wallet trx id / bank reference is recorded once: the same money again is a replay; another amount under
		// the same reference is a mistake (or a second payment) that must not vanish behind the first one.
		p, ok, err := paymentWhere(ctx, tx, false, `p.method = $1 AND p.ref = $2 AND p.direction = 'inbound' AND p.state = 'posted'`,
			in.Method, in.Ref)
		if err != nil {
			return p, false, err
		}
		if ok {
			if p.AmountMinor != in.AmountMinor || (in.Currency != "" && !strings.EqualFold(strings.TrimSpace(in.Currency), p.Currency)) {
				return Payment{}, false, apperr.Conflict("duplicate_reference", fmt.Sprintf(
					"%s reference %s is already recorded as %s for %d %s", in.Method, in.Ref, p.Number, p.AmountMinor, p.Currency))
			}
			return p, true, nil
		}
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return Payment{}, false, err
	}
	c, err := s.company(ctx, tx, tid, uuid.Nil)
	if err != nil {
		return Payment{}, false, err
	}
	// target invoice
	var target *Invoice
	if in.InvoiceID != nil {
		inv, err := invoiceByID(ctx, tx, *in.InvoiceID, true)
		if err != nil {
			return Payment{}, false, err
		}
		if inv.State == InvDraft || inv.State == InvCancelled {
			return Payment{}, false, ErrInvoiceState.WithMessage("invoice is %s; post it first", inv.State)
		}
		if !compatible(in.Direction, inv.Kind) {
			return Payment{}, false, apperr.Invalid("invalid payment", apperr.Field("direction", "mismatch",
				fmt.Sprintf("a %s payment cannot settle a %s", in.Direction, inv.Kind)))
		}
		target = &inv
	} else if in.OrderID != nil && in.Direction == DirInbound && !in.heldForRefund {
		inv, ok, err := orderInvoice(ctx, tx, *in.OrderID, true)
		if err != nil {
			return Payment{}, false, err
		}
		// only an invoice that is still open takes the money; a late advance for an order that was already paid,
		// credited (refused) or is not invoiced yet is a customer advance (2310), where the advance policy and the
		// refund flow find it — not an unexplained credit on AR that no ageing report shows.
		if ok && (inv.State == InvPosted || inv.State == InvPartial) {
			target = &inv
		}
	}
	if target != nil {
		if in.ContactID == nil {
			in.ContactID = target.ContactID
			if in.ContactID == nil {
				in.ContactID = target.SupplierID
			}
		}
		if in.PartnerName == "" {
			in.PartnerName = target.PartnerName
		}
		if in.OrderID == nil {
			in.OrderID = target.OrderID
		}
		if in.Currency == "" {
			in.Currency = target.Currency
		}
	}
	cur := strings.ToUpper(strings.TrimSpace(orDefault(in.Currency, c.BaseCurrency)))
	if target != nil && cur != target.Currency {
		return Payment{}, false, ErrCurrency.WithMessage("payment in %s cannot settle a %s invoice", cur, target.Currency)
	}
	// accounts
	moneyCode := strings.TrimSpace(in.AccountCode)
	if moneyCode == "" {
		moneyCode = st.methodAccount(in.Method)
	}
	var counterID uuid.UUID
	counterCode := strings.TrimSpace(in.CounterpartCode)
	switch {
	case counterCode != "":
	case target != nil && target.ReceivableAccID != nil:
		counterID = *target.ReceivableAccID
	case in.Direction == DirInbound:
		// money received before any invoice (order prepayment, advance fee, on-account receipt) is a customer
		// advance — a liability applied to AR at allocation time (D-051, contracts.Invoicing.RecordPayment).
		counterCode = st.Accounts.CustomerAdvances
	default:
		counterCode = st.Accounts.Payable
	}
	codes := []string{moneyCode}
	if counterCode != "" {
		codes = append(codes, counterCode)
	}
	accs, err := accountsFor(ctx, tx, c.ID, codes...)
	if err != nil {
		return Payment{}, false, err
	}
	money := accs[moneyCode]
	if counterCode != "" {
		counterID = accs[counterCode].ID
	}
	if counterID == money.ID {
		return Payment{}, false, apperr.Invalid("invalid payment", apperr.Field("counterpart_account_code", "same_account", "counterpart must differ from the money account"))
	}
	jcode := methodJournal(in.Method)
	j, err := journalByCode(ctx, tx, c.ID, jcode)
	if err != nil {
		return Payment{}, false, err
	}
	pid := ids.New()
	moneyLine := PostLine{AccountID: money.ID, ContactID: in.ContactID, PartnerName: in.PartnerName, Description: in.Ref}
	counterLine := PostLine{AccountID: counterID, ContactID: in.ContactID, PartnerName: in.PartnerName, Description: in.Ref}
	if in.Direction == DirInbound {
		moneyLine.Debit, counterLine.Credit = in.AmountMinor, in.AmountMinor
	} else {
		moneyLine.Credit, counterLine.Debit = in.AmountMinor, in.AmountMinor
	}
	stype := "payment"
	if in.refundOf != nil {
		stype = "payment_refund"
	}
	memo := strings.TrimSpace(in.Memo)
	if memo == "" {
		var num string
		if target != nil && target.Number != nil {
			num = *target.Number
		}
		memo = paymentMemo(in.Direction, in.Method, num, in.refundOf != nil)
	}
	rate := in.FXRate
	if cur == c.BaseCurrency {
		rate = 0
	}
	res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: j.Code, Date: in.Date, Ref: in.Ref, Memo: memo,
		SourceModule: sourceBooks, SourceType: stype, SourceID: &pid, SourceRef: "payment:" + pid.String(), Currency: cur, FXRate: rate,
		Lines: []PostLine{moneyLine, counterLine}, Automated: in.automated})
	if err != nil {
		return Payment{}, false, err
	}
	var srcRef *string
	if in.sourceRef != "" {
		srcRef = &in.sourceRef
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `INSERT INTO books.payments (id, tenant_id, company_id, number, direction, method, journal_id, account_id,
		counterpart_account_id, amount_minor, currency, fx_rate, payment_date, contact_id, partner_name, order_id, ref, memo, entry_id,
		source_module, source_ref, refund_of, created_by, created_at, updated_at, held_for_refund, statement_ref)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::text::numeric,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$24,$25,$26)`,
		pid, tid, c.ID, res.Entry.Number, in.Direction, in.Method, j.ID, money.ID, counterID, in.AmountMinor, cur, res.Entry.FXRate.String(),
		res.Entry.Date, in.ContactID, truncate(in.PartnerName, 200), in.OrderID, in.Ref, truncate(in.Memo, 1000), res.Entry.ID,
		in.sourceModule, srcRef, in.refundOf, truncate(actorName(ctx), 200), now, in.heldForRefund && in.Direction == DirInbound,
		in.StatementRef); err != nil {
		return Payment{}, false, mapPgErr(err)
	}
	p, err := paymentByID(ctx, tx, pid, true)
	if err != nil {
		return p, false, err
	}
	payload := map[string]any{"payment_id": p.ID, "number": p.Number, "direction": p.Direction, "method": p.Method,
		"amount_minor": p.AmountMinor, "currency": p.Currency, "invoice_id": nil, "order_id": p.OrderID, "contact_id": p.ContactID,
		"external_ref": p.Ref, "paid_at": now, "payment_date": p.Date.String(), "journal_entry_id": p.EntryID, "refund_of": p.RefundOf,
		// source_module "payments": an online payment sales records from payments.* itself; source_ref "advance:<id>" or
		// "advance:<id>:refund": a wallet advance or its refund, which sales leaves out while shield holds it (BUG-1009)
		"source_module": p.SourceModule, "source_ref": p.SourceRef}
	if target != nil {
		payload["invoice_id"] = target.ID
	}
	if err := s.publish(ctx, tx, tid, EventPaymentRecorded, p.ID.String(), payload); err != nil {
		return p, false, err
	}
	if target != nil && !in.noAllocate {
		if amt := min(p.AmountMinor, target.amountDue()); amt > 0 {
			if err := s.allocatePaymentTx(ctx, tx, tid, p.ID, target.ID, amt); err != nil {
				return p, false, err
			}
		}
	}
	if !in.automated {
		if err := s.audit(ctx, tx, "books.payment.recorded", "books.payment", p.ID.String(), nil,
			map[string]any{"number": p.Number, "method": p.Method, "amount_minor": p.AmountMinor, "direction": p.Direction}); err != nil {
			return p, false, err
		}
	}
	p, err = paymentByID(ctx, tx, pid, false)
	if err == nil {
		p.Allocations, err = allocationsOf(ctx, tx, pid, false)
	}
	return p, false, err
}

// allocatePaymentTx settles amount of an invoice with a payment. When the payment's counterpart is not the
// invoice's receivable/payable account (e.g. a customer advance on 2310), a transfer entry moves the amount. In a
// foreign currency the payment and the document carry different rates: the transfer clears the counterpart at the
// payment's base amount and an exchange-difference entry books the realised gain/loss (Dr/Cr the document's
// account against fx_gain / fx_loss), so a settled document leaves no base-currency residue on AR/AP. Both are
// dated on the later of the payment, the document and the payment's last un-apply (the day the settlement became
// possible: money un-applied on a day is free from that day only, see paymentFreedOn).
func (s *service) allocatePaymentTx(ctx context.Context, tx pgx.Tx, tid, paymentID, invoiceID uuid.UUID, amount int64) error {
	p, err := paymentByID(ctx, tx, paymentID, true)
	if err != nil {
		return err
	}
	inv, err := invoiceByID(ctx, tx, invoiceID, true)
	if err != nil {
		return err
	}
	if p.State != "posted" || p.RefundOf != nil {
		return apperr.Conflict("payment_not_allocatable", "only posted payments can be allocated")
	}
	if inv.State != InvPosted && inv.State != InvPartial {
		return ErrInvoiceState.WithMessage("invoice %s is %s", deref(inv.Number), inv.State)
	}
	if !compatible(p.Direction, inv.Kind) {
		return apperr.Unprocessable("direction_mismatch", fmt.Sprintf("a %s payment cannot settle a %s", p.Direction, inv.Kind))
	}
	if p.Currency != inv.Currency {
		return ErrCurrency.WithMessage("payment currency %s ≠ invoice currency %s", p.Currency, inv.Currency)
	}
	if amount <= 0 || amount > p.unapplied() || amount > inv.amountDue() {
		return ErrOverAllocation.WithMessage("cannot allocate %d (payment unapplied %d, invoice due %d)", amount, p.unapplied(), inv.amountDue())
	}
	payBase, docBase, err := allocationBases(ctx, tx, p, inv, amount)
	if err != nil {
		return err
	}
	date := p.Date
	if inv.IssueDate.After(date) {
		date = inv.IssueDate
	}
	if freed, err := paymentFreedOn(ctx, tx, p.ID); err != nil {
		return err
	} else if freed.After(date) {
		date = freed
	}
	aid := ids.New()
	partner := inv.ContactID
	if partner == nil {
		partner = inv.SupplierID
	}
	var entryID *uuid.UUID
	if inv.ReceivableAccID != nil && *inv.ReceivableAccID != p.CounterpartAccountID {
		// inbound payments credited their counterpart: Dr counterpart / Cr receivable; outbound debited it: Dr payable / Cr counterpart.
		a := PostLine{AccountID: p.CounterpartAccountID, ContactID: partner, PartnerName: inv.PartnerName, Description: p.Number}
		b := PostLine{AccountID: *inv.ReceivableAccID, ContactID: partner, PartnerName: inv.PartnerName, Description: deref(inv.Number)}
		if p.Direction == DirInbound {
			a.Debit, b.Credit = amount, amount
			a.baseDebit, b.baseCredit = payBase, payBase
		} else {
			b.Debit, a.Credit = amount, amount
			b.baseDebit, a.baseCredit = payBase, payBase
		}
		res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: inv.CompanyID, JournalCode: defaultJournalMisc, Date: date,
			Ref: deref(inv.Number), Memo: fmt.Sprintf("Apply %s to %s", p.Number, deref(inv.Number)), SourceModule: sourceBooks,
			SourceType: "allocation", SourceID: &aid, SourceRef: "allocation:" + aid.String(), Currency: p.Currency, FXRate: p.FXRate,
			Lines: []PostLine{a, b}, Automated: true, exactBase: true})
		if err != nil {
			return err
		}
		entryID = &res.Entry.ID
	}
	if diff := payBase - docBase; diff != 0 && inv.ReceivableAccID != nil {
		st, err := s.settings(ctx, tid)
		if err != nil {
			return err
		}
		gain, loss := st.Accounts.fxAccounts()
		doc := PostLine{AccountID: *inv.ReceivableAccID, ContactID: partner, PartnerName: inv.PartnerName, Description: deref(inv.Number)}
		fx := PostLine{ContactID: partner, PartnerName: inv.PartnerName, Description: p.Number}
		// inbound: the document's account had to be credited docBase and got payBase; outbound: debited.
		over := diff > 0
		amt := abs64(diff)
		switch {
		case p.Direction == DirInbound && over:
			doc.Debit, fx.AccountCode, fx.Credit = amt, gain, amt
		case p.Direction == DirInbound:
			doc.Credit, fx.AccountCode, fx.Debit = amt, loss, amt
		case over:
			doc.Credit, fx.AccountCode, fx.Debit = amt, loss, amt
		default:
			doc.Debit, fx.AccountCode, fx.Credit = amt, gain, amt
		}
		if _, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: inv.CompanyID, JournalCode: defaultJournalMisc, Date: date,
			Ref: deref(inv.Number), Memo: fmt.Sprintf("Exchange difference: %s on %s (%s)", p.Number, deref(inv.Number), p.Currency),
			SourceModule: sourceBooks, SourceType: "fx_difference", SourceID: &aid, SourceRef: refAllocationFX(aid),
			Lines: []PostLine{doc, fx}, Automated: true}); err != nil {
			return err
		}
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `INSERT INTO books.payment_allocations (id, tenant_id, invoice_id, payment_id, amount_minor, entry_id,
		allocated_at, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$7)`, aid, tid, inv.ID, p.ID, amount, entryID, now); err != nil {
		return mapPgErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE books.payments SET amount_allocated_minor = amount_allocated_minor + $2, updated_at = $3 WHERE id = $1`,
		p.ID, amount, now); err != nil {
		return mapPgErr(err)
	}
	return s.afterSettlement(ctx, tx, tid, inv.ID)
}

func refAllocationFX(aid uuid.UUID) string { return "allocation:" + aid.String() + ":fx" }

// paymentFreedOn is the latest date on which one of the payment's allocations was un-applied: the date its reversal
// entries were actually posted (a refund's date, the allocation's own date for an undated one, never before the
// allocation, moved past a locked period); zero when none was. The payment's money is applied in the books up to
// that day, so an allocation dated earlier would count it twice in the books of the days between (BUG-0449: a
// second refund re-applied what it un-applied before the first refund's reversal). Allocations without entries
// (a payment on the document's own receivable) move nothing in the ledger and are left out.
func paymentFreedOn(ctx context.Context, tx pgx.Tx, paymentID uuid.UUID) (Date, error) {
	var d Date
	err := tx.QueryRow(ctx, `SELECT max(r.entry_date) FROM books.payment_allocations a
		JOIN books.journal_entries o ON o.source_id = a.id AND o.source_type IN ('allocation', 'fx_difference')
		JOIN books.journal_entries r ON r.reversal_of = o.id
		WHERE a.payment_id = $1 AND a.reversed_at IS NOT NULL`, paymentID).Scan(&d)
	return d, err
}

// allocationBases returns the base-currency value of allocating amount (document currency) on the payment's side
// (its counterpart line) and on the document's side (its receivable/payable line). Shares are cumulative
// (round(base × settled_after / total) − round(base × settled_before / total)), so a fully settled payment or
// document clears its ledger line exactly. Base-currency documents return amount on both sides.
func allocationBases(ctx context.Context, tx pgx.Tx, p Payment, inv Invoice, amount int64) (int64, int64, error) {
	if p.FXRate == RateOne && inv.FXRate == RateOne {
		return amount, amount, nil
	}
	lineBase := func(entryID, accountID uuid.UUID) (int64, error) {
		var b int64
		err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor + credit_minor), 0) FROM books.journal_lines WHERE entry_id = $1 AND account_id = $2`,
			entryID, accountID).Scan(&b)
		return b, err
	}
	share := func(base, before, total int64) (int64, error) {
		if total <= 0 {
			return amount, nil
		}
		hi, err := MulDiv(base, before+amount, total)
		if err != nil {
			return 0, err
		}
		lo, err := MulDiv(base, before, total)
		return hi - lo, err
	}
	pb, err := lineBase(p.EntryID, p.CounterpartAccountID)
	if err != nil {
		return 0, 0, err
	}
	payBase, err := share(pb, p.AmountAllocatedMinor, p.AmountMinor)
	if err != nil {
		return 0, 0, err
	}
	docBase := payBase
	if inv.EntryID != nil && inv.ReceivableAccID != nil {
		ib, err := lineBase(*inv.EntryID, *inv.ReceivableAccID)
		if err != nil {
			return 0, 0, err
		}
		if docBase, err = share(ib, inv.AmountPaidMinor, inv.TotalMinor); err != nil {
			return 0, 0, err
		}
	}
	return payBase, docBase, nil
}

// afterSettlement recomputes an invoice and publishes books.invoice.paid when it became fully paid.
func (s *service) afterSettlement(ctx context.Context, tx pgx.Tx, tid, invoiceID uuid.UUID) error {
	v, paid, err := recomputeInvoice(ctx, tx, invoiceID, s.now())
	if err != nil || !paid || v.Kind != KindOutInvoice {
		return err
	}
	return s.publish(ctx, tx, tid, EventInvoicePaid, v.ID.String(), map[string]any{"invoice_id": v.ID, "number": v.Number,
		"order_id": v.OrderID, "paid_at": s.now(), "total_minor": v.TotalMinor, "currency": v.Currency})
}

// unallocateTx reverses an allocation (and its transfer / exchange-difference entries). at is the business date
// of the unwind (zero = the entries' own dates).
func (s *service) unallocateTx(ctx context.Context, tx pgx.Tx, tid, allocationID uuid.UUID, reason string, at Date) error {
	var a Allocation
	a, err := scanAllocation(tx.QueryRow(ctx, `SELECT `+allocationCols+allocationFrom+` WHERE a.id = $1 FOR UPDATE OF a`, allocationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound("allocation", allocationID)
	}
	if err != nil {
		return err
	}
	if a.ReversedAt != nil {
		return nil
	}
	var revID *uuid.UUID
	if a.EntryID != nil {
		e, err := s.reverseTx(ctx, tx, tid, *a.EntryID, ReverseInput{Reason: "unallocated: " + reason, allowDocuments: true,
			sourceRef: "allocation:" + a.ID.String() + ":reversal", Date: at, automated: !at.IsZero()})
		if err != nil {
			return err
		}
		revID = &e.ID
	}
	if fxID, ok, err := entryIDBySource(ctx, tx, sourceBooks, refAllocationFX(a.ID)); err != nil {
		return err
	} else if ok {
		if _, err := s.reverseTx(ctx, tx, tid, fxID, ReverseInput{Reason: "unallocated: " + reason, allowDocuments: true,
			sourceRef: refAllocationFX(a.ID) + ":reversal", Date: at, automated: !at.IsZero()}); err != nil {
			return err
		}
	}
	now := s.now()
	// reversed_on: the business date from which the allocation no longer settles the document (the aged report,
	// BUG-1017). Its reversal entry's date when it has one (never before the transfer, moved past a locked period);
	// else at (a refund, cancellation or order outcome dated in the past), or for an undated un-apply the payment's or
	// credit note's own date, as a reversal entry would be: it never settled anything (a refund and a payment's
	// cancellation then date it on their own entry: dateUnapplied). reversed_at stays the wall clock.
	if _, err := tx.Exec(ctx, `UPDATE books.payment_allocations a SET reversed_at = $2, reversal_entry_id = $3,
		reversed_on = coalesce((SELECT r.entry_date FROM books.journal_entries r WHERE r.id = $3), $4::date,
			(SELECT p.payment_date FROM books.payments p WHERE p.id = a.payment_id),
			(SELECT c.issue_date FROM books.invoices c WHERE c.id = a.credit_note_id))
		WHERE a.id = $1`, a.ID, now, revID, at); err != nil {
		return mapPgErr(err)
	}
	if a.PaymentID != nil {
		if _, err := tx.Exec(ctx, `UPDATE books.payments SET amount_allocated_minor = amount_allocated_minor - $2, updated_at = $3 WHERE id = $1`,
			*a.PaymentID, a.AmountMinor, now); err != nil {
			return mapPgErr(err)
		}
	}
	if a.CreditNoteID != nil {
		if _, _, err := recomputeInvoice(ctx, tx, *a.CreditNoteID, now); err != nil {
			return err
		}
	}
	_, _, err = recomputeInvoice(ctx, tx, a.InvoiceID, now)
	return err
}

// dateUnapplied dates the un-apply of those allocations that had no entries (a payment on the document's own
// receivable) on the entry that opened the document again in the ledger: the refund's (today for an undated refund,
// where unallocateTx took the payment's date) or the cancelled payment's reversal (moved past a locked period). The
// aged report ends them on it, as the ledger does (BUG-1017).
func dateUnapplied(ctx context.Context, tx pgx.Tx, allocs []Allocation, d Date) error {
	var ids []uuid.UUID
	for _, a := range allocs {
		if a.EntryID == nil {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 || d.IsZero() {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE books.payment_allocations SET reversed_on = $2
		WHERE id = ANY($1) AND reversed_at IS NOT NULL AND reversal_entry_id IS NULL`, ids, d)
	return mapPgErr(err)
}

// Allocate applies part of a payment to an invoice (POST /payments/{id}/allocate).
func (s *service) Allocate(ctx context.Context, tid, paymentID, invoiceID uuid.UUID, amount int64) (Payment, error) {
	var out Payment
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if amount == 0 {
			p, err := paymentByID(ctx, tx, paymentID, false)
			if err != nil {
				return err
			}
			inv, err := invoiceByID(ctx, tx, invoiceID, false)
			if err != nil {
				return err
			}
			amount = min(p.unapplied(), inv.amountDue())
		}
		if err := s.allocatePaymentTx(ctx, tx, tid, paymentID, invoiceID, amount); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "books.payment.allocated", "books.payment", paymentID.String(), nil,
			map[string]any{"invoice_id": invoiceID, "amount_minor": amount}); err != nil {
			return err
		}
		var err error
		out, err = s.paymentDetail(ctx, tx, paymentID)
		return err
	})
	return out, err
}

func (s *service) paymentDetail(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Payment, error) {
	p, err := paymentByID(ctx, tx, id, false)
	if err != nil {
		return p, err
	}
	p.Allocations, err = allocationsOf(ctx, tx, id, false)
	return p, err
}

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

// ListPayments lists payments.
func (s *service) ListPayments(ctx context.Context, tid uuid.UUID, f PaymentFilter) ([]Payment, error) {
	var out []Payment
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, f.CompanyID)
		if err != nil {
			return err
		}
		f.CompanyID = c.ID
		out, err = listPayments(ctx, tx, f)
		return err
	})
	return out, err
}

// GetPayment returns a payment with its allocations.
func (s *service) GetPayment(ctx context.Context, tid, id uuid.UUID) (Payment, error) {
	var out Payment
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.paymentDetail(ctx, tx, id)
		return err
	})
	return out, err
}
