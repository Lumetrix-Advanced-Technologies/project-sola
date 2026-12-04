package shield_test

// The advance fee through the payments integration (ADR-0021 step 4, 2026-12-02): shield + the REAL payments
// module with its simulator (bKash and Nagad, both first-class in Bangladesh since the founders' decision of
// 2026-12-02), fake sales/closer/crm/identity. The shopper pays
// on the simulator's TEST page; payments verifies and publishes; shield follows payments.payment.* only.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeWorkspace is identity's contracts.Workspace (payments' rails and shield's country-locked rules).
type fakeWorkspace struct {
	contracts.Workspace
	mu      sync.Mutex
	country map[uuid.UUID]string
}

func (f *fakeWorkspace) set(tenant uuid.UUID, cc string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.country[tenant] = cc
}

func (f *fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	f.mu.Lock()
	cc := f.country[tenantID]
	f.mu.Unlock()
	if cc == "" {
		cc = "BD"
	}
	p := countrypack.For(cc)
	return contracts.WorkspaceProfile{TenantID: tenantID, Name: "Dhaka Threads", Slug: "dt-" + strings.ToLower(cc), Country: cc,
		Currency: p.Currency, Timezone: p.Timezone, Locale: p.Locale, Plan: "trial", Status: contracts.WorkspaceActive, Pack: p}, nil
}

func (f *fakeWorkspace) Owners(context.Context, uuid.UUID) ([]contracts.WorkspaceUser, error) {
	return []contracts.WorkspaceUser{{ID: uuid.New(), Name: "Owner", Email: "owner@shop.test"}}, nil
}

type payHarness struct {
	*harness
	ws  *fakeWorkspace
	pay contracts.Payments
}

// newPayHarness is shield with the real payments module (simulator mode): bKash enabled for the tenant (the
// demo default), simulator webhooks dispatched into the router in-process.
func newPayHarness(t *testing.T) *payHarness {
	t.Helper()
	env := testkit.New(t, shield.New(), payments.New())
	h := &harness{env: env, orders: newFakeOrders(), msgr: &fakeMessenger{}, contacts: &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}},
		ctx: context.Background()}
	ws := &fakeWorkspace{country: map[uuid.UUID]string{}}
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	ports.Replace[contracts.Messenger](env.Deps.Ports, h.msgr)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	ports.Replace[contracts.Workspace](env.Deps.Ports, ws)
	h.setSettings(t, env.Tenant, map[string]any{"courier_history_providers": []any{"steadfast"}})
	if err := env.Deps.Jobs.EnsureSchedules(h.ctx); err != nil { // payments' periodic expiry / reconcile jobs
		t.Fatal(err)
	}
	env.Deps.Integr.SetPaymentDeliverer(func(ctx context.Context, owner string, body []byte, hdr http.Header) error {
		req := httptest.NewRequest(http.MethodPost, "/hooks/"+owner+"/simulator", bytes.NewReader(body))
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			return fmt.Errorf("hook %s: HTTP %d %s", owner, rec.Code, rec.Body.String())
		}
		return nil
	})
	testkit.Status(t, env.Do(t, "POST", "/v1/payments/providers/bkash/enable", env.Token(t), nil), 200)
	return &payHarness{harness: h, ws: ws, pay: ports.MustGet[contracts.Payments](env.Deps.Ports)}
}

func (h *payHarness) payWith(t *testing.T, token, provider string) shield.PayStart {
	t.Helper()
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": provider})
	testkit.Status(t, rec, 200)
	return testkit.JSON[shield.PayStart](t, rec)
}

func (h *payHarness) publicView(t *testing.T, token string) shield.AdvanceView {
	t.Helper()
	rec := h.env.Do(t, "GET", "/public/v1/shield/advance/"+token, "", nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[shield.AdvanceView](t, rec)
}

// complete chooses an outcome on the simulator's TEST page (as the checkout app does) and lets events flow.
func (h *payHarness) complete(t *testing.T, start shield.PayStart, outcome string) payments.SimPage {
	t.Helper()
	if start.NextAction == nil || start.NextAction.Type != contracts.PaymentNextRedirect {
		t.Fatalf("no next action: %+v", start)
	}
	i := strings.Index(start.NextAction.URL, payment.SimPagePath)
	if i < 0 {
		t.Fatalf("not a simulator page: %s", start.NextAction.URL)
	}
	rec := h.env.Do(t, "POST", "/public/v1/payments/sim/"+start.NextAction.URL[i+len(payment.SimPagePath):]+"/complete", "",
		map[string]string{"outcome": outcome})
	testkit.Status(t, rec, 200)
	h.settle(t)
	return testkit.JSON[payments.SimPage](t, rec)
}

// pathOf turns an absolute URL on owletly-core into a router path.
func pathOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}

