package books

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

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

// --- periods --------------------------------------------------------------------------------------------------

// LockResult reports a period lock.
type LockResult struct {
	CompanyID     uuid.UUID      `json:"company_id"`
	ThroughDate   Date           `json:"through_date"`
	LockedPeriods []FiscalPeriod `json:"locked_periods"`
}

// LockPeriod hard-locks the books through a date: every period ending on or before it is locked and the
// company lock date moves forward (never backward — use ReopenPeriod).
func (s *service) LockPeriod(ctx context.Context, tid uuid.UUID, companyID uuid.UUID, through Date) (LockResult, error) {
	var res LockResult
	if through.IsZero() {
		return res, apperr.Invalid("invalid lock", apperr.Field("through_date", "required", "through_date is required"))
	}
	if through.After(s.today()) {
		return res, apperr.Unprocessable("lock_in_future", "cannot lock a date in the future")
	}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, companyID)
		if err != nil {
			return err
		}
		res.CompanyID, res.ThroughDate = c.ID, through
		if !c.LockDate.IsZero() && !through.After(c.LockDate) {
			return apperr.Conflict("already_locked", fmt.Sprintf("books are already locked through %s", c.LockDate))
		}
		for fy := FiscalYear(through, c.FiscalYearStartMonth) - 1; fy <= FiscalYear(through, c.FiscalYearStartMonth); fy++ {
			if err := ensurePeriods(ctx, tx, tid, c, fy, s.now()); err != nil {
				return err
			}
		}
		who := actorName(ctx)
		rows, err := tx.Query(ctx, `UPDATE books.fiscal_periods SET locked_at=$2, locked_by=$3, updated_at=$2
			WHERE company_id=$1 AND locked_at IS NULL AND ends_on <= $4
			RETURNING id, fiscal_year, name, starts_on, ends_on, locked_at, locked_by`, c.ID, s.now(), who, through)
		if err != nil {
			return err
		}
		res.LockedPeriods, err = collect(rows, func(r pgx.Row) (FiscalPeriod, error) {
			var p FiscalPeriod
			err := r.Scan(&p.ID, &p.FiscalYear, &p.Name, &p.StartsOn, &p.EndsOn, &p.LockedAt, &p.LockedBy)
			p.Locked = true
			return p, err
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.companies SET lock_date=$2, updated_at=$3 WHERE id=$1`, c.ID, through, s.now()); err != nil {
			return err
		}
		for _, p := range res.LockedPeriods {
			if err := s.publish(ctx, tx, tid, EventPeriodClosed, p.ID.String(), map[string]any{"company_id": c.ID, "period_id": p.ID,
				"name": p.Name, "starts_on": p.StartsOn.String(), "ends_on": p.EndsOn.String(), "by": who}); err != nil {
				return err
			}
		}
		if len(res.LockedPeriods) == 0 { // lock date inside a period: still announce the lock
			if err := s.publish(ctx, tx, tid, EventPeriodClosed, c.ID.String(), map[string]any{"company_id": c.ID, "period_id": nil,
				"name": "lock_date", "starts_on": nil, "ends_on": through.String(), "by": who}); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "books.period.locked", "books.company", c.ID.String(),
			map[string]any{"lock_date": c.LockDate}, map[string]any{"lock_date": through, "periods": len(res.LockedPeriods)})
	})
	if err == nil {
		s.bumpReportEpoch(ctx, tid)
	}
	return res, err
}

// ReopenPeriod unlocks every period from a date on and moves the company lock date back before it.
func (s *service) ReopenPeriod(ctx context.Context, tid, companyID uuid.UUID, from Date, reason string) (LockResult, error) {
	var res LockResult
	if from.IsZero() || strings.TrimSpace(reason) == "" {
		return res, apperr.Invalid("invalid reopen", apperr.Field("from_date", "required", "from_date and reason are required"))
	}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, companyID)
		if err != nil {
			return err
		}
		who := actorName(ctx)
		rows, err := tx.Query(ctx, `UPDATE books.fiscal_periods SET locked_at=NULL, locked_by='', updated_at=$2
			WHERE company_id=$1 AND locked_at IS NOT NULL AND ends_on >= $3
			RETURNING id, fiscal_year, name, starts_on, ends_on, locked_at, locked_by`, c.ID, s.now(), from)
		if err != nil {
			return err
		}
		res.LockedPeriods, err = collect(rows, func(r pgx.Row) (FiscalPeriod, error) {
			var p FiscalPeriod
			return p, r.Scan(&p.ID, &p.FiscalYear, &p.Name, &p.StartsOn, &p.EndsOn, &p.LockedAt, &p.LockedBy)
		})
		if err != nil {
			return err
		}
		newLock := from.AddDays(-1)
		res.CompanyID, res.ThroughDate = c.ID, newLock
		if !c.LockDate.IsZero() && !c.LockDate.Before(from) {
			if _, err := tx.Exec(ctx, `UPDATE books.companies SET lock_date=$2, updated_at=$3 WHERE id=$1`, c.ID, newLock, s.now()); err != nil {
				return err
			}
		}
		for _, p := range res.LockedPeriods {
			if err := s.publish(ctx, tx, tid, EventPeriodReopened, p.ID.String(), map[string]any{"company_id": c.ID, "period_id": p.ID,
				"name": p.Name, "starts_on": p.StartsOn.String(), "ends_on": p.EndsOn.String(), "by": who, "reason": reason}); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "books.period.reopened", "books.company", c.ID.String(),
			map[string]any{"lock_date": c.LockDate}, map[string]any{"from": from, "reason": reason, "periods": len(res.LockedPeriods)})
	})
	return res, err
}

// Periods lists fiscal periods (ensuring the current fiscal year exists).
func (s *service) Periods(ctx context.Context, tid uuid.UUID, fy *int) ([]FiscalPeriod, error) {
	var out []FiscalPeriod
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		cur := FiscalYear(s.today(), c.FiscalYearStartMonth)
		if fy != nil {
			cur = *fy
		}
		if err := ensurePeriods(ctx, tx, tid, c, cur, s.now()); err != nil {
			return err
		}
		out, err = listPeriods(ctx, tx, c.ID, fy)
		return err
	})
	return out, err
}

// --- fx rates ---------------------------------------------------------------------------------------------------

// FXRateInput stores a rate.
type FXRateInput struct {
	Date         Date   `json:"date"`
	FromCurrency string `json:"from_currency" ts:"!"`
	ToCurrency   string `json:"to_currency" ts:"!"`
	Rate         Rate   `json:"rate" ts:"! RateString | number"`
	Source       string `json:"source"`
}

// SetFXRate upserts a rate for a date and publishes books.fx_rate.updated.
func (s *service) SetFXRate(ctx context.Context, tid uuid.UUID, in FXRateInput) (FXRate, error) {
	in.FromCurrency = strings.ToUpper(strings.TrimSpace(in.FromCurrency))
	in.ToCurrency = strings.ToUpper(strings.TrimSpace(in.ToCurrency))
	var fes []apperr.FieldError
	if len(in.FromCurrency) != 3 || len(in.ToCurrency) != 3 || in.FromCurrency == in.ToCurrency {
		fes = append(fes, apperr.Field("from_currency", "invalid", "two different ISO 4217 codes are required"))
	}
	if in.Rate <= 0 {
		fes = append(fes, apperr.Field("rate", "invalid", "rate must be positive"))
	}
	if in.Date.IsZero() {
		in.Date = s.today()
	}
	if len(fes) > 0 {
		return FXRate{}, apperr.Invalid("invalid rate", fes...)
	}
	out := FXRate{ID: ids.New(), Date: in.Date, FromCurrency: in.FromCurrency, ToCurrency: in.ToCurrency, Rate: in.Rate,
		Source: orDefault(in.Source, "manual"), CreatedAt: s.now()}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO books.fx_rates (id, tenant_id, rate_date, from_currency, to_currency, rate, source, created_by, created_at)
			VALUES ($1,$2,$3,$4,$5,$6::text::numeric,$7,$8,$9)
			ON CONFLICT (tenant_id, from_currency, to_currency, rate_date) DO UPDATE SET rate = EXCLUDED.rate, source = EXCLUDED.source,
			  created_by = EXCLUDED.created_by, created_at = EXCLUDED.created_at
			RETURNING id`, out.ID, tid, out.Date, out.FromCurrency, out.ToCurrency, out.Rate.String(), out.Source, actorName(ctx), out.CreatedAt).
			Scan(&out.ID); err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, EventFXRateUpdated, out.ID.String(), map[string]any{"base": out.FromCurrency, "quote": out.ToCurrency,
			"rate": out.Rate.String(), "as_of": out.Date.String()})
	})
	return out, err
}

