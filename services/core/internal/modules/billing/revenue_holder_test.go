package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// ADR-0028 (D-1675): Lumetrix is the one holder. A report over every settlement account (bKash, Nagad, Stripe) keeps one
// row per account × currency (by_account) and ONE holder row per currency (by_holder: BDT = bKash + Nagad, AUD = Stripe),
// equal to the currency row; the converted total has one holder row, MRR one row per currency, and every level still
// reconciles. Nothing in the report names patiHash.
func TestRevenueHasOneHolder(t *testing.T) {
	cfg := revCfg(t)
	cfg.Reporting.Currency = "USD"
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 0, time.UTC) }
	ptr := func(t time.Time) *time.Time { return &t }
	bd := func(account, plan string, d int) revInvoice {
		return revInvoice{Rail: "bkash", Account: account, Currency: "BDT", Plan: plan, Status: InvoicePaid, Issued: at(d), Paid: ptr(at(d)),
			Amount: 149_000, Net: 129_565, Tax: 19_435, TaxStatus: TaxComputed, Regime: "BD_VAT", Country: "BD", Code: "VAT15", RateBps: 1500}
	}
	f := revFacts{
		Invoices: []revInvoice{
			bd("bkash", "closer", 3), bd("nagad", "closer", 4), bd("bkash", "growth", 5),
			{Rail: "stripe", Account: "stripe", Currency: "AUD", Plan: "growth", Status: InvoicePaid, Issued: at(6), Paid: ptr(at(6)), Amount: 5900, Net: 5364, Tax: 536,
				TaxStatus: TaxProvider, Regime: "AU_GST", Country: "AU", Code: "GST10", RateBps: 1000},
		},
		Subs: []revSub{
			{Rail: "bkash", Currency: "BDT", Interval: IntervalMonth, Amount: 149_000, RateBps: ptrInt(1500), Inclusive: true},
			{Rail: "stripe", Currency: "AUD", Interval: IntervalMonth, Amount: 5900, RateBps: ptrInt(1000), Inclusive: true},
		},
	}
	bdtUSD, _ := parseFXRate("0.00817")
	audUSD, _ := parseFXRate("0.65")
	f.FX = fxTable{
		{FromCurrency: "BDT", ToCurrency: "USD", Rate: "0.00817", AsOf: "2026-11-30", Source: "Bangladesh Bank", rate: bdtUSD, asOf: at(29)},
		{FromCurrency: "AUD", ToCurrency: "USD", Rate: "0.65", AsOf: "2026-11-30", Source: "RBA", rate: audUSD, asOf: at(29)},
	}
	q, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to}, cfg)
	must.NoErr(t, err)
	rep := buildRevenue(q, cfg, f, to)

	// by_account: one row per settlement account × currency, every one Lumetrix's
	if len(rep.ByAccount) != 3 {
		t.Fatalf("by_account rows %+v", rep.ByAccount)
	}
	for _, r := range rep.ByAccount {
		if r.Holder != contracts.HolderLumetrix || r.HolderEntity != "Lumetrix" || r.HolderCountry != "AU" {
			t.Fatalf("account row of another holder %+v", r)
		}
	}
	// by_holder: ONE row per currency, equal to the currency row, the sum of the currency's accounts
	if len(rep.ByHolder) != 2 || len(rep.ByCurrency) != 2 {
		t.Fatalf("by_holder %+v by_currency %+v", rep.ByHolder, rep.ByCurrency)
	}
	for i, h := range rep.ByHolder {
		c := rep.ByCurrency[i]
		if h.Holder != contracts.HolderLumetrix || h.Account != "" || h.Currency != c.Currency || h.RevenueFigures != c.RevenueFigures {
			t.Fatalf("holder row %+v is not the %s currency row %+v", h, c.Currency, c)
		}
	}
	bdt := holderRow(rep, contracts.HolderLumetrix, "BDT")
	if sum := accountRow(rep, "bkash", "BDT").CollectedMinor + accountRow(rep, "nagad", "BDT").CollectedMinor; bdt.CollectedMinor != 3*149_000 || sum != bdt.CollectedMinor ||
		bdt.NetRevenueMinor != 3*129_565 {
		t.Fatalf("BDT holder row %+v (bKash + Nagad collected %d)", bdt.RevenueFigures, sum)
	}
	if aud := holderRow(rep, contracts.HolderLumetrix, "AUD"); aud.CollectedMinor != 5900 || aud.CollectedMinor != accountRow(rep, "stripe", "AUD").CollectedMinor {
		t.Fatalf("AUD holder row %+v", aud.RevenueFigures)
	}
	// MRR: one row per currency, the one holder; tax by regime: one holder, two regimes, never netted
	if len(rep.MRR) != 2 || rep.MRR[0].Holder != contracts.HolderLumetrix || rep.MRR[1].Holder != contracts.HolderLumetrix {
		t.Fatalf("MRR %+v", rep.MRR)
	}
	if len(rep.TaxByRegime) != 2 || rep.TaxByRegime[0].Holder != contracts.HolderLumetrix || rep.TaxByRegime[1].Holder != contracts.HolderLumetrix ||
		rep.TaxByRegime[0].Regime == rep.TaxByRegime[1].Regime {
		t.Fatalf("tax by regime %+v", rep.TaxByRegime)
	}
	// the converted total: three account rows, ONE holder row equal to the total
	if len(rep.Total.ByAccount) != 3 || len(rep.Total.ByHolder) != 1 || rep.Total.ByHolder[0].Holder != contracts.HolderLumetrix ||
		!rep.Total.ByHolder[0].Complete || rep.Total.ByHolder[0].RevenueFigures != rep.Total.RevenueFigures || rep.Total.ByHolder[0].MRRMinor != rep.Total.MRRMinor {
		t.Fatalf("converted total %+v", rep.Total)
	}
	if !rep.Reconciliation.Balanced {
		t.Fatalf("reconciliation %+v", rep.Reconciliation)
	}
	// a holder filter changes nothing (there is one); the report never names patiHash
	q.Holder = contracts.HolderLumetrix
	if filtered := buildRevenue(q, cfg, f, to); len(filtered.ByAccount) != 3 || len(filtered.ByHolder) != 2 || filtered.Total.RevenueFigures != rep.Total.RevenueFigures {
		t.Fatalf("holder=lumetrix filter changed the report: %+v", filtered.Total)
	}
	if notes := strings.ToLower(strings.Join(append(rep.Notes, managementLabel), " ")); strings.Contains(notes, "patihash") {
		t.Fatalf("the report names patiHash: %s", notes)
	}
}