func (h *payHarness) attemptsOf(t *testing.T, orderID uuid.UUID) []contracts.PaymentAttempt {
	t.Helper()
	as, err := h.pay.AttemptsFor(h.ctx, h.env.Tenant, "sales.order", orderID)
	if err != nil {
		t.Fatal(err)
	}
	return as
}

// republish publishes a copy of an already published event under a NEW event id (a redelivery the inbox cannot
// dedupe): consumers must stay exactly-once on their own keys.
func republish(t *testing.T, env *testkit.Env, tenant uuid.UUID, typ string, match func(map[string]any) bool) int {
	t.Helper()
	ctx := context.Background()
	type row struct {
		subject string
		data    []byte
	}
	var rows []row
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT subject, data FROM platform.outbox WHERE tenant_id=$1 AND type=$2 ORDER BY created_at, id`, tenant, typ)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.subject, &r.data); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	}); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		var m map[string]any
		if err := json.Unmarshal(r.data, &m); err != nil || (match != nil && !match(m)) {
			continue
		}
		if err := env.DB.InTenantTx(ctx, tenant, func(tx pgx.Tx) error {
			ev, err := events.New(tenant, typ, r.subject, m)
			if err != nil {
				return err
			}
			ev.OccurredAt = env.Clock.Now()
			return env.Deps.Bus.PublishTx(ctx, tx, ev)
		}); err != nil {
			t.Fatal(err)
		}
		n++
	}
	env.Drain(t)
	return n
}

// TestAdvanceFeeThroughPaymentsDecisionPaths: the three shield decisions with the advance now collected through
// contracts.Payments — auto-approve (no payment), voice confirmation (unanswered → advance fee through payments)
// and advance fee (bKash on the TEST page → captured by payments → paid → ready_for_dispatch). The redirect never
// pays; a redelivered capture changes nothing.
func TestAdvanceFeeThroughPaymentsDecisionPaths(t *testing.T) {
	h := newPayHarness(t)
	sf := h.courierSim(t, "steadfast")

	// 1. auto-approve: a good delivery history needs nothing
	sf.SetHistory("+8801711000402", courier.History{Delivered: 12, Returned: 0})
	good := h.newOrder(t, "+8801711000402", 150000, 12000)
	h.orderEvent(t, good, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if st := h.orders.status(good.ID); st != contracts.StatusReadyForDispatch || len(h.view(t, good.ID).Advances) != 0 || len(h.attemptsOf(t, good.ID)) != 0 {
		t.Fatalf("auto-approve: %s", st)
	}

	// 2. voice confirmation: unanswered calls escalate to an advance fee collected through payments
	sf.SetHistory("+8801711000407", courier.History{Delivered: 6, Returned: 4}) // simulator: 7 = no answer
	vo := h.newOrder(t, "+8801711000407", 150000, 12000)
	h.orderEvent(t, vo, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if st := h.orders.status(vo.ID); st != contracts.StatusVoiceConfirming {
		t.Fatalf("voice: order is %s", st)
	}
	for i := 0; i < 48 && h.orders.status(vo.ID) == contracts.StatusVoiceConfirming; i++ {
		h.advance(t, 31*time.Minute)
	}
	vv := h.view(t, vo.ID)
	if h.orders.status(vo.ID) != contracts.StatusAdvanceRequired || vv.Verification.State != shield.StAwaitingPayment || len(vv.Advances) != 1 ||
		vv.Advances[0].Rail != shield.RailPayments || vv.Advances[0].Provider != "bkash" || vv.Advances[0].ProviderPaymentID != nil {
		t.Fatalf("voice exhausted → advance: %s %s %+v", h.orders.status(vo.ID), vv.Verification.State, vv.Advances)
	}

	// 3. advance fee: the page offers the workspace's payments providers (BD → bKash, the default, and Nagad) with the
	// Bangla disclosures
	o, token := h.advanceOrder(t, "+8801711000403", 250000, 12500)
	pv := h.publicView(t, token)
	if pv.Rail != shield.RailPayments || pv.AmountMinor != 13000 || pv.Status != "awaiting_payment" || strings.Join(pv.Providers, ",") != "bkash,nagad" ||
		pv.Provider != "bkash" || pv.Country != "BD" || pv.NextAction != nil || len(pv.Disclosures) < 5 {
		t.Fatalf("public view %+v", pv)
	}
	keys := map[string]shield.Disclosure{}
	for _, d := range pv.Disclosures {
		keys[d.Key] = d
	}
	if r := keys["refund"]; !strings.Contains(r.EN, "within 3 days") || !strings.Contains(r.BN, "৩ দিনের") || !strings.Contains(r.Source, "৩.৫.১") ||
		!keys["refusal"].NeedsCounsel {
		t.Fatalf("disclosures %+v", pv.Disclosures)
	}
	if len(pv.ProviderOptions) != 2 || pv.ProviderOptions[1].Name != "nagad" || pv.ProviderOptions[1].RefundMode != contracts.PaymentRefundModeManual ||
		pv.ProviderOptions[0].RefundMode != contracts.PaymentRefundModeAPI {
		t.Fatalf("provider options %+v", pv.ProviderOptions)
	}
	// a provider the workspace cannot use (cards are not offered in Bangladesh) is refused
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "stripe"}); rec.Code != 400 {
		t.Fatalf("stripe accepted for a Bangladeshi advance: %d %s", rec.Code, rec.Body.String())
	}
	start := h.payWith(t, token, "")
	if start.Rail != shield.RailPayments || start.Provider != "bkash" || start.AttemptID == nil || start.NextAction == nil ||
		!strings.Contains(start.RedirectURL, payment.SimPagePath) || start.PaymentID != start.AttemptID.String() {
		t.Fatalf("pay start %+v", start)
	}
	att, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID)
	if err != nil || att.Purpose != contracts.PaymentPurposeAdvanceFee || att.RefType != "sales.order" || att.RefID != o.ID ||
		att.Amount.Minor != 13000 || att.Provider != "bkash" {
		t.Fatalf("payments attempt %+v %v", att, err)
	}
	// the page offers to resume the open attempt; paying again on the same provider resumes it
	if pv := h.publicView(t, token); pv.NextAction == nil || pv.NextAction.URL != start.NextAction.URL || pv.AttemptStatus != contracts.PaymentRequiresAction {
		t.Fatalf("resume view %+v", pv)
	}
	if again := h.payWith(t, token, "bkash"); *again.AttemptID != *start.AttemptID {
		t.Fatalf("a second click opened another attempt: %s vs %s", again.AttemptID, start.AttemptID)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("before paying: %s", st)
	}
	page := h.complete(t, start, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid: order is %s", st)
	}
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.Unallocated || adv.PaymentAttemptID == nil || *adv.PaymentAttemptID != *start.AttemptID ||
		adv.PaidAmountMinor == nil || *adv.PaidAmountMinor != 13000 {
		t.Fatalf("advance %+v", adv)
	}
	paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)
	if len(paid) != 1 || paid[0]["rail"] != "payments" || paid[0]["payment_attempt_id"] != start.AttemptID.String() || paid[0]["provider"] != "bkash" ||
		paid[0]["amount_minor"].(float64) != 13000 || paid[0]["unallocated"] != false {
		t.Fatalf("advance_fee.paid %+v", paid)
	}
	// the payer comes back through payments' return page to shield's, then to the payment page (?payment=paid)
	rec := h.env.Do(t, "GET", pathOf(t, page.RedirectURL), "", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/public/v1/shield/advance/") {
		t.Fatalf("payments return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = h.env.Do(t, "GET", pathOf(t, rec.Header().Get("Location")), "", nil)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "payment=paid") {
		t.Fatalf("shield return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// a forged attempt id on the return page is not shield's: 404
	if rec := h.env.Do(t, "GET", "/public/v1/shield/advance/"+token+"/return?payment_attempt="+uuid.NewString(), "", nil); rec.Code != 404 {
		t.Fatalf("forged attempt on return: %d", rec.Code)
	}
	// redelivered capture (new event id): nothing changes, no second paid event
	if n := republish(t, h.env, h.env.Tenant, contracts.EventPaymentCaptured, nil); n != 1 {
		t.Fatalf("republished %d captures", n)
	}
	h.settle(t)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)); n != 1 {
		t.Fatalf("paid events after redelivery: %d", n)
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{}); rec.Code != 409 {
		t.Fatalf("paying a paid advance: %d", rec.Code)
	}
}

// TestAdvanceThroughPaymentsDeclineRetryAndExpiry: a declined or expired payments attempt only closes that attempt
// (the shopper tries again, a new attempt); the advance's own deadline closes it (D-046: manual review by default,
// cancel opt-in) and cancels the attempt still open at payments.
func TestAdvanceThroughPaymentsDeclineRetryAndExpiry(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711000413", 150000, 12000)
	s1 := h.payWith(t, token, "")
	h.complete(t, s1, payment.OutcomeDecline)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("declined: order is %s", st)
	}
	pv := h.publicView(t, token)
	if pv.Status != "awaiting_payment" || pv.FailureCode != "insufficient_balance" || pv.NextAction != nil {
		t.Fatalf("after decline %+v", pv)
	}
	s2 := h.payWith(t, token, "")
	if *s2.AttemptID == *s1.AttemptID {
		t.Fatal("a closed attempt was reused")
	}
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("retry paid: order is %s", st)
	}
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM shield.advance_payment_attempts WHERE order_id=$1`, o.ID); n != 2 {
		t.Fatalf("attempts recorded: %d", n)
	}

	// a payments attempt expires after attempt_ttl_minutes (30): the advance (24 h) stays open
	o2, tok2 := h.advanceOrder(t, "+8801711000423", 150000, 12000)
	s3 := h.payWith(t, tok2, "")
	h.advance(t, 31*time.Minute)
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s3.AttemptID); a.Status != contracts.PaymentExpired {
		t.Fatalf("payments attempt %s", a.Status)
	}
	if pv := h.publicView(t, tok2); pv.Status != "awaiting_payment" || pv.FailureCode != "payment_expired" || pv.NextAction != nil {
		t.Fatalf("after the attempt expired %+v", pv)
	}
	// an attempt that outlives the advance (payments' attempt_ttl_minutes at its 24 h maximum) is open at the deadline
	testkit.Status(t, h.env.Do(t, "PUT", "/v1/payments/settings", h.env.Token(t), map[string]any{"attempt_ttl_minutes": 1440}), 200)
	s4 := h.payWith(t, tok2, "")
	// the advance's own deadline (24 h after the request, before the attempt's own expiry): the open attempt is
	// cancelled at payments, the order goes to manual review
	h.advance(t, 23*time.Hour+30*time.Minute)
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s4.AttemptID); a.Status != contracts.PaymentCancelled {
		t.Fatalf("open attempt at expiry: %s", a.Status)
	}
	v := h.view(t, o2.ID)
	if st := h.orders.status(o2.ID); st != contracts.StatusAdvanceRequired || v.Verification.State != shield.StManualReview || v.Advances[0].Status != shield.PayExpired {
		t.Fatalf("expired: order %s state %s advance %s", st, v.Verification.State, v.Advances[0].Status)
	}
	if exp := h.outbox(t, h.env.Tenant, shield.EvAdvanceExpired); len(exp) != 1 || exp[0]["action"] != "manual_review" {
		t.Fatalf("expired events %+v", exp)
	}

	// merchant opt-in: an unpaid advance cancels the order
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_fee_expired_action": "cancel"})
	o3, _ := h.advanceOrder(t, "+8801711000433", 150000, 12000)
	h.advance(t, 25*time.Hour)
	if st := h.orders.status(o3.ID); st != contracts.StatusCancelled {
		t.Fatalf("expired (cancel): order is %s", st)
	}

	// no provider ready (bKash and Nagad disabled for the workspace): the advance goes to manual review, never a dead link
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/bkash/disable", h.env.Token(t), nil), 200)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/nagad/disable", h.env.Token(t), nil), 200)
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_fee_expired_action": "manual_review"})
	h.courierSim(t, "steadfast").SetHistory("+8801711000443", courier.History{Delivered: 0, Returned: 20})
	nop := h.newOrder(t, "+8801711000443", 150000, 12000)
	h.orderEvent(t, nop, contracts.StatusPendingVerification, nil)
	h.settle(t)
	nv := h.view(t, nop.ID)
	if nv.Verification.State != shield.StManualReview || nv.Verification.ReviewReason == nil || !strings.Contains(*nv.Verification.ReviewReason, "Payments") ||
		nv.Advances[0].Status != shield.PayCancelled {
		t.Fatalf("no provider: %+v %+v", nv.Verification, nv.Advances)
	}
}