// --- accounts ---------------------------------------------------------------------------------------------------

// AccountInput creates an account.
type AccountInput struct {
	Code         string      `json:"code" ts:"!"`
	Name         string      `json:"name" ts:"!"`
	NameBn       string      `json:"name_bn"`
	Type         AccountType `json:"type" ts:"!"`
	Subtype      string      `json:"subtype"`
	ParentID     *uuid.UUID  `json:"parent_id" ts:"null"`
	Reconcilable bool        `json:"reconcilable"`
	Currency     *string     `json:"currency" ts:"null"`
	Description  string      `json:"description"`
}

// AccountPatch edits an account (code and type are fixed once created).
type AccountPatch struct {
	Name         *string    `json:"name"`
	NameBn       *string    `json:"name_bn"`
	Subtype      *string    `json:"subtype"`
	ParentID     *uuid.UUID `json:"parent_id" ts:"null"`
	Reconcilable *bool      `json:"reconcilable"`
	Description  *string    `json:"description"`
}

func validateAccount(a AccountInput) error {
	var fes []apperr.FieldError
	if !accountCodeRe.MatchString(a.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "1–20 letters, digits, '.', '_' or '-'"))
	}
	if n := len(strings.TrimSpace(a.Name)); n == 0 || n > 200 {
		fes = append(fes, apperr.Field("name", "invalid", "name is required (max 200 chars)"))
	}
	if !ValidAccountType(a.Type) {
		fes = append(fes, apperr.Field("type", "invalid", "asset, liability, equity, income or expense"))
	}
	if a.Subtype != "" && !subtypeRe.MatchString(a.Subtype) {
		fes = append(fes, apperr.Field("subtype", "invalid", "snake_case, max 40 chars"))
	}
	if a.Currency != nil && *a.Currency != "" && !currencyRe.MatchString(*a.Currency) {
		fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid account", fes...)
	}
	return nil
}

