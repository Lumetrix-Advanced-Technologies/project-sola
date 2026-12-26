package shield_test

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestVoiceCallScheduledIsPublished (BUG-0424, D-054): every voice call shield schedules publishes
// shield.voice_call.scheduled — the first one (deferred past the quiet hours) and the retry after no answer.
// Payload as in event-catalog.md §3.8.
func TestVoiceCallScheduledIsPublished(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"voice_retry_interval_minutes": 45})
	const phone = "+8801711000427" // the telephony simulator: a number ending in 7 never answers
	h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 6, Returned: 4})
	h.env.Clock.Set(time.Date(2026, 11, 18, 16, 30, 0, 0, time.UTC)) // 22:30 Asia/Dhaka, inside the quiet hours
	o := h.newOrder(t, phone, 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	scheduledFor := func(ev map[string]any) time.Time {
		t.Helper()
		s, _ := ev["scheduled_for"].(string)
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatalf("scheduled_for %v: %v", ev["scheduled_for"], err)
		}
		return at
	}
	first := time.Date(2026, 11, 19, 3, 0, 0, 0, time.UTC) // 09:00 Asia/Dhaka
	v := h.view(t, o.ID)
	evs := h.outbox(t, h.env.Tenant, shield.EvVoiceCallScheduled)
	if v.Verification == nil || len(evs) != 1 {
		t.Fatalf("voice_call.scheduled after the assessment: %v (verification %+v)", evs, v.Verification)
	}
	if ev := evs[0]; ev["verification_id"] != v.Verification.ID.String() || ev["order_id"] != o.ID.String() || ev["attempt"] != float64(1) ||
		!scheduledFor(ev).Equal(first) {
		t.Fatalf("first call: %v", ev)
	}

	h.env.Clock.Set(first.Add(time.Minute))
	h.settle(t)                 // places call 1
	h.advance(t, 2*time.Minute) // the poll finds no answer: call 2 in 45 minutes
	evs = h.outbox(t, h.env.Tenant, shield.EvVoiceCallScheduled)
	if v := h.view(t, o.ID); v.Verification.State != shield.StRetryWait || len(evs) != 2 {
		t.Fatalf("after no answer: verification %s, %d voice_call.scheduled events", v.Verification.State, len(evs))
	}
	if ev := evs[1]; ev["verification_id"] != v.Verification.ID.String() || ev["order_id"] != o.ID.String() || ev["attempt"] != float64(2) ||
		!scheduledFor(ev).Equal(h.env.Clock.Now().Add(45*time.Minute)) {
		t.Fatalf("retry: %v (now %s)", ev, h.env.Clock.Now())
	}
}