// TestAdvanceRefundsOnCancellation: a paid advance of a cancelled order goes back to the shopper — automatically,
// in full, to the same payment, within the Bangladeshi deadline (3 days; 72 h for force majeure / out of stock);
// with automatic refunds off the deadline raises refund_overdue; bKash refunds stop after 60 days.
func TestAdvanceRefundsOnCancellation(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711000453", 150000, 12000)
	h.complete(t, h.payWith(t, token, ""), payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid: %s", st)
	}
	now := h.env.Clock.Now()
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
	if len(due) != 1 || due[0]["automatic"] != true || due[0]["amount_minor"].(float64) != 12000 || due[0]["rail"] != "payments" {
		t.Fatalf("refund_due %+v", due)
	}
	if at, _ := time.Parse(time.RFC3339Nano, due[0]["due_at"].(string)); at.Sub(now).Round(time.Hour) != 3*24*time.Hour {
		t.Fatalf("due_at %v (cancelled at %v): want 3 days", at, now)
	}
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayRefunded || adv.RefundedAmountMinor == nil || *adv.RefundedAmountMinor != 12000 || adv.RefundDueAt != nil || adv.NetPaid() != 0 {
		t.Fatalf("after the automatic refund %+v", adv)
	}
	rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)
	if len(rf) != 1 || rf[0]["rail"] != "payments" || rf[0]["amount_minor"].(float64) != 12000 {
		t.Fatalf("refunded events %+v", rf)
	}
	if as := h.attemptsOf(t, o.ID); len(as) != 1 || as[0].AmountRefunded.Minor != 12000 || as[0].Status != contracts.PaymentRefunded {
		t.Fatalf("payments attempt after refund %+v", as)
	}
	// a redelivered refund changes nothing
	republish(t, h.env, h.env.Tenant, contracts.EventPaymentRefunded, nil)
	h.settle(t)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)); n != 1 {
		t.Fatalf("refunded events after redelivery: %d", n)
	}
	h.advance(t, 4*24*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
		t.Fatalf("overdue after a refund: %d", n)
	}

	// out of stock (force majeure clock: 72 h) with automatic refunds off: the deadline raises an alert
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false, "advance_refund_due_days": 5})
	o2, tok2 := h.advanceOrder(t, "+8801711000463", 150000, 12000)
	h.complete(t, h.payWith(t, tok2, ""), payment.OutcomeApprove)
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	h.orderEvent(t, o2, contracts.StatusCancelled, map[string]any{"cancel_reason": "out_of_stock"})
	h.settle(t)
	a2 := h.view(t, o2.ID).Advances[0]
	if a2.Status != shield.PayPaid || a2.RefundDueAt == nil || a2.RefundDueAt.Sub(h.env.Clock.Now()).Round(time.Hour) != 72*time.Hour {
		t.Fatalf("force majeure clock %+v", a2)
	}
	h.advance(t, 73*time.Hour)
	if od := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue); len(od) != 1 || od[0]["advance_fee_id"] != a2.ID.String() {
		t.Fatalf("overdue %+v", od)
	}
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+a2.ID.String()+"/refund", map[string]any{"reason": "out of stock, refunded late"})
	testkit.Status(t, rec, 200)
	if p := testkit.JSON[shield.AdvancePayment](t, rec); p.Status != shield.PayRefunded || p.RefundDueAt != nil {
		t.Fatalf("manual refund %+v", p)
	}

	// bKash refunds a payment only within 60 days (legal §5 A10)
	o3, tok3 := h.advanceOrder(t, "+8801711000473", 150000, 12000)
	h.complete(t, h.payWith(t, tok3, ""), payment.OutcomeApprove)
	h.env.Clock.Advance(61 * 24 * time.Hour)
	a3 := h.view(t, o3.ID).Advances[0]
	rec = h.do(t, "POST", "/v1/shield/advance-payments/"+a3.ID.String()+"/refund", map[string]any{"reason": "late return"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_window_closed" {
		t.Fatalf("refund after 60 days: %d %s", rec.Code, rec.Body.String())
	}
}

