package payments_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) stripeSim(t *testing.T) *payment.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Payment("stripe", nil)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := payment.AsSimulator(p)
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

func (h *harness) action(t *testing.T, tenant uuid.UUID, key string, input any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(input)
	out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: key, TenantID: &tenant, Input: raw, Actor: audit.System("test")})
	if err != nil {
		t.Fatalf("action %s: %v", key, err)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func TestDisputesSettlementsAndStats(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	sim := h.stripeSim(t)

	pay := func(minor int64) contracts.PaymentAttempt {
		a, err := h.port.CreatePayment(h.ctx, au, h.request(minor, "AUD", ""))
		if err != nil {
			t.Fatal(err)
		}
		h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
		return a
	}
	a, b := pay(10000), pay(6000)
	d := h.attempt(t, au, a.ID)

	// dispute won: disputed → captured again
	if _, err := sim.Dispute(h.ctx, d.ProviderRef); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentDisputed {
		t.Fatalf("disputed %+v", got)
	}
	if _, err := sim.ResolveDispute(h.ctx, d.ProviderRef, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured || got.AmountRefunded.Minor != 0 {
		t.Fatalf("won %+v", got)
	}
	// dispute lost on b: the money is gone (dispute_lost), status refunded, no refund event
	db := h.attempt(t, au, b.ID)
	if _, err := sim.Dispute(h.ctx, db.ProviderRef); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.ResolveDispute(h.ctx, db.ProviderRef, false); err != nil {
		t.Fatal(err)
	}
	db = h.attempt(t, au, b.ID)
	if db.Status != contracts.PaymentRefunded || db.AmountDisputeLost.Minor != 6000 || db.AmountRefunded.Minor != 0 || len(db.Disputes) != 1 || db.Disputes[0].Status != "lost" {
		t.Fatalf("lost %+v %+v", db.Attempt, db.Disputes)
	}
	// a later pull does not turn the chargeback into a refund
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+b.ID.String()+"/sync", tok, nil), 200)
	if db = h.attempt(t, au, b.ID); db.AmountRefunded.Minor != 0 || len(db.Refunds) != 0 {
		t.Fatalf("chargeback counted as refund %+v", db.Attempt)
	}
	if n := len(h.events(t, au, contracts.EventPaymentRefunded)); n != 0 {
		t.Fatalf("refund events for a chargeback: %d", n)
	}
	if n := len(h.events(t, au, contracts.EventDisputeClosed)); n != 2 {
		t.Fatalf("dispute closed events %d", n)
	}
	disputes := testkit.JSON[httpx.Page[payments.Dispute]](t, h.do(t, "GET", "/v1/payments/disputes", tok, nil))
	if len(disputes.Data) != 2 {
		t.Fatalf("disputes %+v", disputes)
	}

	// a partial refund on a, then a payout with fees: payout.paid → settlements recorded once with lines
	if _, err := h.port.Refund(h.ctx, au, a.ID, money.New(1000, "AUD"), "partial"); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.Payout(h.ctx, au); err != nil {
		t.Fatal(err)
	}
	page := testkit.JSON[httpx.Page[payments.Settlement]](t, h.do(t, "GET", "/v1/payments/settlements", tok, nil))
	if len(page.Data) != 1 || page.Data[0].Provider != "stripe" || page.Data[0].LineCount < 3 || page.Data[0].Fees.Minor <= 0 {
		t.Fatalf("settlements %+v", page.Data)
	}
	st := testkit.JSON[payments.Settlement](t, h.do(t, "GET", "/v1/payments/settlements/"+page.Data[0].ID.String(), tok, nil))
	var linked int
	for _, l := range st.Lines {
		if l.AttemptID != nil {
			linked++
		}
	}
	if len(st.Lines) != page.Data[0].LineCount || linked != len(st.Lines) {
		t.Fatalf("lines %+v", st.Lines)
	}
	// sync again (job, action): no duplicates
	h.env.Clock.Advance(7 * time.Hour)
	h.env.RunJobs(t, payments.JobSettlements)
	res := h.action(t, au, payments.ActionSyncSettlements, map[string]any{})
	if res["recorded"].(float64) != 0 {
		t.Fatalf("re-sync recorded %v", res)
	}
	evs := h.events(t, au, contracts.EventSettlementRecorded)
	if len(evs) != 1 || evs[0]["net"] == nil || evs[0]["fees"] == nil {
		t.Fatalf("settlement events %+v", evs)
	}

	// stats
	rec := h.do(t, "GET", "/v1/payments/stats?from=2026-01-01", h.owner(t, au, "viewer"), nil)
	testkit.Status(t, rec, 200)
	stats := testkit.JSON[payments.Stats](t, rec)
	if stats.Attempts != 2 || len(stats.ByProvider) != 1 {
		t.Fatalf("stats %+v", stats)
	}
	ps := stats.ByProvider[0]
	if ps.Provider != "stripe" || ps.Currency != "AUD" || ps.Paid != 2 || ps.Volume.Minor != 16000 || ps.Refunded.Minor != 1000 ||
		ps.DisputeLost.Minor != 6000 || ps.Fees.Minor <= 0 || ps.RefundRate != 0.0625 || ps.ConversionRate != 1 {
		t.Fatalf("provider stats %+v", ps)
	}
	if len(stats.Settlements) != 1 {
		t.Fatalf("settled %+v", stats.Settlements)
	}

	// BUG-0442: a partial refund, then a lost dispute over the rest: the provider still reports the refund alone
	// (a chargeback is never a refund), and a pull books nothing more
	c := pay(8000)
	if _, err := h.port.Refund(h.ctx, au, c.ID, money.New(3000, "AUD"), "partial"); err != nil {
		t.Fatal(err)
	}
	refunds := len(h.events(t, au, contracts.EventPaymentRefunded))
	dc := h.attempt(t, au, c.ID)
	if _, err := sim.Dispute(h.ctx, dc.ProviderRef); err != nil {
		t.Fatal(err)
	}
	lost, err := sim.ResolveDispute(h.ctx, dc.ProviderRef, false)
	if err != nil || lost.AmountRefunded.Minor != 3000 {
		t.Fatalf("provider view after the loss %+v %v", lost, err)
	}
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+c.ID.String()+"/sync", tok, nil), 200)
	dc = h.attempt(t, au, c.ID)
	if dc.Status != contracts.PaymentRefunded || dc.AmountRefunded.Minor != 3000 || dc.AmountDisputeLost.Minor != 5000 || len(dc.Refunds) != 1 ||
		dc.AmountRefundable.Minor != 0 {
		t.Fatalf("partial refund + lost dispute %+v refunds %+v", dc.Attempt, dc.Refunds)
	}
	if n := len(h.events(t, au, contracts.EventPaymentRefunded)); n != refunds {
		t.Fatalf("refund events after the loss: %d, want %d", n, refunds)
	}
}