// CreateAccount adds an account to the chart.
func (s *service) CreateAccount(ctx context.Context, tid uuid.UUID, in AccountInput) (Account, error) {
	in.Code = strings.TrimSpace(in.Code)
	in.Name = strings.TrimSpace(in.Name)
	if in.Currency != nil {
		up := strings.ToUpper(strings.TrimSpace(*in.Currency))
		in.Currency = &up
		if up == "" {
			in.Currency = nil
		}
	}
	if err := validateAccount(in); err != nil {
		return Account{}, err
	}
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		if in.ParentID != nil {
			p, err := accountByID(ctx, tx, *in.ParentID)
			if err != nil {
				return err
			}
			if p.Type != in.Type || p.CompanyID != c.ID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "type_mismatch", "parent must be an account of the same company and type"))
			}
		}
		a := Account{ID: ids.New(), CompanyID: c.ID, Code: in.Code, Name: in.Name, NameBn: strings.TrimSpace(in.NameBn), Type: in.Type,
			Subtype: orDefault(in.Subtype, "other"), ParentID: in.ParentID, Reconcilable: in.Reconcilable, Currency: in.Currency,
			Description: strings.TrimSpace(in.Description)}
		if err := insertAccount(ctx, tx, tid, a, s.now()); err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.account.created", "books.account", a.ID.String(), nil, out)
	})
	return out, err
}