// TestAdvanceSecondPaymentIsKeptAndOwedBack: Nagad is a first-class Bangladesh provider (founders' decision
// 2026-12-02): offered next to bKash by default, removed from the page by its own kill switch only. A shopper who
// pays twice (Nagad left open, then bKash) keeps both payments recorded — the late one as an unallocated advance
// owed back (refund clock, review); Nagad has no refund API, so its refund is a pending MANUAL refund the merchant
// makes in the Nagad merchant panel and confirms under Payments.
func TestAdvanceSecondPaymentIsKeptAndOwedBack(t *testing.T) {
	h := newPayHarness(t)
	_, token := h.advanceOrder(t, "+8801711000483", 150000, 12000)
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash,nagad" || pv.Provider != "bkash" {
		t.Fatalf("providers by default %v (%s)", pv.Providers, pv.Provider)
	}
	// Nagad's own kill switch takes it off the page (bKash stays); back on, it is offered again
	h.setFlag(t, h.env.Tenant, "payments.provider.nagad.enabled", false)
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash" {
		t.Fatalf("providers with nagad switched off %v", pv.Providers)
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"}); rec.Code != 400 {
		t.Fatalf("killed nagad accepted: %d %s", rec.Code, rec.Body.String())
	}
	h.setFlag(t, h.env.Tenant, "payments.provider.nagad.enabled", true)
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash,nagad" {
		t.Fatalf("providers with nagad on %v", pv.Providers)
	}
	o, token := h.advanceOrder(t, "+8801711000493", 150000, 12000)
	sN := h.payWith(t, token, "nagad")
	sB := h.payWith(t, token, "bkash") // switching closes the Nagad attempt at payments
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *sN.AttemptID); a.Status != contracts.PaymentCancelled || sN.Provider != "nagad" {
		t.Fatalf("switched-away attempt %s", a.Status)
	}
	h.complete(t, sB, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid with bKash: %s", st)
	}
	// the shopper still completes the Nagad page: payments records a late capture, shield keeps it, owed back
	h.complete(t, sN, payment.OutcomeApprove)
	v := h.view(t, o.ID)
	var dup *shield.AdvancePayment
	for i := range v.Advances {
		if v.Advances[i].Unallocated {
			dup = &v.Advances[i]
		}
	}
	if len(v.Advances) != 2 || dup == nil || dup.Provider != "nagad" || dup.Status != shield.PayPaid || dup.RefundDueAt == nil ||
		*dup.PaymentAttemptID != *sN.AttemptID {
		t.Fatalf("second payment %+v", v.Advances)
	}
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 1 || due[0]["advance_fee_id"] != dup.ID.String() || due[0]["automatic"] != false {
		t.Fatalf("refund_due %+v", due)
	}
	paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)
	if len(paid) != 2 || paid[1]["unallocated"] != true || paid[1]["provider"] != "nagad" {
		t.Fatalf("paid events %+v", paid)
	}
	// Nagad has no refund API: the refund is a PENDING manual refund at payments (made in the Nagad merchant panel)
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+dup.ID.String()+"/refund", map[string]any{"reason": "paid twice"})
	testkit.Status(t, rec, 200)
	mr := testkit.JSON[shield.AdvancePayment](t, rec)
	if mr.Status != shield.PayPaid || mr.RefundMode != contracts.PaymentRefundModeManual || mr.ManualRefundID == nil {
		t.Fatalf("nagad manual refund %+v", mr)
	}
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *sN.AttemptID); a.AmountRefunded.Minor != 0 {
		t.Fatalf("a pending manual refund moved money: %+v", a)
	}
	// asking again while it is pending: 409 (the merchant must confirm it under Payments first)
	if rec := h.do(t, "POST", "/v1/shield/advance-payments/"+dup.ID.String()+"/refund", map[string]any{"reason": "again"}); rec.Code != 409 ||
		testkit.ProblemCode(rec) != "refund_in_progress" {
		t.Fatalf("second refund while the manual one is pending: %d %s", rec.Code, rec.Body.String())
	}
	// the Bangladeshi refund deadline keeps running while the merchant has not refunded
	h.advance(t, 4*24*time.Hour)
	if od := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue); len(od) != 1 || od[0]["advance_fee_id"] != dup.ID.String() {
		t.Fatalf("overdue %+v", od)
	}
	// the merchant refunded from the Nagad merchant panel and confirms it with Nagad's reference: payments publishes
	// payments.payment.refunded and shield marks the advance refunded
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/refunds/"+mr.ManualRefundID.String()+"/confirm", h.env.Token(t),
		map[string]any{"external_ref": "NGD-RF-77", "note": "refunded from the Nagad merchant panel"}), 200)
	h.settle(t)
	var after shield.AdvancePayment
	for _, a := range h.view(t, o.ID).Advances {
		if a.ID == dup.ID {
			after = a
		}
	}
	if after.Status != shield.PayRefunded || after.RefundedAmountMinor == nil || *after.RefundedAmountMinor != 12000 || after.RefundDueAt != nil {
		t.Fatalf("after the confirmed manual refund %+v", after)
	}
	if rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded); len(rf) != 1 || rf[0]["provider"] != "nagad" {
		t.Fatalf("refunded events %+v", rf)
	}

	// a capture of the attempt the shopper switched away from still pays an advance that is open (like a
	// switched-away wallet payment); the advance's other open attempt is then closed at payments
	o2, tok2 := h.advanceOrder(t, "+8801711000593", 150000, 12000)
	sN2 := h.payWith(t, tok2, "nagad")
	sB2 := h.payWith(t, tok2, "bkash")
	h.complete(t, sN2, payment.OutcomeApprove)
	a2 := h.view(t, o2.ID).Advances
	if st := h.orders.status(o2.ID); st != contracts.StatusReadyForDispatch || len(a2) != 1 || a2[0].Unallocated || a2[0].Provider != "nagad" ||
		*a2[0].PaymentAttemptID != *sN2.AttemptID {
		t.Fatalf("switched-away capture: %s %+v", st, a2)
	}
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *sB2.AttemptID); a.Status != contracts.PaymentCancelled {
		t.Fatalf("the other open attempt after payment: %s", a.Status)
	}
}

