package billing

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// The tax summary supports filing (BD Mushak-9.1, AU BAS) for Owletly's own subscription invoices: per holder entity
// (the one issuer, Lumetrix, on every rail: ADR-0028 — tax is never split by account), regime country (the rail's: BD
// VAT on the Bangladesh rail, AU GST on the international one), regime, rate code and rate, currency and month in the
// rail's filing time zone. It
// is never netted across regimes (C-REV-2). Invoice basis (output tax on invoices issued in the month), payment
// basis (tax on invoices paid in the month, VAT withheld at source and certificates still pending), credit notes and
// voids (decreasing adjustments). Voids follow the revenue report's rule (P2-08, D-1442; BUG-0990): an invoice voided
// in a later month, or after the period ends, stays in its issue period and is reversed in the period of the void, so
// a filed month never changes; one voided in its own month counts in neither. It is support for the adviser, not a
// return.

func normaliseTaxQuery(q contracts.TaxSummaryQuery) (contracts.TaxSummaryQuery, error) {
	if fes := periodDates(&q.FromDate, &q.ToDate, &q.From, &q.To); len(fes) > 0 {
		return q, apperr.Invalid("invalid tax summary query", fes...)
	}
	var fes []apperr.FieldError
	if q.From.IsZero() || q.To.IsZero() || !q.To.After(q.From) {
		fes = append(fes, apperr.Field("to", "invalid", "from and to are required and to must be after from"))
	} else if q.To.Sub(q.From) > maxReportDays*24*time.Hour {
		fes = append(fes, apperr.Field("to", "invalid", "a summary covers at most 400 days"))
	}
	q.Holder = strings.ToLower(strings.TrimSpace(q.Holder))
	if h := contracts.HolderOfAccount(q.Holder); h != "" {
		q.Holder = h // legacy: ?holder=bkash meant the bKash account; tax is its holder's
	}
	if q.Holder != "" && !slices.Contains(holderOrder, q.Holder) {
		fes = append(fes, apperr.Field("holder", "invalid", strings.Join(holderOrder, " | ")))
	}
	q.Country = strings.ToUpper(strings.TrimSpace(q.Country))
	if q.Country != "" && len(q.Country) != 2 {
		fes = append(fes, apperr.Field("country", "invalid", "ISO 3166-1 alpha-2"))
	}
	if len(fes) > 0 {
		return q, apperr.Invalid("invalid tax summary query", fes...)
	}
	q.From, q.To = q.From.UTC(), q.To.UTC()
	return q, nil
}

