package billing

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0548: month rows are counted in each rail's filing time zone (Bangladesh rail: Asia/Dhaka, UTC+6; international rail: Australia/Sydney,
// UTC+11 in summer), so a period given as calendar dates is those days in each rail's zone too: an invoice issued at
// 01:00 on 1 December in Dhaka (30 November in UTC) belongs to December, and a December report never carries a
// "2027-01" row. A period given as instants keeps instant semantics (the same bounds for every rail). The one holder
// (Lumetrix, ADR-0028) has a row per currency, each counted in its rail's zone. The test keeps its BUG-0548 name.
func TestRevenuePeriodFollowsEachHoldersDays(t *testing.T) {
	cfg := revCfg(t)
	cfg.Reporting.Currency = "BDT"
	ptr := func(t time.Time) *time.Time { return &t }
	utc := func(mo time.Month, d, h int) time.Time { return time.Date(2026, mo, d, h, 0, 0, 0, time.UTC) }
	bd := func(plan string, issued time.Time, paid *time.Time, status string) revInvoice {
		return revInvoice{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: plan, Status: status, Issued: issued, Paid: paid,
			Amount: 149_000, Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}
	}
	au := func(plan string, issued time.Time) revInvoice {
		return revInvoice{Rail: "stripe", Account: "stripe", Currency: "AUD", Plan: plan, Status: InvoicePaid, Issued: issued, Paid: ptr(issued),
			Amount: 5900, Net: 5364, Tax: 536, TaxStatus: TaxProvider, Regime: "AU_GST", Country: "AU", Code: "GST10", RateBps: 1000}
	}
	f := revFacts{
		Invoices: []revInvoice{
			bd("dec-first", utc(11, 30, 19), ptr(utc(11, 30, 19)), InvoicePaid), // Dhaka 1 Dec 01:00: December
			bd("nov-last", utc(11, 30, 17), ptr(utc(11, 30, 17)), InvoicePaid),  // Dhaka 30 Nov 23:00: November
			bd("jan-first", utc(12, 31, 19), ptr(utc(12, 31, 19)), InvoicePaid), // Dhaka 1 Jan 2027 01:00
			// open, issued at 23:00 on 31 Dec in Dhaka: December's, outstanding at Dhaka's month end
			bd("dec-open", utc(12, 31, 17), nil, InvoiceOpen),
			au("au-dec-first", utc(11, 30, 14)), // Sydney 1 Dec 01:00 (AEDT): December
			au("au-jan-first", utc(12, 31, 14)), // Sydney 1 Jan 2027 01:00
		},
		Credits: []revCredit{ // a refund at Dhaka 1 Dec 00:30 (30 Nov 18:30 UTC): December's
			{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "dec-first", At: time.Date(2026, 11, 30, 18, 30, 0, 0, time.UTC),
				Amount: 1000, Net: 870, Tax: 130, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500},
		},
	}
	report := func(q contracts.RevenueQuery) contracts.RevenueReport {
		t.Helper()
		q, err := normaliseRevenueQuery(q, cfg)
		must.NoErr(t, err)
		return buildRevenue(q, cfg, f, q.To)
	}
	plans := func(rep contracts.RevenueReport) map[string]string {
		out := map[string]string{}
		for _, r := range rep.Rows {
			if r.InvoicedMinor > 0 || r.OutstandingMinor > 0 {
				out[r.Plan] = r.Month
			}
		}
		return out
	}

	dec := report(contracts.RevenueQuery{FromDate: "2026-12-01", ToDate: "2027-01-01"})
	if dec.FromDate != "2026-12-01" || dec.ToDate != "2027-01-01" || !dec.From.Equal(utc(12, 1, 0)) {
		t.Fatalf("period echo %s..%s %s", dec.FromDate, dec.ToDate, dec.From)
	}
	for _, r := range dec.Rows {
		if r.Month != "2026-12" {
			t.Fatalf("a December report has a %s row: %+v", r.Month, r)
		}
	}
	got := plans(dec)
	if got["dec-first"] != "2026-12" || got["au-dec-first"] != "2026-12" || got["dec-open"] != "2026-12" || len(got) != 3 {
		t.Fatalf("December by each rail's days: %v", got)
	}
	bdt, aud := holderRow(dec, contracts.HolderLumetrix, "BDT"), holderRow(dec, contracts.HolderLumetrix, "AUD")
	// Dhaka's December: the 1 Dec 01:00 invoice and the open one; the refund of 1 Dec 00:30; outstanding at Dhaka's 1 Jan
	if bdt.InvoicedMinor != 2*149_000 || bdt.CollectedMinor != 149_000 || bdt.OutstandingMinor != 149_000 || bdt.RefundedMinor != 1000 ||
		aud.InvoicedMinor != 5900 || aud.CollectedMinor != 5900 || !dec.Reconciliation.Balanced {
		t.Fatalf("December figures: BDT %+v AUD %+v", bdt.RevenueFigures, aud.RevenueFigures)
	}
	nov := report(contracts.RevenueQuery{FromDate: "2026-11-01", ToDate: "2026-12-01"})
	if got := plans(nov); got["nov-last"] != "2026-11" || len(got) != 1 {
		t.Fatalf("November by each rail's days: %v", got)
	}
	for _, r := range nov.Rows {
		if r.Month != "2026-11" {
			t.Fatalf("a November report has a %s row: %+v", r.Month, r)
		}
	}

	// instants keep instant semantics (the period is the same for every rail): UTC December holds the invoices issued
	// on 31 December in UTC, labelled with the rails' January, and misses 1 December in Dhaka and Sydney
	inst := report(contracts.RevenueQuery{From: utc(12, 1, 0), To: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)})
	if got := plans(inst); got["jan-first"] != "2027-01" || got["au-jan-first"] != "2027-01" || got["dec-first"] != "" || inst.FromDate != "" {
		t.Fatalf("instant period: %v", got)
	}

	// the tax summary follows the same days
	sum := buildTaxSummary(mustTaxQuery(t, contracts.TaxSummaryQuery{FromDate: "2026-12-01", ToDate: "2027-01-01"}), cfg, f, utc(12, 1, 0))
	for _, r := range sum.Rows {
		if r.Period != "2026-12" {
			t.Fatalf("a December tax summary has a %s row: %+v", r.Period, r)
		}
	}
	if sum.FromDate != "2026-12-01" || len(sum.Rows) != 2 {
		t.Fatalf("December tax summary %+v", sum)
	}

	// calendar dates: both required, YYYY-MM-DD, to after from
	for _, bad := range []contracts.RevenueQuery{{FromDate: "2026-12-01"}, {ToDate: "2027-01-01"}, {FromDate: "1 Dec", ToDate: "2027-01-01"},
		{FromDate: "2027-01-01", ToDate: "2026-12-01"}, {FromDate: "2026-12-01", ToDate: "2028-12-01"}} {
		if _, err := normaliseRevenueQuery(bad, cfg); apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("query %+v accepted", bad)
		}
	}
	if _, err := normaliseTaxQuery(contracts.TaxSummaryQuery{FromDate: "2026-12-01"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Error("tax summary without to_date accepted")
	}

	// each rail's bounds, and the envelope that loads them all
	hs := holders(cfg)
	dhaka, syd := hs.span("bkash", utc(12, 1, 0), utc(12, 2, 0), true), hs.span("stripe", utc(12, 1, 0), utc(12, 2, 0), true)
	if !dhaka.from.Equal(utc(11, 30, 18)) || !syd.from.Equal(utc(11, 30, 13)) || !syd.to.Equal(utc(12, 1, 13)) {
		t.Fatalf("bounds Dhaka %v Sydney %v", dhaka, syd)
	}
	if env := hs.envelope(utc(12, 1, 0), utc(12, 2, 0), true); !env.from.Equal(syd.from) || !env.to.Equal(utc(12, 2, 0)) {
		t.Fatalf("envelope %v", env)
	}
}