// TestAdvanceFeeThroughPaymentsIsolationAndMigration: advances requested before the move (wallet kind, in flight)
// still complete on the legacy path; new ones use payments; shield.migrate_advance_payments reports (dry run) and
// moves the open stragglers onto payments on the same link; tenants never see each other's attempts.
func TestAdvanceFeeThroughPaymentsIsolationAndMigration(t *testing.T) {
	h := newPayHarness(t)
	stop := shield.UseLegacyWalletRail(t, h.env.Tenant)
	o1, tok1 := h.advanceOrder(t, "+8801711000503", 150000, 12000)
	o2, tok2 := h.advanceOrder(t, "+8801711000513", 150000, 12000)
	if a := h.view(t, o2.ID).Advances[0]; a.Rail != shield.RailWallet || a.ProviderPaymentID == nil {
		t.Fatalf("in-flight wallet advance %+v", a)
	}
	stop() // the move: new advance fees use payments
	o3, _ := h.advanceOrder(t, "+8801711000523", 150000, 12000)
	if a := h.view(t, o3.ID).Advances[0]; a.Rail != shield.RailPayments {
		t.Fatalf("new advance after the move %+v", a)
	}

	// in-flight 1 completes on the deprecated wallet path (callback → server-side execute)
	s1 := h.payWith(t, tok1, "bkash")
	if s1.Rail != shield.RailWallet || s1.AttemptID != nil {
		t.Fatalf("legacy pay start %+v", s1)
	}
	u, _ := url.Parse(s1.RedirectURL)
	testkit.Status(t, h.env.Do(t, "GET", "/hooks/shield/bkash/callback?"+u.RawQuery, "", nil, "Accept", "application/json"), 200)
	h.settle(t)
	if st := h.orders.status(o1.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("legacy completion: %s", st)
	}
	if paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid); len(paid) != 1 || paid[0]["rail"] != "wallet" || paid[0]["payment_attempt_id"] != nil {
		t.Fatalf("legacy paid event %+v", paid)
	}

	run := func(dry bool) shield.MigrationReport {
		t.Helper()
		out, err := findShield(t, h.harness).RunAction(h.ctx, actionCall(shield.ActMigrateAdvances, nil, map[string]any{"dry_run": dry}))
		if err != nil {
			t.Fatal(err)
		}
		return out.(shield.MigrationReport)
	}
	dry := run(true)
	if len(dry.Tenants) != 1 || dry.Tenants[0].Open != 1 || dry.Tenants[0].PaidRefundable != 1 || dry.Tenants[0].Moved != 0 ||
		dry.Remaining.Open != 1 || dry.Remaining.PaidRefundable != 1 {
		t.Fatalf("dry run %+v", dry)
	}
	moved := run(false)
	if len(moved.Tenants) != 1 || moved.Tenants[0].Moved != 1 || moved.Remaining.Open != 0 || len(moved.Tenants[0].Errors) != 0 {
		t.Fatalf("migration %+v", moved)
	}
	v2 := h.view(t, o2.ID)
	if len(v2.Advances) != 2 || v2.Advances[0].Rail != shield.RailPayments || v2.Advances[0].Status != shield.PayInitiated ||
		v2.Advances[1].Status != shield.PayCancelled || v2.Advances[1].FailureCode == nil || *v2.Advances[1].FailureCode != "moved_to_payments" ||
		v2.Advances[0].LinkURL == nil || *v2.Advances[0].LinkURL != *v2.Advances[1].LinkURL {
		t.Fatalf("moved advance %+v", v2.Advances)
	}
	// the same link now pays through payments
	s2 := h.payWith(t, tok2, "")
	if s2.Rail != shield.RailPayments || s2.AttemptID == nil {
		t.Fatalf("pay after the move %+v", s2)
	}
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o2.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("moved advance paid: %s", st)
	}
	if again := run(true); again.Remaining.Open != 0 {
		t.Fatalf("stragglers left %+v", again.Remaining)
	}

	// isolation: another workspace sees none of the payments attempts
	other := testkit.NewTenant(t, h.env.DB)
	q := `SELECT count(*)::int FROM shield.advance_payment_attempts`
	if mine, theirs := h.queryInt(t, h.env.Tenant, q), h.queryInt(t, other, q); mine == 0 || theirs != 0 {
		t.Fatalf("advance_payment_attempts: mine %d, theirs %d", mine, theirs)
	}
}

