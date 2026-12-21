package billing

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Money review of the alpha's phases 1-2 (2026-12-08). Each test fails before its fix.

// An upgrade invoice still open when its period renews is voided: paid later, it adds nothing to the new period (which
// was priced without its modules) — before, paying it on day 33 made the module free for the whole new period.
func TestUpgradeUnpaidAtRenewalNeverAddsToTheNewPeriod(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.buyModules(tid, map[string]any{"modules": []string{"shield"}})
	sub := h.sub(tid)
	h.env.Clock.Set(sub.CurrentPeriodEnd.Add(-24 * time.Hour)) // day 29: add pulse, do not pay yet
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid),
		map[string]any{"modules": []string{"shield", "pulse"}}))
	if res.Invoice == nil || res.Invoice.Kind != KindUpgrade || res.NextAction.Type != NextRedirect {
		t.Fatalf("upgrade %+v", res)
	}
	h.env.Clock.Set(sub.CurrentPeriodEnd) // the period renews without pulse
	h.runDunning()
	for _, inv := range h.invoices(tid) {
		if inv.ID == res.Invoice.ID && (inv.Status != InvoiceVoid || inv.VoidReason != VoidPeriodEnded) {
			t.Fatalf("the outlived upgrade invoice is %s (%s)", inv.Status, inv.VoidReason)
		}
		if inv.Kind == KindRenewal && slices.Contains(lineCodes(inv), "pulse") {
			t.Fatalf("pulse in the renewal %+v", inv.Lines)
		}
	}
	h.env.Clock.Set(sub.CurrentPeriodEnd.Add(3 * 24 * time.Hour)) // day 33: the owner pays the old link anyway
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if it, ok := h.items(tid)["pulse"]; ok {
		t.Fatalf("an upgrade for the ended period added pulse to the new one: %+v", it)
	}

	// the guard at payment (an upgrade for an ended period that was not voided in time) refunds it instead
	other := h.tenant("BD", "BDT")
	h.buyModules(other, map[string]any{"modules": []string{"shield"}})
	osub := h.sub(other)
	h.env.Clock.Set(osub.CurrentPeriodEnd.Add(-24 * time.Hour))
	up := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(other),
		map[string]any{"modules": []string{"shield", "pulse"}}))
	h.env.Clock.Set(osub.CurrentPeriodEnd)
	if err := h.s.transition(h.ctx, other, h.mustSettings(), func(tx *txn) error { // renew without the sweep's void
		prev, err := tx.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CurrentPeriodStart, next.CurrentPeriodEnd = osub.CurrentPeriodEnd, addInterval(osub.CurrentPeriodEnd, IntervalMonth)
		_, err = tx.save(prev, next)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.applyInvoicePaid(h.ctx, h.mustSettings(), other, up.Invoice.ID, "TRX-LATE-1", "PAY-LATE-1", "payment", payment.NameBkash); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.items(other)["pulse"]; ok {
		t.Fatal("a late upgrade payment added pulse to the renewed period")
	}
	refs := h.refunds(other)
	if len(refs) != 1 || refs[0].PaymentRef != "TRX-LATE-1" || refs[0].ProviderPaymentID != "PAY-LATE-1" || refs[0].Reason != RefundClosedInvoice {
		t.Fatalf("the late upgrade payment is not refunded: %+v", refs)
	}
}

func (h *harness) mustSettings() Settings {
	h.t.Helper()
	cfg, err := h.s.settings(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return cfg
}

// A module removed with the period (no credit) keeps its access to the period's end when a later change adds a module
// (an immediate, prorated Stripe update): before, the immediate update deleted it at once — paid days lost.
func TestCardRailRemovingModuleSurvivesALaterUpgrade(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield", "connect"}}))
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	end := h.sub(au).CurrentPeriodEnd
	h.env.Clock.Set(h.sub(au).CurrentPeriodStart.Add(5 * 24 * time.Hour))
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"connect"}}), 200)
	if it := h.items(au)["shield"]; it.Status != ItemRemoving {
		t.Fatalf("shield after its removal %+v", it)
	}
	h.env.Clock.Set(h.sub(au).CurrentPeriodStart.Add(10 * 24 * time.Hour))
	up := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"connect", "pulse"}}))
	if up.Change.Kind != ChangeUpgrade {
		t.Fatalf("upgrade %+v", up.Change)
	}
	items := h.items(au)
	if it, ok := items["shield"]; !ok || it.Status != ItemRemoving || it.RemoveAt == nil || !it.RemoveAt.Equal(end) {
		t.Fatalf("shield (paid to %s, not credited) lost at the upgrade: %+v", end, items)
	}
	if items["pulse"].Status != ItemActive {
		t.Fatalf("pulse %+v", items["pulse"])
	}
	if v := h.view(au); !slices.Contains(v.Entitlements.Modules, "shield") {
		t.Fatalf("shield's access ended early: %v", v.Entitlements.Modules)
	}
}

