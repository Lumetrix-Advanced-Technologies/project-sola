package books

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// portImpl provides contracts.Ledger and contracts.Invoicing to other modules. Every call runs in
// d.DB.InTenantTx, which joins a transaction carried by ctx (db.WithTx) — a caller can post atomically with its
// own business write.
type portImpl struct{ s *service }

var (
	_ contracts.Ledger    = (*portImpl)(nil)
	_ contracts.Invoicing = (*portImpl)(nil)
)

// sourceModuleRe mirrors the journal_entries.source_module CHECK.
func validSourceModule(m string) bool {
	if m == "" || len(m) > 31 || m[0] < 'a' || m[0] > 'z' {
		return false
	}
	for _, r := range m {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// Post implements contracts.Ledger: validated, idempotent on (SourceModule, SourceRef), period-lock aware
// (automated: late_posting_policy applies), emits books.journal_entry.posted. Validation failures are recorded
// as books.posting.rejected.
func (p *portImpl) Post(ctx context.Context, tid uuid.UUID, in contracts.JournalEntryInput) (contracts.JournalEntryID, error) {
	s := p.s
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // D-064: a killed module refuses mutating port calls
		return uuid.Nil, err
	}
	src := strings.ToLower(strings.TrimSpace(in.SourceModule))
	if err := in.Validate(); err != nil {
		s.recordRejection(ctx, tid, src, in.SourceRef, err)
		return uuid.Nil, err
	}
	if !validSourceModule(src) {
		return uuid.Nil, apperr.Invalid("invalid journal entry", apperr.Field("source_module", "invalid", "a module id (lower-case)"))
	}
	if src == sourceBooks {
		return uuid.Nil, apperr.Invalid("invalid journal entry", apperr.Field("source_module", "reserved", "books' own source namespace is reserved"))
	}
	if n := len(strings.TrimSpace(in.SourceRef)); n > 200 {
		err := apperr.Invalid("invalid journal entry", apperr.Field("source_ref", "too_long", "source_ref is at most 200 characters"))
		s.recordRejection(ctx, tid, src, truncate(in.SourceRef, 200), err)
		return uuid.Nil, err
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	pi := PostInput{Date: DateOf(orNow(in.Date, s.now())), Memo: in.Memo, Ref: truncate(in.SourceRef, 200), SourceModule: src,
		SourceType: src, SourceRef: in.SourceRef, Currency: cur, Automated: true, JournalCode: defaultJournalMisc, BranchID: in.BranchID}
	for _, l := range in.Lines {
		pi.Lines = append(pi.Lines, PostLine{AccountCode: strings.TrimSpace(l.AccountCode), Debit: l.Debit.Minor, Credit: l.Credit.Minor,
			ContactID: l.PartnerID, Description: l.Memo, TaxCode: strings.ToUpper(strings.TrimSpace(l.TaxCode))})
	}
	res, err := s.Post(ctx, tid, pi)
	if err != nil {
		return uuid.Nil, err
	}
	return res.Entry.ID, nil
}

func orNow(t, now time.Time) time.Time {
	if t.IsZero() {
		return now
	}
	return t
}

// AccountByCode implements contracts.Ledger.
func (p *portImpl) AccountByCode(ctx context.Context, tid uuid.UUID, code string) (contracts.Account, error) {
	var out contracts.Account
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := p.s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		a, err := portAccount(ctx, tx, c.ID, code)
		if err != nil {
			return err
		}
		out = toContractAccount(a, c.BaseCurrency)
		return nil
	})
	return out, err
}

func toContractAccount(a Account, base string) contracts.Account {
	cur := base
	if a.Currency != nil && *a.Currency != "" {
		cur = *a.Currency
	}
	return contracts.Account{ID: a.ID, Code: a.Code, Name: a.Name, Type: a.Type, Currency: cur, Active: a.ArchivedAt == nil}
}

// ReverseEntry implements contracts.Ledger: only entries of non-books sources can be reversed through the port.
func (p *portImpl) ReverseEntry(ctx context.Context, tid uuid.UUID, entryID contracts.JournalEntryID, reason string) (contracts.JournalEntryID, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tid); err != nil {
		return uuid.Nil, err
	}
	var out uuid.UUID
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		e, err := entryByID(ctx, tx, entryID, true)
		if err != nil {
			return err
		}
		if e.SourceModule == sourceBooks {
			return apperr.Conflict("entry_owned_by_books", "entries posted by books itself are reversed through books")
		}
		if e.State == "reversed" && e.ReversedBy != nil { // idempotent
			out = *e.ReversedBy
			return nil
		}
		r, err := p.s.reverseTx(ctx, tx, tid, entryID, ReverseInput{Reason: reason})
		out = r.ID
		return err
	})
	return out, err
}

// EntryBySource implements contracts.Ledger.
func (p *portImpl) EntryBySource(ctx context.Context, tid uuid.UUID, sourceModule, sourceRef string) (contracts.JournalEntryID, bool, error) {
	var (
		id uuid.UUID
		ok bool
	)
	err := p.s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, ok, err = entryIDBySource(ctx, tx, strings.ToLower(strings.TrimSpace(sourceModule)), strings.TrimSpace(sourceRef))
		return err
	})
	return id, ok, err
}

