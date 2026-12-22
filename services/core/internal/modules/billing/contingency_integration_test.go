package billing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The Bangladesh card contingency, subscription side (D-585 / D-586; contingency.go): dormant by default; while
// billing.bd_card_contingency is on, a Bangladeshi workspace may move its subscription to the card rail — Stripe Billing
// on the team's Stripe account, issued by and settled to Lumetrix in USD, GST-free export only with evidence.

const bdBIN = "000123456-0101"

func (h *harness) plansOf(tid uuid.UUID) []PlanView {
	h.t.Helper()
	rec := h.do("GET", "/v1/billing/plans", h.token(tid), nil)
	testkit.Status(h.t, rec, 200)
	return testkit.JSON[struct {
		Data []PlanView `json:"data"`
	}](h.t, rec).Data
}

func planCode(ps []PlanView, code string) PlanView {
	for _, p := range ps {
		if p.Code == code {
			return p
		}
	}
	return PlanView{}
}

// bdBusiness declares the workspace a Bangladeshi business with its BIN (the export evidence).
func (h *harness) bdBusiness(tid uuid.UUID) {
	h.t.Helper()
	testkit.Status(h.t, h.do("PUT", "/v1/billing/tax-profile", h.token(tid), map[string]any{"legal_name": "Dhaka Threads Ltd",
		"address": "Banani, Dhaka", "tax_id": bdBIN, "business_status": StatusBusiness}), 200)
}

func (h *harness) auditCount(action string) int {
	h.t.Helper()
	n := 0
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action = $1`, action).Scan(&n)
	}); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *harness) cardCheckout(tid uuid.UUID, plan string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": plan, "provider": "stripe"})
}

func payNames(ps []PayProvider) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func holderRow(rep contracts.RevenueReport, holder, cur string) contracts.RevenueRow {
	for _, r := range rep.ByHolder {
		if r.Holder == holder && r.Currency == cur {
			return r
		}
	}
	return contracts.RevenueRow{}
}

func (h *harness) revenueBetween(from, to time.Time) contracts.RevenueReport {
	h.t.Helper()
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		h.t.Fatal(err)
	}
	rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: from, To: to})
	if err != nil {
		h.t.Fatal(err)
	}
	return rep
}

func problemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Code string         `json:"code"`
		Meta map[string]any `json:"meta"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Code
}

// Off by default: nothing changes for anyone — a Bangladeshi workspace never sees the card, a card request takes the
// usual path (refused as before) and creates nothing; an Australian workspace is unaffected even with the switch on.
func TestCardContingencyIsDormantByDefault(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	v := h.view(bd)
	if v.CardContingency != nil || !slices.Equal(payNames(v.PayProviders), []string{"bkash", "nagad"}) {
		t.Fatalf("dormant: card %+v providers %v", v.CardContingency, payNames(v.PayProviders))
	}
	for _, p := range h.plansOf(bd) {
		if p.Card != nil {
			t.Fatalf("card price while dormant: %+v", p)
		}
	}
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, http.StatusBadRequest) // unchanged: stripe is not a provider of the Bangladesh rail
	if s := h.sub(bd); s.ProviderCustomerID != "" || s.CheckoutRef != "" || s.Rail != countrypack.RailBkash || s.Contingency != "" {
		t.Fatalf("a dormant card request changed the subscription: %+v", s)
	}
	if len(h.invoices(bd)) != 0 || len(h.sim(payment.NameStripe).Customers()) != 0 {
		t.Fatal("a dormant card request created an invoice or a Stripe customer")
	}
	if det, ok := h.mod.Health(h.ctx).Details["bd_card_contingency"].(map[string]any); !ok || det["switch_global"] != false || det["blocked_by_counsel"] != false {
		t.Fatalf("health %+v", h.mod.Health(h.ctx).Details["bd_card_contingency"])
	}

	// the switch on globally: an Australian workspace is unaffected (its own Stripe rail, domestic GST, no marker)
	h.setFlag(nil, FlagBDCardContingency, true)
	au := h.tenant("AU", "AUD")
	if v := h.view(au); v.CardContingency != nil || !slices.Equal(payNames(v.PayProviders), []string{"stripe"}) {
		t.Fatalf("AU sees the contingency: %+v", v.CardContingency)
	}
	if p := planCode(h.plansOf(au), "growth"); p.Card != nil || p.Amount.Currency != "AUD" {
		t.Fatalf("AU plan %+v", p)
	}
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	s := h.sub(au)
	if s.Contingency != "" || s.Currency != "AUD" || s.Rail != countrypack.RailStripe {
		t.Fatalf("AU subscription %+v", s)
	}
	if _, err := h.sim(payment.NameStripe).Renew(h.ctx, s.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	inv := h.invoices(au)[0]
	if inv.Tax.Code != "GST10" || inv.Tax.Rule != ruleDomestic || slices.Contains(inv.Tax.Warnings, contingencyTaxWarning) {
		t.Fatalf("AU invoice tax %+v", inv.Tax)
	}
	// ...while the Bangladeshi workspace now sees the card offered
	if v := h.view(bd); v.CardContingency == nil || !v.CardContingency.Offered {
		t.Fatalf("BD under the switch: %+v", v.CardContingency)
	}
}