// TestCollectPrepaymentThroughPayments: the legacy collect_prepayment mode (off by default) still asks a
// wallet-paying customer for the full amount due — now as a payments order prepayment — and a prepayment of goods
// not ready to ship goes to manual review (DCOG ৩.২.১০: at most 10 % in advance).
func TestCollectPrepaymentThroughPayments(t *testing.T) {
	h := newPayHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"collect_prepayment": true})
	o := h.newOrder(t, "+8801711000532", 150000, 12000) // simulator 2 = good history: the score alone approves
	o.PaymentMethod = shield.PaymentMethodPrepaid
	h.orders.put(o)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	v := h.view(t, o.ID)
	if len(v.Advances) != 1 || v.Advances[0].Mode != shield.FeeModePrepayment || v.Advances[0].AmountMinor != 150000 || v.Advances[0].Rail != shield.RailPayments {
		t.Fatalf("prepayment request %+v", v.Advances)
	}
	link := *v.Advances[0].LinkURL
	start := h.payWith(t, link[strings.LastIndex(link, "/")+1:], "")
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); a.Purpose != contracts.PaymentPurposeOrderPrepayment || a.Amount.Minor != 150000 {
		t.Fatalf("prepayment attempt %+v", a)
	}
	h.complete(t, start, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("prepaid: %s", st)
	}

	h.setSettings(t, h.env.Tenant, map[string]any{"advance_fee_goods_ready_to_ship": false})
	nr := h.newOrder(t, "+8801711000542", 150000, 12000)
	nr.PaymentMethod = shield.PaymentMethodPrepaid
	h.orders.put(nr)
	h.orderEvent(t, nr, contracts.StatusPendingVerification, nil)
	h.settle(t)
	nv := h.view(t, nr.ID)
	if nv.Verification.State != shield.StManualReview || nv.Verification.ReviewReason == nil || !strings.Contains(*nv.Verification.ReviewReason, "৩.২.১০") {
		t.Fatalf("not ready to ship: %+v", nv.Verification)
	}
}

