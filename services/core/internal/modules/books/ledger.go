package books

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

func withTx(ctx context.Context, tx pgx.Tx) context.Context { return db.WithTx(ctx, tx) }

// PostResult is a posted (or already-posted) entry.
type PostResult struct {
	Entry    Entry
	Existing bool // idempotent replay of an existing source_ref
}

// postTx posts a journal entry inside tx. It is idempotent on (SourceModule, SourceRef): a replay returns the
// first entry unchanged. Validation order: idempotency → structure/balance → accounts/taxes → currency →
// period lock → numbering → insert (the database re-checks balance, lock and immutability).
func (s *service) postTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, in PostInput) (PostResult, error) {
	if in.SourceModule == "" {
		in.SourceModule = sourceBooks
	}
	in.SourceRef = strings.TrimSpace(in.SourceRef)
	if in.SourceRef != "" {
		if id, ok, err := entryIDBySource(ctx, tx, in.SourceModule, in.SourceRef); err != nil {
			return PostResult{}, err
		} else if ok {
			e, err := entryByID(ctx, tx, id, false)
			return PostResult{Entry: e, Existing: true}, err
		}
	}
	if err := ValidateLines(in.Lines); err != nil {
		return PostResult{}, err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return PostResult{}, err
	}
	c, err := s.company(ctx, tx, tid, in.CompanyID)
	if err != nil {
		return PostResult{}, err
	}
	if in.Date.IsZero() {
		in.Date = s.today()
	}
	if in.JournalCode == "" {
		in.JournalCode = defaultJournalMisc
	}
	j, err := journalByCode(ctx, tx, c.ID, in.JournalCode)
	if err != nil {
		return PostResult{}, err
	}
	if j.ArchivedAt != nil {
		return PostResult{}, apperr.Unprocessable("journal_archived", fmt.Sprintf("journal %s is archived", j.Code))
	}

	// currency
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if cur == "" {
		cur = c.BaseCurrency
	}
	rate := RateOne
	if cur != c.BaseCurrency {
		if !s.d.Flags.Enabled(ctx, tid, FlagMultiCurrency) {
			return PostResult{}, ErrMultiCurrency
		}
		if in.FXRate > 0 {
			rate = in.FXRate
		} else {
			r, ok, err := rateOn(ctx, tx, cur, c.BaseCurrency, in.Date)
			if err != nil {
				return PostResult{}, err
			}
			if !ok {
				return PostResult{}, ErrNoFXRate.WithMessage("no %s→%s rate on or before %s", cur, c.BaseCurrency, in.Date)
			}
			rate = r
		}
	}

	// accounts and taxes
	var codes []string
	var accIDs []uuid.UUID
	for _, l := range in.Lines {
		if l.AccountID != uuid.Nil {
			accIDs = append(accIDs, l.AccountID)
		} else {
			codes = append(codes, strings.TrimSpace(l.AccountCode))
		}
	}
	byCode, err := accountsByCodes(ctx, tx, c.ID, codes)
	if err != nil {
		return PostResult{}, err
	}
	byID, err := accountsByIDs(ctx, tx, accIDs)
	if err != nil {
		return PostResult{}, err
	}
	taxes := map[string]Tax{}
	rows := make([]lineRow, len(in.Lines))
	var fes []apperr.FieldError
	for i, l := range in.Lines {
		var a Account
		var ok bool
		if l.AccountID != uuid.Nil {
			a, ok = byID[l.AccountID]
		} else {
			a, ok = byCode[strings.TrimSpace(l.AccountCode)]
		}
		f := fmt.Sprintf("lines[%d]", i)
		switch {
		case !ok || a.CompanyID != c.ID:
			fes = append(fes, apperr.Field(f+".account_code", "account_missing", fmt.Sprintf("account %s does not exist", l.AccountCode)))
			continue
		case a.ArchivedAt != nil:
			fes = append(fes, apperr.Field(f+".account_code", "account_archived", fmt.Sprintf("account %s is archived", a.Code)))
			continue
		case a.Currency != nil && *a.Currency != "" && *a.Currency != cur:
			fes = append(fes, apperr.Field(f+".account_code", "currency_mismatch", fmt.Sprintf("account %s only takes %s", a.Code, *a.Currency)))
			continue
		}
		r := lineRow{ID: ids.New(), AccountID: a.ID, ContactID: l.ContactID, PartnerName: truncate(l.PartnerName, 200), Currency: cur,
			Description: truncate(l.Description, 500), AmountCurrencyMinor: l.Debit - l.Credit}
		if l.TaxID != nil || l.TaxCode != "" {
			var t Tax
			if l.TaxID != nil {
				if t, err = taxByID(ctx, tx, *l.TaxID); err != nil {
					fes = append(fes, apperr.Field(f+".tax_code", "tax_missing", "tax does not exist"))
					continue
				}
			} else if cached, ok := taxes[l.TaxCode]; ok {
				t = cached
			} else if t, err = taxByCode(ctx, tx, c.ID, l.TaxCode); err != nil {
				if owner, ok := taxpack.CountryOfCode(l.TaxCode); ok && owner != c.Country {
					return PostResult{}, taxLocked(c, Tax{Code: l.TaxCode, Country: owner}).WithMeta("field", f+".tax_code")
				}
				fes = append(fes, apperr.Field(f+".tax_code", "tax_missing", fmt.Sprintf("tax %s does not exist", l.TaxCode)))
				continue
			}
			if err := taxUsable(c, t); err != nil && in.ReversalOf == nil { // a reversal mirrors history, even a locked code
				return PostResult{}, apperr.From(err).WithMeta("field", f+".tax_code")
			}
			taxes[t.Code] = t
			role := l.TaxRole
			if role == "" {
				role = "base"
				if a.Subtype == "tax_output" || a.Subtype == "tax_input" {
					role = "tax"
				}
			}
			r.TaxID, r.TaxRole = &t.ID, &role
		}
		rows[i] = r
	}
	if len(fes) > 0 {
		return PostResult{}, apperr.Invalid("invalid journal entry", fes...).WithMeta("reason", "account_missing")
	}
	debits, credits, err := BaseAmounts(in.Lines, rate)
	if err != nil {
		return PostResult{}, apperr.Unprocessable("currency_mismatch", err.Error())
	}
	if in.exactBase { // reversals mirror the original base amounts exactly (no re-rounding)
		for i, l := range in.Lines {
			debits[i], credits[i] = l.baseDebit, l.baseCredit
		}
	}
	var total int64
	for i := range rows {
		rows[i].Debit, rows[i].Credit = debits[i], credits[i]
		total += debits[i]
	}

	// period lock (soft setting + hard company lock + locked periods)
	date, err := s.resolveDate(ctx, tx, c, st, in.Date, in.Automated)
	if err != nil {
		return PostResult{}, err
	}
	memo := in.Memo
	if !date.Equal(in.Date) {
		memo = strings.TrimSpace(fmt.Sprintf("%s [accounting date moved from locked %s]", memo, in.Date))
	}

	fy := FiscalYear(date, c.FiscalYearStartMonth)
	if err := ensurePeriods(ctx, tx, tid, c, fy, s.now()); err != nil {
		return PostResult{}, err
	}
	n, err := nextNumber(ctx, tx, tid, c.ID, j.Code, fy, s.now())
	if err != nil {
		return PostResult{}, err
	}
	st.SequencePadding = clampPad(st.SequencePadding)
	sourceType := in.SourceType
	if sourceType == "" {
		sourceType = "manual"
		if in.SourceModule != sourceBooks {
			sourceType = in.SourceModule
		}
	}
	e := Entry{ID: ids.New(), CompanyID: c.ID, JournalID: j.ID, JournalCode: j.Code, Number: FormatNumber(j.Code, fy, n, st.SequencePadding),
		Date: date, Ref: truncate(in.Ref, 200), Memo: truncate(memo, 2000), SourceModule: in.SourceModule, SourceType: truncate(sourceType, 40),
		SourceID: in.SourceID, State: "posted", ReversalOf: in.ReversalOf, Currency: cur, FXRate: rate, TotalMinor: total,
		CreatedBy: truncate(orDefault(in.CreatedBy, actorName(ctx)), 200), PostedAt: s.now(), BranchID: branchOr(in.BranchID, tid)}
	var ref *string
	if in.SourceRef != "" {
		ref = &in.SourceRef
		e.SourceRef = ref
	}
	if err := insertEntry(ctx, tx, tid, e, ref, rows, s.now()); err != nil {
		return PostResult{}, err
	}
	lines, err := entryLines(ctx, tx, e.ID)
	if err != nil {
		return PostResult{}, err
	}
	e.Lines = lines[e.ID]
	if err := s.publish(ctx, tx, tid, EventEntryPosted, e.ID.String(), entryPostedPayload(e, c.BaseCurrency)); err != nil {
		return PostResult{}, err
	}
	if s.posted != nil {
		s.posted.WithLabelValues(in.SourceModule).Inc()
	}
	s.bumpReportEpoch(ctx, tid)
	markPosted(ctx)
	return PostResult{Entry: e}, nil
}