// BUG-0492: the simulator's customer portal is a TEST page on the single-segment route the checkout app serves
// (/pay/sim/<token>): nothing to choose on it, only the way back (redirect_url, the signed return URL).
func TestSimPortalPage(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	sim := h.stripeSim(t)
	k, err := payment.IdempotencyKey(au, payment.PurposeCustomer, "portal-test", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	cust, err := sim.CreateCustomer(h.ctx, payment.CustomerRequest{IdempotencyKey: k, TenantID: au, Reference: "portal-test", Name: "Shop", Email: "o@shop.test"})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := sim.CustomerPortal(h.ctx, payment.PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/billing"})
	if err != nil {
		t.Fatal(err)
	}
	tok := simToken(t, contracts.PaymentNextAction{Type: contracts.PaymentNextRedirect, URL: ps.URL})
	if strings.ContainsAny(tok, "/?") {
		t.Fatalf("portal URL %s", ps.URL)
	}
	page := testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+tok, "", nil))
	if page.Kind != payment.SimKindPortal || page.Finished || len(page.Outcomes) != 0 || page.RedirectURL != "https://console.test/billing" ||
		!page.Test || page.Owner != payment.OwnerBilling {
		t.Fatalf("portal page %+v", page)
	}
	// BUG-0463: the customer has no subscription yet, so the portal names no workspace: no currency, never BDT by default
	if page.Amount != money.Zero("XXX") {
		t.Fatalf("portal page amount %+v", page.Amount)
	}
	if done := h.complete(t, tok, payment.OutcomeApprove); done.Kind != payment.SimKindPortal || done.Finished || done.RedirectURL != page.RedirectURL {
		t.Fatalf("portal page after a click %+v", done)
	}
	// BUG-0999: an hour later the link has expired (it answered open forever): the page says so, keeps the way back and
	// offers nothing to choose
	h.env.Clock.Advance(time.Hour)
	for _, late := range []payments.SimPage{testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+tok, "", nil)),
		h.complete(t, tok, payment.OutcomeApprove)} {
		if late.Kind != payment.SimKindPortal || late.Status != payment.StatusExpired || late.Finished || len(late.Outcomes) != 0 ||
			late.RedirectURL != page.RedirectURL {
			t.Fatalf("expired portal page %+v", late)
		}
	}
	if n := len(sim.Deliveries()); n != 0 {
		t.Fatalf("the portal page delivered %d webhooks", n)
	}
}