// TestAdvanceFeeRulesAreCountryLocked: Bangladesh's bounds are validated on write (refund ≤ 10 days, force majeure
// ≤ 72 h, ≤ 10 % for goods not ready to ship), the 10 % cap applies to the fee, overrides never exceed the order
// total, and none of it applies to a workspace outside Bangladesh.
func TestAdvanceFeeRulesAreCountryLocked(t *testing.T) {
	h := newPayHarness(t)
	for _, bad := range []map[string]any{{"advance_refund_due_days": 15}, {"advance_refund_force_majeure_hours": 96},
		{"advance_fee_cap_percent_not_ready": 20}} {
		rec := h.do(t, "PUT", "/v1/shield/settings", bad)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "out_of_legal_range") {
			t.Fatalf("BD accepted %v: %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"advance_refund_due_days": 7, "dispatch_sla_hours": 72}), 200)
	cv := testkit.JSON[shield.ComplianceView](t, h.do(t, "GET", "/v1/shield/compliance", nil))
	byID := map[string]shield.ComplianceRule{}
	for _, r := range cv.Rules {
		byID[r.ID] = r
		if r.VerifiedByAdvisor || r.AccessedOn != "2026-12-02" || !strings.Contains(r.Source, "kb/legal/bangladesh-payments-and-bkash.md") || r.Citation == "" {
			t.Errorf("rule %s metadata %+v", r.ID, r)
		}
	}
	if cv.Country != "BD" || !cv.Applies || byID["A7"].Value == nil || !byID["A3"].NeedsCounsel || !byID["A12"].NeedsCounsel || byID["A7"].Enforcement != "validation" {
		t.Fatalf("compliance %+v", cv)
	}
	warned := map[string]bool{}
	for _, w := range cv.Warnings {
		warned[w.Setting] = true
	}
	if !warned["dispatch_sla_hours"] || !warned["merchant_identity_number"] || !warned["complaint_contact"] {
		t.Fatalf("warnings %+v", cv.Warnings)
	}

	// goods not ready to ship: a 50 % advance is capped at 10 % of the goods value (100000 − 10000 → 9000)
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"advance_fee_goods_ready_to_ship": false,
		"advance_fee_mode": "percent", "advance_fee_percent": 50, "merchant_name": "Dhaka Threads", "merchant_identity_type": "dbid",
		"merchant_identity_number": "DBID-2026-0042", "complaint_contact": "01711000000"}), 200)
	o, token := h.advanceOrder(t, "+8801711000553", 100000, 10000)
	if a := h.view(t, o.ID).Advances[0]; a.AmountMinor != 9000 {
		t.Fatalf("not-ready cap: advance %d", a.AmountMinor)
	}
	pv := h.publicView(t, token)
	seller := pv.Disclosures[0]
	if seller.Key != "seller" || !strings.Contains(seller.EN, "DBID-2026-0042") || !strings.Contains(seller.BN, "Dhaka Threads") {
		t.Fatalf("seller disclosure %+v", seller)
	}
	// an override never asks more than the order total
	h.courierSim(t, "steadfast").SetHistory("+8801711000563", courier.History{Delivered: 6, Returned: 4})
	vo := h.newOrder(t, "+8801711000563", 100000, 10000)
	h.orderEvent(t, vo, contracts.StatusPendingVerification, nil)
	h.settle(t)
	rec := h.do(t, "POST", "/v1/shield/orders/"+vo.ID.String()+"/override", map[string]any{"decision": "advance_fee", "reason": "too much", "amount_minor": 100001})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "exceeds_total") {
		t.Fatalf("override above the total: %d %s", rec.Code, rec.Body.String())
	}

	// outside Bangladesh: no Bangladeshi bounds, no rules applied
	au := testkit.NewTenant(t, h.env.DB)
	h.ws.set(au, "AU")
	tok := h.env.TokenFor(t, au, uuid.New())
	testkit.Status(t, h.env.Do(t, "PUT", "/v1/shield/settings", tok, map[string]any{"advance_refund_due_days": 15}), 200)
	acv := testkit.JSON[shield.ComplianceView](t, h.env.Do(t, "GET", "/v1/shield/compliance", tok, nil))
	if acv.Country != "AU" || acv.Applies || len(acv.Rules) != 0 {
		t.Fatalf("AU compliance %+v", acv)
	}
}
