package billing

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0992: in a period given as calendar dates every invoiced, collected, refunded and voided figure falls in a month
// inside the period, but an outstanding balance stays under its invoice's month of issue (revenue.go, the documents
// that describe the period say so): an October invoice still unpaid at the end of December is a "2026-10" row of the
// December report carrying only its balance, while an October invoice paid in December is collected in December.
func TestRevenueOutstandingStaysUnderTheMonthOfIssue(t *testing.T) {
	cfg := revCfg(t)
	cfg.Reporting.Currency = "BDT"
	at := func(mo time.Month, d int) time.Time { return time.Date(2026, mo, d, 6, 0, 0, 0, time.UTC) }
	paidDec := at(12, 10)
	bd := func(plan string, issued time.Time, paid *time.Time, status string) revInvoice {
		return revInvoice{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: plan, Status: status, Issued: issued, Paid: paid,
			Amount: 149_000, Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}
	}
	f := revFacts{Invoices: []revInvoice{
		bd("oct-open", at(10, 14), nil, InvoiceOpen),
		bd("oct-paid-dec", at(10, 20), &paidDec, InvoicePaid),
		bd("dec-open", at(12, 3), nil, InvoiceOpen),
	}}
	q, err := normaliseRevenueQuery(contracts.RevenueQuery{FromDate: "2026-12-01", ToDate: "2027-01-01"}, cfg)
	must.NoErr(t, err)
	rep := buildRevenue(q, cfg, f, q.To)
	rows := map[string]contracts.RevenueRow{}
	for _, r := range rep.Rows {
		rows[r.Plan+"@"+r.Month] = r
		if r.Month != "2026-12" && r.InvoicedMinor+r.CollectedMinor+r.RefundedMinor+r.VoidedMinor != 0 {
			t.Errorf("a figure other than an outstanding balance outside December: %+v", r)
		}
	}
	if r, ok := rows["oct-open@2026-10"]; !ok || r.OutstandingMinor != 149_000 || r.Invoices != 0 || r.InvoicedMinor != 0 {
		t.Errorf("the October balance at the end of December: %+v (found %v)", r, ok)
	}
	if r := rows["oct-paid-dec@2026-12"]; r.CollectedMinor != 149_000 || r.OutstandingMinor != 0 {
		t.Errorf("an October invoice paid in December is collected in December: %+v", r)
	}
	if _, ok := rows["oct-paid-dec@2026-10"]; ok {
		t.Errorf("a paid October invoice has no October row in December's report: %+v", rep.Rows)
	}
	if r := rows["dec-open@2026-12"]; r.InvoicedMinor != 149_000 || r.OutstandingMinor != 149_000 {
		t.Errorf("December's own open invoice: %+v", r)
	}
	if h := holderRow(rep, contracts.HolderLumetrix, "BDT"); h.OutstandingMinor != 2*149_000 || h.InvoicedMinor != 149_000 ||
		h.CollectedMinor != 149_000 || !rep.Reconciliation.Balanced {
		t.Errorf("holder figures %+v, reconciliation %+v", h.RevenueFigures, rep.Reconciliation)
	}
}
