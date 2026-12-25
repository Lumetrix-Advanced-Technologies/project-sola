package shield_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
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
		if _, listed := calls[other.ID.String()]; listed { // BUG-1460: not even the row
			t.Fatalf("another branch's review row is listed")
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

// BUG-1460: shield's own lists narrow a branch-scoped caller to their branches like sales' orders: the verifications
// (and their count), assessments, voice calls and advance payments of another branch's order are absent, and its single
// reads are 403 branch_forbidden; an unscoped member sees both. Rows written before migration 0047 carry no branch
// and are hidden from the scoped caller until the provenance pass labels them from the order.
func TestShieldListsKeepToTheCallersBranches(t *testing.T) {
	h := newHarness(t)
	ctg, sylhet := ids.New(), ids.New()
	placed := func(phone string, branch uuid.UUID) contracts.OrderSnapshot {
		t.Helper()
		h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 6, Returned: 4}) // score 32: voice
		o := h.newOrder(t, phone, 150000, 12000)
		o.BranchID = branch
		h.orders.put(o)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		return o
	}
	own, other := placed("+8801711000661", ctg), placed("+8801711000662", sylhet)
	if v := h.view(t, other.ID); len(v.Calls) == 0 {
		t.Fatalf("no call placed for the other branch's order: %+v", v.Verification)
	}
	scoped := h.env.BranchToken(t, []string{"branch_manager"}, ctg)
	owner := h.env.Token(t, "owner")
	orderIDs := func(tok, path string) map[string]bool {
		t.Helper()
		rec := h.env.Do(t, "GET", path, tok, nil)
		testkit.Status(t, rec, 200)
		out := map[string]bool{}
		for _, r := range testkit.JSON[struct {
			Data []struct {
				OrderID uuid.UUID `json:"order_id"`
			} `json:"data"`
		}](t, rec).Data {
			out[r.OrderID.String()] = true
		}
		return out
	}
	for _, path := range []string{"/v1/shield/verifications", "/v1/shield/assessments", "/v1/shield/voice-calls"} {
		if got := orderIDs(scoped, path); !got[own.ID.String()] || got[other.ID.String()] {
			t.Errorf("%s for the Chattogram manager: %v", path, got)
		}
		if got := orderIDs(owner, path); !got[own.ID.String()] || !got[other.ID.String()] {
			t.Errorf("%s for the owner: %v", path, got)
		}
	}
	total := func(tok string) int {
		t.Helper()
		return testkit.JSON[struct {
			Total int `json:"total"`
		}](t, h.env.Do(t, "GET", "/v1/shield/verifications", tok, nil)).Total
	}
	if a, b := total(scoped), total(owner); a != 1 || b != 2 {
		t.Errorf("verification totals: scoped %d, owner %d", a, b)
	}
	forbidden := func(path string) {
		t.Helper()
		if rec := h.env.Do(t, "GET", path, scoped, nil); rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Errorf("%s: %d %s, want 403 branch_forbidden", path, rec.Code, rec.Body)
		}
	}
	ov := h.view(t, other.ID)
	forbidden("/v1/shield/orders/" + other.ID.String())
	forbidden("/v1/shield/assessments/" + ov.Assessment.ID.String())
	forbidden("/v1/shield/voice-calls/" + ov.Calls[0].ID.String())
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/orders/"+own.ID.String(), scoped, nil), 200)
	// the workspace's figures have no branch form (BUG-1502)
	forbidden("/v1/shield/stats")
	forbidden("/v1/shield/calibration")
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/stats", owner, nil), 200)
	// the customer reports are the workspace's by design (one active report per number, weighing on every branch's
	// orders): a branch manager reads them like crm's contacts
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/blacklist", scoped, nil), 200)

	// rows from before 0047: hidden from the scoped caller until labelled from the order
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		for _, q := range []string{`UPDATE shield.verifications SET branch_id = NULL WHERE tenant_id = $1`,
			`UPDATE shield.assessments SET branch_id = NULL WHERE tenant_id = $1`} {
			if _, err := tx.Exec(h.ctx, q, h.env.Tenant); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := orderIDs(scoped, "/v1/shield/verifications"); len(got) != 0 {
		t.Fatalf("unlabelled rows shown to a scoped caller: %v", got)
	}
	// the single reads ask sales for an unlabelled order's branch (BUG-1460 review): the own branch's opens, the
	// other's stays refused
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/orders/"+own.ID.String(), scoped, nil), 200)
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/assessments/"+h.view(t, own.ID).Assessment.ID.String(), scoped, nil), 200)
	forbidden("/v1/shield/orders/" + other.ID.String())
	forbidden("/v1/shield/assessments/" + ov.Assessment.ID.String())
	forbidden("/v1/shield/voice-calls/" + ov.Calls[0].ID.String())
	if got := orderIDs(owner, "/v1/shield/verifications"); len(got) != 2 {
		t.Fatalf("unlabelled rows for the owner: %v", got)
	}
	if n, left, err := shield.LabelBranchesForTest(findShield(t, h), h.ctx); err != nil || n != 2 || left != 0 {
		t.Fatalf("labelled %d orders, %d workspaces left: %v", n, left, err)
	}
	if got := orderIDs(scoped, "/v1/shield/verifications"); !got[own.ID.String()] || got[other.ID.String()] {
		t.Fatalf("after labelling: %v", got)
	}
	if got := orderIDs(scoped, "/v1/shield/assessments"); !got[own.ID.String()] || got[other.ID.String()] {
		t.Fatalf("assessments after labelling: %v", got)
	}
	if n, _, err := shield.LabelBranchesForTest(findShield(t, h), h.ctx); err != nil || n != 0 {
		t.Fatalf("a second pass labelled %d: %v", n, err)
	}
}