// BUG-0999: a TEST onboarding link past its expiry (5 minutes, like Stripe's account links) worked forever. Now its
// page says expired, offers nothing to choose and leads to the refresh URL (the console's "link expired, connect
// again"); approving it finishes nothing.
func TestSimOnboardingLinkExpires(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	res := testkit.JSON[payments.ConnectResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil))
	link := res.OnboardingURL[strings.Index(res.OnboardingURL, payment.SimPagePath)+len(payment.SimPagePath):]
	if page := testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+link, "", nil)); page.Status != "pending" || len(page.Outcomes) != 2 {
		t.Fatalf("open onboarding page %+v", page)
	}
	h.env.Clock.Advance(res.ExpiresAt.Sub(h.env.Clock.Now()))
	for _, page := range []payments.SimPage{testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+link, "", nil)),
		h.complete(t, link, payment.OutcomeApprove)} {
		if page.Kind != payment.SimKindOnboarding || page.Status != payment.StatusExpired || page.Finished || len(page.Outcomes) != 0 ||
			!strings.Contains(page.RedirectURL, "stripe=refresh") {
			t.Fatalf("expired onboarding page %+v", page)
		}
	}
	rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
	testkit.Status(t, rec, 200)
	if acct := testkit.JSON[payments.ProviderAccount](t, rec); acct.Status != "pending" || acct.ChargesEnabled {
		t.Fatalf("an expired link onboarded the account %+v", acct)
	}
}

type unavailableWorkspace struct{ contracts.Workspace }

func (unavailableWorkspace) Profile(context.Context, uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{}, apperr.Unavailable("workspace_unavailable", "the workspace profile is not available")
}

// BUG-0463: a TEST page whose session carries no amount (here the customer portal of a workspace's subscription)
// says zero in the currency its owner deals in, never money's BDT default: billing's pages in what owletly bills the
// workspace in (AUD in Australia, USD in New Zealand, whose own currency is NZD), and no currency (ISO 4217 XXX)
// when the workspace profile cannot be read.
func TestSimPageWithoutAnAmount(t *testing.T) {
	h := newHarness(t)
	sim := h.stripeSim(t)
	portal := func(t *testing.T, tenant uuid.UUID, ref string) string {
		t.Helper()
		ck, err := payment.IdempotencyKey(tenant, payment.PurposeCustomer, ref, 1, "")
		if err != nil {
			t.Fatal(err)
		}
		cust, err := sim.CreateCustomer(h.ctx, payment.CustomerRequest{IdempotencyKey: ck, TenantID: tenant, Reference: ref, Name: "Shop", Email: "o@shop.test"})
		if err != nil {
			t.Fatal(err)
		}
		sk, err := payment.IdempotencyKey(tenant, payment.PurposeSubscription, ref, 1, "")
		if err != nil {
			t.Fatal(err)
		}
		at, err := sim.CreateSubscriptionCheckout(h.ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: sk, TenantID: tenant,
			Owner: payment.OwnerBilling, Reference: ref, CustomerID: cust.ID,
			Price:      payment.Price{Code: "growth", Name: "Growth", Amount: money.New(2900, "USD"), Interval: payment.IntervalMonth},
			SuccessURL: "https://console.test/billing", CancelURL: "https://console.test/billing"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sim.Complete(h.ctx, simToken(t, contracts.PaymentNextAction{Type: at.NextAction.Type, URL: at.NextAction.URL}),
			payment.OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		ps, err := sim.CustomerPortal(h.ctx, payment.PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/billing"})
		if err != nil {
			t.Fatal(err)
		}
		return simToken(t, contracts.PaymentNextAction{Type: contracts.PaymentNextRedirect, URL: ps.URL})
	}
	au, nz := portal(t, h.tenant(t, "AU"), "portal-au"), portal(t, h.tenant(t, "NZ"), "portal-nz")
	for tok, want := range map[string]money.Amount{au: money.Zero("AUD"), nz: money.Zero("USD")} {
		page := testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+tok, "", nil))
		if page.Kind != payment.SimKindPortal || page.Amount != want || page.Merchant == "" {
			t.Fatalf("portal page %+v, want amount %+v", page, want)
		}
		if done := h.complete(t, tok, payment.OutcomeApprove); done.Amount != want {
			t.Fatalf("portal page after a click %+v, want amount %+v", done, want)
		}
	}
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, unavailableWorkspace{})
	defer ports.Replace[contracts.Workspace](h.env.Deps.Ports, h.ws)
	if page := testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+au, "", nil)); page.Amount != money.Zero("XXX") {
		t.Fatalf("portal page without its workspace profile %+v", page)
	}
}