// BUG-0548 (void half): a period that ends or starts inside a month is reported as at its own end. An invoice issued on
// 20 November in Dhaka and voided on 28 November counts in a 1–25 November report, which shows it outstanding at its
// end, and the same figures before and after the void; it is reversed in a 25 November – 1 December report; and it never
// counts in November's month report (P2-08: voided in its own month). Before, the later void took it out of the 1–25
// November invoicing while that report still counted it outstanding.
func TestRevenuePeriodVoidAfterThePeriodEnd(t *testing.T) {
	cfg := revCfg(t)
	cfg.Reporting.Currency = "BDT"
	dhaka := mustLoc(t, "Asia/Dhaka")
	voidedAt := time.Date(2026, 11, 28, 12, 0, 0, 0, dhaka)
	open := revInvoice{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: "closer", Status: InvoiceOpen,
		Issued: time.Date(2026, 11, 20, 12, 0, 0, 0, dhaka), Amount: 149_000, Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed,
		Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}
	void := open
	void.Status, void.Voided = InvoiceVoid, &voidedAt
	report := func(from, to string, inv revInvoice) contracts.RevenueFigures {
		t.Helper()
		q, err := normaliseRevenueQuery(contracts.RevenueQuery{FromDate: from, ToDate: to}, cfg)
		must.NoErr(t, err)
		rep := buildRevenue(q, cfg, revFacts{Invoices: []revInvoice{inv}}, q.To)
		if !rep.Reconciliation.Balanced {
			t.Fatalf("%s..%s unbalanced %v", from, to, rep.Reconciliation.Mismatches)
		}
		for _, r := range rep.Rows {
			if r.Month != "2026-11" {
				t.Fatalf("%s..%s has a %s row", from, to, r.Month)
			}
		}
		return holderRow(rep, contracts.HolderLumetrix, "BDT").RevenueFigures
	}
	before, after := report("2026-11-01", "2026-11-25", open), report("2026-11-01", "2026-11-25", void)
	if after != before || after.InvoicedMinor != 149_000 || after.InvoicedNetMinor != 129_565 || after.Invoices != 1 ||
		after.OutstandingMinor != 149_000 || after.VoidedMinor != 0 {
		t.Fatalf("1-25 November changed by a later void: before %+v after %+v", before, after)
	}
	rest := report("2026-11-25", "2026-12-01", void)
	if rest.InvoicedMinor != 0 || rest.VoidedMinor != 149_000 || rest.VoidedNetMinor != 129_565 || rest.VoidedTaxMinor != 19_435 ||
		rest.Voids != 1 || rest.OutstandingMinor != 0 {
		t.Fatalf("25 November - 1 December does not reverse it: %+v", rest)
	}
	month := report("2026-11-01", "2026-12-01", void)
	if month.InvoicedMinor != 0 || month.VoidedMinor != 0 || month.Voids != 0 || month.OutstandingMinor != 0 {
		t.Fatalf("November counts an invoice voided in its own month: %+v", month)
	}
	if net := (after.InvoicedMinor - after.VoidedMinor) + (rest.InvoicedMinor - rest.VoidedMinor); net != month.InvoicedMinor-month.VoidedMinor {
		t.Fatalf("the two halves' net invoicing %d is not the month's", net)
	}
	// a void before the period end still never counts (voided in its own month, inside the period)
	if early := report("2026-11-01", "2026-11-29", void); early.InvoicedMinor != 0 || early.VoidedMinor != 0 || early.OutstandingMinor != 0 {
		t.Fatalf("1-29 November counts a void inside it: %+v", early)
	}
}