// TestBlacklistModerationEventsArePublished (BUG-0424, D-054): trust & safety verifying or rejecting a report and the
// merchant withdrawing one publish shield.blacklist.verified / .rejected / .withdrawn with report_id, status and by.
func TestBlacklistModerationEventsArePublished(t *testing.T) {
	h := newHarness(t)
	mod := findShield(t, h)
	A := h.env.Tenant
	file := func(phone string) shield.BlacklistReport {
		t.Helper()
		rec := h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"phone": phone, "reason_code": "fake_order"})
		r := testkit.StatusJSON[shield.BlacklistReport](t, rec, 201)
		if r.Verified || r.Status != "active" {
			t.Fatalf("report without evidence %+v", r)
		}
		return r
	}
	one := func(typ string) map[string]any {
		t.Helper()
		evs := h.outbox(t, A, typ)
		if len(evs) != 1 {
			t.Fatalf("%d %s events: %v", len(evs), typ, evs)
		}
		return evs[0]
	}

	verified := file("+8801711000424")
	_, err := mod.RunAction(h.ctx, actionCall(shield.ActVerifyReport, &A, map[string]any{"report_id": verified.ID}))
	must.NoErr(t, err)
	if ev := one(shield.EvBlacklistVerified); ev["report_id"] != verified.ID.String() || ev["status"] != "verified" || ev["by"] != "ops" {
		t.Fatalf("blacklist.verified: %v", ev)
	}

	rejected := file("+8801711000425")
	_, err = mod.RunAction(h.ctx, actionCall(shield.ActRejectReport, &A, map[string]any{"report_id": rejected.ID}))
	must.NoErr(t, err)
	if ev := one(shield.EvBlacklistRejected); ev["report_id"] != rejected.ID.String() || ev["status"] != "rejected" || ev["by"] != "ops" {
		t.Fatalf("blacklist.rejected: %v", ev)
	}

	withdrawn := file("+8801711000426")
	testkit.Status(t, h.do(t, "POST", "/v1/shield/blacklist/"+withdrawn.ID.String()+"/withdraw", nil), 200)
	if ev := one(shield.EvBlacklistWithdrawn); ev["report_id"] != withdrawn.ID.String() || ev["status"] != "withdrawn" || ev["by"] == "" || ev["by"] == nil {
		t.Fatalf("blacklist.withdrawn: %v", ev)
	}
	// a closed report cannot change again, and nothing more is announced
	if rec := h.do(t, "POST", "/v1/shield/blacklist/"+rejected.ID.String()+"/withdraw", nil); rec.Code != 409 {
		t.Fatalf("withdrawing a rejected report: %d", rec.Code)
	}
	one(shield.EvBlacklistWithdrawn)
}

// TestAdvanceAllocatedIsPublished (BUG-1009): reinstating an order whose advance arrived late (override auto_approve)
// applies the held payment and publishes shield.advance_fee.allocated, so sales and books stop holding it as owed back
// to the shopper (paid and due count it again; books applies it to the invoice). The late payment itself was
// announced with unallocated = true. On rail payments the event names the attempt (the key of the money's rows).
func TestAdvanceAllocatedIsPublished(t *testing.T) {
	h := newPayHarness(t)
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000963", 250000, 12500) // advance 13000
	start := h.payWith(t, token, "sslcommerz")
	// the merchant asks a new advance while the shopper is still on the card page of the first one
	testkit.Status(t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/override",
		map[string]any{"decision": "advance_fee", "reason": "ask the full delivery charge", "amount_minor": 12500}), 200)
	h.complete(t, start, payment.OutcomeApprove) // the old page completed anyway: a late payment, held to refund
	h.settle(t)
	paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)
	if len(paid) != 1 || paid[0]["unallocated"] != true || paid[0]["payment_attempt_id"] != start.AttemptID.String() {
		t.Fatalf("advance_fee.paid of the late payment: %+v", paid)
	}
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceAllocated)); n != 0 {
		t.Fatalf("allocated before the reinstatement: %d", n)
	}
	testkit.Status(t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/override",
		map[string]any{"decision": "auto_approve", "reason": "paid late, reinstated"}), 200)
	var adv shield.AdvancePayment
	for _, a := range h.view(t, o.ID).Advances {
		if a.PaymentAttemptID != nil && *a.PaymentAttemptID == *start.AttemptID {
			adv = a
		}
	}
	if adv.Unallocated || adv.Status != shield.PayPaid {
		t.Fatalf("not reinstated: %+v", adv)
	}
	got := h.outbox(t, h.env.Tenant, shield.EvAdvanceAllocated)
	if len(got) != 1 {
		t.Fatalf("advance_fee.allocated: %+v", got)
	}
	if ev := got[0]; ev["advance_fee_id"] != adv.ID.String() || ev["order_id"] != o.ID.String() || ev["amount_minor"] != float64(13000) ||
		ev["currency"] != "BDT" || ev["rail"] != shield.RailPayments || ev["provider"] != "sslcommerz" ||
		ev["payment_attempt_id"] != start.AttemptID.String() || ev["reason"] != "order reinstated" || ev["allocated_at"] == nil {
		t.Fatalf("advance_fee.allocated payload %+v", ev)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("reinstated order: %s", st)
	}
}