func TestOpsActionsAndConnectSimulator(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")

	// Stripe Connect in simulator mode: the TEST onboarding page finishes onboarding (account.updated webhook)
	rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
	testkit.Status(t, rec, 200)
	res := testkit.JSON[payments.ConnectResult](t, rec)
	if res.Account.ExternalAccountID == "" || res.Account.Status != "pending" || !res.Test || !strings.Contains(res.OnboardingURL, payment.SimPagePath) {
		t.Fatalf("sim connect %+v", res)
	}
	// BUG-0491: the simulator-mode placeholder Stripe row (active since the rail was enabled) replaced by the account
	// being onboarded is no disconnect: the rail kept taking payments
	if evs := h.events(t, au, contracts.EventProviderDisconnect); len(evs) != 0 {
		t.Fatalf("connecting published disconnected: %+v", evs)
	}
	connected := len(h.events(t, au, contracts.EventProviderConnected))
	tok2 := res.OnboardingURL[strings.Index(res.OnboardingURL, payment.SimPagePath)+len(payment.SimPagePath):]
	view := testkit.JSON[payments.SimPage](t, h.do(t, "GET", "/public/v1/payments/sim/"+tok2, "", nil))
	if view.Kind != payment.SimKindOnboarding || view.Finished {
		t.Fatalf("onboarding page %+v", view)
	}
	// BUG-0463: no money in onboarding, but the amount is in the workspace's currency (it said BDT)
	if view.Amount.Currency != "AUD" || view.Amount.Minor != 0 {
		t.Fatalf("onboarding page amount %+v", view.Amount)
	}
	if view = h.complete(t, tok2, payment.OutcomeApprove); !view.Finished || view.Amount.Currency != "AUD" {
		t.Fatalf("onboarding done %+v", view)
	}
	acct := testkit.JSON[payments.ProviderAccount](t, h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil))
	if acct.Status != "active" || !acct.ChargesEnabled || acct.ConnectedAt == nil {
		t.Fatalf("after onboarding %+v", acct)
	}
	if evs := h.events(t, au, contracts.EventProviderConnected); len(evs) != connected+1 ||
		evs[len(evs)-1]["external_account_id"] != res.Account.ExternalAccountID {
		t.Fatalf("connected events after onboarding %+v", evs)
	}
	if evs := h.events(t, au, contracts.EventProviderDisconnect); len(evs) != 0 {
		t.Fatalf("onboarding published disconnected: %+v", evs)
	}
	if out := h.action(t, au, payments.ActionSyncConnect, map[string]any{}); out["status"] != "active" {
		t.Fatalf("sync connect %+v", out)
	}
	// disconnect: no new payments through it; account disabled + event; reconnecting reuses the account
	testkit.Status(t, h.do(t, "DELETE", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	if evs := h.events(t, au, contracts.EventProviderDisconnect); len(evs) == 0 {
		t.Fatal("disconnected event")
	}
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(3300, "AUD", "")); !errors.Is(err, contracts.ErrProviderNotReady) ||
		apperr.From(err).Meta["reason"] != "disconnected" {
		t.Fatalf("payment through a disconnected account: %v", err)
	}
	res2 := testkit.JSON[payments.ConnectResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil))
	if res2.Account.ExternalAccountID != res.Account.ExternalAccountID || res2.Account.Status != "active" {
		t.Fatalf("reconnect %+v", res2.Account)
	}

	// replay a recorded webhook: pull again, no duplicate effects
	a, err := h.port.CreatePayment(h.ctx, au, h.request(3300, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	events := testkit.JSON[httpx.Page[payments.WebhookEvent]](t, h.do(t, "GET", "/v1/payments/webhook-events?attempt_id="+a.ID.String(), tok, nil))
	if len(events.Data) == 0 || !events.Data[0].Verified || events.Data[0].Status != "processed" {
		t.Fatalf("webhook events %+v", events.Data)
	}
	out := h.action(t, au, payments.ActionReplayWebhook, map[string]any{"event_id": events.Data[0].EventID})
	if out["status"] != "processed" {
		t.Fatalf("replay %+v", out)
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("replay re-captured: %d", n)
	}

	// reconcile: a capture whose webhook never arrived is found by pulling
	h.env.Deps.Integr.SetPaymentDeliverer(nil) // webhooks lost
	b, _ := h.port.CreatePayment(h.ctx, au, h.request(1200, "AUD", ""))
	if _, err := h.stripeSim(t).Complete(h.ctx, simToken(t, b.NextAction), payment.OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, b.ID); got.Status != contracts.PaymentRequiresAction {
		t.Fatalf("captured without a webhook or pull: %+v", got)
	}
	out = h.action(t, au, payments.ActionReconcile, map[string]any{"provider": "stripe"})
	if got, _ := h.port.GetAttempt(h.ctx, au, b.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("reconcile %+v %+v", got, out)
	}
	// the periodic reconcile job does the same for stale open attempts
	c, _ := h.port.CreatePayment(h.ctx, au, h.request(1300, "AUD", ""))
	if _, err := h.stripeSim(t).Complete(h.ctx, simToken(t, c.NextAction), payment.OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(6 * time.Minute)
	h.env.RunJobs(t, payments.JobReconcile)
	if got, _ := h.port.GetAttempt(h.ctx, au, c.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("reconcile job %+v", got)
	}
	// expire action
	e, _ := h.port.CreatePayment(h.ctx, au, h.request(1400, "AUD", ""))
	h.env.Clock.Advance(31 * time.Minute)
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{}); out["expired"].(float64) < 1 {
		t.Fatalf("expire action %+v", out)
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, e.ID); got.Status != contracts.PaymentExpired {
		t.Fatalf("expired %+v", got)
	}
	// health
	hl := h.mod.Health(h.ctx)
	if hl.Status == "down" || hl.Details["integrations_mode"] != "simulator" {
		t.Fatalf("health %+v", hl)
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	for i := 0; i < 2; i++ {
		if err := h.mod.Seed(h.ctx, h.env.Deps, bd); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := h.port.ListProviders(h.ctx, bd)
	if err != nil || ps[0].Name != "bkash" || !ps[0].Enabled || !ps[0].Ready || ps[0].Mode != "simulator" {
		t.Fatalf("seeded providers %+v %v", ps, err)
	}
	if n := h.count(t, bd, `SELECT count(*) FROM payments.attempts`); n != 5 {
		t.Fatalf("seeded attempts %d", n)
	}
	if n := h.count(t, bd, `SELECT count(*) FROM payments.refunds`); n != 2 {
		t.Fatalf("seeded refunds %d", n)
	}
	byStatus := map[string]int{}
	for _, s := range []string{"captured", "partially_refunded", "refunded", "failed"} {
		byStatus[s] = h.count(t, bd, `SELECT count(*) FROM payments.attempts WHERE status = $1`, s)
	}
	if byStatus["captured"] != 2 || byStatus["partially_refunded"] != 1 || byStatus["refunded"] != 1 || byStatus["failed"] != 1 {
		t.Fatalf("seeded statuses %+v", byStatus)
	}
	stats := testkit.JSON[payments.Stats](t, h.do(t, "GET", "/v1/payments/stats?from=2000-01-01", h.owner(t, bd), nil))
	if stats.Attempts != 5 || stats.ByProvider[0].Volume.Currency != "BDT" {
		t.Fatalf("seeded stats %+v", stats)
	}
	// historical rows publish nothing; the seed's sync connected the Bangladeshi rail (bKash; Nagad is Owletly's
	// subscription rail only since 2026-12-07) once
	if n := len(h.events(t, bd, contracts.EventPaymentCaptured)); n != 0 {
		t.Fatalf("seed published captures: %d", n)
	}
	if n := len(h.events(t, bd, contracts.EventProviderConnected)); n != 1 {
		t.Fatalf("seed connected events: %d", n)
	}
	// a seeded captured attempt can be refunded through the simulator (the token-less session is unknown to the
	// in-memory simulator, so the refund fails cleanly at the provider)
	var id uuid.UUID
	for _, a := range testkit.JSON[httpx.Page[payments.Attempt]](t, h.do(t, "GET", "/v1/payments/attempts?status=captured", h.owner(t, bd), nil)).Data {
		id = a.ID
	}
	if _, err := h.port.Refund(h.ctx, bd, id, money.BDT(100), "demo"); err == nil {
		t.Log("seeded refund accepted by the simulator")
	}
}

func TestSeedTiesHistoryToPrepaidOrders(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	contact := uuid.New()
	ports.Replace[contracts.Contacts](h.env.Deps.Ports, &fakeContacts{byPhone: map[string]uuid.UUID{"+8801711500001": contact}})
	mk := func(method string, total, delivery, paid int64, at time.Time) contracts.OrderSnapshot {
		o := h.orders.add(total, "BDT")
		h.orders.mu.Lock()
		o.ContactID, o.PaymentMethod, o.CreatedAt = &contact, method, at
		o.Totals.Delivery, o.Totals.Paid = money.BDT(delivery), money.BDT(paid)
		h.orders.orders[o.ID] = o
		h.orders.mu.Unlock()
		return o
	}
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	full := mk("prepaid", 202000, 7000, 202000, base)
	adv := mk("partial", 657000, 7000, 657000, base.Add(time.Hour))
	mk("cod", 99000, 7000, 99000, base.Add(2*time.Hour))  // cash on delivery: no online payment
	mk("prepaid", 663000, 7000, 0, base.Add(3*time.Hour)) // not paid yet: skipped
	for i := 0; i < 2; i++ {
		if err := h.mod.Seed(h.ctx, h.env.Deps, bd); err != nil {
			t.Fatal(err)
		}
	}
	list, err := h.port.AttemptsFor(h.ctx, bd, "sales.order", full.ID)
	if err != nil || len(list) != 1 || list[0].Purpose != "order_prepayment" || list[0].Amount != money.BDT(202000) || list[0].Status != "captured" {
		t.Fatalf("prepaid order history %+v %v", list, err)
	}
	list, err = h.port.AttemptsFor(h.ctx, bd, "sales.order", adv.ID)
	if err != nil || len(list) != 1 || list[0].Purpose != "advance_fee" || list[0].Amount != money.BDT(7000) || list[0].Status != "partially_refunded" {
		t.Fatalf("advance history %+v %v", list, err)
	}
	if n := h.count(t, bd, `SELECT count(*) FROM payments.attempts`); n != 2 {
		t.Fatalf("attempts %d", n)
	}
	if n := h.count(t, bd, `SELECT count(*) FROM payments.attempts WHERE ref_type = 'payments.demo'`); n != 0 {
		t.Fatalf("standalone refs despite orders: %d", n)
	}
}

// payments.expire_attempts {as_of}: dev/test lever (the E2E suite expires a 30-minute attempt without waiting); only
// attempts past their expiry at as_of are closed, and production refuses it.
func TestExpireAttemptsAsOf(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	a, err := h.port.CreatePayment(h.ctx, au, h.request(1500, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	soon := h.env.Clock.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{"as_of": soon}); out["expired"].(float64) != 0 {
		t.Fatalf("an attempt not yet due at as_of was expired: %+v", out)
	}
	later := a.ExpiresAt.Add(time.Minute).UTC().Format(time.RFC3339)
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{"as_of": later}); out["expired"].(float64) != 1 {
		t.Fatalf("expire as_of %+v", out)
	}
	got, _ := h.port.GetAttempt(h.ctx, au, a.ID)
	if got.Status != contracts.PaymentExpired {
		t.Fatalf("not expired: %+v", got)
	}
	if n := len(h.events(t, au, contracts.EventPaymentExpired)); n != 1 {
		t.Fatalf("payments.payment.expired events: %d", n)
	}
	if _, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: payments.ActionExpireAttempts, TenantID: &au, Input: []byte(`{"as_of":"tomorrow"}`)}); err == nil {
		t.Fatal("a malformed as_of was accepted")
	}
}

func TestExpireAttemptsRefusesAsOfInProduction(t *testing.T) {
	mod := payments.New().(*payments.Module)
	env := testkit.NewWith(t, []module.Module{mod}, []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })})
	h := wire(t, env, mod)
	au := h.tenant(t, "AU")
	_, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: payments.ActionExpireAttempts, TenantID: &au, Input: []byte(`{"as_of":"2030-01-01T00:00:00Z"}`)})
	if apperr.From(err).Code != "as_of_not_allowed" {
		t.Fatalf("as_of in production: %v", err)
	}
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{}); out["expired"].(float64) != 0 {
		t.Fatalf("expire now in production: %+v", out)
	}
}