// UpdateAccount edits an account.
func (s *service) UpdateAccount(ctx context.Context, tid, id uuid.UUID, p AccountPatch) (Account, error) {
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		a, err := accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		before := a
		if p.Name != nil {
			a.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBn != nil {
			a.NameBn = strings.TrimSpace(*p.NameBn)
		}
		if p.Subtype != nil {
			a.Subtype = strings.TrimSpace(*p.Subtype)
		}
		if p.Reconcilable != nil {
			a.Reconcilable = *p.Reconcilable
		}
		if p.Description != nil {
			a.Description = strings.TrimSpace(*p.Description)
		}
		if p.ParentID != nil {
			if *p.ParentID == a.ID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "self", "an account cannot be its own parent"))
			}
			par, err := accountByID(ctx, tx, *p.ParentID)
			if err != nil {
				return err
			}
			if par.Type != a.Type || par.CompanyID != a.CompanyID {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "type_mismatch", "parent must be an account of the same company and type"))
			}
			// the new parent must not descend from the account (6901 → 6903 → 6902 → 6901 would loop the chart)
			var cycle bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up(id, parent_id, depth) AS (
					SELECT id, parent_id, 0 FROM books.accounts WHERE id = $1
					UNION ALL
					SELECT x.id, x.parent_id, up.depth + 1 FROM books.accounts x JOIN up ON x.id = up.parent_id WHERE up.depth < 100)
				SELECT EXISTS (SELECT 1 FROM up WHERE id = $2)`, par.ID, a.ID).Scan(&cycle); err != nil {
				return err
			}
			if cycle {
				return apperr.Invalid("invalid parent", apperr.Field("parent_id", "cycle",
					fmt.Sprintf("account %s is an ancestor of %s; the chart would loop", a.Code, par.Code)))
			}
			a.ParentID = p.ParentID
		}
		if err := validateAccount(AccountInput{Code: a.Code, Name: a.Name, Type: a.Type, Subtype: a.Subtype}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.accounts SET name=$2, name_bn=$3, subtype=$4, parent_id=$5, reconcilable=$6,
			description=$7, updated_at=$8 WHERE id=$1`, a.ID, a.Name, a.NameBn, a.Subtype, a.ParentID, a.Reconcilable, a.Description, s.now()); err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.account.updated", "books.account", id.String(), before, out)
	})
	return out, err
}