// branchOr is the branch an entry is reported under: the one the source names, else the workspace's default branch
// (contracts.DefaultBranchID: the id stock creates it under, and the id history was backfilled to).
func branchOr(id *uuid.UUID, tid uuid.UUID) uuid.UUID {
	if id != nil && *id != uuid.Nil {
		return *id
	}
	return contracts.DefaultBranchID(tid)
}

// resolveDate returns the accounting date to post on: date itself when open; for automated postings under
// late_posting_policy = next_open_date, the first open day after the locked range(s); otherwise period_locked.
func (s *service) resolveDate(ctx context.Context, tx pgx.Tx, c Company, st Settings, date Date, automated bool) (Date, error) {
	var soft Date
	if st.LockDate != "" {
		var err error
		if soft, err = ParseDate(st.LockDate); err != nil {
			return Date{}, apperr.Internal(fmt.Errorf("books: bad lock_date setting: %w", err))
		}
	}
	for i := 0; i < 36; i++ {
		through, why, err := lockedThrough(ctx, tx, c, soft, date)
		if err != nil {
			return Date{}, err
		}
		if through.IsZero() {
			return date, nil
		}
		if !automated || st.LatePostingPolicy != LateNextOpenDate {
			return Date{}, ErrPeriodLocked.WithMessage("cannot post on %s: %s", date, why)
		}
		date = through.AddDays(1)
	}
	return Date{}, ErrPeriodLocked.WithMessage("no open accounting date found after %s", date)
}