// BUG-1460 review: an order shield never assessed (a prepaid order booked through dispatch) has no shield row to take
// a branch from, so its shield view asks sales as the caller: a branch-scoped dispatcher opens their own branch's
// parcel's order from the Dispatch drawer, and another branch's, or an order sales does not hold, stays 403.
func TestOrderViewOfAnUnassessedOrderKeepsToTheCallersBranches(t *testing.T) {
	h := newHarness(t)
	h.courierSim(t, "steadfast")
	ctg, sylhet := ids.New(), ids.New()
	booked := func(phone string, branch uuid.UUID) contracts.OrderSnapshot {
		t.Helper()
		o := h.newOrder(t, phone, 150000, 6000)
		o.BranchID, o.Status, o.PaymentMethod = branch, contracts.StatusReadyForDispatch, "bkash"
		h.orders.put(o)
		h.orders.setPaid(o.ID, 150000) // prepaid: never in pending_verification, never assessed
		testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID, "courier": "steadfast"}, "warehouse"), 201)
		return o
	}
	own, other := booked("+8801711000681", ctg), booked("+8801711000682", sylhet)
	if v := h.view(t, own.ID); v.Assessment != nil || v.Verification != nil || len(v.Shipments) != 1 {
		t.Fatalf("setup: the order has shield rows to take a branch from or no parcel: %+v", v)
	}
	scoped := h.env.BranchToken(t, []string{"branch_manager"}, ctg)
	rec := h.env.Do(t, "GET", "/v1/shield/orders/"+own.ID.String(), scoped, nil)
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[shield.OrderView](t, rec); len(v.Shipments) != 1 {
		t.Fatalf("the own branch's order view: %+v", v)
	}
	for _, id := range []uuid.UUID{other.ID, ids.New()} {
		if rec := h.env.Do(t, "GET", "/v1/shield/orders/"+id.String(), scoped, nil); rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Errorf("order %s: %d %s, want 403 branch_forbidden", id, rec.Code, rec.Body)
		}
	}
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/orders/"+other.ID.String(), h.env.Token(t, "owner"), nil), 200)
}