// BalanceOf implements contracts.Ledger.
func (p *portImpl) BalanceOf(ctx context.Context, tid uuid.UUID, code string, asOf time.Time) (contracts.AccountBalance, error) {
	var out contracts.AccountBalance
	day := DateOf(orNow(asOf, p.s.now()))
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := p.s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		a, err := portAccount(ctx, tx, c.ID, code)
		if err != nil {
			return err
		}
		var d, cr int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0) FROM books.account_balances
			WHERE account_id = $1 AND balance_date <= $2`, a.ID, day).Scan(&d, &cr); err != nil {
			return err
		}
		out = contracts.AccountBalance{Account: toContractAccount(a, c.BaseCurrency), AsOf: day.Time(),
			Debit: money.New(d, c.BaseCurrency), Credit: money.New(cr, c.BaseCurrency), Balance: money.New(natural(a.Type, d, cr), c.BaseCurrency)}
		return nil
	})
	return out, err
}

// invoiceRef maps an invoice to the contracts view.
func invoiceRef(v Invoice) contracts.InvoiceRef {
	status := v.State
	if status == InvPartial {
		status = "partially_paid"
	}
	return contracts.InvoiceRef{ID: v.ID, Number: deref(v.Number), Status: status, Total: money.New(v.TotalMinor, v.Currency),
		AmountDue: money.New(v.amountDue(), v.Currency), EntryID: v.EntryID}
}

// InvoiceFromOrder implements contracts.Invoicing (idempotent per order: source ref order:<id>:invoice).
func (p *portImpl) InvoiceFromOrder(ctx context.Context, tid uuid.UUID, o contracts.OrderSnapshot) (contracts.InvoiceRef, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.InvoiceRef{}, err
	}
	if o.ID == uuid.Nil {
		return contracts.InvoiceRef{}, apperr.Invalid("invalid order", apperr.Field("id", "required", "order id is required"))
	}
	at := p.s.now()
	f := factsFromSnapshot(o, at)
	partner := truncate(o.Customer.Name, 200)
	if partner == "" {
		partner = p.s.partnerName(ctx, tid, o.ContactID)
	}
	var out Invoice
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		inv, _, err := p.s.invoiceOrderTx(ctx, tx, tid, f, partner)
		if err != nil {
			return err
		}
		if inv.ID == uuid.Nil {
			return contracts.ErrOrderClosed
		}
		out = inv
		return nil
	})
	if err != nil {
		if _, ok := rejectionReason(err); ok && !apperr.HasCode(err, contracts.ErrOrderClosed.Code) {
			p.s.recordRejection(ctx, tid, "sales", refInvoice(o.ID), err)
		}
		return contracts.InvoiceRef{}, err
	}
	return invoiceRef(out), nil
}

// RecordPayment implements contracts.Invoicing.
func (p *portImpl) RecordPayment(ctx context.Context, tid uuid.UUID, in contracts.PaymentInput) (contracts.PaymentRef, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.PaymentRef{}, err
	}
	pi := PaymentInput{Method: in.Method, AmountMinor: in.Amount.Minor, Currency: in.Amount.Currency, ContactID: in.ContactID,
		OrderID: in.OrderID, InvoiceID: in.InvoiceID, Ref: in.Reference, Memo: in.Memo, StatementRef: in.StatementRef, automated: true}
	if code := strings.TrimSpace(in.AccountCode); code != "" {
		if err := p.checkMoneyAccount(ctx, tid, code); err != nil {
			return contracts.PaymentRef{}, err
		}
		pi.AccountCode = code
	}
	if !in.ReceivedAt.IsZero() {
		pi.Date = DateOf(in.ReceivedAt)
	}
	pay, err := p.s.RecordPayment(ctx, tid, pi)
	if err != nil {
		return contracts.PaymentRef{}, err
	}
	ref := contracts.PaymentRef{ID: pay.ID, Amount: money.New(pay.AmountMinor, pay.Currency), Number: pay.Number,
		Unapplied: money.New(pay.AmountUnappliedMinor, pay.Currency)}
	for _, a := range pay.Allocations {
		if a.ReversedAt == nil {
			id := a.InvoiceID
			ref.InvoiceID = &id
			break
		}
	}
	return ref, nil
}

// InvoiceForOrder implements contracts.Invoicing.
func (p *portImpl) InvoiceForOrder(ctx context.Context, tid, orderID uuid.UUID) (contracts.InvoiceRef, error) {
	var out contracts.InvoiceRef
	err := p.s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		v, ok, err := orderInvoice(ctx, tx, orderID, false)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.NotFound("invoice", orderID)
		}
		out = invoiceRef(v)
		return nil
	})
	return out, err
}

// portAccount looks an account up for another module: an unknown code is 404 not_found (a lookup, not a
// posting validation failure).
func portAccount(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, code string) (Account, error) {
	code = strings.TrimSpace(code)
	a, err := accountByCode(ctx, tx, companyID, code)
	if apperr.HasCode(err, ErrAccountMissing.Code) {
		return a, apperr.NotFound("account", code)
	}
	return a, err
}
