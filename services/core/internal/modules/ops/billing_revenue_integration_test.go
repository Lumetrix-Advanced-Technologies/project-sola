package ops_test

import (
	"context"
	"encoding/csv"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// revenueBilling answers Revenue and TaxSummary with canned reports and records the queries it got.
type revenueBilling struct {
	contracts.Billing
	mu   sync.Mutex
	revQ []contracts.RevenueQuery
	taxQ []contracts.TaxSummaryQuery
}

func (b *revenueBilling) Revenue(_ context.Context, q contracts.RevenueQuery) (contracts.RevenueReport, error) {
	b.mu.Lock()
	b.revQ = append(b.revQ, q)
	b.mu.Unlock()
	if q.Holder == "paypal" {
		return contracts.RevenueReport{}, apperr.Invalid("invalid revenue query", apperr.Field("holder", "invalid", "bkash | stripe"))
	}
	fig := contracts.RevenueFigures{InvoicedMinor: 499_000, InvoicedNetMinor: 433_913, InvoicedTaxMinor: 65_087, CollectedMinor: 433_913,
		VATWithheldMinor: 65_087, TaxCollectedMinor: 65_087, NetRevenueMinor: 433_913, Invoices: 1, PaidInvoices: 1}
	nag := contracts.RevenueFigures{InvoicedMinor: 149_000, CollectedMinor: 149_000, NetRevenueMinor: 129_565, TaxCollectedMinor: 19_435,
		Invoices: 1, PaidInvoices: 1}
	both := fig
	both.InvoicedMinor, both.CollectedMinor, both.NetRevenueMinor, both.TaxCollectedMinor = 648_000, 582_913, 563_478, 84_522
	both.Invoices, both.PaidInvoices = 2, 2
	pati := contracts.RevenueRow{Holder: "patihash", HolderEntity: "=patiHash · Owletly team", HolderCountry: "BD", Currency: "BDT"}
	bk, ng := pati, pati
	bk.Account, bk.AccountLabel, bk.RevenueFigures = "bkash", "bKash merchant account", fig
	ng.Account, ng.AccountLabel, ng.RevenueFigures = "nagad", "Nagad merchant account", nag
	pati.RevenueFigures = both
	detail := bk
	detail.Plan, detail.Month = "growth", "2026-11"
	return contracts.RevenueReport{From: q.From, To: q.To, ReportingCurrency: "USD",
		Rows:       []contracts.RevenueRow{detail},
		ByAccount:  []contracts.RevenueRow{bk, ng},
		ByHolder:   []contracts.RevenueRow{pati},
		ByCurrency: []contracts.RevenueRow{{Currency: "BDT", RevenueFigures: both}},
		Total: contracts.ReportingTotal{Currency: "USD", Label: "Management view (not statutory)", Complete: false, Missing: []string{"AUD"},
			RevenueFigures: contracts.RevenueFigures{CollectedMinor: 4762},
			Rates:          []contracts.FXRateUsed{{From: "BDT", To: "USD", Rate: "0.00817", AsOf: "2026-11-30", Source: "Bangladesh Bank"}},
			ByAccount: []contracts.ConvertedRow{
				{Holder: "patihash", HolderEntity: "patiHash · Owletly team", Account: "bkash", AccountLabel: "bKash merchant account", Complete: true,
					Missing: []string{}, RevenueFigures: contracts.RevenueFigures{CollectedMinor: 3545}},
				{Holder: "patihash", HolderEntity: "patiHash · Owletly team", Account: "nagad", AccountLabel: "Nagad merchant account", Complete: true,
					Missing: []string{}, RevenueFigures: contracts.RevenueFigures{CollectedMinor: 1217}}},
			ByHolder: []contracts.ConvertedRow{{Holder: "patihash", HolderEntity: "patiHash · Owletly team", Complete: true, Missing: []string{},
				RevenueFigures: contracts.RevenueFigures{CollectedMinor: 4762}}}},
		Reconciliation: contracts.RevenueReconciliation{Balanced: true, Checked: 6, Mismatches: []string{}},
	}, nil
}

func (b *revenueBilling) TaxSummary(_ context.Context, q contracts.TaxSummaryQuery) (contracts.TaxSummary, error) {
	b.mu.Lock()
	b.taxQ = append(b.taxQ, q)
	b.mu.Unlock()
	return contracts.TaxSummary{From: q.From, To: q.To, Rows: []contracts.TaxSummaryRow{{Holder: "patihash", HolderEntity: "patiHash · Owletly team",
		Country: "BD", Regime: "BD_VAT", TaxName: "VAT", Code: "VAT15", RateBps: 1500, Currency: "BDT", Period: "2026-11", Invoices: 1,
		TaxableMinor: 433_913, TaxMinor: 65_087, TaxPaidMinor: 65_087, VATWithheldMinor: 65_087, Voids: 1, VoidedTaxableMinor: 129_565,
		VoidedTaxMinor: 19_435, NetTaxMinor: 65_087 - 19_435}}}, nil
}

func TestOpsBillingRevenueAndTaxSummary(t *testing.T) {
	h := newHarness(t)
	// platform admins only; without the billing module 503
	owner := h.Token(t, "owner")
	for _, p := range []string{"/ops/v1/billing/revenue", "/ops/v1/billing/tax-summary"} {
		if rec := h.do(t, "GET", p, owner, nil, http.StatusForbidden); asProblem(t, rec).Code != "platform_admin_required" {
			t.Fatalf("%s for a tenant owner", p)
		}
		h.do(t, "GET", p, "", nil, http.StatusUnauthorized)
		if rec := h.do(t, "GET", p, h.admin, nil, http.StatusServiceUnavailable); asProblem(t, rec).Code != "billing_unavailable" {
			t.Fatalf("%s without billing", p)
		}
	}
	b := &revenueBilling{}
	ports.Replace[contracts.Billing](h.Deps.Ports, b)

	// JSON: the query reaches the port (to exclusive); defaults to the current month. BUG-0548: dates are calendar days
	// (FromDate / ToDate: each holder's own days in billing; From / To carry them at 00:00 UTC), RFC 3339 times instants
	rep := decode[contracts.RevenueReport](t, h.do(t, "GET",
		"/ops/v1/billing/revenue?from=2026-11-01&to=2026-12-01&reporting_currency=USD&holder=patihash&account=nagad&currency=BDT", h.admin, nil, http.StatusOK))
	if len(rep.ByHolder) != 1 || len(rep.ByAccount) != 2 || rep.ByAccount[1].Account != "nagad" || rep.Total.Rates[0].Rate != "0.00817" ||
		len(rep.Total.ByAccount) != 2 || !rep.Reconciliation.Balanced {
		t.Fatalf("report %+v", rep)
	}
	q := b.revQ[0]
	if !q.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !q.To.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) ||
		q.ReportingCurrency != "USD" || q.Holder != "patihash" || q.Account != "nagad" || q.Currency != "BDT" ||
		q.FromDate != "2026-11-01" || q.ToDate != "2026-12-01" {
		t.Fatalf("query %+v", q)
	}
	h.do(t, "GET", "/ops/v1/billing/revenue", h.admin, nil, http.StatusOK)
	if d := b.revQ[1]; d.To.Sub(d.From) < 28*24*time.Hour || d.From.Day() != 1 || d.FromDate != d.From.Format(time.DateOnly) ||
		d.ToDate != d.To.Format(time.DateOnly) {
		t.Fatalf("default period %+v", d)
	}
	h.do(t, "GET", "/ops/v1/billing/revenue?from=2026-11-01T06:00:00%2B06:00", h.admin, nil, http.StatusOK)
	if d := b.revQ[2]; !d.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || !d.To.Equal(d.From.AddDate(0, 1, 0)) || d.FromDate != "" || d.ToDate != "" {
		t.Fatalf("RFC 3339 from %+v", d)
	}
	h.do(t, "GET", "/ops/v1/billing/revenue?from=2026-11-01&to=2026-11-15T12:00:00Z", h.admin, nil, http.StatusOK)
	if d := b.revQ[3]; d.FromDate != "" || !d.To.Equal(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)) { // an instant on one side: instants
		t.Fatalf("mixed period %+v", d)
	}
	// errors: bad dates and formats are 400; the port's validation passes through
	h.do(t, "GET", "/ops/v1/billing/revenue?from=1+Nov", h.admin, nil, http.StatusBadRequest)
	h.do(t, "GET", "/ops/v1/billing/revenue?format=xml", h.admin, nil, http.StatusBadRequest)
	h.do(t, "GET", "/ops/v1/billing/revenue?holder=paypal", h.admin, nil, http.StatusBadRequest)

	// CSV: detail rows, holder totals, FX rates used and the reporting total, decimals in the currency's exponent,
	// spreadsheet formulas neutralised, the missing currency named
	rec := h.do(t, "GET", "/ops/v1/billing/revenue?from=2026-11-01&to=2026-12-01&format=csv", h.admin, nil, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="owletly-revenue-20261101-20261201.csv"` {
		t.Fatalf("headers %v", rec.Header())
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for _, r := range rows {
		kinds = append(kinds, r[0])
	}
	if strings.Join(kinds, ",") != "row_type,detail,account_total,account_total,holder_total,currency_total,fx_rate,reporting_account,"+
		"reporting_account,reporting_holder,reporting_total,reconciliation" {
		t.Fatalf("csv rows %v", kinds)
	}
	col := map[string]int{}
	for i, c := range rows[0] {
		col[c] = i
	}
	if d := rows[1]; d[col["invoiced"]] != "4990.00" || d[col["vat_withheld"]] != "650.87" || d[col["net_revenue"]] != "4339.13" ||
		d[col["holder_entity"]] != "'=patiHash · Owletly team" || d[col["month"]] != "2026-11" || d[col["plan"]] != "growth" ||
		d[col["holder"]] != "patihash" || d[col["account"]] != "bkash" || d[col["account_label"]] != "bKash merchant account" {
		t.Fatalf("detail row %v", d)
	}
	// accounts add up to their holder: bKash 4,339.13 + Nagad 1,490.00 collected = patiHash 5,829.13
	if a, n, hold := rows[2], rows[3], rows[4]; a[col["account"]] != "bkash" || n[col["account"]] != "nagad" || n[col["collected"]] != "1490.00" ||
		hold[col["holder"]] != "patihash" || hold[col["account"]] != "" || hold[col["collected"]] != "5829.13" || rows[5][col["collected"]] != "5829.13" {
		t.Fatalf("level rows %v %v %v %v", a, n, hold, rows[5])
	}
	if r := rows[6]; r[col["fx_rate"]] != "0.00817" || r[col["fx_as_of"]] != "2026-11-30" || r[col["fx_source"]] != "Bangladesh Bank" {
		t.Fatalf("fx row %v", r)
	}
	if ra, rh := rows[8], rows[9]; ra[col["account"]] != "nagad" || ra[col["collected"]] != "12.17" || ra[col["currency"]] != "USD" ||
		rh[col["holder"]] != "patihash" || rh[col["collected"]] != "47.62" {
		t.Fatalf("reporting rows %v %v", ra, rh)
	}
	if tot := rows[10]; tot[col["currency"]] != "USD" || tot[col["collected"]] != "47.62" || !strings.Contains(tot[col["note"]], "Not included (no FX rate): AUD") {
		t.Fatalf("total row %v", tot)
	}
	if rec := rows[11]; !strings.HasPrefix(rec[col["note"]], "Balanced: 6 checks") {
		t.Fatalf("reconciliation row %v", rec)
	}

	// tax summary: JSON and CSV, filters passed through
	sum := decode[contracts.TaxSummary](t, h.do(t, "GET", "/ops/v1/billing/tax-summary?from=2026-11-01&to=2026-12-01&country=BD&holder=patihash", h.admin, nil, http.StatusOK))
	if len(sum.Rows) != 1 || b.taxQ[0].Country != "BD" || b.taxQ[0].Holder != "patihash" || b.taxQ[0].FromDate != "2026-11-01" || b.taxQ[0].ToDate != "2026-12-01" {
		t.Fatalf("tax summary %+v %+v", sum, b.taxQ)
	}
	rec = h.do(t, "GET", "/ops/v1/billing/tax-summary?from=2026-11-01&to=2026-12-01&format=csv", h.admin, nil, http.StatusOK)
	rows, err = csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil || len(rows) != 2 || rows[0][0] != "holder" || rows[1][5] != "VAT15" || rows[1][11] != "650.87" {
		t.Fatalf("tax csv %v %v", rows, err)
	}
	// BUG-0990: voids of invoices counted in an earlier month are a decreasing adjustment, in their own columns
	tcol := map[string]int{}
	for i, name := range rows[0] {
		tcol[name] = i
	}
	if r := rows[1]; r[tcol["voids"]] != "1" || r[tcol["voided_taxable"]] != "1295.65" || r[tcol["voided_tax"]] != "194.35" ||
		r[tcol["net_tax"]] != "456.52" || len(r) != len(rows[0]) {
		t.Fatalf("tax csv void columns %v %v", rows[0], r)
	}

	// read-only operators may read the reports (a .read permission)
	support := ids.New()
	supportTok := h.adminToken(t, support, "support")
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"read_only_operators": []string{support.String()}}}, http.StatusOK)
	h.do(t, "GET", "/ops/v1/billing/revenue?format=csv", supportTok, nil, http.StatusOK)
	h.do(t, "GET", "/ops/v1/billing/tax-summary", supportTok, nil, http.StatusOK)
	me := decode[map[string]any](t, h.do(t, "GET", "/ops/v1/me", supportTok, nil, http.StatusOK))
	if !strings.Contains(strings.Join(toStrings(me["permissions"]), ","), "ops.billing.read") {
		t.Fatalf("read-only operator permissions %v", me["permissions"])
	}
}