// ADR-0028: patihash is no holder, so `?holder=patihash` is a validation error on the revenue report and on the tax
// summary (old bookmarks must be fixed, not silently widened to everything); `?holder=lumetrix` and no holder are
// accepted, and a legacy account id as the holder (the pre-2026-12-02 vocabulary) is still read as that account.
func TestHolderQueryRejectsPatiHash(t *testing.T) {
	cfg := revCfg(t)
	from, to := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	holderField := func(err error) bool {
		return err != nil && apperr.From(err).Kind == apperr.KindInvalid && slices.ContainsFunc(apperr.From(err).Fields, func(fe apperr.FieldError) bool { return fe.Field == "holder" })
	}
	for _, holder := range []string{"patihash", " PatiHash ", "nobody"} {
		if _, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: holder}, cfg); !holderField(err) {
			t.Fatalf("revenue ?holder=%q accepted: %+v", holder, apperr.From(err))
		}
		if _, err := normaliseTaxQuery(contracts.TaxSummaryQuery{From: from, To: to, Holder: holder}); !holderField(err) {
			t.Fatalf("tax summary ?holder=%q accepted: %+v", holder, apperr.From(err))
		}
	}
	for _, holder := range []string{"", "lumetrix", " Lumetrix "} {
		want := strings.ToLower(strings.TrimSpace(holder))
		if q, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: holder}, cfg); err != nil || q.Holder != want || q.Account != "" {
			t.Fatalf("revenue ?holder=%q: %+v (%v)", holder, q, err)
		}
		if q, err := normaliseTaxQuery(contracts.TaxSummaryQuery{From: from, To: to, Holder: holder}); err != nil || q.Holder != want {
			t.Fatalf("tax summary ?holder=%q: %+v (%v)", holder, q, err)
		}
	}
	// legacy: ?holder=bkash is the bKash account filter on the revenue report; on the tax summary (per holder, never per
	// account) it is the account's holder
	if q, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: "bkash"}, cfg); err != nil || q.Holder != "" || q.Account != "bkash" {
		t.Fatalf("legacy revenue ?holder=bkash: %+v (%v)", q, err)
	}
	if q, err := normaliseTaxQuery(contracts.TaxSummaryQuery{From: from, To: to, Holder: "nagad"}); err != nil || q.Holder != contracts.HolderLumetrix {
		t.Fatalf("legacy tax summary ?holder=nagad: %+v (%v)", q, err)
	}
	// a holder and an account of another holder cannot both be given; there is one holder, so only an unknown account fails
	if _, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: contracts.HolderLumetrix, Account: "paypal"}, cfg); err == nil ||
		!slices.ContainsFunc(apperr.From(err).Fields, func(fe apperr.FieldError) bool { return fe.Field == "account" }) {
		t.Fatalf("revenue ?account=paypal accepted: %+v", apperr.From(err))
	}
	if q, err := normaliseRevenueQuery(contracts.RevenueQuery{From: from, To: to, Holder: contracts.HolderLumetrix, Account: "stripe"}, cfg); err != nil || q.Holder != contracts.HolderLumetrix || q.Account != "stripe" {
		t.Fatalf("revenue ?holder=lumetrix&account=stripe: %+v (%v)", q, err)
	}
}
