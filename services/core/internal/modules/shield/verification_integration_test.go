package shield_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestVerificationFlows drives the §10 state machine end to end against the simulators:
// auto-approve, voice confirm / decline / corrected address, no-answer exhaustion → advance fee.
func TestVerificationFlows(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	tel := h.phoneSim(t)

	// --- auto-approve: 12 delivered at the courier → score 6
	good := h.newOrder(t, "+8801711000002", 150000, 12000)
	h.orderEvent(t, good, contracts.StatusPendingVerification, nil)
	if st := h.orders.status(good.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("auto-approve: order is %s", st)
	}
	v := h.view(t, good.ID)
	if v.Assessment == nil || v.Assessment.Score != 6 || v.Assessment.Decision != contracts.DecisionAutoApprove ||
		v.Verification == nil || v.Verification.State != shield.StApproved {
		t.Fatalf("auto-approve view: %+v %+v", v.Assessment, v.Verification)
	}
	if strings.Contains(string(v.Assessment.Inputs), "+880") {
		t.Fatal("assessment snapshot contains a raw phone")
	}
	evs := h.outbox(t, h.env.Tenant, shield.EvAssessmentCompleted)
	if len(evs) != 1 || evs[0]["model_version"] != "srs-2" || evs[0]["decision"] != "auto_approve" {
		t.Fatalf("assessment.completed: %+v", evs)
	}
	// redelivery of the same event is a no-op
	h.orderEvent(t, good, contracts.StatusPendingVerification, nil)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAssessmentCompleted)); n != 1 {
		t.Fatalf("redelivery re-assessed (%d events)", n)
	}

	// --- voice confirmed (webhook path)
	sf.SetHistory("+8801711000001", courier.History{Delivered: 6, Returned: 4})
	conf := h.newOrder(t, "+8801711000001", 150000, 12000)
	h.orderEvent(t, conf, contracts.StatusPendingVerification, nil)
	if st := h.orders.status(conf.ID); st != contracts.StatusVoiceConfirming {
		t.Fatalf("voice: order is %s", st)
	}
	if v := h.view(t, conf.ID); v.Assessment.Score != 32 || v.Verification.State != shield.StVoicePending {
		t.Fatalf("voice: %d %s", v.Assessment.Score, v.Verification.State)
	}
	h.settle(t) // places call 1
	v = h.view(t, conf.ID)
	if len(v.Calls) != 1 || v.Calls[0].Status != shield.CallQueued || v.Calls[0].ProviderCallID == nil || len(v.Calls[0].Script) < 10 {
		t.Fatalf("call not placed: %+v", v.Calls)
	}
	body, hdr, err := tel.ResultWebhook(*v.Calls[0].ProviderCallID)
	if err != nil {
		t.Fatal(err)
	}
	rec := testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/telephony", "", jsonRaw(body), hdrPairs(hdr)...)
	testkit.Status(t, rec, 200)
	if st := h.orders.status(conf.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("confirmed call: order is %s", st)
	}
	v = h.view(t, conf.ID)
	if v.Calls[0].Status != shield.CallConfirmed || v.Verification.State != shield.StApproved {
		t.Fatalf("confirmed: %+v / %s", v.Calls[0], v.Verification.State)
	}
	// a tampered webhook is rejected
	rec = testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/telephony", "", jsonRaw(body), "X-Owletly-Signature", "sha256=00")
	if rec.Code != 401 {
		t.Fatalf("unsigned telephony webhook accepted: %d", rec.Code)
	}

	// --- declined (poll path) → cancelled
	sf.SetHistory("+8801711000005", courier.History{Delivered: 6, Returned: 4})
	dec := h.newOrder(t, "+8801711000005", 150000, 12000)
	h.orderEvent(t, dec, contracts.StatusPendingVerification, nil)
	h.settle(t)
	h.advance(t, 2*time.Minute)
	if st := h.orders.status(dec.ID); st != contracts.StatusCancelled {
		t.Fatalf("declined: order is %s", st)
	}
	if v := h.view(t, dec.ID); v.Verification.State != shield.StRejected || v.Calls[0].Status != shield.CallDeclined {
		t.Fatalf("declined view %+v", v.Verification)
	}

	// --- confirmed with a corrected address
	sf.SetHistory("+8801711000006", courier.History{Delivered: 6, Returned: 4})
	adr := h.newOrder(t, "+8801711000006", 150000, 12000)
	h.orderEvent(t, adr, contracts.StatusPendingVerification, nil)
	h.settle(t)
	h.advance(t, 2*time.Minute)
	if st := h.orders.status(adr.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("address change: order is %s", st)
	}
	if a := h.orders.addresses[adr.ID]; a.Line1 != "House 12, Road 5" || a.Area != "Dhanmondi" || a.District != "Dhaka" {
		t.Fatalf("corrected address not applied: %+v", a)
	}

	// --- no answer ×3 → voice_exhausted_action = advance_fee
	na := h.newOrder(t, "+8801711000007", 150000, 12000) // simulator: courier 6/4, callee never answers
	h.orderEvent(t, na, contracts.StatusPendingVerification, nil)
	h.settle(t)
	for i := 0; i < 3; i++ {
		h.advance(t, 2*time.Minute)  // poll → no_answer
		h.advance(t, 31*time.Minute) // next attempt
	}
	if st := h.orders.status(na.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("exhausted: order is %s", st)
	}
	v = h.view(t, na.ID)
	if len(v.Calls) != 3 || v.Verification.State != shield.StAwaitingPayment || len(v.Advances) != 1 || v.Advances[0].AmountMinor != 12000 {
		t.Fatalf("exhausted view: calls=%d state=%s advances=%+v", len(v.Calls), v.Verification.State, v.Advances)
	}
	if len(h.outbox(t, h.env.Tenant, shield.EvVoiceCallCompleted)) < 5 || len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested)) != 1 {
		t.Fatal("voice / advance events missing")
	}

	// --- order cancelled elsewhere while a call is pending: shield closes the verification
	sf.SetHistory("+8801711000004", courier.History{Delivered: 6, Returned: 4})
	cx := h.newOrder(t, "+8801711000004", 150000, 12000)
	h.orderEvent(t, cx, contracts.StatusPendingVerification, nil)
	h.orders.setStatus(cx.ID, contracts.StatusCancelled)
	h.orderEvent(t, cx, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed mind"})
	h.settle(t)
	if v := h.view(t, cx.ID); v.Verification.State != shield.StRejected || len(v.Calls) != 0 {
		t.Fatalf("cancelled elsewhere: %s calls=%d", v.Verification.State, len(v.Calls))
	}
}