func clampPad(p int) int {
	if p < 4 || p > 10 {
		return defaultSequencePad
	}
	return p
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	for len(string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// entryPostedPayload is the books.journal_entry.posted payload (event catalog §3.6). Lines are capped; large
// entries carry totals per account type instead. Line amounts are base-currency debit/credit, so `currency` is the
// company's base currency; the entry's own currency and rate travel as transaction_currency / fx_rate.
func entryPostedPayload(e Entry, base string) map[string]any {
	type pl struct {
		AccountCode string `json:"account_code"`
		AccountType string `json:"account_type"`
		DebitMinor  int64  `json:"debit_minor"`
		CreditMinor int64  `json:"credit_minor"`
	}
	lines := make([]pl, 0, len(e.Lines))
	totals := map[string]map[string]int64{}
	for _, l := range e.Lines {
		if len(lines) < eventLinesCap {
			lines = append(lines, pl{l.AccountCode, l.AccountType, l.DebitMinor, l.CreditMinor})
		}
		t := totals[l.AccountType]
		if t == nil {
			t = map[string]int64{"debit_minor": 0, "credit_minor": 0}
			totals[l.AccountType] = t
		}
		t["debit_minor"] += l.DebitMinor
		t["credit_minor"] += l.CreditMinor
	}
	p := map[string]any{
		"entry_id": e.ID, "entry_number": e.Number, "journal": e.JournalCode, "entry_date": e.Date.String(),
		"source_module": e.SourceModule, "source_type": e.SourceType, "source_ref": e.SourceRef, "source_id": e.SourceID,
		"currency": base, "transaction_currency": e.Currency, "fx_rate": e.FXRate.String(),
		"total_minor": e.TotalMinor, "reversal_of": e.ReversalOf, "lines": lines,
		"totals_by_type": totals,
	}
	if len(e.Lines) > eventLinesCap {
		p["lines_truncated"] = true
	}
	return p
}

// Post posts an entry in its own (or the ctx's) transaction; validation failures of automated postings are
// recorded as rejections (books.posting.rejected).
func (s *service) Post(ctx context.Context, tid uuid.UUID, in PostInput) (PostResult, error) {
	var res PostResult
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		res, err = s.postTx(ctx, tx, tid, in)
		return err
	})
	if err != nil && in.Automated {
		s.recordRejection(ctx, tid, in.SourceModule, in.SourceRef, err)
	}
	return res, err
}

