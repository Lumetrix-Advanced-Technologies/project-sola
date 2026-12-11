package billing

import (
	"context"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// stubFX is a published source with fixed month-end figures.
type stubFX struct{ aud, bdt publishedRate }

func (f stubFX) AUDUSD(context.Context, time.Time) (publishedRate, error) { return f.aud, nil }
func (f stubFX) USDBDT(context.Context, time.Time) (publishedRate, error) { return f.bdt, nil }

// P2-08: month-end rates are fetched automatically (RBA and Bangladesh Bank), a person approves them after the month
// ends, and only then can the month close with an AUD total per holder.
func TestMonthEndRatesNeedApprovalBeforeTheMonthCloses(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "closer") // Tk 1,490 collected by bKash · patiHash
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
	// Tk 1,490 at 79.625 BDT per AUD = A$18.71, all under patiHash
	if rm.ReportingCurrency != "AUD" || !rm.Totals.Complete || rm.Totals.CollectedMinor != 1_871 || len(rm.Totals.ByHolder) != 1 ||
		rm.Totals.ByHolder[0].Holder != contracts.HolderPatiHash {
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
