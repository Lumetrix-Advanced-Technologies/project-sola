package books

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestSeedDemoTenantIsIdempotentAndSound(t *testing.T) {
	e := newTestEnv(t)
	if err := e.m.Seed(e.ctx, e.Deps, e.Tenant); err != nil {
		t.Fatalf("seed: %v", err)
	}
	counts := func() [6]int {
		return [6]int{
			e.count(t, `SELECT count(*) FROM books.accounts`),
			e.count(t, `SELECT count(*) FROM books.journal_entries`),
			e.count(t, `SELECT count(*) FROM books.invoices`),
			e.count(t, `SELECT count(*) FROM books.payments`),
			e.count(t, `SELECT count(*) FROM books.fx_rates`),
			e.count(t, `SELECT count(*) FROM books.bank_statement_lines`),
		}
	}
	first := counts()
	if first[0] < 35 {
		t.Fatalf("chart of accounts has %d accounts, want ≥ 35", first[0])
	}
	if first[1] < 30 || first[2] < 8 || first[3] < 6 || first[4] < 10 || first[5] < 5 {
		t.Fatalf("demo data too thin: accounts/entries/invoices/payments/fx/statement lines = %v", first)
	}
	if err := e.m.Seed(e.ctx, e.Deps, e.Tenant); err != nil {
		t.Fatalf("seed (2nd run): %v", err)
	}
	if second := counts(); second != first {
		t.Fatalf("second seed changed data: %v → %v", first, second)
	}
	e.assertBooksSound(t)
	// UI review 2026-12-01: the demo shop is solvent — cash, bank and wallets never go below zero
	for _, code := range []string{"1101", "1102", "1110", "1150", "1151"} {
		var bal int64
		if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `SELECT COALESCE(sum(l.debit_minor - l.credit_minor), 0)::bigint FROM books.journal_lines l
				JOIN books.accounts a ON a.id = l.account_id WHERE a.code = $1`, code).Scan(&bal)
		}); err != nil {
			t.Fatal(err)
		}
		if bal < 0 {
			t.Errorf("seeded account %s is overdrawn: %d", code, bal)
		}
	}

	// taxes and journals of the BD pack
	taxes, err := e.s.ListTaxes(e.ctx, e.Tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	rates := map[int]bool{}
	for _, tx := range taxes {
		rates[tx.RateBps] = true
	}
	if !rates[1500] || !rates[500] || !rates[0] {
		t.Fatalf("missing VAT 15/5/0 %%: %+v", rates)
	}
	js, err := e.s.ListJournals(e.ctx, e.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"SAL": false, "PUR": false, "BNK": false, "CSH": false, "WAL": false, "COD": false, "MISC": false}
	for _, j := range js {
		want[j.Code] = true
	}
	for code, ok := range want {
		if !ok {
			t.Errorf("journal %s missing", code)
		}
	}

	// reports are alive
	today := e.today()
	pl, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 7, 1), today, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pl.IncomeMinor <= 0 || pl.ExpenseMinor <= 0 {
		t.Fatalf("P&L empty: income %d expense %d", pl.IncomeMinor, pl.ExpenseMinor)
	}
	ar, err := e.s.Aged(e.ctx, e.Tenant, "receivable", today)
	if err != nil {
		t.Fatal(err)
	}
	if ar.TotalMinor <= 0 || len(ar.Items) < 3 {
		t.Fatalf("aged receivables empty: %+v", ar)
	}
	if ar.Totals["61_90"] <= 0 && ar.Totals["31_60"] <= 0 {
		t.Fatalf("expected overdue receivables: %+v", ar.Totals)
	}
	ap, err := e.s.Aged(e.ctx, e.Tenant, "payable", today)
	if err != nil {
		t.Fatal(err)
	}
	if ap.TotalMinor <= 0 {
		t.Fatalf("aged payables empty")
	}
	vat, err := e.s.VAT(e.ctx, e.Tenant, NewDate(2026, 7, 1), today)
	if err != nil {
		t.Fatal(err)
	}
	if vat.OutputVATMinor <= 0 || vat.InputVATMinor <= 0 || vat.NetPayableMinor != vat.OutputVATMinor-vat.InputVATMinor {
		t.Fatalf("VAT summary: %+v", vat)
	}
	if !vat.ReconciledToLedger {
		t.Fatalf("VAT summary does not reconcile to the ledger: %+v", vat)
	}

	// July is locked (≥ 100 days old on 2026-11-18)
	c := e.company(t)
	if c.LockDate.String() != "2026-07-31" {
		t.Fatalf("lock date = %s, want 2026-07-31", c.LockDate)
	}
	// bank statement auto-matched, bank charge reconciled, interest left open
	if n := e.count(t, `SELECT count(*) FROM books.bank_statement_lines WHERE state = 'reconciled'`); n < 3 {
		t.Fatalf("only %d statement lines reconciled", n)
	}
	if n := e.count(t, `SELECT count(*) FROM books.bank_statement_lines WHERE state = 'unmatched' AND external_id LIKE 'seed-interest-%'`); n != 1 {
		t.Fatalf("interest line should be left unmatched, got %d", n)
	}
	// the opening balance entry exists exactly once on the fiscal-year start
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = 'seed:opening-balance' AND entry_date = '2026-07-01'`); n != 1 {
		t.Fatalf("opening balance entries = %d", n)
	}
}