func mustTaxQuery(t *testing.T, q contracts.TaxSummaryQuery) contracts.TaxSummaryQuery {
	t.Helper()
	q, err := normaliseTaxQuery(q)
	must.NoErr(t, err)
	return q
}

// BUG-0990: the tax summary follows the revenue report's void rule (P2-08, D-1442). A BD invoice issued in November and
// voided in December stays in November's invoice basis (a filed Mushak-9.1 support sheet never changes after filing) and
// is reversed in December as a decreasing adjustment. Voided in its own month it counts nowhere; a sub-month period that
// ends before the void counts it. Before, a later void took it out of November and December showed nothing.
func TestTaxSummaryVoidsReverseInTheMonthVoided(t *testing.T) {
	cfg := revCfg(t)
	dhaka := mustLoc(t, "Asia/Dhaka")
	at := func(mo time.Month, d int) time.Time { return time.Date(2026, mo, d, 12, 0, 0, 0, dhaka) }
	inv := func(plan string, issued time.Time, voided *time.Time) revInvoice {
		i := revInvoice{Rail: "bkash", Account: "bkash", Currency: "BDT", Plan: plan, Status: InvoiceOpen, Issued: issued,
			Amount: 149_000, Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}
		if voided != nil {
			i.Status, i.Voided = InvoiceVoid, voided
		}
		return i
	}
	decVoid, novVoid := at(12, 3), at(11, 28)
	f := revFacts{Invoices: []revInvoice{
		inv("voided-later", at(11, 20), &decVoid), // issued in November, voided in December
		inv("voided-same", at(11, 21), &novVoid),  // voided in its own month
		inv("kept", at(11, 22), nil),
	}}
	summary := func(from, to string) contracts.TaxSummary {
		t.Helper()
		return buildTaxSummary(mustTaxQuery(t, contracts.TaxSummaryQuery{FromDate: from, ToDate: to}), cfg, f, at(12, 31))
	}
	one := func(sum contracts.TaxSummary, period string) contracts.TaxSummaryRow {
		t.Helper()
		var got []contracts.TaxSummaryRow
		for _, r := range sum.Rows {
			if r.Period == period {
				got = append(got, r)
			}
		}
		if len(got) != 1 || len(sum.Rows) != 1 {
			t.Fatalf("want one %s row: %+v", period, sum.Rows)
		}
		return got[0]
	}
	hasVoidNote := func(sum contracts.TaxSummary) bool {
		for _, n := range sum.Notes {
			if strings.Contains(n, "reversed in the month of the void") {
				return true
			}
		}
		return false
	}

	// November, run after the December void: the invoice voided later still counts; the one voided in November does not
	nov := one(summary("2026-11-01", "2026-12-01"), "2026-11")
	if nov.Invoices != 2 || nov.TaxableMinor != 2*129_565 || nov.TaxMinor != 2*19_435 || nov.Voids != 0 || nov.VoidedTaxMinor != 0 ||
		nov.NetTaxMinor != 2*19_435 {
		t.Fatalf("November after the December void: %+v", nov)
	}
	if !hasVoidNote(summary("2026-11-01", "2026-12-01")) {
		t.Fatal("November counts a voided invoice without saying why")
	}
	// December: the void is a decreasing adjustment, nothing issued
	sumDec := summary("2026-12-01", "2027-01-01")
	dec := one(sumDec, "2026-12")
	if dec.Invoices != 0 || dec.TaxMinor != 0 || dec.Voids != 1 || dec.VoidedTaxableMinor != 129_565 || dec.VoidedTaxMinor != 19_435 ||
		dec.NetTaxMinor != -19_435 || !hasVoidNote(sumDec) {
		t.Fatalf("December does not reverse the void: %+v %v", dec, sumDec.Notes)
	}
	// November + December net to what was never voided (the kept invoice)
	if nov.NetTaxMinor+dec.NetTaxMinor != 19_435 {
		t.Fatalf("the two months net %d", nov.NetTaxMinor+dec.NetTaxMinor)
	}
	// a sub-month period that ends before the in-month void counts it (reported as at its own end, D-1442) …
	early := one(summary("2026-11-01", "2026-11-25"), "2026-11")
	if early.Invoices != 3 || early.TaxMinor != 3*19_435 || early.Voids != 0 {
		t.Fatalf("1-25 November: %+v", early)
	}
	// … and the rest of the month reverses it
	rest := one(summary("2026-11-25", "2026-12-01"), "2026-11")
	if rest.Invoices != 0 || rest.Voids != 1 || rest.VoidedTaxMinor != 19_435 || rest.NetTaxMinor != -19_435 {
		t.Fatalf("25 November - 1 December: %+v", rest)
	}
	// the revenue report agrees month by month
	for _, m := range [][2]string{{"2026-11-01", "2026-12-01"}, {"2026-12-01", "2027-01-01"}} {
		q, err := normaliseRevenueQuery(contracts.RevenueQuery{FromDate: m[0], ToDate: m[1]}, cfg)
		must.NoErr(t, err)
		fig := holderRow(buildRevenue(q, cfg, f, q.To), contracts.HolderLumetrix, "BDT").RevenueFigures
		sum := summary(m[0], m[1]).Rows[0]
		if fig.InvoicedTaxMinor != sum.TaxMinor || fig.VoidedTaxMinor != sum.VoidedTaxMinor || fig.Voids != sum.Voids {
			t.Fatalf("%s: revenue %+v, tax summary %+v", m[0], fig, sum)
		}
	}
	// none of it is a void without a date (legacy rows): such an invoice counts nowhere, as before
	f.Invoices = []revInvoice{{Rail: "bkash", Account: "bkash", Currency: "BDT", Status: InvoiceVoid, Issued: at(11, 20), Net: 1, Tax: 1,
		TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}}
	if sum := summary("2026-11-01", "2026-12-01"); len(sum.Rows) != 0 {
		t.Fatalf("an undated void counted: %+v", sum.Rows)
	}
}