// BUG-1460 review: advance payments are listed under their verification's branch and the single read refuses another
// branch's; an unscoped member sees both.
func TestAdvancePaymentsKeepToTheCallersBranches(t *testing.T) {
	h := newHarness(t)
	ctg, sylhet := ids.New(), ids.New()
	asked := func(phone string, branch uuid.UUID) shield.AdvancePayment {
		t.Helper()
		h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 0, Returned: 20}) // advance fee
		o := h.newOrder(t, phone, 250000, 12500)
		o.BranchID = branch
		h.orders.put(o)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		v := h.view(t, o.ID)
		if len(v.Advances) != 1 {
			t.Fatalf("no advance requested: %+v", v.Verification)
		}
		return v.Advances[0]
	}
	own, other := asked("+8801711000691", ctg), asked("+8801711000692", sylhet)
	scoped := h.env.BranchToken(t, []string{"branch_manager"}, ctg)
	owner := h.env.Token(t, "owner")
	listed := func(tok string) map[uuid.UUID]bool {
		t.Helper()
		rec := h.env.Do(t, "GET", "/v1/shield/advance-payments", tok, nil)
		testkit.Status(t, rec, 200)
		out := map[uuid.UUID]bool{}
		for _, p := range testkit.JSON[struct {
			Data []shield.AdvancePayment `json:"data"`
		}](t, rec).Data {
			out[p.ID] = true
		}
		return out
	}
	if got := listed(scoped); !got[own.ID] || got[other.ID] {
		t.Errorf("advance payments for the Chattogram manager: %v", got)
	}
	if got := listed(owner); !got[own.ID] || !got[other.ID] {
		t.Errorf("advance payments for the owner: %v", got)
	}
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/advance-payments/"+own.ID.String(), scoped, nil), 200)
	if rec := h.env.Do(t, "GET", "/v1/shield/advance-payments/"+other.ID.String(), scoped, nil); rec.Code != 403 ||
		testkit.ProblemCode(rec) != "branch_forbidden" {
		t.Errorf("another branch's advance payment: %d %s, want 403 branch_forbidden", rec.Code, rec.Body)
	}
	testkit.Status(t, h.env.Do(t, "GET", "/v1/shield/advance-payments/"+other.ID.String(), owner, nil), 200)
}

