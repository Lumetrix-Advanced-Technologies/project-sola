package billing

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Flow A in Bangladesh (founders, 2026-12-02): a Bangladeshi workspace pays its Owletly invoice by bKash or Nagad, its
// choice at pay time. Both are Lumetrix's settlement accounts (ADR-0028), enabled by default, each ready once its platform
// credentials are configured (here: simulator mode); kill flags per provider.

// revenueNow is the revenue report over the hour around now.
func (h *harness) revenueNow(q contracts.RevenueQuery) contracts.RevenueReport {
	h.t.Helper()
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		h.t.Fatal(err)
	}
	now := h.env.Clock.Now()
	q.From, q.To = now.Add(-time.Hour), now.Add(time.Hour)
	rep, err := b.Revenue(h.ctx, q)
	if err != nil {
		h.t.Fatal(err)
	}
	return rep
}

func accountRow(rep contracts.RevenueReport, account, cur string) contracts.RevenueRow {
	for _, r := range rep.ByAccount {
		if r.Account == account && r.Currency == cur {
			return r
		}
	}
	return contracts.RevenueRow{}
}

func TestBDWorkspacesChooseBkashOrNagad(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	v := h.view(tid)
	if len(v.PayProviders) != 2 || v.PayProviders[0].Name != "bkash" || !v.PayProviders[0].Default || v.PayProviders[1].Name != "nagad" ||
		!v.PayProviders[1].Usable || !v.PayProviders[1].Ready || v.PayProviders[1].Holder != "" || // never sent to merchants (B-01)
		v.PayProviders[1].HolderEntity != "Lumetrix · Owletly team" || v.PayProviders[1].Mode != payment.ModeSimulator {
		t.Fatalf("BD pay providers %+v", v.PayProviders)
	}
	// B-01 (review 2026-12-11 re-check): the internal holder never reaches a merchant in any field, not only "holder"
	// (the subscription's issuer carried "entity":"patiHash")
	if raw := h.do("GET", "/v1/billing/subscription", h.token(tid), nil).Body.String(); strings.Contains(strings.ToLower(raw), "patihash") {
		t.Fatalf("the subscription a Bangladeshi merchant reads names patiHash: %s", raw)
	}
	if v.CollectionNotice == nil || !slices.Equal(v.CollectionNotice.Providers, []string{"bkash", "nagad"}) ||
		!strings.Contains(v.CollectionNotice.Text, "bKash or Nagad") {
		t.Fatalf("notice %+v", v.CollectionNotice)
	}
	// the international rail: Stripe (Lumetrix) only, no wallet notice
	au := h.view(h.tenant("AU", "AUD"))
	if len(au.PayProviders) != 1 || au.PayProviders[0].Name != "stripe" || au.PayProviders[0].Holder != "" || au.CollectionNotice != nil {
		t.Fatalf("AU pay providers %+v %+v", au.PayProviders, au.CollectionNotice)
	}

	owner := h.token(tid)
	// another rail's provider is refused before anything is issued
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer", "provider": "stripe"})
	testkit.Status(t, rec, http.StatusBadRequest)
	if len(h.invoices(tid)) != 0 {
		t.Fatal("an invoice was issued for a refused provider")
	}
	// the Nagad kill flag for this workspace: Nagad is no longer offered, an explicit choice is refused (503)
	h.setFlag(&tid, FlagProviderNagad, false)
	v = h.view(tid)
	if v.PayProviders[1].Enabled || v.PayProviders[1].Usable || v.PayProviders[1].Reason != payReasonKilled ||
		!slices.Equal(v.CollectionNotice.Providers, []string{"bkash"}) {
		t.Fatalf("Nagad killed: %+v %+v", v.PayProviders, v.CollectionNotice)
	}
	rec = h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer", "provider": "nagad"})
	if testkit.Status(t, rec, http.StatusServiceUnavailable); testkit.ProblemCode(rec) != "provider_disabled" {
		t.Fatalf("killed Nagad %s", rec.Body)
	}
	// both killed: nothing can collect, refused before an invoice is issued
	h.setFlag(&tid, FlagProviderBkash, false)
	rec = h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"})
	if testkit.Status(t, rec, http.StatusServiceUnavailable); testkit.ProblemCode(rec) != "payment_provider_unavailable" {
		t.Fatalf("both killed %s", rec.Body)
	}
	if len(h.invoices(tid)) != 0 {
		t.Fatal("an invoice was issued with no usable provider")
	}
	// bKash killed, Nagad back: the default choice falls to Nagad
	h.setFlag(&tid, FlagProviderNagad, true)
	rec = h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"})
	testkit.Status(t, rec, http.StatusOK)
	res := testkit.JSON[CheckoutResult](t, rec)
	if res.Invoice == nil || res.Invoice.Account != "nagad" || res.Invoice.Provider != "nagad" {
		t.Fatalf("fallback to Nagad %+v", res.Invoice)
	}
	// B-01: the invoice's issuer as a merchant reads it names the public issuer only (its "entity" was served too);
	// the stored snapshot keeps the legal entity for the operators' records
	for _, raw := range []string{rec.Body.String(), h.do("GET", "/v1/billing/invoices", owner, nil).Body.String(),
		h.do("GET", "/v1/billing/invoices/"+res.Invoice.ID.String(), owner, nil).Body.String()} {
		if strings.Contains(strings.ToLower(raw), "patihash") || !strings.Contains(raw, "Lumetrix · Owletly team") {
			t.Fatalf("an invoice a Bangladeshi merchant reads names patiHash (or no issuer): %s", raw)
		}
	}
	var entity string
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT coalesce(legal_issuer->>'entity','') FROM billing.invoices WHERE id=$1`, res.Invoice.ID).Scan(&entity)
	}); err != nil || entity != "Lumetrix" {
		t.Fatalf("the invoice snapshot's legal entity is not the one issuer's legal name (ADR-0028): %q (%v)", entity, err)
	}
	// the operator can still settle it by hand into either wallet account, never into Stripe
	tidp := tid
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionMarkInvoicePaid, &tidp,
		`{"invoice_id":"`+res.Invoice.ID.String()+`","reference":"NGD-TRX-9","account":"stripe"}`)); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("mark paid into Stripe: %v", err)
	}
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionMarkInvoicePaid, &tidp,
		`{"invoice_id":"`+res.Invoice.ID.String()+`","reference":"BKS-TRX-9","account":"bkash"}`)); err != nil {
		t.Fatal(err)
	}
	if inv, _ := h.s.readInvoice(h.ctx, tid, res.Invoice.ID); inv.Status != InvoicePaid || accountOf(inv) != "bkash" {
		t.Fatalf("manually paid %+v", inv)
	}
	if r := accountRow(h.revenueNow(contracts.RevenueQuery{}), "bkash", "BDT"); r.CollectedMinor != 149_000 || r.Holder != contracts.HolderLumetrix {
		t.Fatalf("manual payment counted on %+v", r)
	}
}

func TestNagadPaysIntoOwletlyNagadAccount(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	owner := h.token(tid)
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer", "provider": "Nagad"})
	testkit.Status(t, rec, http.StatusOK)
	res := testkit.JSON[CheckoutResult](t, rec)
	if res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) || res.Invoice.Account != "nagad" ||
		res.Invoice.LegalIssuer.Name != "Lumetrix · Owletly team" || !strings.HasPrefix(res.Invoice.Number, "OWL-BD-") ||
		res.Invoice.PayURLs["nagad"] != res.Invoice.PayURL+"?provider=nagad" || res.Invoice.PayURLs["bkash"] == "" {
		t.Fatalf("Nagad checkout %+v", res)
	}
	// the payer approves on the Nagad TEST page; Nagad sends the payer back with ?payment_ref_id=&status=Success
	ss := h.complete(payment.NameNagad, res.NextAction.URL, payment.OutcomeApprove)
	if !strings.Contains(ss.RedirectURL, "/public/v1/billing/return/") || !strings.Contains(ss.RedirectURL, "payment_ref_id=") ||
		!strings.Contains(ss.RedirectURL, "status=Success") {
		t.Fatalf("redirect %s", ss.RedirectURL)
	}
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != resultPaid {
		t.Fatalf("return %d %s", ret.Code, ret.Header().Get("Location"))
	}
	sub := h.sub(tid)
	inv, _ := h.s.readInvoice(h.ctx, tid, res.Invoice.ID)
	if sub.Status != StatusActive || sub.PlanCode != "closer" || inv.Status != InvoicePaid || inv.Provider != "nagad" || inv.PaymentRef == "" {
		t.Fatalf("after Nagad payment %+v %+v", sub, inv)
	}
	// the unsigned Nagad hook only pulls: a forged "Success" for an unknown payment changes nothing
	retTok := pathAfter(t, strings.SplitN(ss.RedirectURL, "?", 2)[0], "/public/v1/billing/return/")
	rec = h.do("GET", "/hooks/billing/nagad?t="+retTok+"&payment_ref_id=forged-123&status=Success", "", nil)
	testkit.Status(t, rec, http.StatusOK)
	if ev := h.events(tid); count(ev, EventInvoicePaid) != 1 {
		t.Fatalf("events %v", ev)
	}
	// revenue: the payment is on the Nagad account, the holder (Lumetrix) is bKash + Nagad, and the levels reconcile
	rep := h.revenueNow(contracts.RevenueQuery{})
	ng := accountRow(rep, "nagad", "BDT")
	if ng.CollectedMinor != 149_000 || ng.Holder != contracts.HolderLumetrix || ng.AccountLabel != "Nagad merchant account" ||
		ng.PaidInvoices != 1 || accountRow(rep, "bkash", "BDT").CollectedMinor != 0 {
		t.Fatalf("Nagad account %+v (all %+v)", ng, rep.ByAccount)
	}
	if len(rep.ByHolder) != 1 || rep.ByHolder[0].Holder != contracts.HolderLumetrix || rep.ByHolder[0].RevenueFigures != ng.RevenueFigures ||
		!rep.Reconciliation.Balanced {
		t.Fatalf("holder %+v reconciliation %+v", rep.ByHolder, rep.Reconciliation)
	}
	// the account filter (and the legacy ?holder=<account>) narrows to one account
	if r := h.revenueNow(contracts.RevenueQuery{Holder: "bkash"}); len(r.ByAccount) != 0 {
		t.Fatalf("bKash-only report %+v", r.ByAccount)
	}
	// a refund of a Nagad payment is recorded (made in the Nagad merchant panel): no bKash window, a Nagad warning
	in, _ := json.Marshal(RefundInput{InvoiceID: inv.ID, AmountMinor: 49_000, Reference: "NGD-RFD-1", Reason: "goodwill credit"})
	out, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in)))
	if err != nil {
		t.Fatal(err)
	}
	cn := out.(CreditNote)
	if cn.Account != "nagad" || len(cn.Tax.Warnings) == 0 || !strings.Contains(cn.Tax.Warnings[0], "Nagad merchant panel") {
		t.Fatalf("Nagad credit note %+v", cn)
	}
	got := testkit.JSON[Invoice](t, h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), owner, nil))
	if len(got.CreditNotes) != 1 || got.CreditNotes[0].Account != "nagad" || got.Account != "nagad" {
		t.Fatalf("invoice credit notes %+v", got.CreditNotes)
	}
	if ng := accountRow(h.revenueNow(contracts.RevenueQuery{}), "nagad", "BDT"); ng.RefundedMinor != 49_000 || ng.Refunds != 1 {
		t.Fatalf("Nagad refund on the account %+v", ng)
	}
	// Nagad's refund window is enforced only once an operator sets one
	h.setSettings(map[string]any{"nagad": map[string]any{"refund_window_days": 30, "max_payment_minor": 0, "verified_by_adviser": false, "source_note": "test"}})
	h.env.Clock.Advance(31 * 24 * time.Hour)
	in, _ = json.Marshal(RefundInput{InvoiceID: inv.ID, AmountMinor: 1_000, Reference: "NGD-RFD-2", Reason: "goodwill credit"})
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in))); apperr.From(err).Code != "refund_window_passed" {
		t.Fatalf("late Nagad refund: %v", err)
	}
	in, _ = json.Marshal(RefundInput{InvoiceID: inv.ID, AmountMinor: 1_000, Reference: "BANK-RFD-2", Reason: "goodwill credit", OffPlatform: true})
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in))); err != nil {
		t.Fatalf("off-platform refund: %v", err)
	}
}

func TestNagadDeclineThenBkashAndALateNagadCapture(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	owner := h.token(tid)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth", "provider": "nagad"}))
	// declined on Nagad: Nagad still sends the payer back (status=Aborted); the pull records the failure
	ss := h.complete(payment.NameNagad, res.NextAction.URL, payment.OutcomeDecline)
	if !strings.Contains(ss.RedirectURL, "status=Aborted") {
		t.Fatalf("decline redirect %s", ss.RedirectURL)
	}
	ret := h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if r := queryParam(t, ret.Header().Get("Location"), "result"); r != resultFailed && r != resultIgnored {
		t.Fatalf("decline return %s", ret.Header().Get("Location"))
	}
	if s := h.sub(tid); s.Status != StatusTrialing {
		t.Fatalf("declined payment changed the subscription %+v", s)
	}
	if ev := h.events(tid); count(ev, EventPaymentFailed) != 1 {
		t.Fatalf("events %v", ev)
	}
	// the payer tries Nagad again (a fresh attempt), then switches to bKash before finishing it
	rec := h.do("POST", "/v1/billing/invoices/"+res.Invoice.ID.String()+"/pay?provider=nagad", owner, nil)
	testkit.Status(t, rec, http.StatusOK)
	nagadPage := testkit.JSON[PayResult](t, rec).NextAction.URL
	rec = h.do("POST", "/v1/billing/invoices/"+res.Invoice.ID.String()+"/pay", owner, map[string]any{"provider": "bkash"})
	testkit.Status(t, rec, http.StatusOK)
	pay := testkit.JSON[PayResult](t, rec)
	if pay.NextAction.URL == nagadPage || pay.Invoice.Account != "bkash" || pay.Invoice.PaymentAttempts < 3 {
		t.Fatalf("switch to bKash %+v", pay)
	}
	// choosing the same provider again reuses its open attempt
	again := testkit.JSON[PayResult](t, h.do("POST", "/v1/billing/invoices/"+res.Invoice.ID.String()+"/pay", owner, map[string]any{"provider": "bkash"}))
	if again.NextAction.URL != pay.NextAction.URL {
		t.Fatal("same-provider attempt not reused")
	}
	// the public pay link carries the choice too (?provider=)
	tok := pathAfter(t, res.Invoice.PayURL, "/public/v1/billing/pay/")
	if rec := h.do("GET", "/public/v1/billing/pay/"+tok+"?provider=paypal", "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("pay link with an unknown provider %d", rec.Code)
	}
	h.complete(payment.NameBkash, pay.NextAction.URL, payment.OutcomeApprove)
	inv, _ := h.s.readInvoice(h.ctx, tid, res.Invoice.ID)
	if inv.Status != InvoicePaid || accountOf(inv) != "bkash" || h.sub(tid).Status != StatusActive {
		t.Fatalf("paid by bKash %+v", inv)
	}
	// ... and then completes the Nagad page as well: Nagad captured the money, the invoice is already paid — the
	// money is recorded as unapplied on the Nagad account and the owner is told (never dropped silently)
	ss = h.complete(payment.NameNagad, nagadPage, payment.OutcomeApprove)
	ret = h.do("GET", strings.TrimPrefix(ss.RedirectURL, "http://localhost:8080"), "", nil)
	if r := queryParam(t, ret.Header().Get("Location"), "result"); r != resultUnapplied {
		t.Fatalf("late Nagad capture return %s", ret.Header().Get("Location"))
	}
	if after, _ := h.s.readInvoice(h.ctx, tid, res.Invoice.ID); after.PaymentRef != inv.PaymentRef || accountOf(after) != "bkash" {
		t.Fatalf("the late capture changed the paid invoice %+v", after)
	}
	found := false
	for _, n := range h.view(tid).Notifications {
		if n.Kind == "payment_unapplied" && strings.Contains(n.Body, "refunded to the Nagad wallet it came from") { // N-04: the wallet's name
			found = true
		}
	}
	if !found {
		t.Fatalf("no unapplied-payment notice: %+v", h.view(tid).Notifications)
	}
	// redeliveries of everything change nothing (one paid event, one unapplied notice)
	for _, name := range []string{payment.NameNagad, payment.NameBkash} {
		for _, d := range h.sim(name).Deliveries() {
			_ = h.sim(name).Redeliver(h.ctx, d.ID)
		}
	}
	unapplied := 0
	for _, n := range h.view(tid).Notifications {
		if n.Kind == "payment_unapplied" {
			unapplied++
		}
	}
	if ev := h.events(tid); count(ev, EventInvoicePaid) != 1 || unapplied != 1 {
		t.Fatalf("after redelivery: events %v unapplied %d", ev, unapplied)
	}
}