// A declined card on a module change does not block the next attempt: Stripe replays a stored decline under its
// idempotency key for 24 h, so the key must change after a refusal (and differ per selection).
func TestDeclinedCardRailChangeCanBeRetried(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield"}}))
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	stripe := h.sim(payment.NameStripe)
	stripe.FailWith("subscription_update", payment.ErrDeclined)
	if rec := h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield", "connect"}}); rec.Code != 422 {
		t.Fatalf("declined %d %s", rec.Code, rec.Body)
	}
	stripe.FailWith("subscription_update", nil) // the owner fixed the card
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield", "connect"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("the retry after a fixed card got the stored decline back: %d %s", rec.Code, rec.Body)
	}
	if h.items(au)["connect"].Status != ItemActive {
		t.Fatal("connect not added on the retry")
	}
	if h.auditCount("billing.subscription.modules_refused") != 1 {
		t.Fatal("the refusal was not recorded")
	}
}

// catalogWith edits the global catalogue setting.
func (h *harness) catalogWith(edit func(modules []any, bundles []any) ([]any, []any)) {
	h.t.Helper()
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, ModuleID)
	if err != nil {
		h.t.Fatal(err)
	}
	cat, ok := cur["catalog"].(map[string]any)
	if !ok {
		cat = catalogDefaults()
	}
	mods, bundles := edit(cat["modules"].([]any), cat["bundles"].([]any))
	cat["modules"], cat["bundles"] = mods, bundles
	h.setSettings(map[string]any{"catalog": cat})
}

// An operator pausing a module's sale (coming_soon) or removing it from the catalogue never blocks the renewal of the
// workspaces holding it (before: every sweep failed, no invoice, the service went on unpaid) nor their module changes.
func TestPausedOrRemovedModuleStillRenews(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.buyModules(tid, map[string]any{"modules": []string{"pulse", "try"}})
	sub := h.sub(tid)
	h.catalogWith(func(mods, bundles []any) ([]any, []any) {
		var out []any
		for _, m := range mods {
			mm := m.(map[string]any)
			switch mm["code"] {
			case "pulse":
				mm["availability"] = ModuleComingSoon // sales paused
			case "try":
				continue // removed from the catalogue
			}
			out = append(out, mm)
		}
		for _, b := range bundles {
			bb := b.(map[string]any)
			var keep []any
			for _, c := range bb["modules"].([]any) {
				if c != "try" {
					keep = append(keep, c)
				}
			}
			bb["modules"] = keep
		}
		return out, bundles
	})
	h.env.Clock.Set(sub.CurrentPeriodEnd)
	h.runDunning() // fails the test on a sweep error
	renewed := h.sub(tid)
	if !renewed.CurrentPeriodStart.Equal(sub.CurrentPeriodEnd) {
		t.Fatalf("the period did not renew: %+v", renewed)
	}
	var ren *Invoice
	for _, inv := range h.invoices(tid) {
		if inv.Kind == KindRenewal {
			ren = &inv
		}
	}
	if ren == nil || !slices.Contains(lineCodes(*ren), "pulse") || !slices.Contains(lineCodes(*ren), "try") || ren.AmountMinor != sub.AmountMinor {
		t.Fatalf("renewal invoice %+v (was %d)", ren, sub.AmountMinor)
	}
	// keeping the paused module is allowed; dropping both works
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{"pulse", "try"}}), 200)
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"modules": []string{}}))
	if !slices.Contains(res.Change.Removed, "pulse") || !slices.Contains(res.Change.Removed, "try") {
		t.Fatalf("drop %+v", res.Change)
	}
	// a new workspace still cannot buy the paused module
	other := h.tenant("BD", "BDT")
	if rec := h.do("POST", "/v1/billing/subscription/modules", h.token(other), map[string]any{"modules": []string{"pulse"}}); rec.Code != 422 {
		t.Fatalf("a paused module was sold: %d", rec.Code)
	}
}

