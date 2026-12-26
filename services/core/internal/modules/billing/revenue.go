package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Revenue reporting (Owletly's own subscription revenue, founders' requests of 2026-12-02; kb/legal C-REV-1/2, R1) on
// two levels that always reconcile:
//
//   - per SETTLEMENT ACCOUNT, the provider account the money landed in: bKash, Nagad, Stripe (an invoice's account is
//     the provider that collected it; an unpaid invoice is shown under the account it was last offered on, else its
//     rail's default — a Bangladesh invoice may move to the other wallet account when paid);
//   - per HOLDER entity, the legal entity holding the accounts: since D-1675 (ADR-0028) the ONE holder, Lumetrix,
//     Owletly's sole owner and issuer on every rail — the sum of every account, so one row per currency;
//
// each per currency, plan and month, net of VAT / GST (output tax is the holder's liability, not revenue; VAT
// withheld at source by a Bangladeshi customer is paid VAT, never a receivable), with a total converted into one
// reporting currency at the dated FX table — labelled a management view, because currencies are mixed at
// operator-approved rates. Conversions are made per account × currency and summed upwards, so converted accounts add
// up to the holder and the holder to the total exactly. Month rows are counted in each RAIL's filing time zone (the
// Bangladesh rail's Asia/Dhaka, the international rail's). The aggregation is a pure function over facts loaded in one
// platform read transaction; Reconciliation re-checks every level.

// maxReportDays bounds a report's period (one query loads the whole period).
const maxReportDays = 400

// managementLabel is printed on every converted total (counsel item Q13 decides the final wording).
const managementLabel = "Management view (not statutory): Lumetrix's settlement accounts (bKash, Nagad, Stripe) in several currencies, converted at the operator-approved FX rates listed."

// revInvoice is one invoice as the report sees it.
type revInvoice struct {
	Rail, Account, Currency, Plan, Status string
	Issued                                time.Time
	Paid, Voided                          *time.Time
	Amount, Net, Tax, VDS                 int64
	VDSStatus                             string
	TaxStatus, Regime, Country            string
	Code                                  string
	RateBps                               int
	Verified                              bool
}

// revCredit is one credit note (refund), paid out of the account that collected its invoice.
type revCredit struct {
	Rail, Account, Currency, Plan string
	At                            time.Time
	Amount, Net, Tax              int64
	Regime, Country               string
	Code                          string
	RateBps                       int
	Verified                      bool
}

// revSub is one subscription counted in MRR (a holder-level figure: the account is chosen at each payment).
type revSub struct {
	Rail, Currency, Interval string
	Amount                   int64
	// RateBps / Inclusive of the subscription's latest invoice (nil when it has none: no tax assumed).
	RateBps   *int
	Inclusive bool
}

// revFacts is everything a report needs.
type revFacts struct {
	Invoices []revInvoice
	Credits  []revCredit
	Subs     []revSub
	FX       fxTable
}

// holderInfo describes a rail's holder (the one holder, Lumetrix: ADR-0028) and the rail's filing time zone, from
// billing's settings (issuer.legal_name; issuer_bd / issuer_intl timezone).
type holderInfo struct {
	ID, Entity, Country string
	Loc                 *time.Location // the RAIL's zone: month rows and calendar-date periods of its invoices
}

// holderMap maps a rail to its holder and zone.
type holderMap map[string]holderInfo

// holders maps each rail to the holder (the same entity for every rail) and its own filing time zone.
func holders(cfg Settings) holderMap {
	out := holderMap{}
	for _, rail := range rails {
		out[rail] = holderInfo{ID: holderOf(rail), Entity: cfg.holderEntity(), Country: holderCountry, Loc: cfg.issuer(rail).location()}
	}
	return out
}

func (h holderMap) get(rail string) holderInfo {
	if x, ok := h[rail]; ok {
		return x
	}
	return holderInfo{ID: holderOf(rail), Entity: rail, Loc: time.UTC}
}

// Report periods (BUG-0548). Month rows are counted in each rail's filing time zone, so a period given as calendar dates
// (RevenueQuery.FromDate / ToDate, normalised to those dates at 00:00 UTC in From / To) is those days in each rail's
// zone too: every invoiced, collected, refunded or voided figure then falls in a month inside the period, and a month
// report (and a closed month) covers each rail's own month. An outstanding balance stays under its invoice's month of
// issue, which can be earlier than the period (BUG-0992). A period given as instants is the same for every rail.

// reportSpan is a report period's bounds for one rail, [from, to).
type reportSpan struct{ from, to time.Time }

func (p reportSpan) has(t time.Time) bool { return within(t, p.from, p.to) }

