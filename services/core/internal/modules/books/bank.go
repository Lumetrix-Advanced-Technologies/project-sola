package books

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Bank and wallet statement reconciliation (flag books.bank_reconciliation). A statement line is reconciled
// against exactly one ledger line on the statement's account (unique index), either an existing posting (a
// payment, a courier payout …) or a counterpart entry created from the line (bank fee, unknown deposit).

// StatementLineInput is one imported transaction (+ money in, − money out).
type StatementLineInput struct {
	Date        Date   `json:"date" ts:"!"`
	AmountMinor int64  `json:"amount_minor" ts:"!"`
	Ref         string `json:"ref"`
	Description string `json:"description"`
	PartnerName string `json:"partner_name"`
	ExternalID  string `json:"external_id"`
}

// StatementImport is POST /bank-statements. Lines come as a JSON array (lines) or as JSON lines (jsonl: one
// StatementLineInput object per line, the format bank/wallet exports are converted to).
type StatementImport struct {
	AccountCode          string               `json:"account_code" ts:"!"`
	Name                 string               `json:"name"`
	StatementDate        Date                 `json:"statement_date"`
	StartingBalanceMinor *int64               `json:"starting_balance_minor"`
	EndingBalanceMinor   *int64               `json:"ending_balance_minor"`
	Lines                []StatementLineInput `json:"lines"`
	JSONL                string               `json:"jsonl"`
	AutoMatch            bool                 `json:"auto_match"`
}

// ParseJSONLines parses newline-delimited statement lines (blank lines and lines starting with # are skipped).
func ParseJSONLines(s string) ([]StatementLineInput, error) {
	var out []StatementLineInput
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var l StatementLineInput
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			return nil, apperr.Invalid("invalid statement", apperr.Field(fmt.Sprintf("jsonl[%d]", n), "invalid_json", err.Error()))
		}
		out = append(out, l)
		if len(out) > maxStatementLines {
			return nil, apperr.Invalid("invalid statement", apperr.Field("jsonl", "too_many", fmt.Sprintf("at most %d lines", maxStatementLines)))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, apperr.Invalid("invalid statement", apperr.Field("jsonl", "invalid", err.Error()))
	}
	return out, nil
}

// ImportResult reports an import.
type ImportResult struct {
	Statement Statement `json:"statement"`
	Imported  int       `json:"imported"`
	Skipped   int       `json:"skipped_duplicates"`
	AutoMatch *MatchRun `json:"auto_match,omitempty"`
}

func (s *service) bankEnabled(ctx context.Context, tid uuid.UUID) error {
	if !s.d.Flags.Enabled(ctx, tid, FlagBankReconcilation) {
		return ErrBankRecDisabled
	}
	return nil
}

