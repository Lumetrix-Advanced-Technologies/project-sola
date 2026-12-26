package books

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Reports are computed in the company's base currency from books.account_balances (daily debit/credit per
// account, maintained in the posting transaction) and journal_lines, and cached for report_cache_ttl_seconds
// keyed by a per-tenant epoch that every posting bumps.

func (s *service) reportTTL(ctx context.Context, tid uuid.UUID) time.Duration {
	st, err := s.settings(ctx, tid)
	if err != nil {
		return 0
	}
	return time.Duration(st.ReportCacheTTLSeconds) * time.Second
}

// defaultRange fills an empty range with the current fiscal year to date.
func (s *service) defaultRange(c Company, from, to Date) (Date, Date, error) {
	if to.IsZero() {
		to = s.today()
	}
	if from.IsZero() {
		from, _ = FiscalYearRange(FiscalYear(to, c.FiscalYearStartMonth), c.FiscalYearStartMonth)
	}
	if from.After(to) {
		return from, to, apperr.Invalid("invalid range", apperr.Field("from", "after_to", "from must be on or before to"))
	}
	if from.DaysUntil(to) > 3700 {
		return from, to, apperr.Invalid("invalid range", apperr.Field("from", "too_long", "ranges are limited to ten years"))
	}
	return from, to, nil
}

// reportCompany resolves (and provisions on first use) the company in its own short transaction.
func (s *service) reportCompany(ctx context.Context, tid, companyID uuid.UUID) (Company, error) {
	var c Company
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = s.company(ctx, tx, tid, companyID)
		return err
	})
	return c, err
}

// --- trial balance --------------------------------------------------------------------------------------------

// TBRow is one account of the trial balance.
type TBRow struct {
	AccountID          uuid.UUID   `json:"account_id"`
	Code               string      `json:"code"`
	Name               string      `json:"name"`
	NameBn             string      `json:"name_bn"`
	Type               AccountType `json:"type"`
	Subtype            string      `json:"subtype"`
	OpeningDebitMinor  int64       `json:"opening_debit_minor"`
	OpeningCreditMinor int64       `json:"opening_credit_minor"`
	DebitMinor         int64       `json:"debit_minor"`
	CreditMinor        int64       `json:"credit_minor"`
	ClosingDebitMinor  int64       `json:"closing_debit_minor"`
	ClosingCreditMinor int64       `json:"closing_credit_minor"`
	BalanceMinor       int64       `json:"balance_minor"` // closing, in the account's natural sign
}

// TrialBalance is GET /reports/trial-balance.
type TrialBalance struct {
	CompanyID uuid.UUID `json:"company_id"`
	Currency  string    `json:"currency"`
	From      Date      `json:"from"`
	To        Date      `json:"to"`
	Rows      []TBRow   `json:"rows"`
	Totals    TBRow     `json:"totals"`
	Balanced  bool      `json:"balanced"`
}

type acctMove struct {
	Account
	openD, openC, d, c int64
}

// accountMoves returns per-account opening (before from) and period (from..to) debits/credits, from the daily
// balance cache. branchMoves is the same for one branch, read from the lines (the cache has no branch dimension).
func accountMoves(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, from, to Date) ([]acctMove, error) {
	rows, err := tx.Query(ctx, `SELECT `+prefixed("a.", accountCols)+`,
		coalesce(sum(b.debit_minor) FILTER (WHERE b.balance_date < $2), 0),
		coalesce(sum(b.credit_minor) FILTER (WHERE b.balance_date < $2), 0),
		coalesce(sum(b.debit_minor) FILTER (WHERE b.balance_date >= $2), 0),
		coalesce(sum(b.credit_minor) FILTER (WHERE b.balance_date >= $2), 0)
		FROM books.accounts a LEFT JOIN books.account_balances b ON b.account_id = a.id AND b.balance_date <= $3
		WHERE a.company_id = $1 GROUP BY a.id ORDER BY a.code`, companyID, from, to)
	if err != nil {
		return nil, err
	}
	return collectMoves(rows)
}

// branchMoves is accountMoves for the lines reported under one branch (journal_lines.branch_id, beta B1).
func branchMoves(ctx context.Context, tx pgx.Tx, companyID, branchID uuid.UUID, from, to Date) ([]acctMove, error) {
	rows, err := tx.Query(ctx, `SELECT `+prefixed("a.", accountCols)+`,
		coalesce(sum(l.debit_minor) FILTER (WHERE l.entry_date < $2), 0),
		coalesce(sum(l.credit_minor) FILTER (WHERE l.entry_date < $2), 0),
		coalesce(sum(l.debit_minor) FILTER (WHERE l.entry_date >= $2), 0),
		coalesce(sum(l.credit_minor) FILTER (WHERE l.entry_date >= $2), 0)
		FROM books.accounts a LEFT JOIN books.journal_lines l ON l.account_id = a.id AND l.branch_id = $4 AND l.entry_date <= $3
		WHERE a.company_id = $1 GROUP BY a.id ORDER BY a.code`, companyID, from, to, branchID)
	if err != nil {
		return nil, err
	}
	return collectMoves(rows)
}

