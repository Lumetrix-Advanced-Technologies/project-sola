package shield_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1683 (beta plan D2): automated voice is off by default until a SIP trunk exists, so a voice_confirm order waits in
// the manual queue; staff call the customer and mark the call. The marked result is a VoiceCall with provider "manual"
// and moves the verification exactly as an automated call's result does.
func TestVoiceIsOffByDefault(t *testing.T) {
	for _, f := range shield.New().Manifest().Flags {
		if f.Key == shield.FlagVoice && f.Default {
			t.Fatal("shield.voice_enabled defaults to on: it stays off until a SIP trunk exists (D-1683)")
		}
	}
	h := newHarness(t)
	if err := h.env.Deps.Flags.Clear(h.ctx, &h.env.Tenant, shield.FlagVoice); err != nil { // back to the manifest default
		t.Fatal(err)
	}
	h.courierSim(t, "steadfast").SetHistory("+8801711000601", courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, "+8801711000601", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	v := h.view(t, o.ID)
	if h.orders.status(o.ID) != contracts.StatusVoiceConfirming || v.Verification.State != shield.StManualReview || len(v.Calls) != 0 ||
		len(h.phoneSim(t).Calls()) != 0 {
		t.Fatalf("with the default the order should wait for a call by hand: %s %s %d calls", h.orders.status(o.ID), v.Verification.State, len(v.Calls))
	}
}

func TestManualCallMovesTheVerificationLikeAnAutomatedOne(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	voiceOrder := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		sf.SetHistory(phone, courier.History{Delivered: 6, Returned: 4}) // score 32: voice
		o := h.newOrder(t, phone, 150000, 12000)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		return o
	}
	mark := func(o contracts.OrderSnapshot, result string, want int) shield.Verification {
		t.Helper()
		next := h.view(t, o.ID).Verification.VoiceAttempts + 1 // the attempt staff see in the queue
		rec := h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/manual-call", map[string]any{"result": result, "attempt": next,
			"note": "spoke to the customer"})
		testkit.Status(t, rec, want)
		if want != 200 {
			return shield.Verification{}
		}
		return testkit.JSON[shield.Verification](t, rec)
	}
	completed := func(o contracts.OrderSnapshot) []map[string]any {
		var out []map[string]any
		for _, e := range h.outbox(t, h.env.Tenant, shield.EvVoiceCallCompleted) {
			if e["order_id"] == o.ID.String() {
				out = append(out, e)
			}
		}
		return out
	}

	// the automated path (a trunk): the customer confirms on the call
	auto := voiceOrder("+8801711000611")
	v := h.view(t, auto.ID)
	body, hdr, err := h.phoneSim(t).ResultWebhook(*v.Calls[0].ProviderCallID)
	if err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/telephony", "", jsonRaw(body), hdrPairs(hdr)...), 200)
	autoView := h.view(t, auto.ID)

	// voice off: the same order type waits in the manual queue and staff confirm it by phone
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, false)
	man := voiceOrder("+8801711000612")
	if v := h.view(t, man.ID); v.Verification.State != shield.StManualReview || len(v.Calls) != 0 {
		t.Fatalf("voice off: %s, %d calls", v.Verification.State, len(v.Calls))
	}
	got := mark(man, shield.ManualConfirmed, 200)
	manView := h.view(t, man.ID)
	if got.State != shield.StApproved || h.orders.status(man.ID) != contracts.StatusReadyForDispatch ||
		manView.Verification.State != autoView.Verification.State || h.orders.status(auto.ID) != h.orders.status(man.ID) {
		t.Fatalf("manual confirmation: %s / order %s; automated: %s / order %s", got.State, h.orders.status(man.ID),
			autoView.Verification.State, h.orders.status(auto.ID))
	}
	c := manView.Calls[0]
	if len(manView.Calls) != 1 || c.Provider != shield.ProviderManual || c.Status != shield.CallConfirmed || c.Status != autoView.Calls[0].Status ||
		c.Transcript == nil || *c.Transcript != "spoke to the customer" || c.EndedAt == nil || c.Attempt != 1 {
		t.Fatalf("manual call %+v (automated %+v)", c, autoView.Calls[0])
	}
	ae, me := completed(auto), completed(man)
	if len(ae) != 1 || len(me) != 1 || ae[0]["outcome"] != "confirmed" || me[0]["outcome"] != ae[0]["outcome"] {
		t.Fatalf("voice_call.completed: automated %v, manual %v", ae, me)
	}
	if !strings.Contains(*manView.Verification.OutcomeReason, "called by the shop") {
		t.Fatalf("reason %q", *manView.Verification.OutcomeReason)
	}
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM platform.audit_log WHERE action = 'shield.voice_call.marked'`); n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
	// marked again: the order no longer waits for a call
	mark(man, shield.ManualConfirmed, 409)

	// declined: cancelled, like a customer pressing 2
	dec := voiceOrder("+8801711000613")
	if got := mark(dec, shield.ManualDeclined, 200); got.State != shield.StRejected || h.orders.status(dec.ID) != contracts.StatusCancelled {
		t.Fatalf("declined: %s / order %s", got.State, h.orders.status(dec.ID))
	}

	// no answer: back in the queue for the next try by hand (no automated call while voice is off), then after
	// voice_max_attempts the exhausted action (default: advance fee)
	na := voiceOrder("+8801711000614")
	for i := 1; i <= 2; i++ {
		got := mark(na, shield.ManualNoAnswer, 200)
		if got.State != shield.StManualReview || got.VoiceAttempts != i || got.ReviewReason == nil || !strings.Contains(*got.ReviewReason, "no answer when the shop called") {
			t.Fatalf("no answer %d: %+v", i, got)
		}
	}
	// a repeat of the last mark (a double click, a retry after a lost answer) is not a third unanswered call: the same
	// attempt is refused, and the same Idempotency-Key replays the first answer without recording anything
	again := h.do(t, "POST", "/v1/shield/orders/"+na.ID.String()+"/manual-call", map[string]any{"result": shield.ManualNoAnswer, "attempt": 2})
	if again.Code != 409 || testkit.ProblemCode(again) != "attempt_already_marked" {
		t.Fatalf("the same attempt marked twice: %d %s", again.Code, again.Body)
	}
	if missing := h.do(t, "POST", "/v1/shield/orders/"+na.ID.String()+"/manual-call", map[string]any{"result": shield.ManualNoAnswer}); missing.Code != 400 {
		t.Fatalf("a mark without its attempt: %d %s", missing.Code, missing.Body)
	}
	if got := h.view(t, na.ID); got.Verification.VoiceAttempts != 2 || len(got.Calls) != 2 {
		t.Fatalf("a refused repeat recorded a call: %d attempts, %d calls", got.Verification.VoiceAttempts, len(got.Calls))
	}
	keyed := voiceOrder("+8801711000616")
	in := map[string]any{"result": shield.ManualNoAnswer, "attempt": 1}
	tok := h.env.Token(t)
	first := h.env.Do(t, "POST", "/v1/shield/orders/"+keyed.ID.String()+"/manual-call", tok, in, "Idempotency-Key", "mark-keyed-1")
	testkit.Status(t, first, 200)
	replay := h.env.Do(t, "POST", "/v1/shield/orders/"+keyed.ID.String()+"/manual-call", tok, in, "Idempotency-Key", "mark-keyed-1")
	testkit.Status(t, replay, 200)
	if replay.Header().Get("Idempotent-Replayed") != "true" || len(h.view(t, keyed.ID).Calls) != 1 {
		t.Fatalf("a replayed mark: replayed %q, %d calls", replay.Header().Get("Idempotent-Replayed"), len(h.view(t, keyed.ID).Calls))
	}
	h.settle(t)
	if n := len(h.phoneSim(t).Calls()); n != 1 { // the automated order's call only
		t.Fatalf("%d automated calls placed while voice is off", n)
	}
	if got := mark(na, shield.ManualNoAnswer, 200); got.State == shield.StManualReview || h.orders.status(na.ID) != contracts.StatusAdvanceRequired {
		t.Fatalf("after the last attempt: %s / order %s", got.State, h.orders.status(na.ID))
	}

	// refusals: an order not waiting for its call, a bad result, a role without the permission
	mark(auto, shield.ManualConfirmed, 409)
	other := voiceOrder("+8801711000615")
	mark(other, "maybe", 400)
	if rec := h.do(t, "POST", "/v1/shield/orders/"+other.ID.String()+"/manual-call", map[string]any{"result": "confirmed", "attempt": 1}, "viewer"); rec.Code != 403 {
		t.Fatalf("a viewer marked a call: %d", rec.Code)
	}
}

// scriptBrain records the facts shield sends to owletly-brain's /v1/voice/script.
type scriptBrain struct {
	brain.Client
	got []brain.VoiceScriptRequest
}

func (b *scriptBrain) VoiceScript(ctx context.Context, req brain.VoiceScriptRequest) (brain.VoiceScript, error) {
	b.got = append(b.got, req)
	return b.Client.VoiceScript(ctx, req)
}

// GET …/call-script: the normalised number with its tel: link and the Bangla script owletly-brain writes.
func TestCallScriptForTheManualQueue(t *testing.T) {
	h := newHarness(t)
	rb := &scriptBrain{Client: h.env.Deps.Integr.Brain()}
	h.env.Deps.Integr.SetBrain(rb)
	h.setSettings(t, h.env.Tenant, map[string]any{"merchant_name": "Dhaka Threads"})
	o := h.newOrder(t, "01711-000621", 150000, 12000)
	rec := h.do(t, "GET", "/v1/shield/orders/"+o.ID.String()+"/call-script", nil, "viewer")
	testkit.Status(t, rec, 200)
	cs := testkit.JSON[shield.CallScript](t, rec)
	if cs.Phone != "+8801711000621" || cs.PhoneLocal != "01711000621" || cs.TelURL != "tel:+8801711000621" || cs.Language != "bn" || len(cs.Turns) == 0 {
		t.Fatalf("script %+v", cs)
	}
	text := ""
	for _, tu := range cs.Turns {
		text += tu.Text + " "
	}
	if !strings.Contains(text, "Dhaka Threads") || !strings.ContainsAny(text, "অআইউএও") {
		t.Fatalf("not a Bangla script naming the shop: %q", text)
	}
	// the facts carry owletly-brain's own field names (schemas.VoiceOrder), so its script names the shop and reads the order
	if len(rb.got) != 1 || rb.got[0].Language != "bn" {
		t.Fatalf("brain requests %+v", rb.got)
	}
	f := rb.got[0].Order
	items, _ := f["items"].([]map[string]any)
	if f["shop_name"] != "Dhaka Threads" || f["customer_name"] != "Test Customer" || f["cod_amount_minor"] != int64(150000) ||
		f["address"] != "House 23, Road 7/A, Dhanmondi, Dhaka" || len(items) != 1 || items[0]["quantity"] != int64(1) || items[0]["name"] != "Jamdani saree" {
		t.Fatalf("facts %+v", f)
	}
	if rec := h.do(t, "GET", "/v1/shield/orders/"+o.ID.String()+"/call-script?language=fr", nil); rec.Code != 400 {
		t.Fatalf("language fr: %d", rec.Code)
	}
}

// A call scheduled while voice was on is not placed once the flag is switched off: the order goes to the manual queue.
func TestScheduledCallWaitsForStaffOnceVoiceIsOff(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"voice_quiet_hours": map[string]any{"start": "00:00", "end": "23:59"}})
	h.courierSim(t, "steadfast").SetHistory("+8801711000631", courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, "+8801711000631", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil) // scheduled, deferred by the quiet hours
	if v := h.view(t, o.ID); v.Verification.State != shield.StVoicePending || v.Verification.NextAttemptAt == nil {
		t.Fatalf("not scheduled: %+v", v.Verification)
	}
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, false)
	h.advance(t, 24*time.Hour)
	v := h.view(t, o.ID)
	if v.Verification.State != shield.StManualReview || len(v.Calls) != 0 || len(h.phoneSim(t).Calls()) != 0 {
		t.Fatalf("after switching voice off: %s, %d calls", v.Verification.State, len(v.Calls))
	}
	if got := testkit.JSON[shield.Verification](t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/manual-call",
		map[string]any{"result": "confirmed", "attempt": v.Verification.VoiceAttempts + 1})); got.State != shield.StApproved {
		t.Fatalf("marked: %s", got.State)
	}
}

// The review tab's rows carry the number to call, normalised on the server (contracts.NormalizePhone) whatever form the
// order stores it in; rows that do not wait in manual review, and lists without include=call, carry none.
func TestReviewRowsCarryTheNormalisedNumber(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, false)
	h.courierSim(t, "steadfast").SetHistory("+8801711000641", courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, "০১৭১১-০০০৬৪১", 150000, 12000) // Bangla digits and a dash, as a shopper may type it
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	type row struct {
		OrderID string             `json:"order_id"`
		State   string             `json:"state"`
		Call    *shield.CallNumber `json:"call"`
	}
	list := func(q string) []row {
		t.Helper()
		rec := h.do(t, "GET", "/v1/shield/verifications?"+q, nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[struct {
			Data []row `json:"data"`
		}](t, rec).Data
	}
	rows := list("state=manual_review&include=call")
	if len(rows) != 1 || rows[0].OrderID != o.ID.String() || rows[0].Call == nil {
		t.Fatalf("review rows %+v", rows)
	}
	if c := rows[0].Call; c.Phone != "+8801711000641" || c.PhoneLocal != "01711000641" || c.TelURL != "tel:+8801711000641" {
		t.Fatalf("call number %+v", c)
	}
	if rows := list("state=manual_review"); len(rows) != 1 || rows[0].Call != nil {
		t.Fatalf("without include=call: %+v", rows)
	}
	// a number that cannot be called: the row has no call
	bad := h.newOrder(t, "12345", 150000, 12000)
	h.orderEvent(t, bad, contracts.StatusPendingVerification, nil)
	h.settle(t)
	for _, r := range list("include=call") {
		if r.OrderID == bad.ID.String() && r.Call != nil {
			t.Fatalf("an uncallable number got a call link: %+v", r)
		}
	}
}

// Branch scope (public beta B2) on the manual queue: the number, the call script and the mark are read through sales
// as the caller, so a member scoped to one branch gets none of them for another branch's order (403 branch_forbidden),
// and the review list leaves such a row without a number instead of failing or logging a warning on every refetch.
func TestManualQueueKeepsToTheCallersBranches(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, h.env.Tenant, shield.FlagVoice, false)
	logs := shield.CaptureLogForTest(t, findShield(t, h))
	ctg, sylhet := ids.New(), ids.New()
	waiting := func(phone string, branch uuid.UUID) contracts.OrderSnapshot {
		t.Helper()
		h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 6, Returned: 4}) // score 32: voice
		o := h.newOrder(t, phone, 150000, 12000)
		o.BranchID = branch
		h.orders.put(o)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		return o
	}
	own, other := waiting("+8801711000651", ctg), waiting("+8801711000652", sylhet)
	tok := h.env.BranchToken(t, []string{"branch_manager"}, ctg)
	forbidden := func(rec *httptest.ResponseRecorder, what string) {
		t.Helper()
		if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Fatalf("%s for another branch's order: %d %s, want 403 branch_forbidden", what, rec.Code, rec.Body)
		}
	}

	// the review rows: the own branch's carries its number, the other branch's none
	for range 2 { // the console refetches
		rec := h.env.Do(t, "GET", "/v1/shield/verifications?state=manual_review&include=call", tok, nil)
		testkit.Status(t, rec, 200)
		calls := map[string]*shield.CallNumber{}
		for _, r := range testkit.JSON[struct {
			Data []shield.VerificationWithCall `json:"data"`
		}](t, rec).Data {
			calls[r.OrderID.String()] = r.Call
		}
		if c := calls[own.ID.String()]; c == nil || c.Phone != "+8801711000651" {
			t.Fatalf("the own branch's row: %+v", c)
		}
		if c, listed := calls[other.ID.String()]; listed && c != nil {
			t.Fatalf("another branch's row carries its customer's number: %+v", c)
		}
	}
	if l := logs(); strings.Contains(l, "could not be read") {
		t.Fatalf("another branch's row logged a warning: %s", l)
	}

	// the call script
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/orders/"+own.ID.String()+"/call-script", tok, nil), 200)
	forbidden(h.env.Do(t, "GET", "/v1/shield/orders/"+other.ID.String()+"/call-script", tok, nil), "the call script")

	// the mark: refused before anything is recorded, and it records for the own branch
	scoped := httpx.WithPrincipal(h.ctx, httpx.Principal{TenantID: h.env.Tenant, UserID: ids.New(), Roles: []string{"branch_manager"},
		BranchIDs: []uuid.UUID{ctg}})
	_, err := shield.MarkCalledForTest(findShield(t, h), scoped, h.env.Tenant, other.ID,
		shield.ManualCallInput{Result: shield.ManualNoAnswer, Attempt: 1})
	if a := apperr.From(err); a == nil || a.Code != "branch_forbidden" {
		t.Fatalf("marking another branch's call: %v, want branch_forbidden", err)
	}
	if v := h.view(t, other.ID); v.Verification.VoiceAttempts != 0 || len(v.Calls) != 0 {
		t.Fatalf("a refused mark recorded a call: %d attempts, %d calls", v.Verification.VoiceAttempts, len(v.Calls))
	}
	if v, err := shield.MarkCalledForTest(findShield(t, h), scoped, h.env.Tenant, own.ID,
		shield.ManualCallInput{Result: shield.ManualConfirmed, Attempt: 1}); err != nil || v.State != shield.StApproved {
		t.Fatalf("marking the own branch's call: %+v %v", v.State, err)
	}
	// over HTTP the branch manager has no shield.verification.manage at all
	if rec := h.env.Do(t, "POST", "/v1/shield/orders/"+other.ID.String()+"/manual-call", tok,
		map[string]any{"result": "confirmed", "attempt": 1}); rec.Code != 403 {
		t.Fatalf("a branch manager marked a call over HTTP: %d %s", rec.Code, rec.Body)
	}
}