// ImportStatement stores a statement and its lines. Lines whose external_id was already imported for the
// account are skipped (re-importing an overlapping export is safe).
func (s *service) ImportStatement(ctx context.Context, tid uuid.UUID, in StatementImport) (ImportResult, error) {
	var res ImportResult
	if err := s.bankEnabled(ctx, tid); err != nil {
		return res, err
	}
	if strings.TrimSpace(in.JSONL) != "" {
		extra, err := ParseJSONLines(in.JSONL)
		if err != nil {
			return res, err
		}
		in.Lines = append(in.Lines, extra...)
	}
	var fes []apperr.FieldError
	if strings.TrimSpace(in.AccountCode) == "" {
		fes = append(fes, apperr.Field("account_code", "required", "the bank/wallet account to reconcile"))
	}
	if len(in.Lines) == 0 {
		fes = append(fes, apperr.Field("lines", "required", "at least one line (lines or jsonl)"))
	}
	if len(in.Lines) > maxStatementLines {
		fes = append(fes, apperr.Field("lines", "too_many", fmt.Sprintf("at most %d lines", maxStatementLines)))
	}
	var sum int64
	last := Date{}
	for i, l := range in.Lines {
		f := fmt.Sprintf("lines[%d]", i)
		if l.Date.IsZero() {
			fes = append(fes, apperr.Field(f+".date", "required", "date is required"))
		}
		if l.AmountMinor == 0 {
			fes = append(fes, apperr.Field(f+".amount_minor", "zero", "amount must not be zero"))
		}
		if !l.Date.IsZero() && l.Date.After(s.today().AddDays(1)) { // one day of slack for time zones
			fes = append(fes, apperr.Field(f+".date", "future", "statement lines cannot be dated in the future"))
		}
		if len(l.Ref) > 200 || len(l.Description) > 500 || len(l.PartnerName) > 200 || len(l.ExternalID) > 120 {
			fes = append(fes, apperr.Field(f, "too_long", "ref ≤ 200, description ≤ 500, partner_name ≤ 200, external_id ≤ 120"))
		}
		sum += l.AmountMinor
		if l.Date.After(last) {
			last = l.Date
		}
	}
	if len(fes) > 0 {
		return res, apperr.Invalid("invalid statement", fes...)
	}
	start := int64(0)
	if in.StartingBalanceMinor != nil {
		start = *in.StartingBalanceMinor
	}
	end := start + sum
	if in.EndingBalanceMinor != nil && *in.EndingBalanceMinor != end {
		return res, apperr.Unprocessable("statement_unbalanced",
			fmt.Sprintf("starting balance %d + lines %d = %d, but the ending balance is %d", start, sum, end, *in.EndingBalanceMinor))
	}
	if in.StatementDate.IsZero() {
		in.StatementDate = last
	}
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		code := strings.TrimSpace(in.AccountCode)
		accs, err := accountsFor(ctx, tx, c.ID, code)
		if err != nil {
			return err
		}
		acc := accs[code]
		if acc.Type != TypeAsset || !acc.Reconcilable {
			return apperr.Invalid("invalid statement", apperr.Field("account_code", "not_reconcilable",
				fmt.Sprintf("account %s is not a reconcilable asset account", acc.Code)))
		}
		var journalID uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM books.journals WHERE company_id = $1 AND (default_account_id = $2 OR code = 'BNK')
			ORDER BY (default_account_id = $2) DESC NULLS LAST, code LIMIT 1`, c.ID, acc.ID).Scan(&journalID)
		if err != nil {
			return mapPgErr(err)
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = fmt.Sprintf("%s %s", acc.Code, in.StatementDate)
		}
		st := Statement{ID: ids.New(), JournalID: journalID, AccountID: acc.ID, AccountCode: acc.Code, Name: truncate(name, 120),
			Date: in.StatementDate, Currency: orDefault(deref(acc.Currency), c.BaseCurrency), StartingBalanceMinor: start,
			EndingBalanceMinor: end, Source: "import", ImportedBy: truncate(actorName(ctx), 200)}
		now := s.now()
		if _, err := tx.Exec(ctx, `INSERT INTO books.bank_statements (id, tenant_id, company_id, journal_id, account_id, name, statement_date,
			currency, starting_balance_minor, ending_balance_minor, line_count, source, imported_by, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,0,$11,$12,$13,$13)`, st.ID, tid, c.ID, st.JournalID, st.AccountID, st.Name, st.Date,
			st.Currency, st.StartingBalanceMinor, st.EndingBalanceMinor, st.Source, st.ImportedBy, now); err != nil {
			if apperr.HasCode(err, "already_exists") {
				return apperr.Conflict("statement_exists", fmt.Sprintf("a statement named %q already exists for %s", st.Name, acc.Code)).Wrap(err)
			}
			return mapPgErr(err)
		}
		no := 0
		for _, l := range in.Lines {
			ext := strings.TrimSpace(l.ExternalID)
			if ext != "" {
				var dup bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM books.bank_statement_lines WHERE account_id = $1 AND external_id = $2)`,
					acc.ID, ext).Scan(&dup); err != nil {
					return err
				}
				if dup {
					res.Skipped++
					continue
				}
			}
			no++
			if _, err := tx.Exec(ctx, `INSERT INTO books.bank_statement_lines (id, tenant_id, statement_id, account_id, line_no, txn_date,
				amount_minor, ref, description, partner_name, external_id, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12)`, ids.New(), tid, st.ID, acc.ID, no, l.Date, l.AmountMinor,
				strings.TrimSpace(l.Ref), strings.TrimSpace(l.Description), strings.TrimSpace(l.PartnerName), ext, now); err != nil {
				return mapPgErr(err)
			}
		}
		if no == 0 {
			return apperr.Unprocessable("statement_empty", "every line of the statement was already imported")
		}
		res.Imported = no
		if _, err := tx.Exec(ctx, `UPDATE books.bank_statements SET line_count = $2 WHERE id = $1`, st.ID, no); err != nil {
			return err
		}
		if in.AutoMatch {
			run, err := s.autoMatchTx(ctx, tx, tid, st.ID)
			if err != nil {
				return err
			}
			res.AutoMatch = &run
		}
		if res.Statement, err = statementDetail(ctx, tx, st.ID); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.bank_statement.imported", "books.bank_statement", st.ID.String(), nil,
			map[string]any{"account": acc.Code, "lines": no, "skipped": res.Skipped, "name": st.Name})
	})
	return res, err
}

