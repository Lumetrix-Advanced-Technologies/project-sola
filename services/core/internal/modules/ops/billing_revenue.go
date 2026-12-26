package ops

// Owletly's own subscription revenue and the tax on it, for platform administrators (founders' request of
// 2026-12-02): GET /ops/v1/billing/revenue (JSON or ?format=csv; filters holder, account, currency,
// reporting_currency) — revenue per settlement account (bKash, Nagad, Stripe) and per holder entity (the one holder,
// Lumetrix: ADR-0028), currency, plan and month, with a total in a reporting currency
// (management view) and a reconciliation of the levels — and
// GET /ops/v1/billing/tax-summary (JSON or CSV) — VAT / GST per holder, regime, code and month for filing support.
// Both read contracts.Billing (Revenue, TaxSummary); ops computes nothing itself: the filters go to billing as given
// and billing validates them (?holder accepts lumetrix or nothing, a legacy account id is read as the account filter,
// anything else is 400 validation_failed; D-1675). 503 billing_unavailable without the billing module.

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// PermBillingRead lets an operator read Owletly's own revenue and tax reports (read-only operators hold it too).
const PermBillingRead = "ops.billing.read"

// period is a report period: calendar dates, or instants.
type period struct {
	from, to time.Time // to exclusive; dates at 00:00 UTC
	// dates: from / to are calendar days, counted in each rail's filing time zone (the zone its month rows are in;
	// BUG-0548, ADR-0028), not UTC instants
	dates bool
}

// reportPeriod parses from / to (to is exclusive): YYYY-MM-DD dates are calendar days in each rail's filing time zone
// (ADR-0028: Asia/Dhaka for the Bangladesh rail, the international profile's zone for the Stripe rail; the zone its months
// are counted in, so every invoiced, collected, refunded or voided figure falls in a month inside the period; BUG-0548; an
// outstanding balance stays under its invoice's month of issue, which can be earlier, BUG-0992); an RFC 3339 instant on
// either side makes the period those instants on every rail. Default: the current calendar month (the month of now in
// UTC) as dates; a lone from runs one month.
func reportPeriod(r *http.Request, now time.Time) (period, error) {
	parse := func(field, v string) (time.Time, bool, error) {
		if t, err := time.Parse(time.DateOnly, v); err == nil {
			return t.UTC(), true, nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UTC(), false, nil
		}
		return time.Time{}, false, apperr.Invalid("invalid period", apperr.Field(field, "invalid", "a date YYYY-MM-DD or an RFC 3339 time"))
	}
	q := r.URL.Query()
	n := now.UTC()
	p := period{from: time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, time.UTC), dates: true}
	p.to = p.from.AddDate(0, 1, 0)
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		from, date, err := parse("from", v)
		if err != nil {
			return period{}, err
		}
		p.from, p.to, p.dates = from, from.AddDate(0, 1, 0), date
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		to, date, err := parse("to", v)
		if err != nil {
			return period{}, err
		}
		p.to, p.dates = to, p.dates && date
	}
	return p, nil
}

// revenueQuery is the billing query of a period: calendar dates as FromDate / ToDate (From / To carry the same dates at
// 00:00 UTC), instants as From / To.
func (p period) revenueQuery() contracts.RevenueQuery {
	q := contracts.RevenueQuery{From: p.from, To: p.to}
	if p.dates {
		q.FromDate, q.ToDate = p.from.Format(time.DateOnly), p.to.Format(time.DateOnly)
	}
	return q
}

func (m *Module) billingPort() (contracts.Billing, error) {
	b, err := ports.Get[contracts.Billing](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("billing_unavailable", "the billing module is not available")
	}
	return b, nil
}

func wantCSV(r *http.Request) (bool, error) {
	switch f := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))); f {
	case "", "json":
		return false, nil
	case "csv":
		return true, nil
	default:
		return false, apperr.Invalid("invalid format", apperr.Field("format", "invalid", "json | csv"))
	}
}

// billingReport reads what a billing report needs, in this order: the format, the period and billing's port.
func (m *Module) billingReport(r *http.Request) (csvOut bool, p period, b contracts.Billing, err error) {
	if csvOut, err = wantCSV(r); err != nil {
		return false, period{}, nil, err
	}
	if p, err = reportPeriod(r, m.svc.now()); err != nil {
		return false, period{}, nil, err
	}
	b, err = m.billingPort()
	return csvOut, p, b, err
}