// The as_of lever runs on a disposable copy of the production stack (prod + simulator on a reserved test domain: the
// rehearsal and the E2E copy, config.Disposable) and stays refused in live mode, whatever the domain.
func TestExpireAttemptsAsOfOnADisposableProductionCopy(t *testing.T) {
	disposable := func(c *config.Config) {
		c.Env, c.Alpha, c.PublicBaseURL = config.EnvProd, true, "https://pay.owletly.test:18443"
	}
	mod := payments.New().(*payments.Module)
	env := testkit.NewWith(t, []module.Module{mod}, []testkit.Option{testkit.WithConfig(disposable)})
	h := wire(t, env, mod)
	au := h.tenant(t, "AU")
	if out := h.action(t, au, payments.ActionExpireAttempts, map[string]any{"as_of": "2030-01-01T00:00:00Z"}); out["expired"].(float64) != 0 {
		t.Fatalf("as_of on a disposable copy: %+v", out)
	}
	live := payments.New().(*payments.Module)
	lenv := testkit.NewWith(t, []module.Module{live}, []testkit.Option{testkit.WithConfig(disposable), testkit.WithIntegrationsMode(config.ModeLive)})
	lh := wire(t, lenv, live)
	lau := lh.tenant(t, "AU")
	_, err := lh.mod.RunAction(lh.ctx, module.ActionCall{Key: payments.ActionExpireAttempts, TenantID: &lau, Input: []byte(`{"as_of":"2030-01-01T00:00:00Z"}`)})
	if apperr.From(err).Code != "as_of_not_allowed" {
		t.Fatalf("as_of in live mode on a test domain: %v", err)
	}
}

