package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// runRefunds executes the queued refund jobs (billing.refund) like the worker.
func (h *harness) runRefunds() {
	h.t.Helper()
	testkit.RunJobs(h.t, h.env.Deps, JobRefund)
}

func (h *harness) refunds(tid uuid.UUID) []PaymentRefund {
	h.t.Helper()
	var out []PaymentRefund
	err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		var err error
		out, err = h.s.st.tenantRefunds(h.ctx, tx, tid)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// BUG-0571: a second click on "buy" reuses the open checkout instead of creating a second subscription.
func TestSecondCheckoutReusesTheOpenSession(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	first := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	second := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	if first.NextAction.URL == "" || first.NextAction.URL != second.NextAction.URL {
		t.Fatalf("a second checkout opened a second session:\n%s\n%s", first.NextAction.URL, second.NextAction.URL)
	}
	// a different plan is a different checkout (the latest is the one adopted)
	third := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "scale"}))
	if third.NextAction.URL == first.NextAction.URL {
		t.Fatal("another plan reused the growth session")
	}
}

// BUG-0571: two checkouts completed anyway (opened before the fix, or two plans): the first subscription stays, the
// second is cancelled at once and its payment refunded to the card; nothing is cancelled without a refund.
func TestDuplicateSubscriptionIsCancelledAndRefunded(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	// a cancelled workspace (no trial left) pays at once
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	a := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	b := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "scale"}))
	h.complete(payment.NameStripe, a.NextAction.URL, payment.OutcomeApprove)
	kept := h.sub(au)
	if kept.PlanCode != "growth" || kept.ProviderSubscriptionID == "" || kept.Status != StatusActive {
		t.Fatalf("first checkout %+v", kept)
	}
	ss := h.complete(payment.NameStripe, b.NextAction.URL, payment.OutcomeApprove)
	h.runRefunds()
	sub := h.sub(au)
	if sub.ProviderSubscriptionID != kept.ProviderSubscriptionID || sub.PlanCode != "growth" {
		t.Fatalf("the second checkout replaced the first: %+v", sub)
	}
	stripe := h.sim(payment.NameStripe)
	var dup payment.Subscription
	for _, s := range stripe.Subscriptions() {
		if s.ID != kept.ProviderSubscriptionID {
			dup = s
		}
	}
	if dup.ID == "" || dup.Status != payment.SubscriptionCanceled {
		t.Fatalf("duplicate not cancelled: %+v", dup)
	}
	for _, s := range stripe.Subscriptions() {
		if s.ID == kept.ProviderSubscriptionID && s.Status == payment.SubscriptionCanceled {
			t.Fatal("the first subscription was cancelled (BUG-0571)")
		}
	}
	refs := h.refunds(au)
	if len(refs) != 1 || refs[0].Reason != RefundDuplicateSubscription || refs[0].Status != RefundDone || refs[0].InvoiceID == nil ||
		refs[0].ProviderSubscriptionID != dup.ID || refs[0].PaymentRef != ss.ID {
		t.Fatalf("refund %+v (session %s)", refs, ss.ID)
	}
	if got := stripe.Refunds(); len(got) != 1 || got[0].PaymentID != ss.ID || got[0].Amount.Minor != refs[0].AmountMinor {
		t.Fatalf("provider refunds %+v", got)
	}
	// the refunded duplicate invoice carries a credit note; the owner was told
	inv, err := h.s.readInvoice(h.ctx, au, *refs[0].InvoiceID)
	if err != nil {
		t.Fatal(err)
	}
	var cnTotal int64
	_ = h.env.DB.InTenantReadTx(h.ctx, au, func(tx pgx.Tx) error {
		cns, err := h.s.st.creditNotes(h.ctx, tx, au, inv.ID)
		for _, c := range cns {
			cnTotal += c.AmountMinor
		}
		return err
	})
	if cnTotal != inv.AmountMinor {
		t.Fatalf("credit note %d for invoice %d", cnTotal, inv.AmountMinor)
	}
	if len(h.notices(au, "refund_due")) != 1 || len(h.notices(au, "refund_done")) != 1 {
		t.Fatal("refund notices missing")
	}
	if h.auditCount("billing.subscription.duplicate_cancelled") != 1 {
		t.Fatal("duplicate not audited")
	}
	// a redelivered checkout return changes nothing
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if r := queryParam(t, ret.Header().Get("Location"), "result"); r != resultDuplicate && r != resultIgnored {
		t.Fatalf("return after duplicate: %s", r)
	}
	if len(h.refunds(au)) != 1 || len(stripe.Refunds()) != 1 {
		t.Fatal("refunded twice")
	}
}