// rejectionReason classifies a posting error for books.posting.rejected (nil = not a validation failure).
func rejectionReason(err error) (string, bool) {
	ae, ok := apperr.As(err)
	if !ok {
		return "", false
	}
	switch {
	case ae.Code == "unbalanced_entry":
		return "unbalanced", true
	case ae.Code == ErrPeriodLocked.Code:
		return "period_closed", true
	case ae.Code == ErrAccountMissing.Code || ae.Code == "journal_missing" || ae.Code == "tax_missing" || ae.Meta["reason"] == "account_missing":
		return "account_missing", true
	case ae.Code == ErrCurrency.Code || ae.Code == ErrMultiCurrency.Code || ae.Code == ErrNoFXRate.Code:
		return "currency_mismatch", true
	case ae.Code == "duplicate_reference": // a wallet trx id reused with another amount: retrying cannot help
		return "invalid", true
	case ae.Kind == apperr.KindInvalid || ae.Kind == apperr.KindUnprocessable:
		return "invalid", true
	}
	return "", false
}

// recordRejection stores a rejected posting and publishes books.posting.rejected in a SEPARATE transaction (the
// business transaction is rolling back). Best effort: failures are logged.
func (s *service) recordRejection(ctx context.Context, tid uuid.UUID, module, ref string, cause error) {
	reason, ok := rejectionReason(cause)
	if !ok {
		return
	}
	if s.rejected != nil {
		s.rejected.WithLabelValues(reason).Inc()
	}
	// a fresh context: must not join the failing transaction carried by ctx.
	cid, caus := events.CorrelationFrom(ctx)
	fresh := events.WithCorrelation(context.Background(), cid, caus)
	detail := truncate(apperr.From(cause).Message, 1000)
	r := Rejection{ID: ids.New(), SourceModule: orDefault(module, sourceBooks), SourceRef: orDefault(ref, "-"), Reason: reason,
		Detail: detail, CreatedAt: s.now()}
	err := s.d.DB.InTenantTx(fresh, tid, func(tx pgx.Tx) error {
		if err := insertRejection(fresh, tx, tid, r); err != nil {
			return err
		}
		return s.publish(fresh, tx, tid, EventPostingRejected, r.SourceRef, map[string]any{
			"source_module": r.SourceModule, "source_ref": r.SourceRef, "reason": reason, "detail": detail})
	})
	if err != nil && s.d.Log != nil {
		s.d.Log.Error("books: recording posting rejection failed", "tenant", tid, "source_ref", ref, "err", err)
	}
}

// ReverseInput reverses an entry.
type ReverseInput struct {
	Date   Date   `json:"date"`
	Reason string `json:"reason"`
	// internal: documents (invoices, payments, allocations) reverse their own entries.
	allowDocuments bool
	sourceRef      string
	// automated: an event-driven unwind dated at the business date of its cause (Date); a locked date moves to
	// the first open day (late_posting_policy) and the reversal is never dated before the original.
	automated bool
}

// documentSourceTypes are entries owned by a books document; the generic reverse endpoint refuses them.
var documentSourceTypes = map[string]bool{"invoice": true, "credit_note": true, "bill": true, "bill_refund": true,
	"payment": true, "payment_refund": true, "allocation": true, "advance_forfeit": true, "cogs": true, "fx_difference": true,
	"bank_statement": true}

