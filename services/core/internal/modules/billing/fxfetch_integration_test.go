package billing

import (
	"context"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// stubFX is a published source with fixed month-end figures.
type stubFX struct{ aud, bdt publishedRate }

func (f stubFX) AUDUSD(context.Context, time.Time) (publishedRate, error) { return f.aud, nil }
func (f stubFX) USDBDT(context.Context, time.Time) (publishedRate, error) { return f.bdt, nil }

// P2-08: month-end rates are fetched automatically (RBA and Bangladesh Bank), a person approves them after the month
// ends, and only then can the month close with its AUD totals (per account, the one holder, overall).
func TestMonthEndRatesNeedApprovalBeforeTheMonthCloses(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "closer") // Tk 1,490 collected by bKash
	syd := mustLoc(t, "Australia/Sydney")
	now := h.env.Clock.Now().In(syd)
	month := now.Format("2006-01")
	monthEnd := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	aud, _ := parseFXRate("0.65")
	bdt, _ := parseFXRate("122.5")
	h.s.fxSrc = stubFX{aud: publishedRate{Rate: aud, AsOf: monthEnd, Source: srcRBA}, bdt: publishedRate{Rate: bdt, AsOf: monthEnd, Source: srcBB}}

	out, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{}`))
	if err != nil {
		t.Fatal(err)
	}
	fr := out.(FetchResult)
	if fr.Month != month || len(fr.Proposals) != 3 || len(fr.Errors) != 0 {
		t.Fatalf("fetch %+v", fr)
	}
	cross := map[string]string{}
	for _, p := range fr.Proposals {
		cross[p.FromCurrency+"/"+p.ToCurrency] = p.Rate
		if p.Status != FXProposed {
			t.Fatalf("proposal %+v", p)
		}
	}
	if cross["AUD/USD"] != "0.65" || cross["USD/BDT"] != "122.5" || cross["AUD/BDT"] != "79.625" {
		t.Fatalf("rates %v", cross)
	}
	// refetching replaces the open proposals (no duplicates)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{}`)); err != nil {
		t.Fatal(err)
	}
	list, _ := h.mod.RunAction(h.ctx, actionCall(ActionListFXProposal, nil, `{"month":"`+month+`"}`))
	if n := len(list.(map[string]any)["data"].([]FXProposal)); n != 3 {
		t.Fatalf("%d proposals after a refetch", n)
	}
	// nothing reaches the report before a person approves, and not before the month ends
	if rep := h.revenueNow(contracts.RevenueQuery{}); rep.Total.Currency != "AUD" || rep.Total.Complete {
		t.Fatalf("unapproved rates used: %+v", rep.Total)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"`+month+`","decision":"approve"}`)); apperr.From(err).Code != "month_not_ended" {
		t.Fatalf("approved during the month: %v", err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+month+`"}`)); apperr.From(err).Code != "month_not_ended" {
		t.Fatalf("closed during the month: %v", err)
	}
	h.env.Clock.Set(time.Date(now.Year(), now.Month()+1, 2, 0, 0, 0, 0, syd))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+month+`"}`)); apperr.From(err).Code != "rates_not_reviewed" {
		t.Fatalf("closed with rates waiting for review: %v", err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"`+month+`","decision":"approve","note":"checked against both sites"}`)); err != nil {
		t.Fatal(err)
	}
	if h.auditCount("billing.fx_rates.approved") != 1 {
		t.Fatal("approval not audited")
	}
	closed, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+month+`","note":"November close"}`))
	if err != nil {
		t.Fatal(err)
	}
	rm := closed.(RevenueMonth)
	// Tk 1,490 at 79.625 BDT per AUD = A$18.71, all under Lumetrix
	if rm.ReportingCurrency != "AUD" || !rm.Totals.Complete || rm.Totals.CollectedMinor != 1_871 || len(rm.Totals.ByHolder) != 1 ||
		rm.Totals.ByHolder[0].Holder != contracts.HolderLumetrix {
		t.Fatalf("closed month %+v", rm.Totals)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+month+`"}`)); apperr.From(err).Code != "month_closed" {
		t.Fatalf("closed twice: %v", err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{"month":"`+month+`"}`)); err != nil {
		t.Fatal(err) // an approved month is left alone
	}
	months, _ := h.mod.RunAction(h.ctx, actionCall(ActionListMonths, nil, `{}`))
	if l := months.(map[string]any)["data"].([]RevenueMonth); len(l) != 1 || l[0].Month != month {
		t.Fatalf("months %+v", l)
	}
	// the simulator source in simulator mode proposes fixed rates (dev, test)
	h.s.fxSrc = nil
	fr2, err := h.s.fetchFX(h.ctx, "")
	if err != nil || len(fr2.Proposals) != 3 {
		t.Fatalf("simulator source %+v %v", fr2, err)
	}
}

// BUG-0548: a closed month is each rail's own month, in the filing zone its month rows are counted in (it used to be
// the Australian month for both rails). A Bangladeshi workspace pays at 20:00 on 30 November in Dhaka, which
// is already 1 December in Sydney: the payment is the Bangladesh rail's November in the report by dates and in the closed month,
// never December's; and November's rates are approved and the month closed only once it has ended everywhere, in Dhaka
// and in UTC too (00:00 UTC on 1 December, the instant the ops Month-end panel uses: approval used to open at Sydney's
// midnight, so the panel offered Close hours before the server allowed it).
func TestClosedMonthIsEachHoldersOwnMonth(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	dhaka := mustLoc(t, "Asia/Dhaka")
	paidAt := time.Date(2026, 11, 30, 20, 0, 0, 0, dhaka) // 14:00 UTC; Sydney 1 Dec 01:00
	h.env.Clock.Set(paidAt)
	h.activate(tid, "closer") // Tk 1,490 collected by bKash
	byDates := func(from, to string) contracts.RevenueReport {
		t.Helper()
		b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{FromDate: from, ToDate: to})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	nov, dec := byDates("2026-11-01", "2026-12-01"), byDates("2026-12-01", "2027-01-01")
	if r := holderRow(nov, contracts.HolderLumetrix, "BDT"); r.CollectedMinor != 149_000 || len(nov.Rows) != 1 || nov.Rows[0].Month != "2026-11" {
		t.Fatalf("Dhaka's November %+v", nov.Rows)
	}
	if r := holderRow(dec, contracts.HolderLumetrix, "BDT"); r.CollectedMinor != 0 || r.InvoicedMinor != 0 {
		t.Fatalf("December holds a November payment %+v", r)
	}
	// still November in Dhaka: the month cannot close (Sydney's November ended an hour ago)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"2026-11"}`)); apperr.From(err).Code != "month_not_ended" {
		t.Fatalf("closed while November runs in Dhaka: %v", err)
	}
	monthEnd := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	aud, _ := parseFXRate("0.65")
	bdt, _ := parseFXRate("122.5")
	h.s.fxSrc = stubFX{aud: publishedRate{Rate: aud, AsOf: monthEnd, Source: srcRBA}, bdt: publishedRate{Rate: bdt, AsOf: monthEnd, Source: srcBB}}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{"month":"2026-11"}`)); err != nil {
		t.Fatal(err)
	}
	// November has ended in Sydney and in Dhaka, not yet in UTC: neither approval nor closing
	h.env.Clock.Set(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"2026-11","decision":"approve"}`)); apperr.From(err).Code != "month_not_ended" {
		t.Fatalf("rates approved before November ended in UTC: %v", err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"2026-11"}`)); apperr.From(err).Code != "month_not_ended" {
		t.Fatalf("closed before November ended in UTC: %v", err)
	}
	if got := h.cfg().monthEndedAt(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("November ends everywhere at %v", got)
	}
	h.env.Clock.Set(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"2026-11","decision":"approve"}`)); err != nil {
		t.Fatal(err)
	}
	closed, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"2026-11"}`))
	if err != nil {
		t.Fatal(err)
	}
	// Tk 1,490 at 79.625 BDT per AUD = A$18.71, in the Bangladesh rail's November
	if rm := closed.(RevenueMonth); !rm.Totals.Complete || rm.Totals.CollectedMinor != 1_871 || len(rm.Totals.ByHolder) != 1 ||
		rm.Totals.ByHolder[0].Holder != contracts.HolderLumetrix || rm.Totals.ByHolder[0].CollectedMinor != 1_871 {
		t.Fatalf("closed November %+v", rm.Totals)
	}
}