// BUG-1460 review: a backlog of rows from before migration 0047 is finished by follow-up runs of shield.label_branches,
// not one bounded run per hourly pass; an order sales does not hold is read once per sweep and never keeps the
// follow-up running; and a "port" assessment (contracts.Risk.Assess, which requires its order id) is labelled from its
// order like the others (migration 0048).
func TestBranchLabellingFinishesABacklog(t *testing.T) {
	h := newHarness(t)
	shield.SetLabelBranchLimitsForTest(t, 2, 1) // two orders a run
	ctg := ids.New()
	placed := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		o := h.newOrder(t, phone, 90000, 6000)
		o.BranchID = ctg
		h.orders.put(o)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		return o
	}
	for i := range 4 {
		placed(fmt.Sprintf("+88017110007%02d", i))
	}
	gone := map[uuid.UUID]bool{}
	for i := range 2 { // orders sales no longer holds
		o := placed(fmt.Sprintf("+88017110008%02d", i))
		h.orders.drop(o.ID)
		gone[o.ID] = true
	}
	po := h.newOrder(t, "+8801711000790", 90000, 6000)
	po.BranchID = ctg
	h.orders.put(po)
	risk, err := ports.Get[contracts.Risk](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := risk.Assess(h.ctx, h.env.Tenant, contracts.AssessInput{OrderID: po.ID, Phone: "+8801711000790", AmountMinor: 90000,
		Currency: "BDT", Channel: contracts.ChannelMessenger, Address: po.ShippingAddress}); err != nil {
		t.Fatal(err)
	}
	// written with its order's branch at once (portBranch), not only by the next hourly pass
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.assessments WHERE order_id = $1 AND trigger = 'port' AND branch_id = $2`,
		po.ID, ctg); n != 1 {
		t.Fatalf("%d port assessments with the order's branch", n)
	}
	// an order sales does not hand over (not committed yet) is written without one, for the labelling pass
	unheld := h.newOrder(t, "+8801711000791", 90000, 6000)
	h.orders.drop(unheld.ID)
	if _, err := risk.Assess(h.ctx, h.env.Tenant, contracts.AssessInput{OrderID: unheld.ID, Phone: "+8801711000791", AmountMinor: 90000,
		Currency: "BDT", Channel: contracts.ChannelMessenger, Address: unheld.ShippingAddress}); err != nil {
		t.Fatal(err)
	}
	gone[unheld.ID] = true
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.assessments WHERE order_id = $1 AND branch_id IS NULL`, unheld.ID); n != 1 {
		t.Fatalf("an order sales does not hold: %d unlabelled port assessments", n)
	}
	// every row as before 0047
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		for _, q := range []string{`UPDATE shield.verifications SET branch_id = NULL WHERE tenant_id = $1`,
			`UPDATE shield.assessments SET branch_id = NULL WHERE tenant_id = $1`} {
			if _, err := tx.Exec(h.ctx, q, h.env.Tenant); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	unlabelled := func() map[uuid.UUID]bool {
		t.Helper()
		out := map[uuid.UUID]bool{}
		if err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
			rows, err := tx.Query(h.ctx, `SELECT order_id FROM shield.verifications WHERE branch_id IS NULL
				UNION SELECT order_id FROM shield.assessments WHERE branch_id IS NULL`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				out[id] = true
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if n := len(unlabelled()); n != 8 {
		t.Fatalf("%d unlabelled orders, want 8", n)
	}

	// one run reads two orders and leaves the workspace for a follow-up
	if n, left, err := shield.LabelBranchesForTest(findShield(t, h), h.ctx); err != nil || n > 2 || left != 1 {
		t.Fatalf("one run: %d labelled, %d workspaces left: %v", n, left, err)
	}
	// the hourly pass and its follow-ups finish the sweep; only the orders sales does not hold stay unlabelled
	if _, err := h.env.Deps.Jobs.Enqueue(h.ctx, jobs.Job{Kind: shield.JobNetworkProvenance}); err != nil {
		t.Fatal(err)
	}
	h.settle(t)
	got := unlabelled()
	for id := range got {
		if !gone[id] {
			t.Errorf("order %s is still unlabelled after the sweep", id)
		}
	}
	if len(got) != len(gone) {
		t.Fatalf("unlabelled after the sweep: %v, want only the orders sales does not hold", got)
	}
	var done, active int
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FILTER (WHERE status = 'done'), count(*) FILTER (WHERE status IN ('pending','running','failed'))
			FROM platform.jobs WHERE kind = $1`, shield.JobLabelBranches).Scan(&done, &active)
	}); err != nil {
		t.Fatal(err)
	}
	if done < 2 || active != 0 {
		t.Fatalf("shield.label_branches: %d runs done, %d still queued", done, active)
	}

	// the port assessment is now the Chattogram manager's
	rec := h.env.Do(t, "GET", "/v1/shield/assessments", h.env.BranchToken(t, []string{"branch_manager"}, ctg), nil)
	testkit.Status(t, rec, 200)
	seen := false
	for _, r := range testkit.JSON[struct {
		Data []struct {
			OrderID uuid.UUID `json:"order_id"`
		} `json:"data"`
	}](t, rec).Data {
		seen = seen || r.OrderID == po.ID
	}
	if !seen {
		t.Fatalf("the port assessment is not listed for its branch's manager: %s", rec.Body)
	}
}

// BUG-1460 review: the follow-up's requests merge workspace by workspace. The hourly pass's new sweep and a running
// follow-up's own continuation are both kept, whichever lands last, so no workspace waits for the next hour.
func TestBranchLabellingRequestsMerge(t *testing.T) {
	h := newHarness(t)
	m := findShield(t, h)
	a, b, c := ids.New(), ids.New(), ids.New()
	cursorA, cursorA2 := ids.New(), ids.New()
	payloads := func() (map[uuid.UUID]uuid.UUID, map[uuid.UUID]uuid.UUID) {
		t.Helper()
		var payload, rerun []byte
		if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT payload, rerun_payload FROM platform.jobs WHERE kind = $1
				AND status IN ('pending','running','failed')`, shield.JobLabelBranches).Scan(&payload, &rerun)
		}); err != nil {
			t.Fatal(err)
		}
		decode := func(raw []byte) map[uuid.UUID]uuid.UUID {
			out := map[uuid.UUID]uuid.UUID{}
			if raw != nil {
				if err := json.Unmarshal(raw, &out); err != nil {
					t.Fatalf("payload %s: %v", raw, err)
				}
			}
			return out
		}
		return decode(payload), decode(rerun)
	}
	queue := func(left map[uuid.UUID]uuid.UUID) {
		t.Helper()
		if err := shield.ContinueLabellingForTest(m, h.ctx, left); err != nil {
			t.Fatal(err)
		}
	}

	// a queued follow-up takes a later request's workspaces without losing its own
	queue(map[uuid.UUID]uuid.UUID{a: cursorA})
	queue(map[uuid.UUID]uuid.UUID{b: uuid.Nil})
	if p, _ := payloads(); len(p) != 2 || p[a] != cursorA || p[b] != uuid.Nil {
		t.Fatalf("queued follow-up: %v", p)
	}

	// while it runs: the hourly pass's sweep and the run's own continuation make one rerun holding both
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE platform.jobs SET status = 'running', locked_by = 'test', locked_at = now() WHERE kind = $1`,
			shield.JobLabelBranches)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	queue(map[uuid.UUID]uuid.UUID{c: uuid.Nil}) // the hourly pass
	queue(map[uuid.UUID]uuid.UUID{a: cursorA2}) // the running follow-up continues
	if _, r := payloads(); len(r) != 2 || r[c] != uuid.Nil || r[a] != cursorA2 {
		t.Fatalf("the rerun of a running follow-up: %v", r)
	}
}