func collectMoves(rows pgx.Rows) ([]acctMove, error) {
	return collect(rows, func(r pgx.Row) (acctMove, error) {
		var m acctMove
		var cur *string
		err := r.Scan(&m.ID, &m.CompanyID, &m.Code, &m.Name, &m.NameBn, &m.Type, &m.Subtype, &m.ParentID, &m.Reconcilable, &cur,
			&m.Description, &m.IsSystem, &m.ArchivedAt, &m.CreatedAt, &m.UpdatedAt, &m.openD, &m.openC, &m.d, &m.c)
		return m, err
	})
}

// prefixed qualifies a comma-separated column list with a table alias.
func prefixed(alias, cols string) string {
	out := ""
	for i, c := range splitCols(cols) {
		if i > 0 {
			out += ", "
		}
		out += alias + c
	}
	return out
}

func splitCols(cols string) []string {
	var out []string
	cur := ""
	for _, r := range cols {
		switch r {
		case ',':
			out = append(out, cur)
			cur = ""
		case ' ', '\n', '\t':
		default:
			cur += string(r)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func natural(typ string, debit, credit int64) int64 {
	if DebitNormal(typ) {
		return debit - credit
	}
	return credit - debit
}

// TrialBalance computes the trial balance of a period.
func (s *service) TrialBalance(ctx context.Context, tid, companyID uuid.UUID, from, to Date, includeZero bool) (TrialBalance, error) {
	c, err := s.reportCompany(ctx, tid, companyID)
	if err != nil {
		return TrialBalance{}, err
	}
	if from, to, err = s.defaultRange(c, from, to); err != nil {
		return TrialBalance{}, err
	}
	key := fmt.Sprintf("tb:%s:%s:%s:%t", c.ID, from, to, includeZero)
	return cached(ctx, s, tid, s.reportTTL(ctx, tid), key, func() (TrialBalance, error) {
		tb := TrialBalance{CompanyID: c.ID, Currency: c.BaseCurrency, From: from, To: to, Rows: []TBRow{}}
		err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			moves, err := accountMoves(ctx, tx, c.ID, from, to)
			if err != nil {
				return err
			}
			for _, m := range moves {
				open := m.openD - m.openC
				closing := open + m.d - m.c
				r := TBRow{AccountID: m.ID, Code: m.Code, Name: m.Name, NameBn: m.NameBn, Type: m.Type, Subtype: m.Subtype,
					DebitMinor: m.d, CreditMinor: m.c, BalanceMinor: natural(m.Type, m.openD+m.d, m.openC+m.c)}
				if open > 0 {
					r.OpeningDebitMinor = open
				} else {
					r.OpeningCreditMinor = -open
				}
				if closing > 0 {
					r.ClosingDebitMinor = closing
				} else {
					r.ClosingCreditMinor = -closing
				}
				if !includeZero && open == 0 && m.d == 0 && m.c == 0 {
					continue
				}
				tb.Rows = append(tb.Rows, r)
				tb.Totals.OpeningDebitMinor += r.OpeningDebitMinor
				tb.Totals.OpeningCreditMinor += r.OpeningCreditMinor
				tb.Totals.DebitMinor += r.DebitMinor
				tb.Totals.CreditMinor += r.CreditMinor
				tb.Totals.ClosingDebitMinor += r.ClosingDebitMinor
				tb.Totals.ClosingCreditMinor += r.ClosingCreditMinor
			}
			return nil
		})
		tb.Totals.Code, tb.Totals.Name = "", "Total"
		tb.Balanced = tb.Totals.DebitMinor == tb.Totals.CreditMinor && tb.Totals.ClosingDebitMinor == tb.Totals.ClosingCreditMinor &&
			tb.Totals.OpeningDebitMinor == tb.Totals.OpeningCreditMinor
		return tb, err
	})
}

// --- profit and loss --------------------------------------------------------------------------------------------

// ReportLine is one account amount in a statement.
type ReportLine struct {
	AccountID   uuid.UUID `json:"account_id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	NameBn      string    `json:"name_bn"`
	Subtype     string    `json:"subtype"`
	AmountMinor int64     `json:"amount_minor"`
}

// ReportSection groups lines.
type ReportSection struct {
	Key        string       `json:"key"`
	Title      string       `json:"title"`
	Lines      []ReportLine `json:"lines"`
	TotalMinor int64        `json:"total_minor"`
}

// ProfitAndLoss is GET /reports/profit-and-loss.
type ProfitAndLoss struct {
	CompanyID          uuid.UUID        `json:"company_id"`
	BranchID           *uuid.UUID       `json:"branch_id,omitempty" ts:"null"` // set when the report is narrowed to one branch (beta B1)
	Currency           string           `json:"currency"`
	From               Date             `json:"from"`
	To                 Date             `json:"to"`
	Sections           []ReportSection  `json:"sections"`
	IncomeMinor        int64            `json:"income_minor"`
	ExpenseMinor       int64            `json:"expense_minor"`
	GrossProfitMinor   int64            `json:"gross_profit_minor"`
	OperatingProfitMin int64            `json:"operating_profit_minor"`
	NetProfitMinor     int64            `json:"net_profit_minor"`
	GrossMarginBps     int64            `json:"gross_margin_bps"`
	KPIs               map[string]int64 `json:"kpis"`
}

var (
	salesSubtypes = map[string]bool{"revenue": true, "discount": true, "delivery_income": true}
	cosSubtypes   = map[string]bool{"cogs": true, "inventory_writeoff": true}
	otherExpense  = map[string]bool{"fx_loss": true, "rounding": true, "interest": true}
)

// ProfitAndLoss computes the income statement of a period.
// ProfitAndLoss builds the income statement of a period; branchID narrows it to the lines reported under one
// branch (nil = the whole company).
func (s *service) ProfitAndLoss(ctx context.Context, tid, companyID uuid.UUID, from, to Date, branchID *uuid.UUID) (ProfitAndLoss, error) {
	// B2: a branch-scoped caller reads their branch's statement (the lone one unasked), never the company's
	branchID, err := httpx.BranchScopeFrom(ctx).One(branchID)
	if err != nil {
		return ProfitAndLoss{}, err
	}
	c, err := s.reportCompany(ctx, tid, companyID)
	if err != nil {
		return ProfitAndLoss{}, err
	}
	if from, to, err = s.defaultRange(c, from, to); err != nil {
		return ProfitAndLoss{}, err
	}
	key := fmt.Sprintf("pl:%s:%s:%s", c.ID, from, to)
	if branchID != nil {
		key += ":" + branchID.String()
	}
	return cached(ctx, s, tid, s.reportTTL(ctx, tid), key, func() (ProfitAndLoss, error) {
		var moves []acctMove
		err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			if branchID != nil {
				moves, err = branchMoves(ctx, tx, c.ID, *branchID, from, to)
			} else {
				moves, err = accountMoves(ctx, tx, c.ID, from, to)
			}
			return err
		})
		if err != nil {
			return ProfitAndLoss{}, err
		}
		pl := buildPL(c, from, to, moves)
		pl.BranchID = branchID
		return pl, nil
	})
}

func buildPL(c Company, from, to Date, moves []acctMove) ProfitAndLoss {
	pl := ProfitAndLoss{CompanyID: c.ID, Currency: c.BaseCurrency, From: from, To: to, KPIs: map[string]int64{}}
	secs := map[string]*ReportSection{
		"revenue":            {Key: "revenue", Title: "Revenue"},
		"cost_of_sales":      {Key: "cost_of_sales", Title: "Cost of sales"},
		"operating_expenses": {Key: "operating_expenses", Title: "Operating expenses"},
		"other_income":       {Key: "other_income", Title: "Other income"},
		"other_expenses":     {Key: "other_expenses", Title: "Other expenses"},
	}
	for _, m := range moves {
		if m.Type != TypeIncome && m.Type != TypeExpense {
			continue
		}
		amt := natural(m.Type, m.d, m.c)
		if amt == 0 {
			continue
		}
		var k string
		switch {
		case m.Type == TypeIncome && salesSubtypes[m.Subtype]:
			k = "revenue"
		case m.Type == TypeIncome:
			k = "other_income"
		case cosSubtypes[m.Subtype]:
			k = "cost_of_sales"
		case otherExpense[m.Subtype]:
			k = "other_expenses"
		default:
			k = "operating_expenses"
		}
		sec := secs[k]
		sec.Lines = append(sec.Lines, ReportLine{AccountID: m.ID, Code: m.Code, Name: m.Name, NameBn: m.NameBn, Subtype: m.Subtype, AmountMinor: amt})
		sec.TotalMinor += amt
		if m.Type == TypeIncome {
			pl.IncomeMinor += amt
		} else {
			pl.ExpenseMinor += amt
		}
		pl.KPIs[m.Subtype] += amt
	}
	for _, k := range []string{"revenue", "cost_of_sales", "operating_expenses", "other_income", "other_expenses"} {
		if secs[k].Lines == nil {
			secs[k].Lines = []ReportLine{}
		}
		pl.Sections = append(pl.Sections, *secs[k])
	}
	pl.GrossProfitMinor = secs["revenue"].TotalMinor - secs["cost_of_sales"].TotalMinor
	pl.OperatingProfitMin = pl.GrossProfitMinor - secs["operating_expenses"].TotalMinor
	pl.NetProfitMinor = pl.IncomeMinor - pl.ExpenseMinor
	if r := secs["revenue"].TotalMinor; r > 0 {
		pl.GrossMarginBps, _ = MulDiv(pl.GrossProfitMinor, 10000, r)
	}
	return pl
}

// --- balance sheet ------------------------------------------------------------------------------------------------

// BalanceSheet is GET /reports/balance-sheet.
type BalanceSheet struct {
	CompanyID              uuid.UUID     `json:"company_id"`
	Currency               string        `json:"currency"`
	AsOf                   Date          `json:"as_of"`
	Assets                 ReportSection `json:"assets"`
	Liabilities            ReportSection `json:"liabilities"`
	Equity                 ReportSection `json:"equity"`
	CurrentEarningsMinor   int64         `json:"current_year_earnings_minor"`
	PriorEarningsMinor     int64         `json:"unclosed_prior_earnings_minor"`
	TotalAssetsMinor       int64         `json:"total_assets_minor"`
	TotalLiabilitiesMinor  int64         `json:"total_liabilities_minor"`
	TotalEquityMinor       int64         `json:"total_equity_minor"`
	LiabilitiesEquityMinor int64         `json:"total_liabilities_and_equity_minor"`
	Balanced               bool          `json:"balanced"`
}

// BalanceSheet computes the statement of financial position as of a date. Income and expense are not closed
// into retained earnings by entries; the statement shows them as current-year and unclosed prior earnings so
// Assets = Liabilities + Equity holds at any date.
func (s *service) BalanceSheet(ctx context.Context, tid, companyID uuid.UUID, asOf Date) (BalanceSheet, error) {
	c, err := s.reportCompany(ctx, tid, companyID)
	if err != nil {
		return BalanceSheet{}, err
	}
	if asOf.IsZero() {
		asOf = s.today()
	}
	fyStart, _ := FiscalYearRange(FiscalYear(asOf, c.FiscalYearStartMonth), c.FiscalYearStartMonth)
	key := fmt.Sprintf("bs:%s:%s", c.ID, asOf)
	return cached(ctx, s, tid, s.reportTTL(ctx, tid), key, func() (BalanceSheet, error) {
		var moves []acctMove
		err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			moves, err = accountMoves(ctx, tx, c.ID, fyStart, asOf)
			return err
		})
		if err != nil {
			return BalanceSheet{}, err
		}
		return buildBS(c, asOf, moves), nil
	})
}

func buildBS(c Company, asOf Date, moves []acctMove) BalanceSheet {
	bs := BalanceSheet{CompanyID: c.ID, Currency: c.BaseCurrency, AsOf: asOf,
		Assets: ReportSection{Key: "assets", Title: "Assets", Lines: []ReportLine{}}, Liabilities: ReportSection{Key: "liabilities",
			Title: "Liabilities", Lines: []ReportLine{}}, Equity: ReportSection{Key: "equity", Title: "Equity", Lines: []ReportLine{}}}
	for _, m := range moves {
		bal := natural(m.Type, m.openD+m.d, m.openC+m.c)
		switch m.Type {
		case TypeIncome, TypeExpense:
			prior := natural(m.Type, m.openD, m.openC)
			cur := natural(m.Type, m.d, m.c)
			if m.Type == TypeExpense {
				prior, cur = -prior, -cur
			}
			bs.PriorEarningsMinor += prior
			bs.CurrentEarningsMinor += cur
			continue
		}
		if bal == 0 {
			continue
		}
		l := ReportLine{AccountID: m.ID, Code: m.Code, Name: m.Name, NameBn: m.NameBn, Subtype: m.Subtype, AmountMinor: bal}
		switch m.Type {
		case TypeAsset:
			bs.Assets.Lines = append(bs.Assets.Lines, l)
			bs.Assets.TotalMinor += bal
		case TypeLiability:
			bs.Liabilities.Lines = append(bs.Liabilities.Lines, l)
			bs.Liabilities.TotalMinor += bal
		case TypeEquity:
			bs.Equity.Lines = append(bs.Equity.Lines, l)
			bs.Equity.TotalMinor += bal
		}
	}
	if bs.PriorEarningsMinor != 0 {
		bs.Equity.Lines = append(bs.Equity.Lines, ReportLine{Code: "", Name: "Unclosed prior-year earnings", Subtype: "retained_earnings",
			AmountMinor: bs.PriorEarningsMinor})
	}
	bs.Equity.Lines = append(bs.Equity.Lines, ReportLine{Code: "", Name: "Current-year earnings", Subtype: "current_earnings",
		AmountMinor: bs.CurrentEarningsMinor})
	bs.Equity.TotalMinor += bs.PriorEarningsMinor + bs.CurrentEarningsMinor
	bs.TotalAssetsMinor = bs.Assets.TotalMinor
	bs.TotalLiabilitiesMinor = bs.Liabilities.TotalMinor
	bs.TotalEquityMinor = bs.Equity.TotalMinor
	bs.LiabilitiesEquityMinor = bs.TotalLiabilitiesMinor + bs.TotalEquityMinor
	bs.Balanced = bs.TotalAssetsMinor == bs.LiabilitiesEquityMinor
	return bs
}

// --- general ledger -----------------------------------------------------------------------------------------------

// GLLine is one posting on an account.
type GLLine struct {
	EntryID      uuid.UUID  `json:"entry_id"`
	EntryNumber  string     `json:"entry_number"`
	LineID       uuid.UUID  `json:"line_id"`
	Date         Date       `json:"date"`
	Journal      string     `json:"journal"`
	Ref          string     `json:"ref"`
	Memo         string     `json:"memo"`
	Description  string     `json:"description"`
	PartnerName  string     `json:"partner_name"`
	ContactID    *uuid.UUID `json:"contact_id"`
	DebitMinor   int64      `json:"debit_minor"`
	CreditMinor  int64      `json:"credit_minor"`
	BalanceMinor int64      `json:"balance_minor"` // running, natural sign
	State        string     `json:"state" ts:"EntryState"`
	SourceType   string     `json:"source_type"`
}

// GeneralLedger is GET /reports/general-ledger.
type GeneralLedger struct {
	Account      Account  `json:"account"`
	Currency     string   `json:"currency"`
	From         Date     `json:"from"`
	To           Date     `json:"to"`
	OpeningMinor int64    `json:"opening_balance_minor"`
	DebitMinor   int64    `json:"debit_minor"`
	CreditMinor  int64    `json:"credit_minor"`
	ClosingMinor int64    `json:"closing_balance_minor"`
	Lines        []GLLine `json:"lines"`
	Truncated    bool     `json:"truncated"`
}

// GeneralLedger lists an account's postings with a running balance.
func (s *service) GeneralLedger(ctx context.Context, tid uuid.UUID, accountID *uuid.UUID, code string, from, to Date, limit int) (GeneralLedger, error) {
	c, err := s.reportCompany(ctx, tid, uuid.Nil)
	if err != nil {
		return GeneralLedger{}, err
	}
	if from, to, err = s.defaultRange(c, from, to); err != nil {
		return GeneralLedger{}, err
	}
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	gl := GeneralLedger{Currency: c.BaseCurrency, From: from, To: to, Lines: []GLLine{}}
	err = s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		switch {
		case accountID != nil:
			gl.Account, err = accountByID(ctx, tx, *accountID)
		case code != "":
			gl.Account, err = accountByCode(ctx, tx, c.ID, code)
		default:
			return apperr.Invalid("account required", apperr.Field("account_code", "required", "account_id or account_code is required"))
		}
		if err != nil {
			return err
		}
		var od, oc int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0) FROM books.account_balances
			WHERE account_id = $1 AND balance_date < $2`, gl.Account.ID, from).Scan(&od, &oc); err != nil {
			return err
		}
		gl.OpeningMinor = natural(gl.Account.Type, od, oc)
		rows, err := tx.Query(ctx, `SELECT e.id, e.number, l.id, l.entry_date, j.code, e.ref, e.memo, l.description, l.partner_name,
			l.contact_id, l.debit_minor, l.credit_minor, e.state, e.source_type
			FROM books.journal_lines l JOIN books.journal_entries e ON e.id = l.entry_id JOIN books.journals j ON j.id = e.journal_id
			WHERE l.account_id = $1 AND l.entry_date BETWEEN $2 AND $3
			ORDER BY l.entry_date, e.posted_at, e.number, l.line_no LIMIT $4`, gl.Account.ID, from, to, limit+1)
		if err != nil {
			return err
		}
		lines, err := collect(rows, func(r pgx.Row) (GLLine, error) {
			var g GLLine
			return g, r.Scan(&g.EntryID, &g.EntryNumber, &g.LineID, &g.Date, &g.Journal, &g.Ref, &g.Memo, &g.Description, &g.PartnerName,
				&g.ContactID, &g.DebitMinor, &g.CreditMinor, &g.State, &g.SourceType)
		})
		if err != nil {
			return err
		}
		if len(lines) > limit {
			lines, gl.Truncated = lines[:limit], true
		}
		bal := gl.OpeningMinor
		for i := range lines {
			bal += natural(gl.Account.Type, lines[i].DebitMinor, lines[i].CreditMinor)
			lines[i].BalanceMinor = bal
			gl.DebitMinor += lines[i].DebitMinor
			gl.CreditMinor += lines[i].CreditMinor
		}
		gl.Lines = append(gl.Lines, lines...)
		// the closing balance comes from the cache so it is exact even when the listing is truncated
		var d, cr int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0) FROM books.account_balances
			WHERE account_id = $1 AND balance_date <= $2`, gl.Account.ID, to).Scan(&d, &cr); err != nil {
			return err
		}
		gl.ClosingMinor = natural(gl.Account.Type, d, cr)
		if gl.Truncated {
			gl.DebitMinor, gl.CreditMinor = d-od, cr-oc
		}
		return nil
	})
	return gl, err
}

// --- aged receivables / payables ------------------------------------------------------------------------------------

// AgedBucket is the age of an open document (AgeBucket).
type AgedBucket = string

// The age buckets.
const (
	BucketCurrent AgedBucket = "current"
	Bucket1To30   AgedBucket = "1_30"
	Bucket31To60  AgedBucket = "31_60"
	Bucket61To90  AgedBucket = "61_90"
	Bucket90Plus  AgedBucket = "90_plus"
)

// AgedItem is one open document.
type AgedItem struct {
	InvoiceID      uuid.UUID   `json:"invoice_id"`
	Number         string      `json:"number"`
	Kind           InvoiceKind `json:"kind"`
	ContactID      *uuid.UUID  `json:"contact_id"`
	PartnerName    string      `json:"partner_name"`
	OrderNumber    string      `json:"order_number"`
	IssueDate      Date        `json:"issue_date"`
	DueDate        Date        `json:"due_date"`
	DaysOverdue    int         `json:"days_overdue"`
	Bucket         AgedBucket  `json:"bucket"`
	AmountDueMinor int64       `json:"amount_due_minor"`
}

// AgedPartner aggregates a partner's open documents per bucket.
type AgedPartner struct {
	ContactID   *uuid.UUID       `json:"contact_id"`
	PartnerName string           `json:"partner_name"`
	Buckets     map[string]int64 `json:"buckets" ts:"Record<AgeBucket, number>"`
	TotalMinor  int64            `json:"total_minor"`
}

// AgedReport is GET /reports/aged-receivables (and aged-payables).
type AgedReport struct {
	Kind       string           `json:"kind" ts:"'payable' | 'receivable'"` // receivable | payable
	Currency   string           `json:"currency"`
	AsOf       Date             `json:"as_of"`
	Buckets    []AgedBucket     `json:"buckets"`
	Totals     map[string]int64 `json:"totals" ts:"Record<AgeBucket, number>"`
	TotalMinor int64            `json:"total_minor"`
	Partners   []AgedPartner    `json:"partners"`
	Items      []AgedItem       `json:"items"`
}

// Aged lists open invoices (receivable) or bills (payable) by days past due: current (not yet due), 1–30,
// 31–60, 61–90 and 90+ days (the "0–30" bucket of the spec is current + 1–30). Credit notes not yet applied
// reduce the partner's total.
func (s *service) Aged(ctx context.Context, tid uuid.UUID, kind string, asOf Date) (AgedReport, error) {
	c, err := s.reportCompany(ctx, tid, uuid.Nil)
	if err != nil {
		return AgedReport{}, err
	}
	if asOf.IsZero() {
		asOf = s.today()
	}
	kinds := []string{KindOutInvoice, KindOutRefund}
	if kind == "payable" {
		kinds = []string{KindInInvoice, KindInRefund}
	} else {
		kind = "receivable"
	}
	rep := AgedReport{Kind: kind, Currency: c.BaseCurrency, AsOf: asOf, Buckets: AgeBuckets, Totals: map[string]int64{},
		Partners: []AgedPartner{}, Items: []AgedItem{}}
	for _, b := range AgeBuckets {
		rep.Totals[b] = 0
	}
	err = s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		// What was open AS OF the date: documents issued by then, less the settlements effective by then (an
		// allocation counts from the accounting date of the entry that moved AR/AP — its transfer entry, the
		// payment or the credit note — until the date its reversal took effect). A payment's allocation never
		// counts before the end of one the payment had un-applied before it was made: a refund un-applies a
		// payment on the document's own receivable (no transfer entry) and applies the rest again, and both
		// counted from the payment's date settled the document twice (BUG-0449). An un-apply takes effect on its
		// business date (reversed_on: the refund's date for an allocation without entries, not the day it was
		// recorded; BUG-1017); reversed_at's Dhaka day only dates allocations un-applied before it was stored. Paid
		// documents are included so a past date shows them as open.
		rows, err := tx.Query(ctx, `SELECT i.id, coalesce(i.number, ''), i.kind, coalesce(i.contact_id, i.supplier_id), i.partner_name,
			i.order_number, i.issue_date, i.due_date,
			-- base currency: amounts × the posting rate
			round((i.total_minor - coalesce(st.settled, 0)) * i.fx_rate)::bigint
			FROM books.invoices i
			LEFT JOIN LATERAL (
				SELECT sum(a.amount_minor) AS settled
				  FROM books.payment_allocations a
				  LEFT JOIN books.journal_entries ae ON ae.id = a.entry_id
				  LEFT JOIN books.journal_entries ar ON ar.id = a.reversal_entry_id
				  LEFT JOIN books.payments p ON p.id = a.payment_id
				  LEFT JOIN books.journal_entries pe ON pe.id = p.entry_id
				  LEFT JOIN books.journal_entries pr ON pr.id = pe.reversed_by
				  LEFT JOIN books.invoices cn ON cn.id = a.credit_note_id
				  LEFT JOIN LATERAL (
					SELECT max(coalesce(a2.reversed_on, ar2.entry_date, (a2.reversed_at AT TIME ZONE 'Asia/Dhaka')::date)) AS freed
					  FROM books.payment_allocations a2
					  LEFT JOIN books.journal_entries ar2 ON ar2.id = a2.reversal_entry_id
					 WHERE a2.payment_id = a.payment_id AND a2.id <> a.id AND a2.reversed_at <= a.allocated_at
				  ) fr ON true
				 WHERE CASE WHEN i.kind IN ('out_refund', 'in_refund')
				            THEN a.credit_note_id = i.id OR (a.invoice_id = i.id AND a.payment_id IS NOT NULL)
				            ELSE a.invoice_id = i.id END
				   AND greatest(coalesce(ae.entry_date, pe.entry_date, cn.issue_date), fr.freed) <= $3
				   AND (a.reversed_at IS NULL
				        OR coalesce(a.reversed_on, ar.entry_date, pr.entry_date, (a.reversed_at AT TIME ZONE 'Asia/Dhaka')::date) > $3)
			) st ON true
			WHERE i.company_id = $1 AND i.kind = ANY($2) AND i.state IN ('posted','partial','paid','credited') AND i.issue_date <= $3
			ORDER BY i.due_date, i.number`, c.ID, kinds, asOf)
		if err != nil {
			return err
		}
		items, err := collect(rows, func(r pgx.Row) (AgedItem, error) {
			var it AgedItem
			return it, r.Scan(&it.InvoiceID, &it.Number, &it.Kind, &it.ContactID, &it.PartnerName, &it.OrderNumber, &it.IssueDate,
				&it.DueDate, &it.AmountDueMinor)
		})
		if err != nil {
			return err
		}
		byPartner := map[string]*AgedPartner{}
		var order []string
		for _, it := range items {
			if it.AmountDueMinor == 0 {
				continue
			}
			if IsRefund(it.Kind) {
				it.AmountDueMinor = -it.AmountDueMinor
			}
			it.DaysOverdue = it.DueDate.DaysUntil(asOf)
			it.Bucket = AgeBucket(it.DaysOverdue)
			if it.DaysOverdue < 0 {
				it.DaysOverdue = 0
			}
			rep.Items = append(rep.Items, it)
			rep.Totals[it.Bucket] += it.AmountDueMinor
			rep.TotalMinor += it.AmountDueMinor
			k := it.PartnerName
			if it.ContactID != nil {
				k = it.ContactID.String()
			}
			p := byPartner[k]
			if p == nil {
				p = &AgedPartner{ContactID: it.ContactID, PartnerName: orDefault(it.PartnerName, "(no partner)"), Buckets: map[string]int64{}}
				for _, b := range AgeBuckets {
					p.Buckets[b] = 0
				}
				byPartner[k] = p
				order = append(order, k)
			}
			p.Buckets[it.Bucket] += it.AmountDueMinor
			p.TotalMinor += it.AmountDueMinor
		}
		for _, k := range order {
			rep.Partners = append(rep.Partners, *byPartner[k])
		}
		sort.SliceStable(rep.Partners, func(i, j int) bool { return rep.Partners[i].TotalMinor > rep.Partners[j].TotalMinor })
		return nil
	})
	return rep, err
}

// --- VAT summary ----------------------------------------------------------------------------------------------------

// VATRow is one tax of the VAT summary.
type VATRow struct {
	TaxID      uuid.UUID `json:"tax_id"`
	Code       string    `json:"code"`
	Name       string    `json:"name"`
	RateBps    int       `json:"rate_bps"`
	MushakCode string    `json:"mushak_code"`
	BaseMinor  int64     `json:"base_minor"`
	TaxMinor   int64     `json:"tax_minor"`
}

// VATSummary is GET /reports/vat-summary (Mushak-9.1 style).
type VATSummary struct {
	CompanyID          uuid.UUID `json:"company_id"`
	Currency           string    `json:"currency"`
	From               Date      `json:"from"`
	To                 Date      `json:"to"`
	Output             []VATRow  `json:"output"` // sales (supplies)
	Input              []VATRow  `json:"input"`  // purchases (input tax credit)
	SalesBaseMinor     int64     `json:"sales_base_minor"`
	PurchaseBaseMinor  int64     `json:"purchase_base_minor"`
	OutputVATMinor     int64     `json:"output_vat_minor"`
	InputVATMinor      int64     `json:"input_vat_minor"`
	NetPayableMinor    int64     `json:"net_vat_payable_minor"` // > 0 payable, < 0 carried forward
	LedgerOutputMinor  int64     `json:"ledger_output_vat_minor"`
	LedgerInputMinor   int64     `json:"ledger_input_vat_minor"`
	ReconciledToLedger bool      `json:"reconciled_to_ledger"`
}

// VAT summarises output and input VAT of a period by tax (Mushak-9.1 notes), cross-checked against the VAT
// accounts' movement.
func (s *service) VAT(ctx context.Context, tid uuid.UUID, from, to Date) (VATSummary, error) {
	c, err := s.reportCompany(ctx, tid, uuid.Nil)
	if err != nil {
		return VATSummary{}, err
	}
	if from.IsZero() && to.IsZero() { // default: the current month
		to = s.today()
		from = to.StartOfMonth()
	}
	if from, to, err = s.defaultRange(c, from, to); err != nil {
		return VATSummary{}, err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return VATSummary{}, err
	}
	key := fmt.Sprintf("vat:%s:%s:%s", c.ID, from, to)
	return cached(ctx, s, tid, s.reportTTL(ctx, tid), key, func() (VATSummary, error) {
		v := VATSummary{CompanyID: c.ID, Currency: c.BaseCurrency, From: from, To: to, Output: []VATRow{}, Input: []VATRow{}}
		err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT t.id, t.code, t.name, t.rate_bps, t.mushak_code, t.scope,
				coalesce(sum(l.credit_minor - l.debit_minor) FILTER (WHERE l.tax_role = 'base'), 0),
				coalesce(sum(l.credit_minor - l.debit_minor) FILTER (WHERE l.tax_role = 'tax'), 0)
				FROM books.taxes t LEFT JOIN books.journal_lines l ON l.tax_id = t.id AND l.entry_date BETWEEN $2 AND $3
				WHERE t.company_id = $1 GROUP BY t.id ORDER BY t.scope DESC, t.rate_bps DESC, t.code`, c.ID, from, to)
			if err != nil {
				return err
			}
			type row struct {
				VATRow
				scope string
			}
			list, err := collect(rows, func(r pgx.Row) (row, error) {
				var x row
				return x, r.Scan(&x.TaxID, &x.Code, &x.Name, &x.RateBps, &x.MushakCode, &x.scope, &x.BaseMinor, &x.TaxMinor)
			})
			if err != nil {
				return err
			}
			for _, x := range list {
				if x.scope == "purchase" {
					x.BaseMinor, x.TaxMinor = -x.BaseMinor, -x.TaxMinor
					v.Input = append(v.Input, x.VATRow)
					v.PurchaseBaseMinor += x.BaseMinor
					v.InputVATMinor += x.TaxMinor
				} else {
					v.Output = append(v.Output, x.VATRow)
					v.SalesBaseMinor += x.BaseMinor
					v.OutputVATMinor += x.TaxMinor
				}
			}
			v.NetPayableMinor = v.OutputVATMinor - v.InputVATMinor
			ledger := func(code string, debitNormal bool) (int64, error) {
				var d, cr int64
				err := tx.QueryRow(ctx, `SELECT coalesce(sum(b.debit_minor),0), coalesce(sum(b.credit_minor),0) FROM books.account_balances b
					JOIN books.accounts a ON a.id = b.account_id WHERE a.company_id = $1 AND a.code = $2 AND b.balance_date BETWEEN $3 AND $4`,
					c.ID, code, from, to).Scan(&d, &cr)
				if debitNormal {
					return d - cr, err
				}
				return cr - d, err
			}
			if v.LedgerOutputMinor, err = ledger(st.Accounts.VATOutput, false); err != nil {
				return err
			}
			if v.LedgerInputMinor, err = ledger(st.Accounts.VATInput, true); err != nil {
				return err
			}
			v.ReconciledToLedger = v.LedgerOutputMinor == v.OutputVATMinor && v.LedgerInputMinor == v.InputVATMinor
			return nil
		})
		return v, err
	})
}