const statementCols = `s.id, s.journal_id, s.account_id, a.code, s.name, s.statement_date, s.currency, s.starting_balance_minor,
	s.ending_balance_minor, s.line_count,
	(SELECT count(*) FROM books.bank_statement_lines l WHERE l.statement_id = s.id AND l.state <> 'unmatched'),
	s.source, s.imported_by, s.created_at`

func scanStatement(r pgx.Row) (Statement, error) {
	var st Statement
	return st, r.Scan(&st.ID, &st.JournalID, &st.AccountID, &st.AccountCode, &st.Name, &st.Date, &st.Currency, &st.StartingBalanceMinor,
		&st.EndingBalanceMinor, &st.LineCount, &st.ReconciledCount, &st.Source, &st.ImportedBy, &st.CreatedAt)
}

const statementLineCols = `id, statement_id, line_no, txn_date, amount_minor, ref, description, partner_name, external_id, state,
	journal_line_id, counterpart_entry_id, reconciled_at, reconciled_by`

func scanStatementLine(r pgx.Row) (StatementLine, error) {
	var l StatementLine
	return l, r.Scan(&l.ID, &l.StatementID, &l.LineNo, &l.Date, &l.AmountMinor, &l.Ref, &l.Description, &l.PartnerName, &l.ExternalID,
		&l.State, &l.JournalLineID, &l.CounterpartEntryID, &l.ReconciledAt, &l.ReconciledBy)
}

