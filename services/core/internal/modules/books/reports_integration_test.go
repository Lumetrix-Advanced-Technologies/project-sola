package books

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestReportsIdentityAndContent(t *testing.T) {
	e := newTestEnv(t)
	// prior fiscal year (FY 2025-26): capital + one sale + an expense, never closed to retained earnings
	e.post(t, NewDate(2026, 3, 1), "1110", "3100", 1_000_000)
	e.post(t, NewDate(2026, 3, 5), "1101", "4100", 300_000)
	e.post(t, NewDate(2026, 3, 9), "6420", "1110", 100_000)
	// current fiscal year (FY 2026-27)
	vat15 := "VAT15"
	contact := uuid.New()
	inv := func(issue, due Date, unit int64) Invoice {
		t.Helper()
		v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, ContactID: &contact, PartnerName: "Rangdhonu Boutique",
			IssueDate: issue, DueDate: due, Post: true, Lines: []InvoiceLineInput{{Description: "goods", Qty: qty.Int(1), UnitPriceMinor: unit, TaxCode: &vat15}}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	asOf := NewDate(2026, 11, 18)
	inv(asOf.AddDays(-130), asOf.AddDays(-100), 100_000) // 90+ (issued 2026-07-11)
	inv(asOf.AddDays(-100), asOf.AddDays(-75), 200_000)  // 61–90
	inv(asOf.AddDays(-60), asOf.AddDays(-45), 300_000)   // 31–60
	inv(asOf.AddDays(-20), asOf.AddDays(-10), 400_000)   // 1–30
	inv(asOf.AddDays(-2), asOf.AddDays(5), 500_000)      // current
	e.post(t, NewDate(2026, 10, 10), "6210", "1110", 250_000)
	e.post(t, NewDate(2026, 11, 3), "5100", "1140", 600_000)

	tok := e.Token(t, "viewer") // *.read permissions reach every role
	rec := e.Do(t, "GET", "/v1/books/reports/trial-balance?from=2026-07-01&to=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	tb := testkit.JSON[TrialBalance](t, rec)
	if !tb.Balanced || tb.Totals.ClosingDebitMinor != tb.Totals.ClosingCreditMinor || tb.Totals.OpeningDebitMinor != tb.Totals.OpeningCreditMinor {
		t.Fatalf("trial balance %+v", tb.Totals)
	}
	for _, r := range tb.Rows {
		if r.Code == "1110" && r.OpeningDebitMinor-r.OpeningCreditMinor != 900_000 {
			t.Fatalf("bank opening %+v", r)
		}
	}

	rec = e.Do(t, "GET", "/v1/books/reports/profit-and-loss?from=2026-07-01&to=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	pl := testkit.JSON[ProfitAndLoss](t, rec)
	if pl.IncomeMinor != 1_500_000 || pl.ExpenseMinor != 850_000 || pl.NetProfitMinor != 650_000 || pl.GrossProfitMinor != 900_000 {
		t.Fatalf("P&L income %d expense %d net %d gross %d", pl.IncomeMinor, pl.ExpenseMinor, pl.NetProfitMinor, pl.GrossProfitMinor)
	}

	rec = e.Do(t, "GET", "/v1/books/reports/balance-sheet?as_of=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	bs := testkit.JSON[BalanceSheet](t, rec)
	if !bs.Balanced || bs.TotalAssetsMinor != bs.LiabilitiesEquityMinor {
		t.Fatalf("A ≠ L + E: %d vs %d", bs.TotalAssetsMinor, bs.LiabilitiesEquityMinor)
	}
	if bs.CurrentEarningsMinor != pl.NetProfitMinor || bs.PriorEarningsMinor != 200_000 {
		t.Fatalf("earnings: current %d (P&L %d), prior %d", bs.CurrentEarningsMinor, pl.NetProfitMinor, bs.PriorEarningsMinor)
	}
	// identity holds on every date, including inside the prior year
	for _, d := range []string{"2026-03-01", "2026-06-30", "2026-07-01", "2026-10-31"} {
		b, err := e.s.BalanceSheet(e.ctx, e.Tenant, uuid.Nil, MustDate(d))
		if err != nil || !b.Balanced {
			t.Fatalf("balance sheet %s: %+v %v", d, b, err)
		}
	}

	rec = e.Do(t, "GET", "/v1/books/reports/general-ledger?account_code=1110&from=2026-07-01&to=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	gl := testkit.JSON[GeneralLedger](t, rec)
	if gl.OpeningMinor != 900_000 || gl.ClosingMinor != 650_000 || len(gl.Lines) != 1 || gl.Lines[0].BalanceMinor != 650_000 {
		t.Fatalf("general ledger %+v", gl)
	}

	rec = e.Do(t, "GET", "/v1/books/reports/aged-receivables?as_of=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	ar := testkit.JSON[AgedReport](t, rec)
	want := map[string]int64{"90_plus": 115_000, "61_90": 230_000, "31_60": 345_000, "1_30": 460_000, "current": 575_000}
	for b, v := range want {
		if ar.Totals[b] != v {
			t.Errorf("bucket %s = %d, want %d", b, ar.Totals[b], v)
		}
	}
	if ar.TotalMinor != 1_725_000 || len(ar.Partners) != 1 || ar.Partners[0].TotalMinor != 1_725_000 {
		t.Fatalf("aged receivables %+v", ar)
	}

	rec = e.Do(t, "GET", "/v1/books/reports/vat-summary?from=2026-07-01&to=2026-11-18", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	vat := testkit.JSON[VATSummary](t, rec)
	if vat.OutputVATMinor != 225_000 || vat.SalesBaseMinor != 1_500_000 || vat.InputVATMinor != 0 || vat.NetPayableMinor != 225_000 || !vat.ReconciledToLedger {
		t.Fatalf("VAT summary %+v", vat)
	}

	rec = e.Do(t, "GET", "/v1/books/reports/summary", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	sum := testkit.JSON[Summary](t, rec)
	if sum.ReceivableMinor != 1_725_000 || sum.OpenInvoices != 5 || sum.OverdueReceivablesMinor != 1_150_000 {
		t.Fatalf("summary %+v", sum)
	}

	rec = e.Do(t, "GET", "/v1/books/reports/trial-balance?from=2026-12-01&to=2026-11-01", tok, nil)
	testkit.Status(t, rec, http.StatusBadRequest)
	rec = e.Do(t, "GET", "/v1/books/reports/integrity", e.Token(t, "accountant"), nil)
	testkit.Status(t, rec, http.StatusOK)
	if r := testkit.JSON[IntegrityReport](t, rec); !r.OK {
		t.Fatalf("integrity %+v", r)
	}
	e.assertBooksSound(t)
}

func TestReportCacheInvalidatedByPostings(t *testing.T) {
	e := newTestEnv(t)
	e.post(t, NewDate(2026, 11, 1), "1101", "4100", 1000)
	p1, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.post(t, NewDate(2026, 11, 2), "1101", "4100", 500)
	p2, _ := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	if p1.IncomeMinor != 1000 || p2.IncomeMinor != 1500 {
		t.Fatalf("stale report: %d then %d", p1.IncomeMinor, p2.IncomeMinor)
	}
	// the cache table can be rebuilt from the journal lines without changing any figure
	if _, err := e.s.RebuildReportCache(e.ctx, e.Tenant); err != nil {
		t.Fatal(err)
	}
	p3, _ := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	if p3.IncomeMinor != 1500 {
		t.Fatalf("after rebuild %d", p3.IncomeMinor)
	}
	e.assertBooksSound(t)
}

func TestBankStatementImportMatchAndReconcile(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	rent, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "BNK", Date: NewDate(2026, 11, 5), Ref: "RENT-2026-11",
		Memo: "November rent", Lines: []ManualEntryLine{{AccountCode: "6420", DebitMinor: 6_500_000}, {AccountCode: "1110", CreditMinor: 6_500_000}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RecordPayment(e.ctx, e.Tenant, PaymentInput{Method: MethodBank, AmountMinor: 9_660_000, Date: NewDate(2026, 11, 8),
		PartnerName: "Rangdhonu Boutique", Ref: "BEFTN-RB-1108"}); err != nil {
		t.Fatal(err)
	}
	jsonl := strings.Join([]string{
		`{"date":"2026-11-05","amount_minor":-6500000,"ref":"RENT-2026-11","description":"Transfer to landlord","external_id":"dbl-1"}`,
		`{"date":"2026-11-09","amount_minor":9660000,"ref":"BEFTN-RB-1108","description":"BEFTN credit Rangdhonu","external_id":"dbl-2"}`,
		`{"date":"2026-11-15","amount_minor":-57500,"ref":"CHG","description":"SMS + maintenance","external_id":"dbl-3"}`,
		`{"date":"2026-11-16","amount_minor":31240,"ref":"INT","description":"Interest","external_id":"dbl-4"}`,
	}, "\n")
	start := int64(0)
	rec := e.Do(t, "POST", "/v1/books/bank-statements", e.Token(t, "viewer"), map[string]any{"account_code": "1110", "jsonl": jsonl})
	testkit.Status(t, rec, http.StatusForbidden)
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "Dhaka Bank Nov 2026",
		"starting_balance_minor": start, "ending_balance_minor": start - 6500000 + 9660000 - 57500 + 31240, "jsonl": jsonl, "auto_match": true})
	testkit.Status(t, rec, http.StatusCreated)
	res := testkit.JSON[ImportResult](t, rec)
	if res.Imported != 4 || res.AutoMatch == nil || res.AutoMatch.Matched != 2 || res.AutoMatch.NoMatch != 2 {
		t.Fatalf("import %+v auto-match %+v", res, res.AutoMatch)
	}
	// wrong ending balance is refused; re-importing the same external ids is skipped
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "dup", "jsonl": jsonl})
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "statement_empty" {
		t.Fatalf("re-import: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "bad", "ending_balance_minor": 1,
		"lines": []map[string]any{{"date": "2026-11-17", "amount_minor": 5, "external_id": "x"}}})
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "statement_unbalanced" {
		t.Fatalf("unbalanced statement: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "4100", "name": "x",
		"lines": []map[string]any{{"date": "2026-11-17", "amount_minor": 5}}})
	testkit.Status(t, rec, http.StatusBadRequest)
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "future",
		"lines": []map[string]any{{"date": "2026-12-25", "amount_minor": 5}}})
	testkit.Status(t, rec, http.StatusBadRequest)

	stmt, err := e.s.GetStatement(e.ctx, e.Tenant, res.Statement.ID)
	if err != nil {
		t.Fatal(err)
	}
	var chg, interest StatementLine
	for _, l := range stmt.Lines {
		switch l.ExternalID {
		case "dbl-3":
			chg = l
		case "dbl-4":
			interest = l
		}
	}
	// the matched rent entry can no longer be reversed
	rec = e.Do(t, "POST", "/v1/books/entries/"+rent.ID.String()+"/reverse", tok, nil)
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "entry_reconciled" {
		t.Fatalf("reverse reconciled entry: %d %s", rec.Code, rec.Body.String())
	}
	// bank charge: reconcile against an expense account (creates the bank entry)
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+chg.ID.String()+"/reconcile", tok, map[string]any{"counterpart_account_code": "6320"})
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[StatementLine](t, rec); got.State != "reconciled" || got.CounterpartEntryID == nil {
		t.Fatalf("reconciled line %+v", got)
	}
	if e.balance(t, "6320", Date{}) != 57500 {
		t.Fatalf("bank charges %d", e.balance(t, "6320", Date{}))
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+chg.ID.String()+"/reconcile", tok, map[string]any{"counterpart_account_code": "6320"})
	testkit.Status(t, rec, http.StatusConflict)
	// unreconcile reverses the entry created from the line
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+chg.ID.String()+"/unreconcile", tok, map[string]any{"reason": "wrong account"})
	testkit.Status(t, rec, http.StatusOK)
	if e.balance(t, "6320", Date{}) != 0 {
		t.Fatal("unreconcile did not reverse the counterpart entry")
	}
	// interest: suggestions are empty (no ledger line), ignore it
	rec = e.Do(t, "GET", "/v1/books/bank-statement-lines/"+interest.ID.String()+"/suggestions", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+interest.ID.String()+"/ignore", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[StatementLine](t, rec); got.State != "ignored" {
		t.Fatalf("ignored line %+v", got)
	}
	// both sides of a reconcile must not be given
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+chg.ID.String()+"/reconcile", tok, map[string]any{})
	testkit.Status(t, rec, http.StatusBadRequest)

	// flag off → 403 bank_reconciliation_disabled
	if err := e.Deps.Flags.Set(e.ctx, &e.Tenant, FlagBankReconcilation, false, "test"); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "GET", "/v1/books/bank-statements", tok, nil)
	if rec.Code != http.StatusForbidden && rec.Code != http.StatusOK {
		t.Fatalf("list with flag off: %d", rec.Code)
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "n",
		"lines": []map[string]any{{"date": "2026-11-30", "amount_minor": 5}}})
	if rec.Code != http.StatusForbidden || testkit.ProblemCode(rec) != "bank_reconciliation_disabled" {
		t.Fatalf("import with flag off: %d %s", rec.Code, rec.Body.String())
	}
	e.assertBooksSound(t)
}