// buildTaxSummary aggregates facts (pure).
func buildTaxSummary(q contracts.TaxSummaryQuery, cfg Settings, f revFacts, now time.Time) contracts.TaxSummary {
	hs := holders(cfg)
	local := q.FromDate != ""
	period := func(rail string) reportSpan { return hs.span(rail, q.From, q.To, local) } // each rail's own days (BUG-0548)
	type key struct {
		holder, country, regime, code string
		rate                          int
		cur, period                   string
	}
	rows := map[key]*contracts.TaxSummaryRow{}
	out := contracts.TaxSummary{From: q.From, To: q.To, FromDate: q.FromDate, ToDate: q.ToDate, GeneratedAt: now.UTC(),
		Rows: []contracts.TaxSummaryRow{}}
	keep := func(rail, country string) bool {
		return (q.Holder == "" || q.Holder == holderOf(rail)) && (q.Country == "" || q.Country == country)
	}
	row := func(rail, country, regime, code string, rate int, cur string, at time.Time, verified bool) *contracts.TaxSummaryRow {
		h := hs.get(rail)
		k := key{h.ID, country, regime, code, rate, cur, monthOf(at, h.Loc)}
		r, ok := rows[k]
		if !ok {
			r = &contracts.TaxSummaryRow{Holder: h.ID, HolderEntity: h.Entity, Country: country, Regime: regime,
				TaxName: taxpack.For(country).TaxName, Code: code, RateBps: rate, Currency: cur, Period: k.period, VerifiedByAdviser: verified}
			rows[k] = r
		}
		r.VerifiedByAdviser = r.VerifiedByAdviser && verified
		return r
	}
	notTaxed, voids := 0, false
	for _, inv := range f.Invoices {
		p := period(inv.Rail)
		// voids reverse in the period voided, as in buildRevenue (P2-08, D-1442; BUG-0990): an invoice voided in a later
		// month or after the period ends still counts where it was issued (a filed month never changes) and is reversed
		// where the void falls; voided in its own month inside the period, it counts in neither
		loc := hs.get(inv.Rail).Loc
		voided := inv.Status == InvoiceVoid && inv.Voided != nil
		sameMonth := voided && monthOf(*inv.Voided, loc) == monthOf(inv.Issued, loc)
		voidedLater := voided && (!sameMonth || !inv.Voided.Before(p.to))
		reversed := voided && p.has(*inv.Voided) && (!sameMonth || inv.Issued.Before(p.from))
		issued := p.has(inv.Issued) && (inv.Status != InvoiceVoid || voidedLater)
		if inv.TaxStatus == TaxLegacy {
			if issued && keep(inv.Rail, q.Country) {
				out.LegacyInvoices++
			}
			continue
		}
		if inv.TaxStatus != TaxComputed && inv.TaxStatus != TaxProvider {
			if issued {
				notTaxed++
			}
			continue
		}
		if !keep(inv.Rail, inv.Country) {
			continue
		}
		if issued && inv.Status != InvoiceDraft {
			r := row(inv.Rail, inv.Country, inv.Regime, inv.Code, inv.RateBps, inv.Currency, inv.Issued, inv.Verified)
			r.Invoices++
			r.TaxableMinor += inv.Net
			r.TaxMinor += inv.Tax
			voids = voids || voided
		}
		if reversed {
			r := row(inv.Rail, inv.Country, inv.Regime, inv.Code, inv.RateBps, inv.Currency, *inv.Voided, inv.Verified)
			r.Voids++
			r.VoidedTaxableMinor += inv.Net
			r.VoidedTaxMinor += inv.Tax
			voids = true
		}
		if inv.Paid != nil && p.has(*inv.Paid) {
			r := row(inv.Rail, inv.Country, inv.Regime, inv.Code, inv.RateBps, inv.Currency, *inv.Paid, inv.Verified)
			r.TaxPaidMinor += inv.Tax
			r.VATWithheldMinor += inv.VDS
			if inv.VDSStatus == VDSPending {
				r.CertificatesPending++
			}
		}
	}
	for _, cn := range f.Credits {
		if cn.Regime == "" || !keep(cn.Rail, cn.Country) || !period(cn.Rail).has(cn.At) {
			continue
		}
		r := row(cn.Rail, cn.Country, cn.Regime, cn.Code, cn.RateBps, cn.Currency, cn.At, cn.Verified)
		r.CreditNotes++
		r.CreditNoteTaxMinor += cn.Tax
	}
	for _, r := range rows {
		r.NetTaxMinor = r.TaxMinor - r.CreditNoteTaxMinor - r.VoidedTaxMinor
		out.Rows = append(out.Rows, *r)
	}
	slices.SortFunc(out.Rows, func(a, b contracts.TaxSummaryRow) int {
		return cmpHolderAccount(a.Holder, "", a.Country+"|"+a.Regime+"|"+a.Period+"|"+a.Code+"|"+a.Currency,
			b.Holder, "", b.Country+"|"+b.Regime+"|"+b.Period+"|"+b.Code+"|"+b.Currency)
	})
	out.Notes = []string{
		"Filing support only, not a return and not tax advice: the adviser prepares Mushak-9.1 (BD) and the BAS (AU).",
		"Invoice basis: output tax on invoices issued in the month. Payment basis: tax on invoices paid in the month; VAT withheld at source is settled by the customer's Mushak-6.6 certificate.",
		"Never netted across regimes; months are in each rail's filing time zone (Bangladesh rail: Asia/Dhaka).",
	}
	if local {
		out.Notes = append(out.Notes, "The period is calendar days in each rail's filing time zone, the zone its months are counted in.")
	}
	if out.LegacyInvoices > 0 {
		out.Notes = append(out.Notes, "Invoices issued before tax was computed (legacy) are counted in legacy_invoices and carry no tax.")
	}
	if voids {
		out.Notes = append(out.Notes, "An invoice voided after its month stays in that month and is reversed in the month of the void (voids, a decreasing adjustment); one voided in its own month counts in neither.")
	}
	if notTaxed > 0 {
		out.Notes = append(out.Notes, "Some invoices were issued without tax because the issuer is not registered or the regime is not configured (tax_status not_registered / unconfigured).")
	}
	return out
}

// taxSummary is contracts.Billing.TaxSummary.
func (s *service) taxSummary(ctx context.Context, q contracts.TaxSummaryQuery) (contracts.TaxSummary, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return contracts.TaxSummary{}, err
	}
	if q, err = normaliseTaxQuery(q); err != nil {
		return contracts.TaxSummary{}, err
	}
	env := holders(cfg).envelope(q.From, q.To, q.FromDate != "")
	f, err := s.revenueFacts(ctx, env.from, env.to, q.To)
	if err != nil {
		return contracts.TaxSummary{}, err
	}
	return buildTaxSummary(q, cfg, f, s.now()), nil
}