// E2E (TestPaymentsDeclineAndExpiry, after a server restart): an open bKash attempt the provider no longer knew
// (the simulator restarted; in live mode a payment bKash never created or purged) could never be expired — the
// pull-before-close failed with not_found, so the attempt stayed open forever, the expire job failed on it every
// minute and the ops action answered 404. A provider that does not know the payment cannot capture it: it closes.
// An outage still keeps the attempt open (the money might have moved).
func TestExpireClosesAttemptsTheProviderDoesNotKnow(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	p, err := h.env.Deps.Integr.Payment("bkash", nil)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := payment.AsSimulator(p)
	if err != nil {
		t.Fatal(err)
	}
	gone, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", ""))
	if err != nil {
		t.Fatal(err)
	}
	later := gone.ExpiresAt.Add(time.Minute).UTC().Format(time.RFC3339)

	sim.FailWith("retrieve", ikit.Unavailable("bkash", errors.New("timeout")))
	if _, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: payments.ActionExpireAttempts, TenantID: &bd,
		Input: []byte(`{"as_of":"` + later + `"}`)}); err == nil {
		t.Fatal("an outage must not close the attempt (the money might have moved)")
	}
	if got, _ := h.port.GetAttempt(h.ctx, bd, gone.ID); got.Status != contracts.PaymentRequiresAction {
		t.Fatalf("closed during an outage: %+v", got)
	}

	sim.FailWith("retrieve", apperr.NotFound("payment", "simpay_unknown"))
	defer sim.FailWith("retrieve", nil)
	if out := h.action(t, bd, payments.ActionExpireAttempts, map[string]any{"as_of": later}); out["expired"].(float64) != 1 {
		t.Fatalf("expire an attempt the provider does not know: %+v", out)
	}
	got, _ := h.port.GetAttempt(h.ctx, bd, gone.ID)
	if got.Status != contracts.PaymentExpired || got.AmountCaptured.Minor != 0 {
		t.Fatalf("not expired: %+v", got)
	}
	if n := len(h.events(t, bd, contracts.EventPaymentExpired)); n != 1 {
		t.Fatalf("payments.payment.expired events: %d", n)
	}
}