func TestMultiCurrency(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	body := map[string]any{"kind": "out_invoice", "partner_name": "Bengal Crafts UK", "issue_date": "2026-11-10", "currency": "USD", "post": true,
		"lines": []map[string]any{{"description": "Nakshi kantha (export, zero-rated)", "qty": "10", "unit_price_minor": 4500, "tax_code": "VAT0"}}}
	rec := e.Do(t, "POST", "/v1/books/invoices", tok, body)
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "multi_currency_disabled" {
		t.Fatalf("flag off: %d %s", rec.Code, rec.Body.String())
	}
	if err := e.Deps.Flags.Set(e.ctx, &e.Tenant, FlagMultiCurrency, true, "test"); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/invoices", tok, body)
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "fx_rate_missing" {
		t.Fatalf("no rate: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, "POST", "/v1/books/fx-rates", tok, map[string]any{"date": "2026-11-01", "from_currency": "usd", "to_currency": "BDT", "rate": "122.45"})
	testkit.Status(t, rec, http.StatusCreated)
	rec = e.Do(t, "POST", "/v1/books/invoices", tok, body)
	testkit.Status(t, rec, http.StatusCreated)
	v := testkit.JSON[Invoice](t, rec)
	if v.Currency != "USD" || v.TotalMinor != 45000 || v.FXRate.String() != "122.45" {
		t.Fatalf("USD invoice %+v", v)
	}
	ent, _ := e.s.GetEntry(e.ctx, e.Tenant, *v.EntryID)
	if ent.Currency != "USD" || ent.TotalMinor != 5_510_250 { // $450.00 × 122.45 = ৳55,102.50
		t.Fatalf("entry currency %s total %d", ent.Currency, ent.TotalMinor)
	}
	for _, l := range ent.Lines {
		if l.Currency != "USD" || (l.AccountCode == "1120" && l.AmountCurrencyMinor != 45000) {
			t.Fatalf("line %+v", l)
		}
	}
	if e.balance(t, "1120", Date{}) != 5_510_250 || e.outbox(t, EventFXRateUpdated) != 1 {
		t.Fatal("base-currency AR or fx event wrong")
	}
	e.assertBooksSound(t)
}