func statementDetail(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Statement, error) {
	st, err := scanStatement(tx.QueryRow(ctx, `SELECT `+statementCols+` FROM books.bank_statements s JOIN books.accounts a ON a.id = s.account_id
		WHERE s.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return st, apperr.NotFound("bank statement", id)
	}
	if err != nil {
		return st, err
	}
	rows, err := tx.Query(ctx, `SELECT `+statementLineCols+` FROM books.bank_statement_lines WHERE statement_id = $1 ORDER BY line_no`, id)
	if err != nil {
		return st, err
	}
	st.Lines, err = collect(rows, scanStatementLine)
	return st, err
}

// ListStatements lists statements (newest first).
func (s *service) ListStatements(ctx context.Context, tid uuid.UUID, accountCode string, limit int) ([]Statement, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Statement
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+statementCols+` FROM books.bank_statements s JOIN books.accounts a ON a.id = s.account_id
			WHERE ($1 = '' OR a.code = $1) ORDER BY s.statement_date DESC, s.id DESC LIMIT $2`, strings.TrimSpace(accountCode), limit)
		if err != nil {
			return err
		}
		out, err = collect(rows, scanStatement)
		return err
	})
	return out, err
}

// GetStatement returns a statement with its lines.
func (s *service) GetStatement(ctx context.Context, tid, id uuid.UUID) (Statement, error) {
	var out Statement
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = statementDetail(ctx, tx, id)
		return err
	})
	return out, err
}

func statementLine(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (StatementLine, uuid.UUID, error) {
	q := `SELECT ` + statementLineCols + `, account_id FROM books.bank_statement_lines WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var l StatementLine
	var acc uuid.UUID
	err := tx.QueryRow(ctx, q, id).Scan(&l.ID, &l.StatementID, &l.LineNo, &l.Date, &l.AmountMinor, &l.Ref, &l.Description, &l.PartnerName,
		&l.ExternalID, &l.State, &l.JournalLineID, &l.CounterpartEntryID, &l.ReconciledAt, &l.ReconciledBy, &acc)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, acc, apperr.NotFound("statement line", id)
	}
	return l, acc, err
}

// stmtCurrency is the currency a statement is kept in and whether it is foreign to the company: statements of a
// foreign-currency account match and post on the transaction-currency amounts of its ledger lines.
type stmtCurrency struct {
	Code    string
	Foreign bool
}

func statementCurrency(ctx context.Context, tx pgx.Tx, statementID uuid.UUID) (stmtCurrency, error) {
	var c stmtCurrency
	var base string
	err := tx.QueryRow(ctx, `SELECT s.currency, c.base_currency FROM books.bank_statements s JOIN books.companies c ON c.id = s.company_id
		WHERE s.id = $1`, statementID).Scan(&c.Code, &base)
	c.Code, base = strings.TrimSpace(c.Code), strings.TrimSpace(base)
	c.Foreign = c.Code != "" && c.Code != base
	return c, err
}

// candidates returns the unreconciled ledger lines on account that may match l, scored and best first.
func (s *service) candidates(ctx context.Context, tx pgx.Tx, st Settings, accountID uuid.UUID, l StatementLine, limit int) ([]MatchCandidate, error) {
	w := st.BankMatchWindowDays
	from, to := l.Date.AddDays(-w), l.Date.AddDays(w)
	tol := st.BankMatchToleranceMinor
	cur, err := statementCurrency(ctx, tx, l.StatementID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT jl.id, e.id, e.number, jl.entry_date, x.amount, e.ref, e.memo, jl.partner_name, p.id,
		coalesce(p.statement_ref, '')
		FROM books.journal_lines jl JOIN books.journal_entries e ON e.id = jl.entry_id
		CROSS JOIN LATERAL (SELECT CASE WHEN $7 THEN jl.amount_currency_minor ELSE jl.debit_minor - jl.credit_minor END AS amount) x
		LEFT JOIN books.payments p ON p.entry_id = e.id
		WHERE jl.account_id = $1 AND jl.entry_date BETWEEN $2 AND $3
		  AND e.state = 'posted' AND e.reversal_of IS NULL
		  AND (NOT $7 OR jl.currency = $8)
		  AND abs(x.amount - $4) <= $5
		  AND NOT EXISTS (SELECT 1 FROM books.bank_statement_lines b WHERE b.journal_line_id = jl.id)
		ORDER BY abs(jl.entry_date - $6::date), jl.id LIMIT 200`, accountID, from, to, l.AmountMinor, tol, l.Date, cur.Foreign, cur.Code)
	if err != nil {
		return nil, err
	}
	list, err := collect(rows, func(r pgx.Row) (MatchCandidate, error) {
		var c MatchCandidate
		return c, r.Scan(&c.JournalLineID, &c.EntryID, &c.EntryNumber, &c.Date, &c.AmountMinor, &c.Ref, &c.Memo, &c.PartnerName, &c.PaymentID,
			&c.StatementRef)
	})
	if err != nil {
		return nil, err
	}
	out := make([]MatchCandidate, 0, len(list))
	for i := range list {
		c := list[i]
		if ScoreMatch(l.AmountMinor, l.Date, l.Ref, l.Description, l.PartnerName, &c, w, tol) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Date.Before(out[j].Date)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Suggestions returns match suggestions for a statement line (best first).
func (s *service) Suggestions(ctx context.Context, tid, lineID uuid.UUID) ([]MatchCandidate, error) {
	if err := s.bankEnabled(ctx, tid); err != nil {
		return nil, err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return nil, err
	}
	var out []MatchCandidate
	err = s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		l, acc, err := statementLine(ctx, tx, lineID, false)
		if err != nil {
			return err
		}
		if l.State != "unmatched" {
			out = []MatchCandidate{}
			return nil
		}
		out, err = s.candidates(ctx, tx, st, acc, l, 5)
		return err
	})
	return out, err
}

// ReconcileInput reconciles a statement line: with an existing ledger line (journal_line_id) or by posting a
// counterpart entry (counterpart_account_code: bank fees, interest, an unknown deposit).
type ReconcileInput struct {
	JournalLineID          *uuid.UUID `json:"journal_line_id"`
	CounterpartAccountCode string     `json:"counterpart_account_code"`
	ContactID              *uuid.UUID `json:"contact_id" ts:"null"`
	Description            string     `json:"description"`
}

// Reconcile reconciles one statement line.
func (s *service) Reconcile(ctx context.Context, tid, lineID uuid.UUID, in ReconcileInput) (StatementLine, error) {
	if err := s.bankEnabled(ctx, tid); err != nil {
		return StatementLine{}, err
	}
	var out StatementLine
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out, err = s.reconcileTx(ctx, tx, tid, lineID, in); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.bank_line.reconciled", "books.bank_statement_line", lineID.String(), nil, in)
	})
	return out, err
}

func (s *service) reconcileTx(ctx context.Context, tx pgx.Tx, tid, lineID uuid.UUID, in ReconcileInput) (StatementLine, error) {
	l, accID, err := statementLine(ctx, tx, lineID, true)
	if err != nil {
		return l, err
	}
	if l.State == "reconciled" {
		return l, apperr.Conflict("already_reconciled", fmt.Sprintf("statement line %d is already reconciled", l.LineNo))
	}
	if (in.JournalLineID == nil) == (strings.TrimSpace(in.CounterpartAccountCode) == "") {
		return l, apperr.Invalid("invalid reconciliation", apperr.Field("journal_line_id", "one_of",
			"give exactly one of journal_line_id or counterpart_account_code"))
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return l, err
	}
	var stmtJournal string
	var companyID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT j.code, s.company_id FROM books.bank_statements s JOIN books.journals j ON j.id = s.journal_id
		WHERE s.id = $1`, l.StatementID).Scan(&stmtJournal, &companyID); err != nil {
		return l, err
	}
	cur, err := statementCurrency(ctx, tx, l.StatementID)
	if err != nil {
		return l, err
	}
	postCur := "" // base currency
	if cur.Foreign {
		postCur = cur.Code
	}
	now := s.now()
	var jlID uuid.UUID
	var counterpart *uuid.UUID
	if in.JournalLineID != nil {
		var acc uuid.UUID
		var amount, amountCur int64
		var lineCur, state string
		var reversalOf *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT jl.account_id, jl.debit_minor - jl.credit_minor, jl.amount_currency_minor, jl.currency, e.state, e.reversal_of
			FROM books.journal_lines jl JOIN books.journal_entries e ON e.id = jl.entry_id WHERE jl.id = $1`, *in.JournalLineID).
			Scan(&acc, &amount, &amountCur, &lineCur, &state, &reversalOf)
		if errors.Is(err, pgx.ErrNoRows) {
			return l, apperr.NotFound("journal line", *in.JournalLineID)
		}
		if err != nil {
			return l, err
		}
		if acc != accID {
			return l, apperr.Invalid("invalid reconciliation", apperr.Field("journal_line_id", "wrong_account", "the ledger line is on another account"))
		}
		if state != "posted" || reversalOf != nil {
			return l, apperr.Conflict("entry_reversed", "the ledger line belongs to a reversed (or reversal) entry")
		}
		if cur.Foreign {
			if strings.TrimSpace(lineCur) != cur.Code {
				return l, ErrCurrency.WithMessage("the ledger line is in %s, the statement in %s", lineCur, cur.Code)
			}
			amount = amountCur
		}
		diff := l.AmountMinor - amount
		if diff != 0 {
			if abs64(diff) > st.BankMatchToleranceMinor {
				return l, apperr.Unprocessable("amount_mismatch",
					fmt.Sprintf("statement amount %d differs from the ledger line %d by more than the tolerance %d", l.AmountMinor, amount, st.BankMatchToleranceMinor))
			}
			// book the difference against the rounding account so the bank account matches the statement
			lines := []PostLine{{AccountID: accID, Description: "statement difference"}, {AccountCode: st.Accounts.Rounding, Description: "bank difference"}}
			if diff > 0 {
				lines[0].Debit, lines[1].Credit = diff, diff
			} else {
				lines[0].Credit, lines[1].Debit = -diff, -diff
			}
			if _, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: companyID, JournalCode: stmtJournal, Date: l.Date, Ref: l.Ref,
				Memo: "Bank difference on statement line " + fmt.Sprint(l.LineNo), SourceModule: sourceBooks, SourceType: "bank_statement",
				SourceID: &l.ID, SourceRef: "bank_line:" + l.ID.String() + ":difference:" + ids.New().String(), Currency: postCur,
				Lines: lines}); err != nil {
				return l, err
			}
		}
		jlID = *in.JournalLineID
	} else {
		code := strings.TrimSpace(in.CounterpartAccountCode)
		desc := orDefault(strings.TrimSpace(in.Description), orDefault(l.Description, l.Ref))
		bank := PostLine{AccountID: accID, ContactID: in.ContactID, PartnerName: l.PartnerName, Description: truncate(desc, 500)}
		other := PostLine{AccountCode: code, ContactID: in.ContactID, PartnerName: l.PartnerName, Description: truncate(desc, 500)}
		if l.AmountMinor > 0 {
			bank.Debit, other.Credit = l.AmountMinor, l.AmountMinor
		} else {
			bank.Credit, other.Debit = -l.AmountMinor, -l.AmountMinor
		}
		res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: companyID, JournalCode: stmtJournal, Date: l.Date, Ref: l.Ref,
			Memo: truncate("Statement line: "+desc, 2000), SourceModule: sourceBooks, SourceType: "bank_statement", SourceID: &l.ID,
			SourceRef: "bank_line:" + l.ID.String() + ":" + ids.New().String(), Currency: postCur, Lines: []PostLine{bank, other}})
		if err != nil {
			return l, err
		}
		for _, x := range res.Entry.Lines {
			if x.AccountID == accID {
				jlID = x.ID
				break
			}
		}
		counterpart = &res.Entry.ID
	}
	if _, err := tx.Exec(ctx, `UPDATE books.bank_statement_lines SET state = 'reconciled', journal_line_id = $2, counterpart_entry_id = $3,
		reconciled_at = $4, reconciled_by = $5, updated_at = $4 WHERE id = $1`, l.ID, jlID, counterpart, now, truncate(actorName(ctx), 200)); err != nil {
		if apperr.HasCode(err, "already_exists") {
			return l, apperr.Conflict("ledger_line_taken", "the ledger line is already reconciled with another statement line").Wrap(err)
		}
		return l, mapPgErr(err)
	}
	out, _, err := statementLine(ctx, tx, l.ID, false)
	return out, err
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// Unreconcile undoes a reconciliation (reversing a counterpart entry created from the line) or un-ignores a line.
func (s *service) Unreconcile(ctx context.Context, tid, lineID uuid.UUID, reason string) (StatementLine, error) {
	if err := s.bankEnabled(ctx, tid); err != nil {
		return StatementLine{}, err
	}
	var out StatementLine
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		l, _, err := statementLine(ctx, tx, lineID, true)
		if err != nil {
			return err
		}
		if l.State == "unmatched" {
			out = l
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE books.bank_statement_lines SET state = 'unmatched', journal_line_id = NULL, counterpart_entry_id = NULL,
			reconciled_at = NULL, reconciled_by = '', updated_at = $2 WHERE id = $1`, l.ID, s.now()); err != nil {
			return mapPgErr(err)
		}
		// reverse the entries created from this line (counterpart and difference postings)
		rows, err := tx.Query(ctx, `SELECT id FROM books.journal_entries WHERE source_module = 'books' AND source_type = 'bank_statement'
			AND source_id = $1 AND state = 'posted' AND reversal_of IS NULL ORDER BY posted_at`, l.ID)
		if err != nil {
			return err
		}
		created, err := collect(rows, func(r pgx.Row) (uuid.UUID, error) {
			var id uuid.UUID
			return id, r.Scan(&id)
		})
		if err != nil {
			return err
		}
		for _, id := range created {
			if _, err := s.reverseTx(ctx, tx, tid, id, ReverseInput{Reason: orDefault(reason, "unreconciled"), allowDocuments: true,
				sourceRef: "reversal:" + id.String()}); err != nil {
				return err
			}
		}
		if out, _, err = statementLine(ctx, tx, l.ID, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.bank_line.unreconciled", "books.bank_statement_line", lineID.String(),
			map[string]any{"state": l.State, "journal_line_id": l.JournalLineID}, map[string]any{"reason": reason})
	})
	return out, err
}

