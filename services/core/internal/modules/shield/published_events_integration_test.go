package shield_test

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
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
		testkit.Status(t, rec, 201)
		r := testkit.JSON[shield.BlacklistReport](t, rec)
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
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActVerifyReport, &A, map[string]any{"report_id": verified.ID})); err != nil {
		t.Fatal(err)
	}
	if ev := one(shield.EvBlacklistVerified); ev["report_id"] != verified.ID.String() || ev["status"] != "verified" || ev["by"] != "ops" {
		t.Fatalf("blacklist.verified: %v", ev)
	}

	rejected := file("+8801711000425")
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActRejectReport, &A, map[string]any{"report_id": rejected.ID})); err != nil {
		t.Fatal(err)
	}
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
