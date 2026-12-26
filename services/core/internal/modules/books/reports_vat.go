package books

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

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