// --- dashboard summary ---------------------------------------------------------------------------------------------

// Summary is GET /reports/summary: the books tiles of the console home.
type Summary struct {
	Currency                string           `json:"currency"`
	AsOf                    Date             `json:"as_of"`
	CashMinor               int64            `json:"cash_minor"`
	BankMinor               int64            `json:"bank_minor"`
	WalletsMinor            int64            `json:"wallets_minor"`
	CourierReceivableMinor  int64            `json:"courier_receivable_minor"`
	ReceivableMinor         int64            `json:"receivable_minor"`
	PayableMinor            int64            `json:"payable_minor"`
	CustomerAdvancesMinor   int64            `json:"customer_advances_minor"`
	VATPayableMinor         int64            `json:"vat_payable_minor"`
	MonthRevenueMinor       int64            `json:"month_revenue_minor"`
	MonthNetProfitMinor     int64            `json:"month_net_profit_minor"`
	OverdueReceivablesMinor int64            `json:"overdue_receivables_minor"`
	OpenInvoices            int              `json:"open_invoices"`
	BySubtype               map[string]int64 `json:"balances_by_subtype"`
}

// Summary computes the dashboard tiles.
func (s *service) Summary(ctx context.Context, tid uuid.UUID) (Summary, error) {
	c, err := s.reportCompany(ctx, tid, uuid.Nil)
	if err != nil {
		return Summary{}, err
	}
	today := s.today()
	key := fmt.Sprintf("sum:%s:%s", c.ID, today)
	return cached(ctx, s, tid, s.reportTTL(ctx, tid), key, func() (Summary, error) {
		sm := Summary{Currency: c.BaseCurrency, AsOf: today, BySubtype: map[string]int64{}}
		var moves []acctMove
		err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			if moves, err = accountMoves(ctx, tx, c.ID, today.StartOfMonth(), today); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*), coalesce(round(sum((total_minor - amount_paid_minor) * fx_rate) FILTER (WHERE due_date < $2))::bigint, 0)
				FROM books.invoices WHERE company_id = $1 AND kind = 'out_invoice' AND state IN ('posted','partial')`, c.ID, today).
				Scan(&sm.OpenInvoices, &sm.OverdueReceivablesMinor)
		})
		if err != nil {
			return sm, err
		}
		for _, m := range moves {
			bal := natural(m.Type, m.openD+m.d, m.openC+m.c)
			if m.Type != TypeIncome && m.Type != TypeExpense {
				sm.BySubtype[m.Subtype] += bal
			}
			switch m.Subtype {
			case "cash":
				sm.CashMinor += bal
			case "bank":
				sm.BankMinor += bal
			case "wallet":
				sm.WalletsMinor += bal
			case "courier_receivable":
				sm.CourierReceivableMinor += bal
			case "receivable":
				sm.ReceivableMinor += bal
			case "payable":
				sm.PayableMinor += bal
			case "customer_advances":
				sm.CustomerAdvancesMinor += bal
			case "tax_output":
				sm.VATPayableMinor += bal
			case "tax_input":
				sm.VATPayableMinor -= bal
			}
		}
		pl := buildPL(c, today.StartOfMonth(), today, moves)
		for _, sec := range pl.Sections {
			if sec.Key == "revenue" {
				sm.MonthRevenueMinor = sec.TotalMinor
			}
		}
		sm.MonthNetProfitMinor = pl.NetProfitMinor
		return sm, nil
	})
}