// The card rail: modules bought by checkout, an upgrade in place charged at once (prorated by Stripe), a removal at
// the period end, a declined upgrade changing nothing.
func TestModulesOnTheCardRail(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield"}}))
	if res.Change.Kind != ChangePurchase || res.NextAction.Type != NextRedirect || res.Quote.Tax.Code != "GST10" {
		t.Fatalf("purchase %+v", res)
	}
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(au)
	items := h.items(au)
	if sub.PlanCode != PlanModules || sub.AmountMinor != 2_900+3_900 || items["shield"].Status != ItemActive || items["base"].Status != ItemActive {
		t.Fatalf("after checkout %+v %+v", sub, items)
	}
	stripe := h.sim(payment.NameStripe)
	before := len(h.invoices(au))
	// upgrade: the running subscription is updated in place, charged at once
	res = testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield", "connect"}}))
	if res.Change.Kind != ChangeUpgrade || !slices.Equal(res.Change.Added, []string{"connect"}) {
		t.Fatalf("upgrade %+v", res.Change)
	}
	if n := len(stripe.Subscriptions()); n != 1 {
		t.Fatalf("an upgrade created a second subscription (%d)", n)
	}
	sub = h.sub(au)
	if sub.AmountMinor != 2_900+3_900+4_500 || h.items(au)["connect"].Status != ItemActive || len(h.invoices(au)) != before+1 {
		t.Fatalf("after upgrade %+v items %+v invoices %d", sub, h.items(au), len(h.invoices(au)))
	}
	// remove shield: the price drops from the next period, shield stays until then
	res = testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"connect"}}))
	if res.Change.RemoveAt == nil || !slices.Equal(res.Change.Removed, []string{"shield"}) {
		t.Fatalf("downgrade %+v", res.Change)
	}
	if it := h.items(au)["shield"]; it.Status != ItemRemoving || h.sub(au).AmountMinor != 2_900+4_500 {
		t.Fatalf("removing %+v amount %d", it, h.sub(au).AmountMinor)
	}
	// the renewal ends the removed module
	if _, err := stripe.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.items(au)["shield"]; ok {
		t.Fatal("shield kept after the period")
	}
	// a declined upgrade changes nothing
	stripe.FailWith("subscription_update", payment.ErrDeclined)
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"connect", "pulse"}})
	if rec.Code != 422 {
		t.Fatalf("declined upgrade %d %s", rec.Code, rec.Body)
	}
	stripe.FailWith("subscription_update", nil)
	if _, ok := h.items(au)["pulse"]; ok {
		t.Fatal("a declined upgrade added the module")
	}
}

// BUG-0994: a card workspace on a ladder plan (growth) moving to dearer modules is changed in place and charged the
// difference at once; that proration invoice charges the modules, so it is mirrored as a modules invoice and its
// billing.invoice.issued and .paid name plan modules (like Stripe's, whose update sets the price and owletly_plan in
// the same call). The simulator built it from the subscription before the change, so it was mirrored as Growth.
func TestLadderPlanToModulesProrationInvoiceIsModules(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	// a cancelled workspace (no trial left) pays at once
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	co := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	h.complete(payment.NameStripe, co.NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(au)
	if sub.PlanCode != "growth" || sub.ProviderSubscriptionID == "" || sub.Status != StatusActive {
		t.Fatalf("growth on the card rail %+v", sub)
	}
	growth, _ := h.cfg().plan("growth")
	seen := map[uuid.UUID]bool{}
	for _, inv := range h.invoices(au) {
		seen[inv.ID] = true
	}
	h.env.Clock.Advance(10 * 24 * time.Hour) // part of the period is left to prorate
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"modules": []string{"shield", "connect"}}))
	if res.Change.Kind != ChangeUpgrade || res.Quote.PriceMinor <= sub.AmountMinor || res.Change.ProratedMinor <= 0 {
		t.Fatalf("growth to modules %+v (growth %d)", res.Change, sub.AmountMinor)
	}
	if n := len(h.sim(payment.NameStripe).Subscriptions()); n != 1 {
		t.Fatalf("the move created a second subscription (%d)", n)
	}
	if s := h.sub(au); s.PlanCode != PlanModules || s.ProviderSubscriptionID != sub.ProviderSubscriptionID {
		t.Fatalf("after the move %+v", s)
	}
	var prorated []Invoice
	for _, inv := range h.invoices(au) {
		if !seen[inv.ID] {
			prorated = append(prorated, inv)
		}
	}
	if len(prorated) != 1 {
		t.Fatalf("%d new invoices: %+v", len(prorated), prorated)
	}
	inv := prorated[0]
	if inv.PlanCode != PlanModules || inv.Kind != KindProvider || inv.Status != InvoicePaid || len(inv.Lines) != 1 ||
		strings.HasPrefix(inv.Lines[0].Description, growth.Name) {
		t.Fatalf("the proration invoice is not a modules invoice: plan %q, lines %+v", inv.PlanCode, inv.Lines)
	}
	for _, typ := range []string{EventInvoiceIssued, EventInvoicePaid} {
		var got []map[string]any
		for _, p := range h.eventPayloads(au, typ) {
			if p["invoice_id"] == inv.ID.String() {
				got = append(got, p)
			}
		}
		if len(got) != 1 || got[0]["plan"] != PlanModules || got[0]["kind"] != KindProvider {
			t.Fatalf("%s of the proration invoice: %v", typ, got)
		}
		noPII(t, typ, got[0])
	}
}