// periodSpan is the period [from, to) in loc: with local dates, the dates (00:00 UTC) at 00:00 in loc.
func periodSpan(from, to time.Time, local bool, loc *time.Location) reportSpan {
	if !local {
		return reportSpan{from, to}
	}
	at := func(d time.Time) time.Time {
		y, m, day := d.Date()
		return time.Date(y, m, day, 0, 0, 0, 0, loc)
	}
	return reportSpan{at(from), at(to)}
}

// span is a rail's bounds of the period.
func (h holderMap) span(rail string, from, to time.Time, local bool) reportSpan {
	return periodSpan(from, to, local, h.get(rail).Loc)
}

// byRail maps each rail to its bounds of the period.
func (h holderMap) byRail(from, to time.Time, local bool) map[string]reportSpan {
	out := map[string]reportSpan{}
	for rail, x := range h {
		out[rail] = periodSpan(from, to, local, x.Loc)
	}
	return out
}

// envelope covers every rail's bounds (and the UTC ones): the facts a report loads.
func (h holderMap) envelope(from, to time.Time, local bool) reportSpan {
	e := periodSpan(from, to, local, time.UTC)
	for _, x := range h {
		p := periodSpan(from, to, local, x.Loc)
		if p.from.Before(e.from) {
			e.from = p.from
		}
		if p.to.After(e.to) {
			e.to = p.to
		}
	}
	return e
}

// periodDates validates a calendar-date period and stores it in from / to as 00:00 UTC (dates normalised); nil
// errors and no change when neither date is given.
func periodDates(fromDate, toDate *string, from, to *time.Time) []apperr.FieldError {
	if strings.TrimSpace(*fromDate) == "" && strings.TrimSpace(*toDate) == "" {
		*fromDate, *toDate = "", ""
		return nil
	}
	var fes []apperr.FieldError
	f, err := time.Parse(time.DateOnly, strings.TrimSpace(*fromDate))
	if err != nil {
		fes = append(fes, apperr.Field("from_date", "invalid", "a date YYYY-MM-DD"))
	}
	t, err := time.Parse(time.DateOnly, strings.TrimSpace(*toDate))
	if err != nil {
		fes = append(fes, apperr.Field("to_date", "invalid", "a date YYYY-MM-DD (exclusive)"))
	}
	if len(fes) == 0 {
		*from, *to = f, t
		*fromDate, *toDate = f.Format(time.DateOnly), t.Format(time.DateOnly)
	}
	return fes
}

// Fixed display order of holders and accounts (never by size).
var (
	holderOrder  = contracts.Holders
	accountOrder = []string{contracts.AccountBkash, contracts.AccountNagad, contracts.AccountStripe}
)

func rank(order []string, v string) int {
	if i := slices.Index(order, v); i >= 0 {
		return i
	}
	return len(order)
}

// cmpHolderAccount orders by holder, then account, then the rest of the key.
func cmpHolderAccount(h1, a1, rest1, h2, a2, rest2 string) int {
	if c := rank(holderOrder, h1) - rank(holderOrder, h2); c != 0 {
		return c
	}
	if c := strings.Compare(h1, h2); c != 0 {
		return c
	}
	if c := rank(accountOrder, a1) - rank(accountOrder, a2); c != 0 {
		return c
	}
	if c := strings.Compare(a1, a2); c != 0 {
		return c
	}
	return strings.Compare(rest1, rest2)
}

// normaliseRevenueQuery validates a query and fills the reporting currency. A holder filter given as an account
// id (bkash | nagad | stripe: the pre-2026-12-02 vocabulary, when rows' holder was the account) is read as the
// account filter.
func normaliseRevenueQuery(q contracts.RevenueQuery, cfg Settings) (contracts.RevenueQuery, error) {
	if fes := periodDates(&q.FromDate, &q.ToDate, &q.From, &q.To); len(fes) > 0 {
		return q, apperr.Invalid("invalid revenue query", fes...)
	}
	var fes []apperr.FieldError
	if q.From.IsZero() || q.To.IsZero() || !q.To.After(q.From) {
		fes = append(fes, apperr.Field("to", "invalid", "from and to are required and to must be after from"))
	} else if q.To.Sub(q.From) > maxReportDays*24*time.Hour {
		fes = append(fes, apperr.Field("to", "invalid", fmt.Sprintf("a report covers at most %d days", maxReportDays)))
	}
	q.ReportingCurrency = strings.ToUpper(strings.TrimSpace(orStr(q.ReportingCurrency, cfg.Reporting.Currency)))
	if q.ReportingCurrency == "" {
		q.ReportingCurrency = "USD"
	}
	if !currencyRe.MatchString(q.ReportingCurrency) {
		fes = append(fes, apperr.Field("reporting_currency", "invalid", "ISO 4217 code"))
	}
	q.Currency = strings.ToUpper(strings.TrimSpace(q.Currency))
	if q.Currency != "" && !currencyRe.MatchString(q.Currency) {
		fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code"))
	}
	q.Holder, q.Account = strings.ToLower(strings.TrimSpace(q.Holder)), strings.ToLower(strings.TrimSpace(q.Account))
	if q.Account == "" && contracts.HolderOfAccount(q.Holder) != "" {
		q.Holder, q.Account = "", q.Holder // legacy: ?holder=bkash meant the bKash account
	}
	if q.Holder != "" && !slices.Contains(holderOrder, q.Holder) {
		fes = append(fes, apperr.Field("holder", "invalid", strings.Join(holderOrder, " | ")))
	}
	if q.Account != "" && contracts.HolderOfAccount(q.Account) == "" {
		fes = append(fes, apperr.Field("account", "invalid", strings.Join(accountOrder, " | ")))
	} else if q.Account != "" && q.Holder != "" && contracts.HolderOfAccount(q.Account) != q.Holder {
		fes = append(fes, apperr.Field("account", "invalid", "account "+q.Account+" is not held by "+q.Holder))
	}
	if len(fes) > 0 {
		return q, apperr.Invalid("invalid revenue query", fes...)
	}
	q.From, q.To = q.From.UTC(), q.To.UTC()
	return q, nil
}