// reverseTx posts the mirror of an entry (debits ↔ credits) and flips the original to reversed.
func (s *service) reverseTx(ctx context.Context, tx pgx.Tx, tid, entryID uuid.UUID, in ReverseInput) (Entry, error) {
	orig, err := entryByID(ctx, tx, entryID, true)
	if err != nil {
		return Entry{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(orig.BranchID); err != nil { // B2: the reversal lands in the origin's branch
		return Entry{}, err
	}
	if orig.State == "reversed" {
		return Entry{}, ErrAlreadyReversed.WithMessage("entry %s is already reversed", orig.Number)
	}
	if orig.ReversalOf != nil {
		return Entry{}, apperr.Conflict("cannot_reverse_reversal", fmt.Sprintf("entry %s is itself a reversal; post a new entry instead", orig.Number))
	}
	if !in.allowDocuments && documentSourceTypes[orig.SourceType] {
		return Entry{}, apperr.Conflict("entry_owned_by_document",
			fmt.Sprintf("entry %s belongs to a %s; cancel or credit the document instead", orig.Number, orig.SourceType))
	}
	var reconciled bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM books.bank_statement_lines s JOIN books.journal_lines l ON l.id = s.journal_line_id
		WHERE l.entry_id = $1)`, entryID).Scan(&reconciled); err != nil {
		return Entry{}, err
	}
	if reconciled {
		return Entry{}, apperr.Conflict("entry_reconciled", fmt.Sprintf("entry %s is reconciled with a bank statement line; unreconcile it first", orig.Number))
	}
	lines, err := entryLines(ctx, tx, entryID)
	if err != nil {
		return Entry{}, err
	}
	// default date: the original date when open, else the first open day after the lock (Automated).
	date, automated := in.Date, in.automated
	if date.IsZero() || (in.automated && date.Before(orig.Date)) {
		date, automated = orig.Date, true
	}
	pls := make([]PostLine, 0, len(lines[entryID]))
	for _, l := range lines[entryID] {
		// mirror in the transaction currency; the original rate keeps the base amounts identical.
		amt := l.AmountCurrencyMinor
		pl := PostLine{AccountID: l.AccountID, ContactID: l.ContactID, PartnerName: l.PartnerName, TaxID: l.TaxID,
			Description: l.Description, baseDebit: l.CreditMinor, baseCredit: l.DebitMinor}
		if l.TaxRole != nil {
			pl.TaxRole = *l.TaxRole
		}
		if amt > 0 {
			pl.Credit = amt
		} else {
			pl.Debit = -amt
		}
		pls = append(pls, pl)
	}
	reason := strings.TrimSpace(in.Reason)
	memo := "Reversal of " + orig.Number
	if reason != "" {
		memo += ": " + reason
	}
	ref := in.sourceRef
	if ref == "" {
		ref = "reversal:" + orig.ID.String()
	}
	res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: orig.CompanyID, JournalCode: orig.JournalCode, Date: date, Ref: orig.Number,
		Memo: memo, SourceModule: sourceBooks, SourceType: "reversal", SourceID: &orig.ID, SourceRef: ref, Currency: orig.Currency,
		FXRate: orig.FXRate, ReversalOf: &orig.ID, Lines: pls, Automated: automated, exactBase: true, BranchID: &orig.BranchID})
	if err != nil {
		return Entry{}, err
	}
	if res.Existing {
		return res.Entry, nil
	}
	if err := markReversed(ctx, tx, orig.ID, res.Entry.ID, s.now()); err != nil {
		return Entry{}, err
	}
	if err := s.publish(ctx, tx, tid, EventEntryReversed, orig.ID.String(), map[string]any{
		"entry_id": orig.ID, "entry_number": orig.Number, "reversal_entry_id": res.Entry.ID,
		"reversal_entry_number": res.Entry.Number, "reason": reason}); err != nil {
		return Entry{}, err
	}
	if err := s.audit(ctx, tx, "books.journal_entry.reversed", "books.journal_entry", orig.ID.String(),
		map[string]any{"number": orig.Number}, map[string]any{"reversal": res.Entry.Number, "reason": reason}); err != nil {
		return Entry{}, err
	}
	return res.Entry, nil
}

// Reverse reverses a manual (non-document) entry.
func (s *service) Reverse(ctx context.Context, tid, entryID uuid.UUID, in ReverseInput) (Entry, error) {
	var out Entry
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.reverseTx(ctx, tx, tid, entryID, in)
		return err
	})
	return out, err
}

// ManualEntryInput is POST /entries.
type ManualEntryInput struct {
	CompanyID   *uuid.UUID        `json:"company_id"`
	JournalCode string            `json:"journal_code"`
	Date        Date              `json:"date"`
	Ref         string            `json:"ref"`
	Memo        string            `json:"memo"`
	Currency    string            `json:"currency"`
	FXRate      Rate              `json:"fx_rate"`
	BranchID    *uuid.UUID        `json:"branch_id"` // the branch to report the entry under (default: the default branch)
	Lines       []ManualEntryLine `json:"lines" ts:"!"`
}

// ManualEntryLine is one line of a manual entry.
type ManualEntryLine struct {
	AccountID   *uuid.UUID `json:"account_id"`
	AccountCode string     `json:"account_code"`
	DebitMinor  int64      `json:"debit_minor"`
	CreditMinor int64      `json:"credit_minor"`
	ContactID   *uuid.UUID `json:"contact_id" ts:"null"`
	PartnerName string     `json:"partner_name"`
	TaxCode     string     `json:"tax_code"`
	Description string     `json:"description"`
}

// PostManual posts a manual entry (books.journal.post). The entry's branch — the one named, else the workspace's
// default — must be within the caller's branches (httpx.BranchScope.Check, public beta B2) before anything is written.
func (s *service) PostManual(ctx context.Context, tid uuid.UUID, in ManualEntryInput, idemKey string) (Entry, error) {
	if err := httpx.BranchScopeFrom(ctx).Check(branchOr(in.BranchID, tid)); err != nil {
		return Entry{}, err
	}
	pi := PostInput{JournalCode: strings.ToUpper(strings.TrimSpace(in.JournalCode)), Date: in.Date, Ref: in.Ref, Memo: in.Memo,
		Currency: in.Currency, FXRate: in.FXRate, SourceModule: sourceBooks, SourceType: "manual", BranchID: in.BranchID}
	if in.CompanyID != nil {
		pi.CompanyID = *in.CompanyID
	}
	if idemKey != "" {
		pi.SourceRef = manualSourceRef(idemKey)
	}
	for _, l := range in.Lines {
		pl := PostLine{AccountCode: l.AccountCode, Debit: l.DebitMinor, Credit: l.CreditMinor, ContactID: l.ContactID,
			PartnerName: l.PartnerName, TaxCode: strings.ToUpper(strings.TrimSpace(l.TaxCode)), Description: l.Description}
		if l.AccountID != nil {
			pl.AccountID = *l.AccountID
		}
		pi.Lines = append(pi.Lines, pl)
	}
	var out Entry
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		res, err := s.postTx(ctx, tx, tid, pi)
		if err != nil {
			return err
		}
		out = res.Entry
		return s.audit(ctx, tx, "books.journal_entry.posted", "books.journal_entry", out.ID.String(), nil,
			map[string]any{"number": out.Number, "total_minor": out.TotalMinor, "memo": out.Memo})
	})
	return out, err
}

// manualSourceRef is the ledger idempotency key of a manual entry posted with an Idempotency-Key: "manual:<key>",
// or "manual:sha256:<hex>" for keys that would not fit journal_entries.source_ref (≤ 200 characters; the platform
// accepts keys up to 255).
func manualSourceRef(key string) string {
	if len(key) <= 180 {
		return "manual:" + key
	}
	sum := sha256.Sum256([]byte(key))
	return "manual:sha256:" + hex.EncodeToString(sum[:])
}

// GetEntry returns an entry with its lines.
func (s *service) GetEntry(ctx context.Context, tid, id uuid.UUID) (Entry, error) {
	var e Entry
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if e, err = entryByID(ctx, tx, id, false); err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(e.BranchID); err != nil { // B2
			return err
		}
		lines, err := entryLines(ctx, tx, id)
		e.Lines = lines[id]
		return err
	})
	return e, err
}

// ListEntries lists entries (keyset pagination on (date, id) descending).
func (s *service) ListEntries(ctx context.Context, tid uuid.UUID, f EntryFilter) ([]Entry, error) {
	var out []Entry
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(nil); err != nil { // B2: the caller's branches
		return nil, err
	}
	err = s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, f.CompanyID)
		if err != nil {
			return err
		}
		f.CompanyID = c.ID
		out, err = listEntries(ctx, tx, f)
		return err
	})
	return out, err
}