// billingRevenue is GET /ops/v1/billing/revenue.
func (m *Module) billingRevenue(w http.ResponseWriter, r *http.Request) error {
	csvOut, p, b, err := m.billingReport(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	rq := p.revenueQuery()
	rq.ReportingCurrency, rq.Holder, rq.Account, rq.Currency = q.Get("reporting_currency"), q.Get("holder"), q.Get("account"), q.Get("currency")
	rep, err := b.Revenue(r.Context(), rq)
	if err != nil {
		return err
	}
	if !csvOut {
		return httpx.OK(w, rep)
	}
	body, err := revenueCSV(rep)
	if err != nil {
		return err
	}
	return writeCSV(w, fmt.Sprintf("owletly-revenue-%s-%s.csv", p.from.Format("20060102"), p.to.Format("20060102")), body)
}

// billingTaxSummary is GET /ops/v1/billing/tax-summary.
func (m *Module) billingTaxSummary(w http.ResponseWriter, r *http.Request) error {
	csvOut, p, b, err := m.billingReport(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	pq := p.revenueQuery()
	sum, err := b.TaxSummary(r.Context(), contracts.TaxSummaryQuery{From: pq.From, To: pq.To, FromDate: pq.FromDate, ToDate: pq.ToDate,
		Holder: q.Get("holder"), Country: q.Get("country")})
	if err != nil {
		return err
	}
	if !csvOut {
		return httpx.OK(w, sum)
	}
	body, err := taxSummaryCSV(sum)
	if err != nil {
		return err
	}
	return writeCSV(w, fmt.Sprintf("owletly-tax-summary-%s-%s.csv", p.from.Format("20060102"), p.to.Format("20060102")), body)
}

func writeCSV(w http.ResponseWriter, filename string, body []byte) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(body)
	return err
}

// cell neutralises spreadsheet formulas in free text (CSV injection): a leading = + - @ gets a quote.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// decimal renders minor units as a plain decimal in the currency's exponent ("4990.00"), for spreadsheets.
func decimal(minor int64, currency string) string {
	exp := money.Exponent(currency)
	if exp <= 0 {
		return strconv.FormatInt(minor, 10)
	}
	neg := minor < 0
	if neg {
		minor = -minor
	}
	s := strconv.FormatInt(minor, 10)
	for len(s) <= exp {
		s = "0" + s
	}
	out := s[:len(s)-exp] + "." + s[len(s)-exp:]
	if neg {
		out = "-" + out
	}
	return out
}

var revenueHeader = []string{"row_type", "holder", "holder_entity", "holder_country", "account", "account_label", "currency", "plan", "month",
	"invoices", "invoiced", "invoiced_net", "invoiced_tax", "paid_invoices", "collected", "vat_withheld", "tax_collected",
	"refunds", "refunded", "refunded_tax", "outstanding", "net_revenue", "fx_rate", "fx_as_of", "fx_source", "note"}

// revenueCSV renders every level of the report; row_type tells them apart:
//
//	detail            account × currency × plan × month
//	account_total     settlement account × currency (bKash, Nagad, Stripe)
//	holder_total      holder entity × currency (Lumetrix = every account; one row per currency since ADR-0028)
//	currency_total    currency (all holders)
//	fx_rate           a rate the converted rows used
//	reporting_account a settlement account in the reporting currency
//	reporting_holder  a holder entity in the reporting currency
//	reporting_total   everything in the reporting currency (a currency left out for lack of a rate is named in the note)
//	reconciliation    whether the levels add up (note: the checks made, or the mismatches)
func revenueCSV(rep contracts.RevenueReport) ([]byte, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(revenueHeader); err != nil {
		return nil, err
	}
	type who struct{ holder, entity, country, account, label string }
	row := func(kind string, w who, cur, plan, month string, f contracts.RevenueFigures, fx contracts.FXRateUsed, note string) error {
		d := func(v int64) string { return decimal(v, cur) }
		return cw.Write([]string{kind, w.holder, cell(w.entity), w.country, w.account, cell(w.label), cur, plan, month,
			strconv.Itoa(f.Invoices), d(f.InvoicedMinor), d(f.InvoicedNetMinor), d(f.InvoicedTaxMinor), strconv.Itoa(f.PaidInvoices),
			d(f.CollectedMinor), d(f.VATWithheldMinor), d(f.TaxCollectedMinor), strconv.Itoa(f.Refunds), d(f.RefundedMinor),
			d(f.RefundedTaxMinor), d(f.OutstandingMinor), d(f.NetRevenueMinor), fx.Rate, fx.AsOf, cell(fx.Source), cell(note)})
	}
	of := func(x contracts.RevenueRow) who {
		return who{x.Holder, x.HolderEntity, x.HolderCountry, x.Account, x.AccountLabel}
	}
	for _, x := range rep.Rows {
		if err := row("detail", of(x), x.Currency, x.Plan, x.Month, x.RevenueFigures, contracts.FXRateUsed{}, ""); err != nil {
			return nil, err
		}
	}
	for _, level := range []struct {
		kind string
		rows []contracts.RevenueRow
	}{{"account_total", rep.ByAccount}, {"holder_total", rep.ByHolder}, {"currency_total", rep.ByCurrency}} {
		for _, x := range level.rows {
			if err := row(level.kind, of(x), x.Currency, "", "", x.RevenueFigures, contracts.FXRateUsed{}, ""); err != nil {
				return nil, err
			}
		}
	}
	for _, fx := range rep.Total.Rates {
		if err := row("fx_rate", who{}, fx.From, "", "", contracts.RevenueFigures{}, fx, "1 "+fx.From+" = "+fx.Rate+" "+fx.To); err != nil {
			return nil, err
		}
	}
	missing := func(complete bool, cur []string) string {
		if complete {
			return ""
		}
		return "Not included (no FX rate): " + strings.Join(cur, ", ") + "."
	}
	for _, x := range rep.Total.ByAccount {
		if err := row("reporting_account", who{x.Holder, x.HolderEntity, "", x.Account, x.AccountLabel}, rep.Total.Currency, "", "",
			x.RevenueFigures, contracts.FXRateUsed{}, missing(x.Complete, x.Missing)); err != nil {
			return nil, err
		}
	}
	for _, x := range rep.Total.ByHolder {
		if err := row("reporting_holder", who{x.Holder, x.HolderEntity, "", "", ""}, rep.Total.Currency, "", "",
			x.RevenueFigures, contracts.FXRateUsed{}, missing(x.Complete, x.Missing)); err != nil {
			return nil, err
		}
	}
	note := strings.TrimSpace(rep.Total.Label + " " + missing(rep.Total.Complete, rep.Total.Missing))
	if err := row("reporting_total", who{}, rep.Total.Currency, "", "", rep.Total.RevenueFigures, contracts.FXRateUsed{}, note); err != nil {
		return nil, err
	}
	rec := fmt.Sprintf("Balanced: %d checks (detail → account → holder → currency; converted account → holder → total).", rep.Reconciliation.Checked)
	if !rep.Reconciliation.Balanced {
		rec = "NOT BALANCED — report this defect: " + strings.Join(rep.Reconciliation.Mismatches, "; ")
	}
	if err := row("reconciliation", who{}, "", "", "", contracts.RevenueFigures{}, contracts.FXRateUsed{}, rec); err != nil {
		return nil, err
	}
	cw.Flush()
	return buf.Bytes(), cw.Error()
}

var taxSummaryHeader = []string{"holder", "holder_entity", "country", "regime", "tax_name", "code", "rate_bps", "currency", "period",
	"invoices", "taxable", "tax", "tax_paid", "vat_withheld", "certificates_pending", "credit_notes", "credit_note_tax", "voids",
	"voided_taxable", "voided_tax", "net_tax", "verified_by_adviser"}

func taxSummaryCSV(sum contracts.TaxSummary) ([]byte, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(taxSummaryHeader); err != nil {
		return nil, err
	}
	for _, x := range sum.Rows {
		d := func(v int64) string { return decimal(v, x.Currency) }
		if err := cw.Write([]string{x.Holder, cell(x.HolderEntity), x.Country, x.Regime, x.TaxName, x.Code, strconv.Itoa(x.RateBps), x.Currency,
			x.Period, strconv.Itoa(x.Invoices), d(x.TaxableMinor), d(x.TaxMinor), d(x.TaxPaidMinor), d(x.VATWithheldMinor),
			strconv.Itoa(x.CertificatesPending), strconv.Itoa(x.CreditNotes), d(x.CreditNoteTaxMinor), strconv.Itoa(x.Voids),
			d(x.VoidedTaxableMinor), d(x.VoidedTaxMinor), d(x.NetTaxMinor), strconv.FormatBool(x.VerifiedByAdviser)}); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	return buf.Bytes(), cw.Error()
}