// ArchiveAccount archives (archive=true) or restores an account. System accounts and accounts with a balance
// cannot be archived.
func (s *service) ArchiveAccount(ctx context.Context, tid, id uuid.UUID, archive bool) (Account, error) {
	var out Account
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		a, err := accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if archive {
			if a.IsSystem {
				return apperr.Conflict("system_account", fmt.Sprintf("account %s is used by automation and cannot be archived", a.Code))
			}
			var bal int64
			if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor - credit_minor), 0) FROM books.account_balances WHERE account_id=$1`, id).Scan(&bal); err != nil {
				return err
			}
			if bal != 0 {
				return apperr.Conflict("account_has_balance", fmt.Sprintf("account %s has a balance of %d; move it first", a.Code, bal))
			}
			_, err = tx.Exec(ctx, `UPDATE books.accounts SET archived_at=$2, updated_at=$2 WHERE id=$1`, id, s.now())
		} else {
			_, err = tx.Exec(ctx, `UPDATE books.accounts SET archived_at=NULL, updated_at=$2 WHERE id=$1`, id, s.now())
		}
		if err != nil {
			return err
		}
		out, err = accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		action := "books.account.archived"
		if !archive {
			action = "books.account.restored"
		}
		return s.audit(ctx, tx, action, "books.account", id.String(), nil, map[string]any{"code": a.Code})
	})
	return out, err
}

// --- integrity ----------------------------------------------------------------------------------------------------

// Anomaly is one integrity finding.
type Anomaly struct {
	Kind    string     `json:"kind"`
	EntryID *uuid.UUID `json:"entry_id,omitempty"`
	Number  string     `json:"number,omitempty"`
	Detail  string     `json:"detail"`
}

// IntegrityReport is the result of books.verify_ledger_integrity.
type IntegrityReport struct {
	CheckedAt     time.Time `json:"checked_at"`
	Entries       int       `json:"entries"`
	Lines         int       `json:"lines"`
	DebitMinor    int64     `json:"debit_minor"`
	CreditMinor   int64     `json:"credit_minor"`
	TrialBalanced bool      `json:"trial_balanced"`
	Anomalies     []Anomaly `json:"anomalies"`
	OK            bool      `json:"ok"`
}

// VerifyIntegrity recomputes Σ debit = Σ credit per entry and overall, checks line counts, stored totals,
// reversal links, the balance cache and invoice totals, and reports anomalies (never fixes the ledger).
func (s *service) VerifyIntegrity(ctx context.Context, tid uuid.UUID, from, to Date) (IntegrityReport, error) {
	rep := IntegrityReport{CheckedAt: s.now(), Anomalies: []Anomaly{}}
	var fromP, toP *Date
	if !from.IsZero() {
		fromP = &from
	}
	if !to.IsZero() {
		toP = &to
	}
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT entry_id), count(*), coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0)
			FROM books.journal_lines WHERE ($1::date IS NULL OR entry_date >= $1) AND ($2::date IS NULL OR entry_date <= $2)`, fromP, toP).
			Scan(&rep.Entries, &rep.Lines, &rep.DebitMinor, &rep.CreditMinor); err != nil {
			return err
		}
		rep.TrialBalanced = rep.DebitMinor == rep.CreditMinor
		if !rep.TrialBalanced {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "trial_balance", Detail: fmt.Sprintf("Σ debit %d ≠ Σ credit %d", rep.DebitMinor, rep.CreditMinor)})
		}
		add := func(kind, q string, args ...any) error {
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id *uuid.UUID
				var num, detail string
				if err := rows.Scan(&id, &num, &detail); err != nil {
					return err
				}
				rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: kind, EntryID: id, Number: num, Detail: detail})
				if len(rep.Anomalies) > 500 {
					break
				}
			}
			return rows.Err()
		}
		if err := add("unbalanced_entry", `SELECT e.id, e.number, format('debit %s credit %s lines %s total %s', coalesce(sum(l.debit_minor),0),
				coalesce(sum(l.credit_minor),0), count(l.id), e.total_minor)
			FROM books.journal_entries e LEFT JOIN books.journal_lines l ON l.entry_id = e.id
			WHERE ($1::date IS NULL OR e.entry_date >= $1) AND ($2::date IS NULL OR e.entry_date <= $2)
			GROUP BY e.id, e.number, e.total_minor
			HAVING coalesce(sum(l.debit_minor),0) <> coalesce(sum(l.credit_minor),0) OR count(l.id) < 2
			    OR coalesce(sum(l.debit_minor),0) <> e.total_minor
			LIMIT 200`, fromP, toP); err != nil {
			return err
		}
		if err := add("reversal_link", `SELECT e.id, e.number, 'reversed entry without a matching reversal'
			FROM books.journal_entries e WHERE e.state = 'reversed'
			  AND NOT EXISTS (SELECT 1 FROM books.journal_entries r WHERE r.id = e.reversed_by AND r.reversal_of = e.id) LIMIT 100`); err != nil {
			return err
		}
		if err := add("balance_cache", `WITH l AS (SELECT account_id, entry_date, sum(debit_minor) d, sum(credit_minor) c
				FROM books.journal_lines GROUP BY account_id, entry_date)
			SELECT NULL::uuid, coalesce(a.code, ''), format('%s on %s: lines %s/%s, cache %s/%s', coalesce(a.code,'?'), coalesce(l.entry_date, b.balance_date),
			       coalesce(l.d,0), coalesce(l.c,0), coalesce(b.debit_minor,0), coalesce(b.credit_minor,0))
			FROM l FULL JOIN books.account_balances b ON b.account_id = l.account_id AND b.balance_date = l.entry_date
			LEFT JOIN books.accounts a ON a.id = coalesce(l.account_id, b.account_id)
			WHERE coalesce(l.d,0) <> coalesce(b.debit_minor,0) OR coalesce(l.c,0) <> coalesce(b.credit_minor,0) LIMIT 100`); err != nil {
			return err
		}
		if err := add("invoice_totals", `SELECT i.entry_id, coalesce(i.number, i.id::text), format('invoice total %s, lines %s', i.total_minor, coalesce(sum(l.total_minor),0))
			FROM books.invoices i LEFT JOIN books.invoice_lines l ON l.invoice_id = i.id
			WHERE i.state <> 'draft' GROUP BY i.id HAVING i.total_minor <> coalesce(sum(l.total_minor),0) LIMIT 100`); err != nil {
			return err
		}
		return add("invoice_paid", `SELECT i.entry_id, coalesce(i.number, i.id::text), format('amount_paid %s, active allocations %s', i.amount_paid_minor, coalesce(sum(a.amount_minor),0))
			FROM books.invoices i LEFT JOIN books.payment_allocations a ON (a.invoice_id = i.id OR a.credit_note_id = i.id) AND a.reversed_at IS NULL
			WHERE i.state <> 'draft' GROUP BY i.id HAVING i.amount_paid_minor <> coalesce(sum(a.amount_minor),0) LIMIT 100`)
	})
	rep.OK = err == nil && len(rep.Anomalies) == 0
	if err == nil {
		s.mu.Lock()
		s.integrity[tid] = integritySummary{At: rep.CheckedAt, Anomalies: len(rep.Anomalies)}
		s.mu.Unlock()
		if s.anomalies != nil {
			s.anomalies.WithLabelValues(tid.String()).Set(float64(len(rep.Anomalies)))
		}
		if len(rep.Anomalies) > 0 && s.d.Log != nil {
			s.d.Log.Error("books: LEDGER INTEGRITY ANOMALIES (SEV1 if unbalanced, incidents/README §3)", "tenant", tid,
				"anomalies", len(rep.Anomalies), "first", rep.Anomalies[0].Kind)
		}
	}
	return rep, err
}

// RebuildReportCache recomputes books.account_balances from journal_lines and invalidates cached reports.
func (s *service) RebuildReportCache(ctx context.Context, tid uuid.UUID) (map[string]any, error) {
	var before, after int64
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		// serialise with concurrent postings of this tenant for the rebuild
		if _, err := tx.Exec(ctx, `LOCK TABLE books.account_balances IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM books.account_balances`).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM books.account_balances`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO books.account_balances (tenant_id, company_id, account_id, balance_date, debit_minor, credit_minor)
			SELECT tenant_id, company_id, account_id, entry_date, sum(debit_minor), sum(credit_minor)
			  FROM books.journal_lines GROUP BY tenant_id, company_id, account_id, entry_date`)
		after = tag.RowsAffected()
		return err
	})
	if err != nil {
		return nil, err
	}
	s.bumpReportEpoch(ctx, tid)
	return map[string]any{"rows_before": before, "rows_after": after, "rebuilt_at": s.now()}, nil
}