func TestQuietHoursDeferCalls(t *testing.T) {
	h := newHarness(t)
	h.courierSim(t, "steadfast").SetHistory("+8801711000001", courier.History{Delivered: 6, Returned: 4})
	h.env.Clock.Set(time.Date(2026, 11, 18, 16, 30, 0, 0, time.UTC)) // 22:30 Asia/Dhaka
	o := h.newOrder(t, "+8801711000001", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	v := h.view(t, o.ID)
	want := time.Date(2026, 11, 19, 3, 0, 0, 0, time.UTC) // 09:00 Asia/Dhaka next day
	if v.Verification.NextAttemptAt == nil || !v.Verification.NextAttemptAt.Equal(want) || len(v.Calls) != 0 {
		t.Fatalf("call not deferred to the quiet-hours end: %v calls=%d", v.Verification.NextAttemptAt, len(v.Calls))
	}
	h.env.Clock.Set(want.Add(time.Minute))
	h.settle(t)
	if v := h.view(t, o.ID); len(v.Calls) != 1 {
		t.Fatalf("call not placed after quiet hours: %d", len(v.Calls))
	}
}

// TestAdvanceFeeFlow: advance decision → payment link → customer pays on shield's page with
// Nagad → server-side verification → paid → ready_for_dispatch; expiry → manual review / cancel;
// voice and advance-fee kill flags → manual review.
func TestAdvanceFeeFlow(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	sf.SetHistory("+8801711000003", courier.History{Delivered: 0, Returned: 20})
	o := h.newOrder(t, "+8801711000003", 250000, 12500)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("order is %s", st)
	}
	v := h.view(t, o.ID)
	if v.Assessment.Score != 81 || v.Assessment.AdvanceFeeMinor == nil || *v.Assessment.AdvanceFeeMinor != 13000 {
		t.Fatalf("assessment %+v", v.Assessment)
	}
	adv := v.Advances[0]
	if v.Verification.State != shield.StAwaitingPayment || adv.LinkURL == nil || adv.ProviderPaymentID == nil || adv.NotifiedAt == nil || h.msgr.count() != 1 {
		t.Fatalf("advance not requested: %s %+v msgs=%d", v.Verification.State, adv, h.msgr.count())
	}
	if !strings.Contains(h.msgr.sent[0].Text, "৳130.00") || h.msgr.sent[0].Link != *adv.LinkURL {
		t.Fatalf("message %+v", h.msgr.sent[0])
	}
	token := (*adv.LinkURL)[strings.LastIndex(*adv.LinkURL, "/")+1:]
	rec := h.env.Do(t, "GET", "/public/v1/shield/advance/"+token, "", nil)
	testkit.Status(t, rec, 200)
	pv := testkit.JSON[shield.AdvanceView](t, rec)
	if pv.AmountMinor != 13000 || pv.Status != "awaiting_payment" || pv.OrderNumber != o.Number {
		t.Fatalf("public view %+v", pv)
	}
	if rec := h.env.Do(t, "GET", "/public/v1/shield/advance/sa1.forged.deadbeef", "", nil); rec.Code != 404 {
		t.Fatalf("forged token: %d", rec.Code)
	}
	rec = h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	start := testkit.JSON[shield.PayStart](t, rec)
	u, err := url.Parse(start.RedirectURL)
	if err != nil || start.Provider != "nagad" || u.Query().Get("paymentID") == "" {
		t.Fatalf("pay start %+v", start)
	}
	// the redirect alone proves nothing: the callback triggers the server-side execute
	rec = h.env.Do(t, "GET", "/hooks/shield/nagad/callback?"+u.RawQuery, "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid: order is %s", st)
	}
	paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)
	if len(paid) != 1 || paid[0]["amount_minor"].(float64) != 13000 || paid[0]["wallet_provider"] != "nagad" || paid[0]["unallocated"] != false {
		t.Fatalf("advance_fee.paid %+v", paid)
	}
	// duplicate callback / IPN: no second event
	h.env.Do(t, "GET", "/hooks/shield/nagad/callback?"+u.RawQuery, "", nil, "Accept", "application/json")
	body, hdr, err := h.walletSim(t, "nagad").Webhook(start.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/nagad", "", jsonRaw(body), hdrPairs(hdr)...), 200)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)); n != 1 {
		t.Fatalf("duplicate paid events: %d", n)
	}
	// the SLA alert fires when the paid order is not dispatched within dispatch_sla_hours
	h.advance(t, 49*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvDispatchSLABreached)); n != 1 {
		t.Fatalf("sla breached events: %d", n)
	}
	// refund (merchant decision)
	pid := h.view(t, o.ID).Advances[0].ID
	if rec := h.do(t, "POST", "/v1/shield/advance-payments/"+pid.String()+"/refund", map[string]any{"reason": "x"}, "viewer"); rec.Code != 403 {
		t.Fatalf("viewer refunded: %d", rec.Code)
	}
	rec = h.do(t, "POST", "/v1/shield/advance-payments/"+pid.String()+"/refund", map[string]any{"reason": "customer cancelled after paying"})
	testkit.Status(t, rec, 200)
	if p := testkit.JSON[shield.AdvancePayment](t, rec); p.Status != shield.PayRefunded || p.RefundRef == nil {
		t.Fatalf("refund %+v", p)
	}
	if rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded); len(rf) != 1 || rf[0]["amount_minor"].(float64) != 13000 {
		t.Fatalf("refunded event %+v", rf)
	}

	// --- expiry → manual review (default, D-046), reminder at 6 h
	sf.SetHistory("+8801711000013", courier.History{Delivered: 0, Returned: 20})
	ex := h.newOrder(t, "+8801711000013", 150000, 12000)
	h.orderEvent(t, ex, contracts.StatusPendingVerification, nil)
	h.settle(t)
	before := h.msgr.count()
	h.advance(t, 7*time.Hour)
	if h.msgr.count() != before+1 || !strings.HasSuffix(h.msgr.sent[len(h.msgr.sent)-1].IdempotencyKey, ":reminder") {
		t.Fatal("reminder not sent")
	}
	h.advance(t, 18*time.Hour)
	if st := h.orders.status(ex.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("expired (manual_review): order is %s", st)
	}
	v = h.view(t, ex.ID)
	if v.Verification.State != shield.StManualReview || v.Advances[0].Status != shield.PayExpired {
		t.Fatalf("expired view %s %s", v.Verification.State, v.Advances[0].Status)
	}
	exp := h.outbox(t, h.env.Tenant, shield.EvAdvanceExpired)
	if len(exp) != 1 || exp[0]["action"] != "manual_review" {
		t.Fatalf("expired event %+v", exp)
	}
	// a late payment of the expired attempt is kept as an unallocated advance (never dropped)
	late := *v.Advances[0].ProviderPaymentID
	if _, err := h.walletSim(t, "bkash").ExecutePayment(h.ctx, late); err != nil {
		t.Fatal(err)
	}
	rec = h.env.Do(t, "GET", "/hooks/shield/bkash/callback?paymentID="+late+"&status=success", "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[map[string]string](t, rec); got["status"] != "unallocated" {
		t.Fatalf("late payment: %+v", got)
	}
	// merchant reinstates with an override (advance already received → approve)
	rec = h.do(t, "POST", "/v1/shield/orders/"+ex.ID.String()+"/override", map[string]any{"decision": "auto_approve", "reason": "paid late, reinstated"})
	testkit.Status(t, rec, 200)
	if st := h.orders.status(ex.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("override: order is %s", st)
	}

	// --- expiry with advance_fee_expired_action = cancel (merchant opt-in)
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_fee_expired_action": "cancel"})
	sf.SetHistory("+8801711000023", courier.History{Delivered: 0, Returned: 20})
	cx := h.newOrder(t, "+8801711000023", 150000, 12000)
	h.orderEvent(t, cx, contracts.StatusPendingVerification, nil)
	h.settle(t)
	h.advance(t, 25*time.Hour)
	if st := h.orders.status(cx.ID); st != contracts.StatusCancelled {
		t.Fatalf("expired (cancel): order is %s", st)
	}

	// --- flags off → manual review instead of calls / payments
	h.setFlag(t, h.env.Tenant, shield.FlagAdvanceFee, false)
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, false)
	sf.SetHistory("+8801711000033", courier.History{Delivered: 0, Returned: 20})
	fa := h.newOrder(t, "+8801711000033", 150000, 12000)
	h.orderEvent(t, fa, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if v := h.view(t, fa.ID); v.Verification.State != shield.StManualReview || len(v.Advances) != 0 {
		t.Fatalf("advance flag off: %s %d", v.Verification.State, len(v.Advances))
	}
	vo := h.newOrder(t, "+8801711000037", 150000, 12000) // simulator 6/4 → voice
	h.orderEvent(t, vo, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if v := h.view(t, vo.ID); v.Verification.State != shield.StManualReview || len(v.Calls) != 0 {
		t.Fatalf("voice flag off: %s %d", v.Verification.State, len(v.Calls))
	}
	if n := len(h.outbox(t, h.env.Tenant, shield.EvReviewRequested)); n < 3 {
		t.Fatalf("review_requested events: %d", n)
	}
}

// TestOverridesAndPermissions covers the override API, the ops actions and role checks.
func TestOverridesAndPermissions(t *testing.T) {
	h := newHarness(t)
	h.courierSim(t, "steadfast").SetHistory("+8801711000001", courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, "+8801711000001", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	path := "/v1/shield/orders/" + o.ID.String() + "/override"
	for _, role := range []string{"viewer", "warehouse", "sales"} {
		if rec := h.do(t, "POST", path, map[string]any{"decision": "auto_approve", "reason": "known customer"}, role); rec.Code != 403 {
			t.Fatalf("%s overrode: %d", role, rec.Code)
		}
	}
	if rec := h.do(t, "POST", path, map[string]any{"decision": "auto_approve", "reason": ""}); rec.Code != 400 {
		t.Fatalf("override without reason: %d", rec.Code)
	}
	rec := h.do(t, "POST", path, map[string]any{"decision": "advance_fee", "reason": "high value", "amount_minor": 50000}, "admin")
	testkit.Status(t, rec, 200)
	h.settle(t)
	v := h.view(t, o.ID)
	if h.orders.status(o.ID) != contracts.StatusAdvanceRequired || v.Advances[0].AmountMinor != 50000 || v.Advances[0].Mode != shield.FeeModeManual ||
		v.Assessment.OverrideDecision == nil || *v.Assessment.OverrideDecision != "advance_fee" {
		t.Fatalf("override to advance: %s %+v %+v", h.orders.status(o.ID), v.Advances, v.Assessment)
	}
	if ev := h.outbox(t, h.env.Tenant, shield.EvVerificationOverriden); len(ev) != 1 || ev[0]["to_decision"] != "advance_fee" {
		t.Fatalf("overridden event %+v", ev)
	}
	rec = h.do(t, "POST", path, map[string]any{"decision": "cancel", "reason": "customer unreachable"})
	testkit.Status(t, rec, 200)
	if h.orders.status(o.ID) != contracts.StatusCancelled || h.view(t, o.ID).Advances[0].Status != shield.PayCancelled {
		t.Fatal("cancel override")
	}
	if rec := h.do(t, "POST", path, map[string]any{"decision": "auto_approve", "reason": "again"}); rec.Code != 409 {
		t.Fatalf("override of a cancelled order: %d", rec.Code)
	}

	// ops actions through the module (platform validates input; RunAction executes)
	mod := findShield(t, h)
	tid := h.env.Tenant
	o2 := h.newOrder(t, "+8801711000002", 150000, 12000)
	res, err := mod.RunAction(h.ctx, actionCall(shield.ActReassess, &tid, map[string]any{"order_id": o2.ID}))
	if err != nil {
		t.Fatalf("reassess action: %v", err)
	}
	if a := res.(shield.Assessment); a.Trigger != "reassess" || a.Score != 6 {
		t.Fatalf("reassess %+v", a)
	}
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActFlushCache, &tid, map[string]any{})); err != nil {
		t.Fatal(err)
	}
	if n := h.queryInt(t, tid, `SELECT count(*) FROM shield.courier_history_cache`); n != 0 {
		t.Fatalf("cache not flushed: %d", n)
	}
	sim, err := mod.RunAction(h.ctx, actionCall(shield.ActSimulate, &tid, map[string]any{"phone": "01711000002", "amount_minor": 600000,
		"evidence": map[string]any{"dc": 0, "rc": 0, "q": 0.8}}))
	if err != nil {
		t.Fatal(err)
	}
	b := mustJSON(t, sim)
	if !strings.Contains(b, `"HIGH_VALUE_NEW"`) || !strings.Contains(b, `"score":28`) {
		t.Fatalf("simulate action: %s", b)
	}
	// the Risk port is provided
	risk, err := ports.Get[contracts.Risk](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	cr, err := risk.CustomerRisk(h.ctx, tid, "+8801711000002")
	if err != nil || cr.Decision != contracts.DecisionAutoApprove || cr.NewCustomer {
		t.Fatalf("customer risk %+v %v", cr, err)
	}
	latest, err := risk.LatestAssessment(h.ctx, tid, o2.ID)
	if err != nil || latest.ModelVersion != "srs-2" {
		t.Fatalf("latest %+v %v", latest, err)
	}
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActEraseNetworkPhn, nil, map[string]any{"phone": "+8801711000002"})); err != nil {
		t.Fatal(err)
	}
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActPurgeNetwork, nil, map[string]any{})); err != nil {
		t.Fatal(err)
	}
	if hc := mod.(module.HealthChecker).Health(h.ctx); hc.Status != module.HealthOK {
		t.Fatalf("health %+v", hc)
	}
}