// A bKash payment captured for an invoice another payment had closed is refunded by its paymentID: the refund row keeps
// the trxID as its reference, but bKash refunds by paymentID (refunding by trxID always failed).
func TestBkashDuplicateIsRefundedByPaymentID(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	co := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "closer"}))
	nag := testkit.JSON[PayResult](t, h.do("POST", "/v1/billing/invoices/"+co.Invoice.ID.String()+"/pay", h.token(tid), map[string]any{"provider": "nagad"}))
	// the payer approves on bKash; the callback is lost for now
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return errors.New("dropped") })
	bk := h.complete(payment.NameBkash, co.NextAction.URL, payment.OutcomeApprove)
	h.env.Deps.Integr.SetPaymentDeliverer(h.deliver)
	h.complete(payment.NameNagad, nag.NextAction.URL, payment.OutcomeApprove) // Nagad closes the invoice
	key, _ := payment.IdempotencyKey(tid, payment.PurposeInvoice, "late-execute", 1, "capture")
	captured, err := h.sim(payment.NameBkash).Capture(h.ctx, payment.CaptureRequest{ID: bk.ID, IdempotencyKey: key}) // executed late
	if err != nil || captured.ChargeID == "" || captured.ChargeID == captured.ID {
		t.Fatalf("capture %+v %v", captured, err)
	}
	h.runRefunds()
	refs := h.refunds(tid)
	if len(refs) != 1 || refs[0].Provider != payment.NameBkash || refs[0].PaymentRef != captured.ChargeID || refs[0].ProviderPaymentID != captured.ID {
		t.Fatalf("refund row %+v", refs)
	}
	if refs[0].Status != RefundDone {
		t.Fatalf("the bKash refund failed (refunded by trxID?): %+v", refs[0])
	}
	got := h.sim(payment.NameBkash).Refunds()
	if len(got) != 1 || got[0].PaymentID != captured.ID {
		t.Fatalf("provider refunds %+v", got)
	}
}

// A month closes only on its own rates: the report falls back to older rates, so a month whose fetch failed all month
// (or whose proposals were rejected) closed at last month's approved rates with nobody approving one for it.
func TestMonthCloseRefusesLastMonthsRates(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "closer")
	syd := mustLoc(t, "Australia/Sydney")
	now := h.env.Clock.Now().In(syd)
	month := now.Format("2006-01")
	monthEnd := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	aud, _ := parseFXRate("0.65")
	bdt, _ := parseFXRate("122.5")
	h.s.fxSrc = stubFX{aud: publishedRate{Rate: aud, AsOf: monthEnd, Source: srcRBA}, bdt: publishedRate{Rate: bdt, AsOf: monthEnd, Source: srcBB}}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{}`)); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Set(time.Date(now.Year(), now.Month()+1, 2, 0, 0, 0, 0, syd))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"`+month+`","decision":"approve"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+month+`"}`)); err != nil {
		t.Fatal(err)
	}
	// the next month has BDT revenue and no rate of its own (the fetch failed all month)
	next := time.Date(now.Year(), now.Month()+1, 10, 0, 0, 0, 0, syd)
	h.env.Clock.Set(next)
	h.activate(h.tenant("BD", "BDT"), "closer")
	nextMonth := next.Format("2006-01")
	h.env.Clock.Set(time.Date(now.Year(), now.Month()+2, 2, 0, 0, 0, 0, syd))
	_, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+nextMonth+`"}`))
	if apperr.From(err).Code != "rates_stale" {
		t.Fatalf("%s closed at %s's rates: %v", nextMonth, month, err)
	}
	// an operator enters the month's rate by hand: it closes
	for _, in := range []string{`{"from_currency":"AUD","to_currency":"BDT","rate":"80.1","as_of":"` + time.Date(now.Year(), now.Month()+1, 20, 0, 0, 0, 0, time.UTC).Format(time.DateOnly) + `","source":"manual","note":"RBA and BB sites, by hand"}`} {
		if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetFXRate, nil, in)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+nextMonth+`"}`)); err != nil {
		t.Fatalf("close with the month's own rate: %v", err)
	}
	// a rate a person approved FOR the month, published a few days before it (fetchFX's grace), is the month's own
	third := time.Date(now.Year(), now.Month()+2, 10, 0, 0, 0, 0, syd)
	h.env.Clock.Set(third)
	h.activate(h.tenant("BD", "BDT"), "closer")
	thirdMonth := third.Format("2006-01")
	early := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -3)
	h.s.fxSrc = stubFX{aud: publishedRate{Rate: aud, AsOf: early, Source: srcRBA}, bdt: publishedRate{Rate: bdt, AsOf: early, Source: srcBB}}
	h.env.Clock.Set(time.Date(now.Year(), now.Month()+3, 2, 0, 0, 0, 0, syd))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionFetchFXRates, nil, `{"month":"`+thirdMonth+`"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewFXRates, nil, `{"month":"`+thirdMonth+`","decision":"approve"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionCloseMonth, nil, `{"month":"`+thirdMonth+`"}`)); err != nil {
		t.Fatalf("close with the rate approved for the month: %v", err)
	}
	_ = uuid.Nil
}