// End to end through the Stripe simulator: a Bangladeshi workspace (switch on for it only) pays by card; the
// subscription moves to the card rail; invoices are Lumetrix's, on the international sequence, GST-free export; revenue
// lands on Stripe · Lumetrix and reconciles; dunning is unchanged; switching off stops card changes but not the
// running subscription; when it ends the workspace returns to bKash / Nagad.
func TestCardContingencyBDWorkspacePaysByCard(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	bd := h.env.Tenant
	other := h.tenant("BD", "BDT")
	h.setFlag(&bd, FlagBDCardContingency, true)
	owner := h.token(bd)
	trialEnd := *h.view(bd).TrialEnd

	v := h.view(bd)
	cc := v.CardContingency
	if cc == nil || !cc.Offered || cc.Active || cc.Provider != "stripe" || cc.Currency != "USD" || cc.Issuer != "Lumetrix · Owletly team" ||
		cc.Holder != contracts.HolderLumetrix || !cc.Ready || cc.Mode != payment.ModeSimulator || cc.Reason != "" ||
		!strings.Contains(cc.Notice, "issued by Lumetrix · Owletly team.") || cc.NoticeBN == "" {
		t.Fatalf("card view %+v", cc)
	}
	// the card is not a way to pay a BDT invoice: the pay buttons stay the wallets
	if !slices.Equal(payNames(v.PayProviders), []string{"bkash", "nagad"}) {
		t.Fatalf("pay providers %v", payNames(v.PayProviders))
	}
	if h.view(other).CardContingency != nil {
		t.Fatal("the per-workspace switch leaked to another Bangladeshi workspace")
	}
	g := planCode(h.plansOf(bd), "growth")
	if g.Card == nil || g.Card.Amount.Minor != 3_900 || g.Card.Amount.Currency != "USD" || g.Card.Issuer != "Lumetrix · Owletly team" ||
		!g.Card.TaxReviewRequired || g.Amount.Currency != "BDT" {
		t.Fatalf("growth card price %+v", g.Card)
	}
	if f := planCode(h.plansOf(bd), "free"); f.Card != nil {
		t.Fatal("the free plan has no card price")
	}

	// evidence first: no business status → held for review; a business without its BIN → details required; nothing created
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, http.StatusUnprocessableEntity)
	if c := problemCode(t, rec); c != "tax_review_required" {
		t.Fatalf("no evidence: %s", c)
	}
	testkit.Status(t, h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"business_status": StatusBusiness}), 200)
	rec = h.cardCheckout(bd, "growth")
	if c := problemCode(t, rec); rec.Code != http.StatusUnprocessableEntity || c != "tax_profile_required" {
		t.Fatalf("no BIN: %d %s", rec.Code, c)
	}
	if s := h.sub(bd); s.ProviderCustomerID != "" || s.CheckoutRef != "" {
		t.Fatalf("a refused card checkout changed the subscription: %+v", s)
	}
	h.bdBusiness(bd)
	if g := planCode(h.plansOf(bd), "growth"); g.Card == nil || g.Card.TaxReviewRequired || g.Card.TaxLabel == "" {
		t.Fatalf("growth card price with evidence %+v", g.Card)
	}

	rec = h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	res := testkit.JSON[CheckoutResult](t, rec)
	if res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) || res.Invoice != nil {
		t.Fatalf("card checkout %+v", res)
	}
	if s := h.sub(bd); s.Rail != countrypack.RailBkash || s.Currency != "BDT" || s.ProviderCustomerID == "" || s.CheckoutRef == "" || s.Contingency != "" {
		t.Fatalf("before the verified subscription the workspace stays on its rail: %+v", s)
	}
	ss := h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != 14 {
		t.Fatalf("the rest of the Owletly trial: %d days", ss.TrialDays)
	}
	s := h.sub(bd)
	if s.Rail != countrypack.RailStripe || s.Collection != contracts.CollectionProviderManaged || s.Currency != "USD" || s.AmountMinor != 3_900 ||
		s.Contingency != ContingencyBDCard || s.Status != StatusTrialing || s.TrialEnd == nil || !s.TrialEnd.Equal(trialEnd) ||
		s.PlanCode != "growth" || s.ProviderSubscriptionID == "" {
		t.Fatalf("adopted %+v", s)
	}
	// the return link pulls the session on the card rail (nothing in the query is trusted)
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != "active" {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	v = h.view(bd)
	if v.Rail != countrypack.RailStripe || v.LegalIssuer != "Lumetrix · Owletly team" || v.CardContingency == nil || !v.CardContingency.Active ||
		!slices.Equal(payNames(v.PayProviders), []string{"stripe"}) || v.CollectionNotice != nil || !v.PortalAvailable {
		t.Fatalf("view on the card rail %+v", v)
	}
	if !slices.ContainsFunc(v.Notifications, func(n Notification) bool { return n.Kind == "card_contingency_started" }) {
		t.Fatalf("owner not told: %+v", v.Notifications)
	}
	if h.auditCount("billing.card_contingency.checkout") != 1 || h.auditCount("billing.card_contingency.adopted") != 1 {
		t.Fatal("contingency checkout / adoption not audited")
	}

	// Stripe renews: the invoice is Lumetrix's, on the international sequence, a GST-free export to a Bangladeshi business
	h.env.Clock.Set(trialEnd)
	stripeSim := h.sim(payment.NameStripe)
	if _, err := stripeSim.Renew(h.ctx, s.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	invs := h.invoices(bd)
	if len(invs) != 1 {
		t.Fatalf("invoices %+v", invs)
	}
	inv := invs[0]
	if !strings.HasPrefix(inv.Number, "OWL-INT-") || inv.Rail != countrypack.RailStripe || inv.Kind != KindProvider || inv.Currency != "USD" ||
		inv.AmountMinor != 3_900 || inv.Status != InvoicePaid || inv.LegalIssuer.Name != "Lumetrix · Owletly team" || accountOf(inv) != "stripe" {
		t.Fatalf("card invoice %+v", inv)
	}
	if inv.TaxStatus != TaxProvider || inv.TaxMinor != 0 || inv.Tax.Regime != "AU_GST" || inv.Tax.Code != "GST_EXPORT" || inv.Tax.Country != "AU" ||
		inv.Tax.Buyer.Country != "BD" || inv.Tax.Buyer.ID != bdBIN || inv.Tax.Rule != ruleForeign || !slices.Contains(inv.Tax.Warnings, contingencyTaxWarning) {
		t.Fatalf("card invoice tax %+v", inv.Tax)
	}
	if h.sub(bd).Status != StatusActive {
		t.Fatalf("after the first charge %+v", h.sub(bd))
	}
	// revenue: the Stripe account of the one holder, Lumetrix (ADR-0028); the levels reconcile
	rep := h.revenueBetween(trialEnd.Add(-time.Hour), trialEnd.Add(time.Hour))
	if a := accountRow(rep, "stripe", "USD"); a.Holder != contracts.HolderLumetrix || a.CollectedMinor != 3_900 || a.NetRevenueMinor != 3_900 {
		t.Fatalf("stripe account %+v", a)
	}
	if l := holderRow(rep, contracts.HolderLumetrix, "USD"); l.CollectedMinor != 3_900 {
		t.Fatalf("lumetrix holder %+v", l)
	}
	for _, r := range rep.ByHolder {
		if r.Holder != contracts.HolderLumetrix {
			t.Fatalf("a holder other than Lumetrix credited with a card payment: %+v", r)
		}
	}
	if !rep.Reconciliation.Balanced || rep.Reconciliation.Checked == 0 {
		t.Fatalf("reconciliation %+v", rep.Reconciliation)
	}
	mrr := false
	for _, m := range rep.MRR {
		if m.Holder == contracts.HolderLumetrix && m.Currency == "USD" && m.MRRMinor == 3_900 {
			mrr = true
		}
	}
	if !mrr {
		t.Fatalf("MRR %+v", rep.MRR)
	}

	// dunning is unchanged: a failed renewal → past_due; the provider's retry → active
	if _, err := stripeSim.Renew(h.ctx, s.ProviderSubscriptionID, payment.RenewFailed); err != nil {
		t.Fatal(err)
	}
	if st := h.sub(bd); st.Status != StatusPastDue || st.PastDueSince == nil {
		t.Fatalf("after a failed renewal %+v", st)
	}
	if _, err := stripeSim.Renew(h.ctx, s.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	if st := h.sub(bd); st.Status != StatusActive {
		t.Fatalf("after recovery %+v", st)
	}

	// the switch off: card plan changes stop at once; the running card subscription continues and can be cancelled
	owner = h.token(bd) // the clock moved past the first token's lifetime
	h.setFlag(&bd, FlagBDCardContingency, false)
	rec = h.do("POST", "/v1/billing/subscription/change-plan", owner, map[string]any{"plan_code": "scale"})
	if c := problemCode(t, rec); rec.Code != http.StatusServiceUnavailable || c != "card_contingency_off" {
		t.Fatalf("plan change with the switch off: %d %s", rec.Code, c)
	}
	if cv := h.view(bd).CardContingency; cv == nil || !cv.Active || cv.Offered || cv.Reason != cardReasonOff || !strings.Contains(cv.Notice, "closed") {
		t.Fatalf("view with the switch off %+v", cv)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", owner, nil), 200)
	if !h.sub(bd).CancelAtPeriodEnd {
		t.Fatal("cancel not mirrored")
	}
	if _, err := stripeSim.Renew(h.ctx, s.ProviderSubscriptionID, payment.RenewPaid); err != nil { // period end: deleted
		t.Fatal(err)
	}
	s = h.sub(bd)
	if s.Rail != countrypack.RailBkash || s.Collection != contracts.CollectionOwletlyManaged || s.Currency != "BDT" || s.Contingency != "" ||
		s.Status != StatusCancelled || s.PlanCode != "free" || s.ProviderSubscriptionID != "" || s.ProviderCustomerID == "" {
		t.Fatalf("back on the Bangladesh rail %+v", s)
	}
	// BUG-0572: the ended card checkout is forgotten, so the ops sync has nothing left to pull
	if s.CheckoutRef != "" || s.CheckoutSessionID != "" || s.CheckoutExpiresAt != nil {
		t.Fatalf("card checkout still remembered %+v", s)
	}
	if out, err := h.mod.RunAction(h.ctx, actionCall(ActionSyncFromStripe, &bd, `{}`)); err != nil || out.(map[string]any)["outcome"] != "nothing_to_sync" {
		t.Fatalf("sync after the return: %+v %v", out, err)
	}
	if v := h.view(bd); v.CardContingency != nil || !slices.Equal(payNames(v.PayProviders), []string{"bkash", "nagad"}) || v.LegalIssuer != "Lumetrix · Owletly team" {
		t.Fatalf("view back on the Bangladesh rail %+v", v)
	}
	if h.auditCount("billing.card_contingency.ended") != 1 {
		t.Fatal("return not audited")
	}
	// and the next purchase is a Bangladesh-rail BDT invoice on the Bangladesh sequence again
	res = testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	if res.Invoice == nil || !strings.HasPrefix(res.Invoice.Number, "OWL-BD-") || res.Invoice.Currency != "BDT" ||
		res.Invoice.LegalIssuer.Name != "Lumetrix · Owletly team" || res.Invoice.Tax.Code != "VAT15" {
		t.Fatalf("bKash purchase after the card %+v", res.Invoice)
	}
}

// bKash rejected Owletly: both wallets killed, a paying Bangladeshi workspace's renewal is overdue. With the contingency on
// it pays by card at once; the overdue BDT invoice is superseded (voided), dunning ends, and each settlement account
// keeps its own money in the revenue report (one holder, ADR-0028).
func TestCardContingencySupersedesAnOverdueBDTInvoice(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	began := h.env.Clock.Now()
	h.bdBusiness(bd)
	h.activate(bd, "growth")
	start := h.sub(bd).CurrentPeriodEnd
	h.env.Clock.Set(start)
	h.runDunning()
	h.env.Clock.Set(start.Add(48 * time.Hour))
	h.runDunning()
	if s := h.sub(bd); s.Status != StatusPastDue {
		t.Fatalf("overdue %+v", s)
	}
	h.setFlag(nil, FlagProviderBkash, false)
	h.setFlag(nil, FlagProviderNagad, false)
	var renewal Invoice
	for _, inv := range h.invoices(bd) {
		if inv.Kind == KindRenewal {
			renewal = inv
		}
	}
	rec := h.do("POST", "/v1/billing/invoices/"+renewal.ID.String()+"/pay", h.token(bd), nil)
	if c := problemCode(t, rec); rec.Code != http.StatusServiceUnavailable || c != "payment_provider_unavailable" {
		t.Fatalf("wallets killed: %d %s", rec.Code, c)
	}
	// without the contingency an unpaid workspace cannot change anything (unchanged)
	if rec := h.cardCheckout(bd, "growth"); rec.Code != http.StatusConflict {
		t.Fatalf("unpaid, contingency off: %d", rec.Code)
	}

	h.setFlag(nil, FlagBDCardContingency, true)
	rec = h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	ss := h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != 0 {
		t.Fatalf("an overdue period is not a trial: %d", ss.TrialDays)
	}
	s := h.sub(bd)
	if s.Status != StatusActive || s.PastDueSince != nil || s.Rail != countrypack.RailStripe || s.Contingency != ContingencyBDCard {
		t.Fatalf("after the card %+v", s)
	}
	var voided, card, purchase Invoice
	for _, inv := range h.invoices(bd) {
		switch inv.Kind {
		case KindRenewal:
			voided = inv
		case KindProvider:
			card = inv
		case KindSubscribe:
			purchase = inv
		}
	}
	if voided.Status != InvoiceVoid || voided.VoidReason != "superseded_by_card" || !strings.HasPrefix(voided.Number, "OWL-BD-") {
		t.Fatalf("overdue BDT invoice %+v", voided)
	}
	if card.Status != InvoicePaid || !strings.HasPrefix(card.Number, "OWL-INT-") || card.AmountMinor != 3_900 || card.Tax.Code != "GST_EXPORT" {
		t.Fatalf("card invoice %+v", card)
	}
	if purchase.Status != InvoicePaid || purchase.Rail != countrypack.RailBkash || accountOf(purchase) != "bkash" {
		t.Fatalf("the bKash purchase is untouched: %+v", purchase)
	}
	if ev := h.events(bd); count(ev, EventInvoiceVoided) != 1 {
		t.Fatalf("events %v", ev)
	}
	// BUG-0478: the payload is binding (D-054): the voided BDT invoice, as the event catalog says (reason superseded_by_card)
	if p := h.eventPayloads(bd, EventInvoiceVoided)[0]; p["invoice_id"] != voided.ID.String() || p["number"] != voided.Number ||
		p["status"] != InvoiceVoid || p["reason"] != "superseded_by_card" || p["rail"] != "bkash" || p["currency"] != "BDT" ||
		p["amount_minor"] != float64(voided.AmountMinor) || p["kind"] != KindRenewal {
		t.Fatalf("invoice.voided %v", p)
	} else {
		noPII(t, "invoice.voided", p)
	}
	rep := h.revenueBetween(began.Add(-time.Hour), h.env.Clock.Now().Add(time.Hour))
	if p := holderRow(rep, contracts.HolderLumetrix, "BDT"); p.CollectedMinor != 499_000 {
		t.Fatalf("BDT %+v", p)
	}
	if l := holderRow(rep, contracts.HolderLumetrix, "USD"); l.CollectedMinor != 3_900 {
		t.Fatalf("lumetrix %+v", l)
	}
	if !rep.Reconciliation.Balanced {
		t.Fatalf("reconciliation %+v", rep.Reconciliation)
	}
}

// A paid-up bKash period runs out first: the card subscription starts billing at its end.
func TestCardContingencyPaidUpPeriodRunsOutFirst(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	h.activate(bd, "closer")
	end := h.sub(bd).CurrentPeriodEnd
	h.setFlag(&bd, FlagBDCardContingency, true)
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	ss := h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	if want := remainingDays(h.env.Clock.Now(), end); ss.TrialDays != want || want < 28 {
		t.Fatalf("trial %d, want %d", ss.TrialDays, want)
	}
	if s := h.sub(bd); s.Rail != countrypack.RailStripe || s.PlanCode != "growth" || s.Status != StatusTrialing {
		t.Fatalf("%+v", s)
	}
	for _, inv := range h.invoices(bd) {
		if inv.Status == InvoiceVoid {
			t.Fatalf("a paid period's invoice was voided: %+v", inv)
		}
	}
}

// A merchant who opened two card checkouts and paid the OLDER one is charged by Stripe: that subscription is adopted
// (money is never dropped), and the unpaid newer session changes nothing.
func TestCardContingencyOlderCheckoutPaidIsAdopted(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	h.setFlag(&bd, FlagBDCardContingency, true)
	first := testkit.JSON[CheckoutResult](t, h.cardCheckout(bd, "growth"))
	ref1 := h.sub(bd).CheckoutRef
	second := testkit.JSON[CheckoutResult](t, h.cardCheckout(bd, "scale"))
	if h.sub(bd).CheckoutRef == ref1 || first.NextAction.URL == second.NextAction.URL {
		t.Fatal("two checkouts expected")
	}
	h.complete(payment.NameStripe, first.NextAction.URL, payment.OutcomeApprove)
	s := h.sub(bd)
	if s.Rail != countrypack.RailStripe || s.Contingency != ContingencyBDCard || s.PlanCode != "growth" || s.ProviderSubscriptionID == "" {
		t.Fatalf("the paid older checkout was not adopted: %+v", s)
	}
}

// Live mode: refused without counsel's clearance (hidden, 503, logged); with it the checkout runs and its audit record
// carries the counsel warning.
func TestCardContingencyLiveModeNeedsCounselClearance(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	h.s.integrationsLive = func() bool { return true }
	h.setSettings(map[string]any{"mode": ModeLive})
	h.setFlag(nil, FlagLiveMode, true)
	h.setFlag(nil, FlagBDCardContingency, true)
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	gate, ok := b.(interface {
		CardContingencyGate(context.Context) (bool, bool, string, error)
	})
	if !ok {
		t.Fatal("billing's port must offer CardContingencyGate")
	}
	if live, cleared, warn, err := gate.CardContingencyGate(h.ctx); err != nil || !live || cleared || !strings.Contains(warn, "P1-16") {
		t.Fatalf("gate live=%v cleared=%v %v", live, cleared, err)
	}
	if v := h.view(bd); v.CardContingency != nil {
		t.Fatalf("offered in live mode without counsel: %+v", v.CardContingency)
	}
	if p := planCode(h.plansOf(bd), "growth"); p.Card != nil {
		t.Fatal("card price in live mode without counsel")
	}
	rec := h.cardCheckout(bd, "growth")
	if c := problemCode(t, rec); rec.Code != http.StatusServiceUnavailable || c != "provider_disabled" || !strings.Contains(rec.Body.String(), cardReasonCounsel) {
		t.Fatalf("live without counsel: %d %s", rec.Code, rec.Body)
	}
	if s := h.sub(bd); s.ProviderCustomerID != "" || s.CheckoutRef != "" {
		t.Fatalf("refused checkout changed the subscription %+v", s)
	}
	if det := h.mod.Health(h.ctx).Details["bd_card_contingency"].(map[string]any); det["blocked_by_counsel"] != true || det["live"] != true {
		t.Fatalf("health %+v", det)
	}
	d, err := b.(interface {
		CardContingencyDetail(context.Context) (map[string]any, error)
	}).CardContingencyDetail(h.ctx)
	if err != nil || d["blocked_by_counsel"] != true || d["currency"] != "USD" || d["holder"] != contracts.HolderLumetrix || d["counsel_warning"] != CounselWarning {
		t.Fatalf("detail %+v %v", d, err)
	}

	h.setSettings(map[string]any{"bd_card_contingency_counsel_cleared": true})
	if live, cleared, _, _ := gate.CardContingencyGate(h.ctx); !live || !cleared {
		t.Fatal("cleared not reported")
	}
	if v := h.view(bd); v.CardContingency == nil || !v.CardContingency.Offered {
		t.Fatalf("cleared: %+v", v.CardContingency)
	}
	testkit.Status(t, h.cardCheckout(bd, "growth"), 200)
	var after []byte
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT after FROM platform.audit_log WHERE action = 'billing.card_contingency.checkout'`).Scan(&after)
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "counsel_warning") || !strings.Contains(string(after), `"live": true`) && !strings.Contains(string(after), `"live":true`) {
		t.Fatalf("audit %s", after)
	}
}

// Stripe does not order its events: the first invoice can arrive before the subscription events. The pending
// contingency checkout is adopted first, so the invoice is mirrored on the card rail (never ignored and lost).
func TestCardContingencyFirstInvoiceBeforeSubscriptionEvents(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	owner := h.token(bd)
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "free"}), 200) // no trial left
	h.setFlag(&bd, FlagBDCardContingency, true)
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	sim := h.sim(payment.NameStripe)
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return nil }) // deliveries lost
	ss := h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != 0 || h.sub(bd).Rail != countrypack.RailBkash {
		t.Fatalf("trial %d, sub %+v", ss.TrialDays, h.sub(bd))
	}
	h.env.Deps.Integr.SetPaymentDeliverer(h.deliver)
	var order []string
	var invoicePaid string
	for _, d := range sim.Deliveries() {
		if d.Owner != payment.OwnerBilling || d.Event.TenantID != bd {
			continue
		}
		order = append(order, d.ID)
		if d.Event.Type == payment.EventInvoicePaid {
			invoicePaid = d.ID
		}
	}
	if invoicePaid == "" || len(order) != 3 {
		t.Fatalf("deliveries %v", order)
	}
	if err := sim.Redeliver(h.ctx, invoicePaid); err != nil { // the invoice first
		t.Fatal(err)
	}
	s := h.sub(bd)
	if s.Rail != countrypack.RailStripe || s.Contingency != ContingencyBDCard || s.Status != StatusActive {
		t.Fatalf("not adopted from the invoice event: %+v", s)
	}
	invs := h.invoices(bd)
	if len(invs) != 1 || invs[0].Status != InvoicePaid || !strings.HasPrefix(invs[0].Number, "OWL-INT-") {
		t.Fatalf("first invoice %+v", invs)
	}
	for _, id := range order { // the late subscription events change nothing; the invoice replay is a duplicate
		if err := sim.Redeliver(h.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.invoices(bd)) != 1 || h.sub(bd).ProviderSubscriptionID != s.ProviderSubscriptionID {
		t.Fatal("redelivery changed the picture")
	}
}

// syncFromStripe runs the ops action billing.sync_from_stripe for a workspace: its outcome and the subscription after it.
func (h *harness) syncFromStripe(tid uuid.UUID) (string, Subscription) {
	h.t.Helper()
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionSyncFromStripe, &tid, `{}`))
	if err != nil {
		h.t.Fatal(err)
	}
	m := out.(map[string]any)
	return m["outcome"].(string), m["subscription"].(Subscription)
}

// withoutWebhooks runs fn with every payment webhook delivery lost.
func (h *harness) withoutWebhooks(fn func()) {
	h.env.Deps.Integr.SetPaymentDeliverer(func(context.Context, string, []byte, http.Header) error { return nil })
	defer h.env.Deps.Integr.SetPaymentDeliverer(h.deliver)
	fn()
}

// providerStatus is a provider subscription's status in the simulator ("" when it has none of that id).
func providerStatus(sim *payment.Simulator, id string) string {
	for _, ps := range sim.Subscriptions() {
		if ps.ID == id {
			return ps.Status
		}
	}
	return ""
}

// BUG-0572: every webhook of a card checkout is lost and the merchant never opens the return link. The ops sync action
// pulls the remembered checkout session and adopts its subscription (it used to answer nothing_to_sync, since no
// provider subscription id is stored before adoption): a Bangladesh card contingency checkout, then a plan change
// through a new card checkout of the same workspace, and a first card checkout.
func TestSyncFromStripeAdoptsAnUnadoptedContingencyCheckout(t *testing.T) {
	h := newHarness(t)
	syncNow := h.syncFromStripe

	bd := h.env.Tenant
	h.bdBusiness(bd)
	h.setFlag(&bd, FlagBDCardContingency, true)
	trialEnd := *h.view(bd).TrialEnd
	if h.summary(bd).CheckoutPending {
		t.Fatal("checkout pending before any checkout")
	}
	rec := h.cardCheckout(bd, "growth")
	testkit.Status(t, rec, 200)
	// the session is remembered for the sync, never as a reusable plan checkout (no URL, no amount)
	if s := h.sub(bd); s.CheckoutSessionID == "" || s.CheckoutURL != "" || s.CheckoutAmountMinor != 0 || s.Rail != countrypack.RailBkash {
		t.Fatalf("contingency checkout %+v", s)
	}
	// BUG-0991: the summary ops reads (GET /ops/v1/tenants/{id}/billing) says a card checkout waits to be adopted, so the
	// tenant panel offers "Sync from Stripe" although the workspace is still on its wallet rail
	if sum := h.summary(bd); !sum.CheckoutPending || sum.Rail != countrypack.RailBkash {
		t.Fatalf("summary of the open contingency checkout %+v", sum)
	}
	// not paid yet: pending, nothing adopted
	if out, s := syncNow(bd); out != resultPending || s.Rail != countrypack.RailBkash || s.ProviderSubscriptionID != "" {
		t.Fatalf("sync before payment: %s %+v", out, s)
	}
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if s := h.sub(bd); s.Rail != countrypack.RailBkash || s.ProviderSubscriptionID != "" {
		t.Fatalf("adopted without a webhook: %+v", s)
	}
	out, s := syncNow(bd)
	if out != "active" || s.Rail != countrypack.RailStripe || s.Collection != contracts.CollectionProviderManaged ||
		s.Contingency != ContingencyBDCard || s.ProviderSubscriptionID == "" || s.PlanCode != "growth" || s.Status != StatusTrialing ||
		s.TrialEnd == nil || !s.TrialEnd.Equal(trialEnd) {
		t.Fatalf("sync after the lost webhooks: %s %+v", out, s)
	}
	if h.auditCount("billing.card_contingency.adopted") != 1 {
		t.Fatal("adoption not audited")
	}
	if sum := h.summary(bd); sum.CheckoutPending || sum.Rail != countrypack.RailStripe { // BUG-0991: adopted, nothing pending
		t.Fatalf("summary after adoption %+v", sum)
	}
	// adopted: the sync now mirrors the subscription itself
	if out, again := syncNow(bd); (out != "unchanged" && out != "mirrored") || again.ProviderSubscriptionID != s.ProviderSubscriptionID ||
		again.Rail != countrypack.RailStripe {
		t.Fatalf("second sync: %s %+v", out, again)
	}

	// a plan change on the card rail is a new checkout replacing the running subscription. Unpaid, the sync mirrors the
	// stored subscription; paid with every webhook lost, the sync adopts the replacement and cancels the old one (it used
	// to mirror the old one only, so the replacement was never adopted and the card was billed for both)
	rec = h.do("POST", "/v1/billing/subscription/change-plan", h.token(bd), map[string]any{"plan_code": "scale"})
	testkit.Status(t, rec, 200)
	if out, s2 := syncNow(bd); out == "active" || s2.ProviderSubscriptionID != s.ProviderSubscriptionID || s2.PlanCode != "growth" {
		t.Fatalf("sync before the plan change is paid: %s %+v", out, s2)
	}
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if s2 := h.sub(bd); s2.ProviderSubscriptionID != s.ProviderSubscriptionID || s2.PlanCode != "growth" {
		t.Fatalf("plan change adopted without a webhook: %+v", s2)
	}
	out, changed := syncNow(bd)
	if out != "active" || changed.ProviderSubscriptionID == s.ProviderSubscriptionID || changed.PlanCode != "scale" ||
		changed.Rail != countrypack.RailStripe || changed.Contingency != ContingencyBDCard {
		t.Fatalf("sync after the plan change's lost webhooks: %s %+v", out, changed)
	}
	if st := providerStatus(h.sim(payment.NameStripe), s.ProviderSubscriptionID); st != payment.SubscriptionCanceled {
		t.Fatalf("the replaced card subscription is still %q", st)
	}
	if out, again := syncNow(bd); out == "active" || again.ProviderSubscriptionID != changed.ProviderSubscriptionID || again.PlanCode != "scale" {
		t.Fatalf("sync after the plan change: %s %+v", out, again)
	}

	// a first card checkout on the Stripe rail is recovered the same way
	au := h.tenant("AU", "AUD")
	rec = h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.withoutWebhooks(func() {
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	})
	if h.sub(au).ProviderSubscriptionID != "" {
		t.Fatal("adopted without a webhook")
	}
	if !h.summary(au).CheckoutPending {
		t.Fatal("BUG-0991: the unadopted first card checkout is not pending")
	}
	if out, s := syncNow(au); out != "active" || s.ProviderSubscriptionID == "" || s.PlanCode != "growth" || s.Rail != countrypack.RailStripe {
		t.Fatalf("Stripe-rail sync after the lost webhooks: %s %+v", out, s)
	}
	if h.summary(au).CheckoutPending {
		t.Fatal("BUG-0991: still pending after adoption")
	}
}

// summary is the subscription summary other modules and ops read (contracts.Billing).
func (h *harness) summary(tid uuid.UUID) contracts.SubscriptionSummary {
	h.t.Helper()
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		h.t.Fatal(err)
	}
	sum, err := b.Subscription(h.ctx, tid)
	if err != nil {
		h.t.Fatal(err)
	}
	return sum
}

// BUG-0572 (review): the sync pulled the latest checkout only while no provider subscription was stored, so a workspace
// still storing an older one never had its paid checkout adopted. On the Stripe rail, with every webhook lost: a plan
// change through a new checkout (its old subscription stayed billed), and a new card plan after a cancelled one (the
// sync mirrored the cancelled one). A checkout whose subscription was adopted and has since been cancelled is never
// reported or adopted again.
func TestSyncFromStripeAdoptsTheLatestCheckoutOverAStoredSubscription(t *testing.T) {
	h := newHarness(t)
	stripeSim := h.sim(payment.NameStripe)
	au := h.tenant("AU", "AUD")
	pay := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		testkit.Status(t, rec, 200)
		h.withoutWebhooks(func() {
			h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
		})
	}
	rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove) // adopted by its webhook
	first := h.sub(au)
	if first.ProviderSubscriptionID == "" || first.CheckoutSessionID == "" || first.PlanCode != "growth" {
		t.Fatalf("first card plan %+v", first)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.ProviderSubscriptionID != first.ProviderSubscriptionID {
		t.Fatalf("sync of an adopted checkout: %s %+v", out, s)
	}

	// a plan change through a new checkout, paid with every webhook lost
	pay(h.do("POST", "/v1/billing/subscription/change-plan", h.token(au), map[string]any{"plan_code": "scale"}))
	if s := h.sub(au); s.ProviderSubscriptionID != first.ProviderSubscriptionID || s.PlanCode != "growth" {
		t.Fatalf("plan change adopted without a webhook: %+v", s)
	}
	out, changed := h.syncFromStripe(au)
	if out != "active" || changed.ProviderSubscriptionID == first.ProviderSubscriptionID || changed.PlanCode != "scale" ||
		changed.AmountMinor != 17_900 {
		t.Fatalf("sync after the plan change's lost webhooks: %s %+v", out, changed)
	}
	if st := providerStatus(stripeSim, first.ProviderSubscriptionID); st != payment.SubscriptionCanceled {
		t.Fatalf("the replaced subscription is still %q", st)
	}

	// cancelled at the period end: the remembered checkout's subscription is the stored, cancelled one
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/cancel", h.token(au), nil), 200)
	if _, err := stripeSim.Renew(h.ctx, changed.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	ended := h.sub(au)
	if ended.Status != StatusCancelled || ended.ProviderSubscriptionID != changed.ProviderSubscriptionID || ended.CheckoutSessionID == "" {
		t.Fatalf("after the cancellation %+v", ended)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.Status != StatusCancelled || s.ProviderSubscriptionID != changed.ProviderSubscriptionID {
		t.Fatalf("sync of a cancelled card plan: %s %+v", out, s)
	}

	// a new card plan after the cancelled one, paid with every webhook lost
	pay(h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"}))
	if s := h.sub(au); s.Status != StatusCancelled || s.ProviderSubscriptionID != changed.ProviderSubscriptionID {
		t.Fatalf("new card plan adopted without a webhook: %+v", s)
	}
	out, again := h.syncFromStripe(au)
	if out != "active" || again.ProviderSubscriptionID == changed.ProviderSubscriptionID || again.PlanCode != "growth" ||
		again.Status != StatusActive || h.tenantRow(au).Plan != "growth" {
		t.Fatalf("sync after the new plan's lost webhooks: %s %+v", out, again)
	}
	if out, s := h.syncFromStripe(au); out == "active" || s.ProviderSubscriptionID != again.ProviderSubscriptionID {
		t.Fatalf("second sync: %s %+v", out, s)
	}
}

// The real Stripe adapter against a fake Stripe: the contingency checkout is a subscription Checkout Session on the
// TEAM's account (no Stripe-Account header), in USD, collecting the billing address, marked as the contingency, with
// the 0 % export tax rate; card data never appears in a request.
func TestCardContingencyStripeRequestShapes(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	fs := newFakeStripe(t)
	bd := h.env.Tenant
	hub := h.s.resolve
	h.s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		if name != payment.NameStripe {
			return hub(name, creds)
		}
		f, _ := payment.Lookup(payment.NameStripe)
		return f(ikit.Config{Name: name, Credentials: creds, Clock: h.env.Clock, HTTP: fs.srv.Client()})
	}
	h.setSettings(map[string]any{"stripe": map[string]any{"secret_key": "sk_test_billing", "webhook_secret": whsec, "base_url": fs.srv.URL}})
	h.bdBusiness(bd)
	h.setFlag(&bd, FlagBDCardContingency, true)
	testkit.Status(t, h.cardCheckout(bd, "growth"), 200)
	cust, ok := fs.find("POST", "/v1/customers")
	if !ok || cust.Account != "" || cust.Form.Get("metadata[owletly_contingency]") != ContingencyBDCard || cust.Form.Get("metadata[owletly_country]") != "BD" {
		t.Fatalf("customer %+v", cust)
	}
	cs, ok := fs.find("POST", "/v1/checkout/sessions")
	f := cs.Form
	if !ok || cs.Account != "" || f.Get("mode") != "subscription" || f.Get("line_items[0][price_data][currency]") != "usd" ||
		f.Get("line_items[0][price_data][unit_amount]") != "3900" || f.Get("billing_address_collection") != "required" ||
		f.Get("metadata[owletly_contingency]") != ContingencyBDCard || f.Get("subscription_data[metadata][owletly_contingency]") != ContingencyBDCard ||
		f.Get("subscription_data[metadata][owletly_country]") != "BD" || f.Get("subscription_data[trial_period_days]") != "14" ||
		f.Get("line_items[0][tax_rates][0]") == "" || cs.Auth != "Bearer sk_test_billing" {
		t.Fatalf("checkout session %+v", cs)
	}
	for k := range f {
		if strings.Contains(strings.ToLower(k), "card") {
			t.Fatalf("card data in a Stripe request: %s", k)
		}
	}
	tr, ok := fs.find("POST", "/v1/tax_rates")
	if !ok || tr.Form.Get("percentage") != "0" || tr.Form.Get("country") != "AU" || tr.Form.Get("metadata[owletly_tax_key]") != "AU_GST:GST_EXPORT:0:exclusive" {
		t.Fatalf("export tax rate %+v", tr)
	}
}