// A wallet capture on an invoice that was already closed (paid twice) is refunded to that wallet: Nagad captures at once
// and has no refund API, so the refund becomes a manual one for an operator (refunded in the Nagad panel and recorded);
// a credit instead needs the merchant's written request (P2-09); with automatic refunds off every refund waits.
func TestCapturesOnClosedInvoicesAreRefunded(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	payTwice := func(tid uuid.UUID) {
		co := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "closer"}))
		nag := testkit.JSON[PayResult](t, h.do("POST", "/v1/billing/invoices/"+co.Invoice.ID.String()+"/pay", h.token(tid), map[string]any{"provider": "nagad"}))
		h.complete(payment.NameBkash, co.NextAction.URL, payment.OutcomeApprove)  // paid by bKash
		h.complete(payment.NameNagad, nag.NextAction.URL, payment.OutcomeApprove) // and by Nagad too
		h.runRefunds()
	}
	payTwice(tid)
	refs := h.refunds(tid)
	if len(refs) != 1 || refs[0].Reason != RefundClosedInvoice || refs[0].Provider != payment.NameNagad || refs[0].Status != RefundManualRequired ||
		refs[0].AmountMinor != 149_000 || !strings.Contains(refs[0].Failure, "no refund API") {
		t.Fatalf("Nagad duplicate refund %+v", refs)
	}
	if len(h.notices(tid, "refund_due")) != 1 || len(h.notices(tid, "payment_unapplied")) != 1 {
		t.Fatal("the owner is told the extra payment will be refunded")
	}
	listed, err := h.mod.RunAction(h.ctx, actionCall(ActionListRefunds, nil, `{"status":"manual_required"}`))
	if err != nil || len(listed.(map[string]any)["data"].([]PaymentRefund)) != 1 {
		t.Fatalf("ops list %+v %v", listed, err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionResolveRefund, &tid, `{"refund_id":"`+refs[0].ID.String()+`","resolution":"credit"}`)); err == nil {
		t.Fatal("a credit without the merchant's written request was accepted (P2-09)")
	}
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionResolveRefund, &tid, `{"refund_id":"`+refs[0].ID.String()+`","resolution":"refunded","reference":"NAGAD-RFD-1"}`))
	if err != nil || out.(PaymentRefund).Status != RefundDone || out.(PaymentRefund).ProviderRefundID != "NAGAD-RFD-1" {
		t.Fatalf("manual refund %+v %v", out, err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionResolveRefund, &tid, `{"refund_id":"`+refs[0].ID.String()+`","resolution":"retry"}`)); err == nil {
		t.Fatal("a settled refund was retried")
	}
	// the owner sees it; another workspace never does
	if l := testkit.JSON[map[string][]PaymentRefund](t, h.do("GET", "/v1/billing/refunds", h.token(tid), nil))["data"]; len(l) != 1 {
		t.Fatalf("owner refunds %+v", l)
	}
	other := h.tenant("BD", "BDT")
	if l := testkit.JSON[map[string][]PaymentRefund](t, h.do("GET", "/v1/billing/refunds", h.token(other), nil))["data"]; len(l) != 0 {
		t.Fatalf("refunds leaked across workspaces %+v", l)
	}
	// a credit with the written request
	payTwice(other)
	refs = h.refunds(other)
	out, err = h.mod.RunAction(h.ctx, actionCall(ActionResolveRefund, &other, `{"refund_id":"`+refs[0].ID.String()+`","resolution":"credit","written_request_ref":"email 2026-11-18 from owner"}`))
	if err != nil || out.(PaymentRefund).Status != RefundCreditRequested {
		t.Fatalf("credit %+v %v", out, err)
	}
	// with automatic refunds off, a duplicate waits for an operator
	h.setFlag(nil, FlagAutoRefund, false)
	third := h.tenant("BD", "BDT")
	payTwice(third)
	if refs = h.refunds(third); len(refs) != 1 || refs[0].Status != RefundManualRequired || !strings.Contains(refs[0].Failure, "switched off") {
		t.Fatalf("kill switch %+v", refs)
	}
}