// Voids reverse in the month voided (P2-08): an invoice issued in November and voided in December still counts in
// November's invoicing (a closed month never changes) and is reversed in December; one voided in its own month never
// counts. Before: a later void silently removed it from November.
func TestVoidsReverseInTheMonthVoided(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	dhaka := mustLoc(t, "Asia/Dhaka")
	h.env.Clock.Set(time.Date(2026, 11, 10, 12, 0, 0, 0, dhaka))
	co := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "closer"}))
	amount := co.Invoice.AmountMinor
	h.env.Clock.Set(time.Date(2026, 12, 3, 12, 0, 0, 0, dhaka))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionVoidInvoice, &tid, `{"invoice_id":"`+co.Invoice.ID.String()+`","reason":"customer left"}`)); err != nil {
		t.Fatal(err)
	}
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	report := func(from, to time.Time) contracts.RevenueFigures {
		rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: from, To: to})
		if err != nil {
			t.Fatal(err)
		}
		if !rep.Reconciliation.Balanced {
			t.Fatalf("unbalanced %v", rep.Reconciliation.Mismatches)
		}
		return accountRow(rep, payment.NameBkash, "BDT").RevenueFigures
	}
	nov := report(time.Date(2026, 11, 1, 0, 0, 0, 0, dhaka), time.Date(2026, 12, 1, 0, 0, 0, 0, dhaka))
	if nov.InvoicedMinor != amount || nov.Invoices != 1 || nov.VoidedMinor != 0 {
		t.Fatalf("November lost an invoice voided in December: %+v (amount %d)", nov, amount)
	}
	dec := report(time.Date(2026, 12, 1, 0, 0, 0, 0, dhaka), time.Date(2027, 1, 1, 0, 0, 0, 0, dhaka))
	if dec.VoidedMinor != amount || dec.Voids != 1 || dec.InvoicedMinor != 0 {
		t.Fatalf("December does not reverse it: %+v", dec)
	}
	// voided in its own month: never counted
	other := h.tenant("BD", "BDT")
	co2 := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(other), map[string]any{"plan_code": "closer"}))
	h.env.Clock.Set(time.Date(2026, 12, 4, 12, 0, 0, 0, dhaka))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionVoidInvoice, &other, `{"invoice_id":"`+co2.Invoice.ID.String()+`","reason":"mistake"}`)); err != nil {
		t.Fatal(err)
	}
	dec = report(time.Date(2026, 12, 1, 0, 0, 0, 0, dhaka), time.Date(2027, 1, 1, 0, 0, 0, 0, dhaka))
	if dec.InvoicedMinor != 0 || dec.VoidedMinor != amount || dec.Voids != 1 {
		t.Fatalf("a same-month void counted: %+v", dec)
	}
}

// On a ladder plan (no items) the catalogue marks as current the modules the plan already includes, so the
// configurator starts from what the workspace has (before: only free modules were marked).
func TestCatalogMarksLadderPlanModulesCurrent(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.activate(tid, "shield")
	cat := testkit.JSON[CatalogView](t, h.do("GET", "/v1/billing/catalog", h.token(tid), nil))
	current := map[string]bool{}
	for _, m := range cat.Modules {
		current[m.Code] = m.Current
	}
	if !current["base"] || !current["shield"] || current["connect"] || current["closer"] || !current["edu"] {
		t.Fatalf("current modules on the shield plan %v", current)
	}
}