// IgnoreLine marks a statement line as not needing reconciliation (duplicates, internal transfers already booked).
func (s *service) IgnoreLine(ctx context.Context, tid, lineID uuid.UUID) (StatementLine, error) {
	if err := s.bankEnabled(ctx, tid); err != nil {
		return StatementLine{}, err
	}
	var out StatementLine
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		l, _, err := statementLine(ctx, tx, lineID, true)
		if err != nil {
			return err
		}
		if l.State == "reconciled" {
			return apperr.Conflict("already_reconciled", "unreconcile the line first")
		}
		if _, err := tx.Exec(ctx, `UPDATE books.bank_statement_lines SET state = 'ignored', reconciled_at = $2, reconciled_by = $3, updated_at = $2
			WHERE id = $1`, l.ID, s.now(), truncate(actorName(ctx), 200)); err != nil {
			return mapPgErr(err)
		}
		out, _, err = statementLine(ctx, tx, l.ID, false)
		return err
	})
	return out, err
}

// MatchRun reports an auto-match pass.
type MatchRun struct {
	Considered int `json:"considered"`
	Matched    int `json:"matched"`
	Ambiguous  int `json:"ambiguous"`
	NoMatch    int `json:"no_match"`
}

// AutoMatch reconciles every unmatched line of a statement whose best suggestion scores at least
// bank_auto_match_min_score and is unambiguous (strictly better than the runner-up).
func (s *service) AutoMatch(ctx context.Context, tid, statementID uuid.UUID) (MatchRun, error) {
	if err := s.bankEnabled(ctx, tid); err != nil {
		return MatchRun{}, err
	}
	var run MatchRun
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if run, err = s.autoMatchTx(ctx, tx, tid, statementID); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.bank_statement.auto_matched", "books.bank_statement", statementID.String(), nil, run)
	})
	return run, err
}

func (s *service) autoMatchTx(ctx context.Context, tx pgx.Tx, tid, statementID uuid.UUID) (MatchRun, error) {
	var run MatchRun
	st, err := s.settings(ctx, tid)
	if err != nil {
		return run, err
	}
	stmt, err := statementDetail(ctx, tx, statementID)
	if err != nil {
		return run, err
	}
	for _, l := range stmt.Lines {
		if l.State != "unmatched" {
			continue
		}
		run.Considered++
		cands, err := s.candidates(ctx, tx, st, stmt.AccountID, l, 2)
		if err != nil {
			return run, err
		}
		switch {
		case len(cands) == 0 || cands[0].Score < st.BankAutoMatchMinScore:
			run.NoMatch++
		case len(cands) > 1 && cands[1].Score == cands[0].Score:
			run.Ambiguous++
		default:
			id := cands[0].JournalLineID
			if _, err := s.reconcileTx(ctx, tx, tid, l.ID, ReconcileInput{JournalLineID: &id}); err != nil {
				return run, err
			}
			run.Matched++
		}
	}
	return run, nil
}
