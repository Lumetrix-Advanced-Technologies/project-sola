package books

import (
	"context"
	"fmt"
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