func within(t time.Time, from, to time.Time) bool { return !t.Before(from) && t.Before(to) }

func monthOf(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01") }

// addFigures accumulates b into a.
func addFigures(a *contracts.RevenueFigures, b contracts.RevenueFigures) {
	a.InvoicedMinor += b.InvoicedMinor
	a.InvoicedNetMinor += b.InvoicedNetMinor
	a.InvoicedTaxMinor += b.InvoicedTaxMinor
	a.CollectedMinor += b.CollectedMinor
	a.VATWithheldMinor += b.VATWithheldMinor
	a.TaxCollectedMinor += b.TaxCollectedMinor
	a.RefundedMinor += b.RefundedMinor
	a.RefundedTaxMinor += b.RefundedTaxMinor
	a.OutstandingMinor += b.OutstandingMinor
	a.NetRevenueMinor += b.NetRevenueMinor
	a.VoidedMinor += b.VoidedMinor
	a.VoidedNetMinor += b.VoidedNetMinor
	a.VoidedTaxMinor += b.VoidedTaxMinor
	a.Invoices += b.Invoices
	a.PaidInvoices += b.PaidInvoices
	a.Refunds += b.Refunds
	a.Voids += b.Voids
}

// mapFigures applies cv to every money figure (counts are kept).
func mapFigures(f contracts.RevenueFigures, cv func(int64) int64) contracts.RevenueFigures {
	return contracts.RevenueFigures{
		InvoicedMinor: cv(f.InvoicedMinor), InvoicedNetMinor: cv(f.InvoicedNetMinor), InvoicedTaxMinor: cv(f.InvoicedTaxMinor),
		CollectedMinor: cv(f.CollectedMinor), VATWithheldMinor: cv(f.VATWithheldMinor), TaxCollectedMinor: cv(f.TaxCollectedMinor),
		RefundedMinor: cv(f.RefundedMinor), RefundedTaxMinor: cv(f.RefundedTaxMinor), OutstandingMinor: cv(f.OutstandingMinor),
		NetRevenueMinor: cv(f.NetRevenueMinor), VoidedMinor: cv(f.VoidedMinor), VoidedNetMinor: cv(f.VoidedNetMinor),
		VoidedTaxMinor: cv(f.VoidedTaxMinor), Invoices: f.Invoices, PaidInvoices: f.PaidInvoices, Refunds: f.Refunds, Voids: f.Voids}
}

// outstandingAt is what an invoice still owed at instant t (0 when paid or voided before t, or not issued yet).
func (i revInvoice) outstandingAt(t time.Time) int64 {
	if !i.Issued.Before(t) || i.Status == InvoiceDraft {
		return 0
	}
	if i.Paid != nil && i.Paid.Before(t) {
		return 0
	}
	if i.Voided != nil && i.Voided.Before(t) {
		return 0
	}
	if i.Status == InvoiceVoid && i.Voided == nil {
		return 0
	}
	return i.Amount - i.VDS
}

// buildRevenue aggregates facts into a report (pure).
func buildRevenue(q contracts.RevenueQuery, cfg Settings, f revFacts, now time.Time) contracts.RevenueReport {
	hs := holders(cfg)
	local := q.FromDate != ""
	period := func(rail string) reportSpan { return hs.span(rail, q.From, q.To, local) }
	type rowKey struct{ account, cur, plan, month string }
	type groupKey struct{ id, cur string }
	type taxKey struct{ holder, country, regime, cur string }
	rows := map[rowKey]*contracts.RevenueRow{}
	taxes := map[taxKey]*contracts.RevenueTaxRow{}
	keep := func(rail, account, cur string) bool {
		return (q.Holder == "" || q.Holder == holderOf(rail)) && (q.Account == "" || q.Account == account) &&
			(q.Currency == "" || q.Currency == cur)
	}
	// holder-level facts (MRR) under an account filter cover the account's RAIL: a Bangladeshi payer chooses bKash or Nagad at
	// every payment, so the wallets' future revenue is the Bangladesh rail's (one holder since ADR-0028: the holder alone
	// would cover every rail)
	keepHolder := func(rail, cur string) bool {
		return (q.Holder == "" || q.Holder == holderOf(rail)) && (q.Account == "" || railOf(q.Account) == rail) &&
			(q.Currency == "" || q.Currency == cur)
	}
	row := func(rail, account, cur, plan string, at time.Time) *contracts.RevenueRow {
		h := hs.get(rail)
		k := rowKey{account, cur, plan, monthOf(at, h.Loc)}
		r, ok := rows[k]
		if !ok {
			r = &contracts.RevenueRow{Holder: h.ID, HolderEntity: h.Entity, HolderCountry: h.Country, Account: account,
				AccountLabel: accountLabel(account), Currency: cur, Plan: plan, Month: k.month}
			rows[k] = r
		}
		return r
	}
	tax := func(rail, country, regime, cur string) *contracts.RevenueTaxRow {
		if regime == "" {
			regime = "LEGACY"
		}
		k := taxKey{holderOf(rail), country, regime, cur}
		r, ok := taxes[k]
		if !ok {
			r = &contracts.RevenueTaxRow{Holder: k.holder, Country: country, Regime: regime, Currency: cur}
			taxes[k] = r
		}
		return r
	}
	for _, inv := range f.Invoices {
		if !keep(inv.Rail, inv.Account, inv.Currency) {
			continue
		}
		// voids reverse in the month voided (P2-08): an invoice voided in a later month than its issue counts in its
		// issue month and is reversed in its void month (a closed month never changes); voided in its own month, it
		// never counts. A period that ends or starts inside a month is reported as at its own end (BUG-0548): an invoice
		// not voided yet when the period ends counts in it (and is outstanding at that end), and its void is reversed in
		// the period it falls in, so a past period never changes either
		loc, p := hs.get(inv.Rail).Loc, period(inv.Rail)
		voided := inv.Status == InvoiceVoid && inv.Voided != nil
		sameMonth := voided && monthOf(*inv.Voided, loc) == monthOf(inv.Issued, loc)
		// voidedLater: still counted where it was issued; reversed: voided in the period, counted by an earlier one
		voidedLater := voided && (!sameMonth || !inv.Voided.Before(p.to))
		reversed := voided && p.has(*inv.Voided) && (!sameMonth || inv.Issued.Before(p.from))
		if p.has(inv.Issued) && inv.Status != InvoiceDraft && (inv.Status != InvoiceVoid || voidedLater) {
			r := row(inv.Rail, inv.Account, inv.Currency, inv.Plan, inv.Issued)
			r.InvoicedMinor += inv.Amount
			r.InvoicedNetMinor += inv.Net
			r.InvoicedTaxMinor += inv.Tax
			r.Invoices++
		}
		if reversed {
			r := row(inv.Rail, inv.Account, inv.Currency, inv.Plan, *inv.Voided)
			r.VoidedMinor += inv.Amount
			r.VoidedNetMinor += inv.Net
			r.VoidedTaxMinor += inv.Tax
			r.Voids++
		}
		if inv.Paid != nil && p.has(*inv.Paid) {
			r := row(inv.Rail, inv.Account, inv.Currency, inv.Plan, *inv.Paid)
			r.CollectedMinor += inv.Amount - inv.VDS
			r.VATWithheldMinor += inv.VDS
			r.TaxCollectedMinor += inv.Tax
			r.NetRevenueMinor += inv.Net
			r.PaidInvoices++
			t := tax(inv.Rail, inv.Country, inv.Regime, inv.Currency)
			t.TaxCollectedMinor += inv.Tax
			t.VATWithheldMinor += inv.VDS
		}
		if o := inv.outstandingAt(p.to); o > 0 {
			// outstanding is a balance at the period end: bucketed under the month of issue
			row(inv.Rail, inv.Account, inv.Currency, inv.Plan, inv.Issued).OutstandingMinor += o
		}
	}
	for _, cn := range f.Credits {
		if !keep(cn.Rail, cn.Account, cn.Currency) || !period(cn.Rail).has(cn.At) {
			continue
		}
		r := row(cn.Rail, cn.Account, cn.Currency, cn.Plan, cn.At)
		r.RefundedMinor += cn.Amount
		r.RefundedTaxMinor += cn.Tax
		r.NetRevenueMinor -= cn.Net
		r.Refunds++
		tax(cn.Rail, cn.Country, cn.Regime, cn.Currency).RefundedTaxMinor += cn.Tax
	}

	rep := contracts.RevenueReport{From: q.From, To: q.To, FromDate: q.FromDate, ToDate: q.ToDate, ReportingCurrency: q.ReportingCurrency,
		GeneratedAt: now.UTC(), ByAccount: []contracts.RevenueRow{}, ByHolder: []contracts.RevenueRow{}, ByCurrency: []contracts.RevenueRow{},
		Rows: []contracts.RevenueRow{}, TaxByRegime: []contracts.RevenueTaxRow{}, MRR: []contracts.MRRRow{}}
	byAccount, byHolder, byCurrency := map[groupKey]*contracts.RevenueRow{}, map[groupKey]*contracts.RevenueRow{}, map[string]*contracts.RevenueRow{}
	for _, r := range rows {
		rep.Rows = append(rep.Rows, *r)
		a, ok := byAccount[groupKey{r.Account, r.Currency}]
		if !ok {
			a = &contracts.RevenueRow{Holder: r.Holder, HolderEntity: r.HolderEntity, HolderCountry: r.HolderCountry, Account: r.Account,
				AccountLabel: r.AccountLabel, Currency: r.Currency}
			byAccount[groupKey{r.Account, r.Currency}] = a
		}
		addFigures(&a.RevenueFigures, r.RevenueFigures)
	}
	// holders are the sum of their accounts, currencies the sum of their holders (one direction only: reconcile)
	for _, a := range byAccount {
		h, ok := byHolder[groupKey{a.Holder, a.Currency}]
		if !ok {
			h = &contracts.RevenueRow{Holder: a.Holder, HolderEntity: a.HolderEntity, HolderCountry: a.HolderCountry, Currency: a.Currency}
			byHolder[groupKey{a.Holder, a.Currency}] = h
		}
		addFigures(&h.RevenueFigures, a.RevenueFigures)
	}
	for _, h := range byHolder {
		c, ok := byCurrency[h.Currency]
		if !ok {
			c = &contracts.RevenueRow{Currency: h.Currency}
			byCurrency[h.Currency] = c
		}
		addFigures(&c.RevenueFigures, h.RevenueFigures)
	}
	slices.SortFunc(rep.Rows, func(a, b contracts.RevenueRow) int {
		return cmpHolderAccount(a.Holder, a.Account, a.Currency+"|"+a.Month+"|"+a.Plan, b.Holder, b.Account, b.Currency+"|"+b.Month+"|"+b.Plan)
	})
	for _, a := range byAccount {
		rep.ByAccount = append(rep.ByAccount, *a)
	}
	slices.SortFunc(rep.ByAccount, func(a, b contracts.RevenueRow) int {
		return cmpHolderAccount(a.Holder, a.Account, a.Currency, b.Holder, b.Account, b.Currency)
	})
	for _, h := range byHolder {
		rep.ByHolder = append(rep.ByHolder, *h)
	}
	slices.SortFunc(rep.ByHolder, func(a, b contracts.RevenueRow) int {
		return cmpHolderAccount(a.Holder, "", a.Currency, b.Holder, "", b.Currency)
	})
	for _, c := range byCurrency {
		rep.ByCurrency = append(rep.ByCurrency, *c)
	}
	slices.SortFunc(rep.ByCurrency, func(a, b contracts.RevenueRow) int { return strings.Compare(a.Currency, b.Currency) })
	for _, t := range taxes {
		rep.TaxByRegime = append(rep.TaxByRegime, *t)
	}
	slices.SortFunc(rep.TaxByRegime, func(a, b contracts.RevenueTaxRow) int {
		return cmpHolderAccount(a.Holder, "", a.Country+"|"+a.Regime+"|"+a.Currency, b.Holder, "", b.Country+"|"+b.Regime+"|"+b.Currency)
	})

	// MRR / ARR per holder and currency (current subscriptions; not period-bound)
	mrr := map[groupKey]*contracts.MRRRow{}
	for _, s := range f.Subs {
		if !keepHolder(s.Rail, s.Currency) {
			continue
		}
		h := hs.get(s.Rail)
		k := groupKey{h.ID, s.Currency}
		m, ok := mrr[k]
		if !ok {
			m = &contracts.MRRRow{Holder: h.ID, HolderEntity: h.Entity, Currency: s.Currency}
			mrr[k] = m
		}
		gross := monthlyMinor(s.Amount, s.Interval)
		net := gross
		if s.RateBps != nil && s.Inclusive && *s.RateBps > 0 {
			net = gross - inclusiveTax(gross, *s.RateBps)
		}
		m.Subscriptions++
		m.MRRMinor += gross
		m.MRRNetMinor += net
	}
	for _, m := range mrr {
		m.ARRMinor, m.ARRNetMinor = m.MRRMinor*12, m.MRRNetMinor*12
		rep.MRR = append(rep.MRR, *m)
	}
	slices.SortFunc(rep.MRR, func(a, b contracts.MRRRow) int {
		return cmpHolderAccount(a.Holder, "", a.Currency, b.Holder, "", b.Currency)
	})

	rep.Total = convertTotal(q.ReportingCurrency, rep.ByAccount, rep.MRR, f.FX)
	rep.Reconciliation = reconcile(rep)
	rep.Notes = []string{
		"Two levels that reconcile: settlement accounts (bKash, Nagad, Stripe) add up to their holder entity (Lumetrix, Owletly's sole owner and issuer: ADR-0028), the holder to the currency totals, and the converted accounts to the converted holder and the reporting total.",
		"An invoice's account is the provider that collected it; an unpaid Bangladesh invoice is shown under the wallet account it was last offered on (else bKash) and may move to the other wallet account when paid.",
		"Revenue is net of VAT / GST: output tax is Lumetrix's liability whichever account collected the money (kb/legal/tax-per-market.md C-REV-1); the regime follows the rail (BD VAT on the Bangladesh rail, AU GST on the international rail).",
		"VAT withheld at source by Bangladeshi customers (VDS) is paid VAT settled by a Mushak-6.6 certificate, not a receivable.",
		"Invoiced figures follow the issue date, collected the payment date, refunds the credit-note date (a refund leaves the account that collected the invoice); outstanding is measured at the end of the period and shown under the month of issue.",
		"MRR is a holder-level figure: Bangladeshi payers choose bKash or Nagad at every payment.",
		"Months are in each rail's filing time zone (the issuer_bd / issuer_intl setting); tax figures are never netted across regimes.",
		"Not tax or legal advice; rates and treatments are unverified by an adviser until marked otherwise.",
	}
	if local {
		rep.Notes = append(rep.Notes, "The period is calendar days in each rail's filing time zone (Bangladesh rail: Asia/Dhaka; international rail: Australia), the zone its months are counted in: each rail's figures start and end at its own midnight.")
	} else {
		rep.Notes = append(rep.Notes, "The period is the same instants for every rail: a month row near its edges may be a neighbouring month in the rail's time zone (ask for calendar dates to follow each rail's days).")
	}
	return rep
}

// convertTotal converts the account × currency figures into the reporting currency and sums them upwards: per
// account, per holder (its accounts plus its MRR), and the total. A currency with no rate is left out and listed
// as missing (Complete false) on the total and on every row it touches.
func convertTotal(rep string, byAccount []contracts.RevenueRow, mrr []contracts.MRRRow, fx fxTable) contracts.ReportingTotal {
	tot := contracts.ReportingTotal{Currency: rep, Label: managementLabel, Complete: true, Missing: []string{}, Rates: []contracts.FXRateUsed{},
		ByHolder: []contracts.ConvertedRow{}, ByAccount: []contracts.ConvertedRow{}}
	used := map[string]bool{}
	converter := func(cur string) (func(int64) int64, bool) {
		if cur == rep {
			return func(v int64) int64 { return v }, true
		}
		r, u, ok := fx.lookup(cur, rep)
		if !ok {
			if !slices.Contains(tot.Missing, cur) {
				tot.Missing = append(tot.Missing, cur)
			}
			tot.Complete = false
			return nil, false
		}
		if !used[cur] {
			used[cur] = true
			tot.Rates = append(tot.Rates, u)
		}
		return func(v int64) int64 { return r.convert(v, cur, rep) }, true
	}
	accounts, holdersTot := map[string]*contracts.ConvertedRow{}, map[string]*contracts.ConvertedRow{}
	holderRow := func(id, entity string) *contracts.ConvertedRow {
		h, ok := holdersTot[id]
		if !ok {
			h = &contracts.ConvertedRow{Holder: id, HolderEntity: entity, Complete: true, Missing: []string{}}
			holdersTot[id] = h
		}
		return h
	}
	miss := func(c *contracts.ConvertedRow, cur string) {
		c.Complete = false
		if !slices.Contains(c.Missing, cur) {
			c.Missing = append(c.Missing, cur)
		}
	}
	for _, a := range byAccount {
		ac, ok := accounts[a.Account]
		if !ok {
			ac = &contracts.ConvertedRow{Holder: a.Holder, HolderEntity: a.HolderEntity, Account: a.Account, AccountLabel: a.AccountLabel,
				Complete: true, Missing: []string{}}
			accounts[a.Account] = ac
		}
		h := holderRow(a.Holder, a.HolderEntity)
		cv, ok := converter(a.Currency)
		if !ok {
			miss(ac, a.Currency)
			miss(h, a.Currency)
			continue
		}
		c := mapFigures(a.RevenueFigures, cv)
		addFigures(&ac.RevenueFigures, c)
		addFigures(&h.RevenueFigures, c)
		addFigures(&tot.RevenueFigures, c)
	}
	for _, m := range mrr {
		h := holderRow(m.Holder, m.HolderEntity)
		cv, ok := converter(m.Currency)
		if !ok {
			miss(h, m.Currency)
			continue
		}
		h.MRRMinor += cv(m.MRRMinor)
		h.MRRNetMinor += cv(m.MRRNetMinor)
		tot.MRRMinor += cv(m.MRRMinor)
		tot.MRRNetMinor += cv(m.MRRNetMinor)
	}
	tot.ARRMinor, tot.ARRNetMinor = tot.MRRMinor*12, tot.MRRNetMinor*12
	for _, a := range accounts {
		slices.Sort(a.Missing)
		tot.ByAccount = append(tot.ByAccount, *a)
	}
	for _, h := range holdersTot {
		h.ARRMinor, h.ARRNetMinor = h.MRRMinor*12, h.MRRNetMinor*12
		slices.Sort(h.Missing)
		tot.ByHolder = append(tot.ByHolder, *h)
	}
	slices.SortFunc(tot.ByAccount, func(a, b contracts.ConvertedRow) int {
		return cmpHolderAccount(a.Holder, a.Account, "", b.Holder, b.Account, "")
	})
	slices.SortFunc(tot.ByHolder, func(a, b contracts.ConvertedRow) int { return cmpHolderAccount(a.Holder, "", "", b.Holder, "", "") })
	slices.Sort(tot.Missing)
	slices.SortFunc(tot.Rates, func(a, b contracts.FXRateUsed) int { return strings.Compare(a.From, b.From) })
	return tot
}

// reconcile re-checks every level of a built report, figure by figure.
func reconcile(rep contracts.RevenueReport) contracts.RevenueReconciliation {
	out := contracts.RevenueReconciliation{Balanced: true, Mismatches: []string{}}
	check := func(what string, got, want contracts.RevenueFigures) {
		out.Checked++
		if got != want {
			out.Balanced = false
			out.Mismatches = append(out.Mismatches, fmt.Sprintf("%s: parts %+v ≠ whole %+v", what, got, want))
		}
	}
	type key struct{ id, cur string }
	rowsOf, accountsOf, holdersOf := map[key]contracts.RevenueFigures{}, map[key]contracts.RevenueFigures{}, map[string]contracts.RevenueFigures{}
	for _, r := range rep.Rows {
		f := rowsOf[key{r.Account, r.Currency}]
		addFigures(&f, r.RevenueFigures)
		rowsOf[key{r.Account, r.Currency}] = f
	}
	for _, a := range rep.ByAccount {
		check("rows → account "+a.Account+"/"+a.Currency, rowsOf[key{a.Account, a.Currency}], a.RevenueFigures)
		delete(rowsOf, key{a.Account, a.Currency})
		f := accountsOf[key{a.Holder, a.Currency}]
		addFigures(&f, a.RevenueFigures)
		accountsOf[key{a.Holder, a.Currency}] = f
	}
	for k, f := range rowsOf {
		check("rows → account "+k.id+"/"+k.cur+" (no account row)", f, contracts.RevenueFigures{})
	}
	for _, h := range rep.ByHolder {
		check("accounts → holder "+h.Holder+"/"+h.Currency, accountsOf[key{h.Holder, h.Currency}], h.RevenueFigures)
		f := holdersOf[h.Currency]
		addFigures(&f, h.RevenueFigures)
		holdersOf[h.Currency] = f
	}
	for _, c := range rep.ByCurrency {
		check("holders → currency "+c.Currency, holdersOf[c.Currency], c.RevenueFigures)
	}
	convAccounts, convHolders := map[string]contracts.RevenueFigures{}, contracts.RevenueFigures{}
	for _, a := range rep.Total.ByAccount {
		f := convAccounts[a.Holder]
		addFigures(&f, a.RevenueFigures)
		convAccounts[a.Holder] = f
	}
	var mrr, mrrNet int64
	for _, h := range rep.Total.ByHolder {
		check("converted accounts → holder "+h.Holder, convAccounts[h.Holder], h.RevenueFigures)
		addFigures(&convHolders, h.RevenueFigures)
		mrr, mrrNet = mrr+h.MRRMinor, mrrNet+h.MRRNetMinor
	}
	check("converted holders → total", convHolders, rep.Total.RevenueFigures)
	out.Checked++
	if mrr != rep.Total.MRRMinor || mrrNet != rep.Total.MRRNetMinor {
		out.Balanced = false
		out.Mismatches = append(out.Mismatches, fmt.Sprintf("converted holders → total MRR: %d/%d ≠ %d/%d", mrr, mrrNet, rep.Total.MRRMinor, rep.Total.MRRNetMinor))
	}
	return out
}

// --- loading ---------------------------------------------------------------------------------------------------

// revenueFacts loads the invoices, credit notes, MRR subscriptions and FX rates a report over [from, to) needs,
// across every tenant (platform read transaction; ops-facing, platform administrators only). [from, to) covers every
// holder's bounds of the period (holderMap.envelope); the FX rates are those on or before the period's last day,
// the day before end (the query's To).
func (s *service) revenueFacts(ctx context.Context, from, to, end time.Time) (revFacts, error) {
	var f revFacts
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		// invoices issued before the end that matter to the period: issued in it, paid in it, or still open at its end
		rows, err := tx.Query(ctx, `SELECT rail, provider, currency, plan_code, status, issued_at, paid_at, voided_at, amount_minor,
			coalesce(net_minor, amount_minor), tax_minor, vds_withheld_minor, vds_status, tax_status, coalesce(tax_regime, ''),
			coalesce(tax_country, ''), coalesce(tax_code, ''), coalesce(tax_rate_bps, 0), coalesce((tax->>'verified_by_adviser')::boolean, false)
			FROM billing.invoices WHERE issued_at < $2
			AND (issued_at >= $1 OR paid_at >= $1 OR (paid_at IS NULL AND (voided_at IS NULL OR voided_at >= $1)))`, from, to)
		if err != nil {
			return err
		}
		for rows.Next() {
			var i revInvoice
			if err := rows.Scan(&i.Rail, &i.Account, &i.Currency, &i.Plan, &i.Status, &i.Issued, &i.Paid, &i.Voided, &i.Amount, &i.Net, &i.Tax,
				&i.VDS, &i.VDSStatus, &i.TaxStatus, &i.Regime, &i.Country, &i.Code, &i.RateBps, &i.Verified); err != nil {
				rows.Close()
				return err
			}
			i.Account = settlementAccount(i.Rail, i.Account)
			f.Invoices = append(f.Invoices, i)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT c.rail, i.provider, c.currency, i.plan_code, c.refunded_at, c.amount_minor, c.net_minor, c.tax_minor,
			coalesce(i.tax_regime, ''), coalesce(i.tax_country, ''), coalesce(i.tax_code, ''), coalesce(i.tax_rate_bps, 0),
			coalesce((i.tax->>'verified_by_adviser')::boolean, false)
			FROM billing.credit_notes c JOIN billing.invoices i ON i.id = c.invoice_id AND i.tenant_id = c.tenant_id
			WHERE c.refunded_at >= $1 AND c.refunded_at < $2`, from, to)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c revCredit
			if err := rows.Scan(&c.Rail, &c.Account, &c.Currency, &c.Plan, &c.At, &c.Amount, &c.Net, &c.Tax, &c.Regime, &c.Country, &c.Code,
				&c.RateBps, &c.Verified); err != nil {
				rows.Close()
				return err
			}
			c.Account = settlementAccount(c.Rail, c.Account)
			f.Credits = append(f.Credits, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT s.rail, s.currency, s."interval", s.amount_minor, li.rate, coalesce(li.inclusive, false)
			FROM billing.subscriptions s
			LEFT JOIN LATERAL (SELECT i.tax_rate_bps AS rate, i.tax_inclusive AS inclusive FROM billing.invoices i
				WHERE i.tenant_id = s.tenant_id AND i.subscription_id = s.id AND i.status <> 'void' AND i.tax_rate_bps IS NOT NULL
				ORDER BY i.issued_at DESC, i.id DESC LIMIT 1) li ON true
			WHERE s.status IN ('active', 'past_due', 'grace') AND s.amount_minor > 0`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r revSub
			if err := rows.Scan(&r.Rail, &r.Currency, &r.Interval, &r.Amount, &r.RateBps, &r.Inclusive); err != nil {
				rows.Close()
				return err
			}
			f.Subs = append(f.Subs, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		f.FX, err = s.loadFXTable(ctx, tx, end.Add(-time.Nanosecond).UTC().Format(time.DateOnly))
		return err
	})
	return f, err
}

// revenue is contracts.Billing.Revenue.
func (s *service) revenue(ctx context.Context, q contracts.RevenueQuery) (contracts.RevenueReport, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return contracts.RevenueReport{}, err
	}
	if q, err = normaliseRevenueQuery(q, cfg); err != nil {
		return contracts.RevenueReport{}, err
	}
	hs, local := holders(cfg), q.FromDate != ""
	env := hs.envelope(q.From, q.To, local)
	f, err := s.revenueFacts(ctx, env.from, env.to, q.To)
	if err != nil {
		return contracts.RevenueReport{}, err
	}
	rep := buildRevenue(q, cfg, f, s.now())
	if rep.Tokens, err = s.tokenRevenue(ctx, q, hs.byRail(q.From, q.To, local), env); err != nil {
		return contracts.RevenueReport{}, err
	}
	return rep, nil
}
