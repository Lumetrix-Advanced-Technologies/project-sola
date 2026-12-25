package pilot_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (w *world) proposalList(token, query string) pilot.ProposalsView {
	w.t.Helper()
	rec := w.env.Do(w.t, "GET", "/v1/pilot/proposals"+query, token, nil)
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[pilot.ProposalsView](w.t, rec)
}

// proposalsAbout are the proposals of a rule about one entity (an order, a conversation, ...).
func (w *world) proposalsAbout(rule string, subject uuid.UUID) []pilot.Proposal {
	w.t.Helper()
	var out []pilot.Proposal
	for _, p := range w.proposalList(w.owner, "?rule="+rule+"&limit=200").Data {
		if p.Subject == subject.String() {
			out = append(out, p)
		}
	}
	return out
}

// theProposal is the one proposal of a rule about an entity.
func (w *world) theProposal(rule string, subject uuid.UUID) pilot.Proposal {
	w.t.Helper()
	ps := w.proposalsAbout(rule, subject)
	if len(ps) != 1 {
		w.t.Fatalf("%d %s proposals about %s, want 1: %+v", len(ps), rule, subject, ps)
	}
	return ps[0]
}

func (w *world) proposal(id uuid.UUID) pilot.Proposal {
	w.t.Helper()
	rec := w.env.Do(w.t, "GET", "/v1/pilot/proposals/"+id.String(), w.owner, nil)
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[pilot.Proposal](w.t, rec)
}

func (w *world) runJobs() int {
	w.t.Helper()
	return w.env.RunJobs(w.t, pilot.JobExecute)
}

// actNow switches an action to "act" with the owner's audited override of the seven dry-run days (the plan has act).
func (w *world) actNow(action string, extra map[string]any) {
	w.t.Helper()
	body := map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "the testers' own shop"}
	for k, v := range extra {
		body[k] = v
	}
	w.put(w.owner, action, body, 200, "")
}

// executions counts the executor's own audit rows for a proposal (one per command call).
func (w *world) executions(proposal uuid.UUID) int {
	w.t.Helper()
	n := 0
	for _, r := range w.auditOf(proposal) {
		if r.action == pilot.AuditExecuted {
			n++
		}
	}
	return n
}

// keyInProgress leaves a proposal's idempotency key as a crash in the middle of its command call would: claimed for
// the very request the executor sends (scope: the workspace and the agent), with no answer stored.
func (w *world) keyInProgress(action string, p pilot.Proposal) {
	w.t.Helper()
	a, _ := pilot.ActionByCode(action)
	target, body, err := a.Request(p.Input)
	if err != nil {
		w.t.Fatal(err)
	}
	var raw []byte
	if body != nil {
		if raw, err = json.Marshal(body); err != nil {
			w.t.Fatal(err)
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		w.t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(a.Method + " " + u.Path + "?" + u.RawQuery + "\n" + string(raw)))
	now := w.env.Clock.Now()
	if err := w.env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO platform.idempotency_keys (scope, key, method, path, request_hash, status_code, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, 0, $6, $7)`, w.tid.String()+":agent:"+pilot.Agent, pilot.IdempotencyKeyOf(p.ID), a.Method, u.Path,
			hex.EncodeToString(sum[:]), now, now.Add(24*time.Hour))
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) sameEvent(id uuid.UUID, typ string, data any) events.Event {
	w.t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		w.t.Fatal(err)
	}
	return events.Event{ID: id, Type: typ, TenantID: w.tid, Source: strings.SplitN(typ, ".", 2)[0], Subject: "s", Version: 1,
		OccurredAt: w.env.Clock.Now(), Data: raw}
}

// Each mode does what it says, on proposals the rule confirm_new_draft makes from sales.order.created: off records
// nothing; dry_run records what would have happened and runs nothing; suggest and approve record and wait for a person;
// act runs the command as the agent principal through its job and records the outcome with the amount; a day's count
// limit refuses; quiet hours hold an act until they end; a policy changed before the job ran records what it now is;
// an order that moved on is skipped.
func TestRuntimeModesDoWhatTheySay(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	pid := w.product("RT-MODES")
	draft := func() uuid.UUID {
		o := w.draftOrder(pid)
		w.env.Drain(t)
		return o
	}

	// off (the default): not even a record
	o := draft()
	if ps := w.proposalsAbout(pilot.RuleConfirmNewDraft, o); len(ps) != 0 {
		t.Fatalf("off made a proposal: %+v", ps)
	}

	// dry run: what it would have done (act: the plan has it), with the amount; nothing runs
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run"}, 200, "")
	o = draft()
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	if p.Status != pilot.StatusDryRun || !p.DryRun || p.Outcome != pilot.OutcomeAct || p.Mode != pilot.ModeDryRun || p.Action != confirm ||
		p.AmountMinor == nil || *p.AmountMinor < 120000 || p.Currency == nil || *p.Currency != "BDT" || p.SourceEventType != "sales.order.created" ||
		p.PolicyID == nil || p.Input["order_id"] != o.String() || p.Title != "Confirm an order" {
		t.Fatalf("dry run %+v", p)
	}
	w.runJobs()
	if s := w.order(o).Status; s != "draft" {
		t.Fatalf("a dry run confirmed the order: %s", s)
	}

	// suggest and approve: recorded, nothing runs
	w.put(w.owner, confirm, map[string]any{"mode": "suggest"}, 200, "")
	o = draft()
	if p := w.theProposal(pilot.RuleConfirmNewDraft, o); p.Status != pilot.StatusSuggested || p.Outcome != pilot.OutcomeSuggest || p.DryRun {
		t.Fatalf("suggest %+v", p)
	}
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	approve := draft()
	if p := w.theProposal(pilot.RuleConfirmNewDraft, approve); p.Status != pilot.StatusAwaitingApproval || p.Outcome != pilot.OutcomeApprove || p.TwoStep {
		t.Fatalf("approve %+v", p)
	}
	w.runJobs()
	if s := w.order(approve).Status; s != "draft" {
		t.Fatalf("an approval ran before anyone approved it: %s", s)
	}

	// act: queued, run by its job as the agent principal; the waiting approval counts towards the day's limit
	w.actNow(confirm, map[string]any{"daily_count": 2})
	o = draft()
	p = w.theProposal(pilot.RuleConfirmNewDraft, o)
	if p.Status != pilot.StatusQueued || p.Outcome != pilot.OutcomeAct || p.Attempts != 0 {
		t.Fatalf("act before its job %+v", p)
	}
	if n := w.runJobs(); n != 1 {
		t.Fatalf("%d jobs ran, want 1", n)
	}
	p = w.proposal(p.ID)
	agent := w.agentView()
	if p.Status != pilot.StatusExecuted || p.HTTPStatus == nil || *p.HTTPStatus != http.StatusOK || p.Attempts != 1 || p.ExecutedAt == nil ||
		p.AgentID == nil || agent.Principal == nil || *p.AgentID != agent.Principal.ID || p.Error != nil || p.Replayed {
		t.Fatalf("act %+v", p)
	}
	if s := w.order(o).Status; s == "draft" {
		t.Fatal("the acting autopilot did not confirm the order")
	}
	for _, r := range w.auditOf(p.ID) {
		if r.actorType != audit.ActorAgent || r.actorID != agent.Principal.ID.String() {
			t.Errorf("audit row %+v of the proposal is not the agent's", r)
		}
	}
	if w.executions(p.ID) != 1 {
		t.Fatalf("%d executions", w.executions(p.ID))
	}
	o = draft() // the day holds two (the approval waiting and the one done): refused, not asked
	if p := w.theProposal(pilot.RuleConfirmNewDraft, o); p.Status != pilot.StatusRefused || p.Outcome != pilot.OutcomeRefused ||
		!slices.Contains(p.Reasons, pilot.ReasonOverDailyCount) {
		t.Fatalf("over the day's count %+v", p)
	}
	if w.runJobs() != 0 || w.order(o).Status != "draft" {
		t.Fatal("a refused proposal ran")
	}

	// quiet hours: queued until they end, then run
	now := w.env.Clock.Now().In(clock.Dhaka)
	quiet := map[string]any{"mode": "act", "quiet_hours": map[string]string{"start": now.Add(-time.Hour).Format("15:04"),
		"end": now.Add(time.Hour).Format("15:04")}}
	w.actNow(confirm, quiet) // lifting the day's count again needs the owner's override
	held, another, moved := draft(), draft(), draft()
	ph := w.theProposal(pilot.RuleConfirmNewDraft, held)
	if ph.Status != pilot.StatusQueued || ph.NotBefore == nil || !ph.NotBefore.After(w.env.Clock.Now()) || !slices.Contains(ph.Reasons, pilot.ReasonQuietHours) {
		t.Fatalf("inside the quiet hours %+v", ph)
	}
	if n := w.runJobs(); n != 0 || w.order(held).Status != "draft" {
		t.Fatalf("ran inside the quiet hours (%d jobs)", n)
	}
	// before they end: a person confirms one order themselves
	w.call("POST", "/v1/sales/orders/"+moved.String()+"/confirm", nil, 200)
	w.env.Drain(t)
	w.env.Clock.Advance(2 * time.Hour)
	w.signIn()
	if n := w.runJobs(); n != 3 {
		t.Fatalf("%d jobs after the quiet hours, want 3", n)
	}
	for _, o := range []uuid.UUID{held, another} {
		if p := w.theProposal(pilot.RuleConfirmNewDraft, o); p.Status != pilot.StatusExecuted || w.order(o).Status == "draft" {
			t.Fatalf("after the quiet hours %+v", p)
		}
	}
	if p := w.theProposal(pilot.RuleConfirmNewDraft, moved); p.Status != pilot.StatusSkipped || !slices.Contains(p.Reasons, pilot.ReasonNoLongerApplies) ||
		w.executions(p.ID) != 0 {
		t.Fatalf("an order that moved on %+v", p)
	}

	// a policy changed before the job ran: recorded as what it is now, never run
	now = w.env.Clock.Now().In(clock.Dhaka)
	w.put(w.owner, confirm, map[string]any{"mode": "act", "quiet_hours": map[string]string{"start": now.Add(-time.Hour).Format("15:04"),
		"end": now.Add(time.Hour).Format("15:04")}}, 200, "")
	later := draft()
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	w.env.Clock.Advance(2 * time.Hour)
	w.signIn()
	w.runJobs()
	if p := w.theProposal(pilot.RuleConfirmNewDraft, later); p.Status != pilot.StatusAwaitingApproval || p.Outcome != pilot.OutcomeApprove ||
		!slices.Contains(p.Reasons, pilot.ReasonPolicyChanged) || w.order(later).Status != "draft" {
		t.Fatalf("policy changed before its job %+v", p)
	}
}

// One source event makes exactly one proposal, however often it is delivered (and a second event about the same
// order makes none), and its action runs once: a job run again, or the proposal handed to its job again, does
// nothing. An execution interrupted after the command ran is resumed under the same idempotency key, so the command is
// replayed, not run twice (under a principal created again in between too); one interrupted during the call, or too
// old to resume, is failed with outcome_unknown, never run again.
func TestRuntimeProposesOnceAndRunsOnce(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	w.actNow(confirm, nil)
	pid := w.product("RT-ONCE")
	o := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	payload := map[string]any{"order_id": o, "to_status": "draft", "currency": "BDT", "total_minor": 120000, "channel": "manual"}
	same := w.sameEvent(p.SourceEventID, "sales.order.created", payload)
	for i := 0; i < 3; i++ { // redelivered, bypassing the inbox
		if err := w.pilot.HandleEvent(w.ctx, pilot.RuleConfirmNewDraft, same); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.pilot.HandleEvent(w.ctx, pilot.RuleConfirmNewDraft, w.sameEvent(ids.New(), "sales.order.created", payload)); err != nil {
		t.Fatal(err)
	}
	w.theProposal(pilot.RuleConfirmNewDraft, o)
	if n := w.runJobs(); n != 1 {
		t.Fatalf("%d jobs for one proposal", n)
	}
	if err := w.pilot.RunExecute(w.ctx, w.tid, p.ID); err != nil {
		t.Fatal(err)
	}
	if p := w.proposal(p.ID); p.Status != pilot.StatusExecuted || p.Attempts != 1 || w.executions(p.ID) != 1 {
		t.Fatalf("ran again: %+v, %d executions", p, w.executions(p.ID))
	}

	// a rule without a port check: the same event twice is one proposal
	w.put(w.owner, "connect.listing_draft.publish", map[string]any{"mode": "dry_run"}, 200, "")
	draftID := ids.New()
	ev := w.sameEvent(ids.New(), contracts.EventConnectListingDraftApproved, contracts.ListingDraftEvent{DraftID: draftID, Platform: "shopify"})
	for i := 0; i < 2; i++ {
		if err := w.pilot.HandleEvent(w.ctx, pilot.RulePublishApprovedDraft, ev); err != nil {
			t.Fatal(err)
		}
	}
	if p := w.theProposal(pilot.RulePublishApprovedDraft, draftID); p.Status != pilot.StatusDryRun {
		t.Fatalf("publish dry run %+v", p)
	}

	// a crash after the command ran, before its outcome was written, and the agent principal revoked and created again
	// before the resume: resumed under the same key, whose scope is the agent ("agent:pilot"), not the principal's id,
	// so the command is replayed under the new principal, never run twice
	crashed := w.draftOrder(pid)
	w.env.Drain(t)
	pc := w.theProposal(pilot.RuleConfirmNewDraft, crashed)
	if _, run, err := w.pilot.Claim(w.ctx, w.tid, pc.ID); err != nil || !run {
		t.Fatalf("claim %v %v", run, err)
	}
	first, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: pc.ID, Action: confirm, Input: pc.Input})
	if err != nil || !first.OK || first.Replayed || first.AgentID == nil {
		t.Fatalf("the interrupted call %+v %v", first, err)
	}
	if p := w.proposal(pc.ID); p.Status != pilot.StatusExecuting {
		t.Fatalf("after the crash %+v", p)
	}
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/identity/api-keys/"+first.AgentID.String(), w.owner, nil), 204)
	again, err := w.pilot.SyncAgent(w.ctx, w.tid, w.ownerID, confirm)
	if err != nil || again == nil || again.ID == *first.AgentID {
		t.Fatalf("a new principal: %+v %v", again, err)
	}
	w.runJobs() // its job (still pending) resumes it
	pc = w.proposal(pc.ID)
	if pc.Status != pilot.StatusExecuted || !pc.Replayed || pc.Attempts != 2 || pc.AgentID == nil || *pc.AgentID != again.ID {
		t.Fatalf("resumed %+v", pc)
	}

	// a crash DURING the call (the idempotency key claimed, its answer never stored): the resume is answered by the
	// idempotency store (409 idempotency_in_progress), not by the command, which may have committed — failed with
	// outcome_unknown, never recorded as the command's own failure and never run again
	during := w.draftOrder(pid)
	w.env.Drain(t)
	pd := w.theProposal(pilot.RuleConfirmNewDraft, during)
	if _, run, err := w.pilot.Claim(w.ctx, w.tid, pd.ID); err != nil || !run {
		t.Fatalf("claim %v %v", run, err)
	}
	w.keyInProgress(confirm, pd)
	w.runJobs()
	pd = w.proposal(pd.ID)
	if pd.Status != pilot.StatusFailed || !slices.Contains(pd.Reasons, pilot.ReasonOutcomeUnknown) || pd.Error == nil ||
		pd.Error.Code != pilot.ReasonOutcomeUnknown || !strings.Contains(pd.Error.Message, "idempotency_in_progress") || pd.HTTPStatus == nil || *pd.HTTPStatus != http.StatusConflict || pd.Attempts != 2 {
		t.Fatalf("interrupted during the call %+v %+v", pd, pd.Error)
	}
	if w.runJobs() != 0 {
		t.Fatal("an unknown outcome was run again")
	}

	// interrupted before the call and found only after the idempotency window: failed, never run
	stale := w.draftOrder(pid)
	w.env.Drain(t)
	ps := w.theProposal(pilot.RuleConfirmNewDraft, stale)
	if _, run, err := w.pilot.Claim(w.ctx, w.tid, ps.ID); err != nil || !run {
		t.Fatalf("claim %v %v", run, err)
	}
	w.env.Clock.Advance(pilot.ReplayWindow + time.Minute)
	w.signIn()
	w.runJobs()
	ps = w.proposal(ps.ID)
	if ps.Status != pilot.StatusFailed || !slices.Contains(ps.Reasons, pilot.ReasonOutcomeUnknown) || ps.Error == nil ||
		w.executions(ps.ID) != 0 || w.order(stale).Status != "draft" {
		t.Fatalf("too old to resume %+v", ps)
	}
}

// A command that refuses or fails is recorded on the proposal with its status and problem and never retried; the
// executor refusing before the call (the flag switched off after the proposal was queued) is recorded as refused.
func TestRuntimeFailureIsRecordedNeverRetried(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const publish = "connect.listing_draft.publish"
	w.actNow(publish, nil)
	approved := func(draft uuid.UUID) error { // a draft that does not exist: connect refuses to publish it
		return w.pilot.HandleEvent(w.ctx, pilot.RulePublishApprovedDraft, w.sameEvent(ids.New(), contracts.EventConnectListingDraftApproved,
			contracts.ListingDraftEvent{DraftID: draft, ConnectionID: ids.New(), Platform: "shopify"}))
	}
	draft := ids.New()
	if err := approved(draft); err != nil {
		t.Fatal(err)
	}
	p := w.theProposal(pilot.RulePublishApprovedDraft, draft)
	if p.Status != pilot.StatusQueued || p.Input["draft_id"] != draft.String() {
		t.Fatalf("queued %+v", p)
	}
	if n := w.runJobs(); n != 1 {
		t.Fatalf("%d jobs", n)
	}
	p = w.proposal(p.ID)
	if p.Status != pilot.StatusFailed || p.HTTPStatus == nil || *p.HTTPStatus < 400 || p.Error == nil || p.Error.Code == "" || p.Attempts != 1 ||
		p.ExecutedAt != nil || slices.Contains(p.Reasons, pilot.ReasonOutcomeUnknown) {
		t.Fatalf("failed %+v %+v", p, p.Error)
	}
	if n := w.runJobs(); n != 0 {
		t.Fatalf("a failure was retried by %d jobs", n)
	}
	if err := w.pilot.RunExecute(w.ctx, w.tid, p.ID); err != nil {
		t.Fatal(err)
	}
	if again := w.proposal(p.ID); again.Attempts != 1 || w.executions(p.ID) != 1 {
		t.Fatalf("a failure was retried: %+v", again)
	}

	// queued while on, the flag off before the job: the executor refuses before any call
	draft2 := ids.New()
	if err := approved(draft2); err != nil {
		t.Fatal(err)
	}
	w.flag(false)
	w.runJobs()
	p2 := w.theProposal(pilot.RulePublishApprovedDraft, draft2)
	if p2.Status != pilot.StatusRefused || p2.Error == nil || p2.Error.Code != "pilot_disabled" || w.executions(p2.ID) != 0 {
		t.Fatalf("refused before the call %+v %+v", p2, p2.Error)
	}
	// and with the flag off nothing is proposed at all
	draft3 := ids.New()
	if err := approved(draft3); err != nil {
		t.Fatal(err)
	}
	if ps := w.proposalsAbout(pilot.RulePublishApprovedDraft, draft3); len(ps) != 0 {
		t.Fatalf("proposed while the autopilot is off: %+v", ps)
	}
}

// failingOrders is sales' Orders port answering every read with an error (sales unavailable).
type failingOrders struct{ contracts.Orders }

func (failingOrders) GetOrder(context.Context, uuid.UUID, uuid.UUID) (contracts.OrderSnapshot, error) {
	return contracts.OrderSnapshot{}, errors.New("sales is unavailable")
}

// A job that runs out of attempts before the call (BUG-1413: the rule's re-check kept failing) never leaves its
// proposal queued for good: it is refused with execution_unavailable, frees the day's budget, and never runs, also not
// when sales answers again. An attempt before the last leaves it queued for the retry.
func TestRuntimeExhaustedJobClosesItsProposal(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	w.actNow(confirm, map[string]any{"daily_count": 1})
	pid := w.product("RT-EXHAUST")
	o := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, o)
	if p.Status != pilot.StatusQueued {
		t.Fatalf("queued %+v", p)
	}
	restore := w.pilot.SetOrders(failingOrders{})
	if err := w.pilot.RunExecuteAttempt(w.ctx, w.tid, p.ID, 1, 6); err == nil {
		t.Fatal("the first attempt hid sales' error")
	}
	if got := w.proposal(p.ID); got.Status != pilot.StatusQueued {
		t.Fatalf("after a failed attempt that is not the last: %+v", got)
	}
	if err := w.pilot.RunExecuteAttempt(w.ctx, w.tid, p.ID, 6, 6); err == nil {
		t.Fatal("the last attempt hid sales' error")
	}
	restore()
	got := w.proposal(p.ID)
	if got.Status != pilot.StatusRefused || !slices.Contains(got.Reasons, pilot.ReasonExecutionUnavailable) || got.Error == nil ||
		got.Error.Code != pilot.ReasonExecutionUnavailable || got.Attempts != 0 || w.executions(p.ID) != 0 {
		t.Fatalf("exhausted %+v %+v", got, got.Error)
	}
	if strings.Contains(got.Error.Message, "unavailable\"") || strings.Contains(got.Error.Message, "sales is unavailable") {
		t.Fatalf("the platform's error leaked into the proposal: %q", got.Error.Message)
	}
	// never run again, and the day's count of one is free for the next order
	w.runJobs()
	if again := w.proposal(p.ID); again.Status != pilot.StatusRefused || w.executions(p.ID) != 0 || w.order(o).Status != "draft" {
		t.Fatalf("an abandoned proposal ran: %+v", again)
	}
	o2 := w.draftOrder(pid)
	w.env.Drain(t)
	if p2 := w.theProposal(pilot.RuleConfirmNewDraft, o2); p2.Status != pilot.StatusQueued {
		t.Fatalf("the abandoned proposal still holds the day's count: %+v", p2)
	}
}

// The rule book_ready_order books the courier of an order a person confirmed, once it is ready for dispatch, through
// shield's own booking route as the agent principal.
func TestRuntimeBooksTheCourierOfAReadyOrder(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	w.actNow("shield.courier.book", nil)
	o := w.draftOrder(w.product("RT-BOOK"))
	w.call("POST", "/v1/sales/orders/"+o.String()+"/confirm", nil, 200)
	w.env.Drain(t)
	if w.order(o).Status != "ready_for_dispatch" {
		w.call("POST", "/v1/shield/orders/"+o.String()+"/override", map[string]any{"decision": "auto_approve", "reason": "known customer"}, 200)
		w.env.Drain(t)
	}
	p := w.theProposal(pilot.RuleBookReadyOrder, o)
	if p.Status != pilot.StatusQueued || p.BranchID == nil {
		t.Fatalf("book %+v", p)
	}
	w.runJobs()
	if p = w.proposal(p.ID); p.Status != pilot.StatusExecuted || p.HTTPStatus == nil || *p.HTTPStatus != http.StatusCreated {
		t.Fatalf("booked %+v %+v", p, p.Error)
	}
}

// pilot.proposals forces RLS; a branch manager reads its own branches' proposals only, and none of another branch by id.
func TestProposalsRowLevelSecurityAndBranchScope(t *testing.T) {
	w := newWorld(t)
	w.put(w.owner, "sales.order.confirm", map[string]any{"mode": "dry_run"}, 200, "")
	pid := w.product("RT-RLS")
	b1, b2 := w.branch("CTG", "Chattogram"), w.branch("SYL", "Sylhet")
	inBranch := func(b uuid.UUID) uuid.UUID {
		rec := w.env.Do(t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual", "branch_id": b,
			"customer":         map[string]any{"name": "Rahima Khatun", "phone": "01712345678"},
			"shipping_address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
			"lines":            []map[string]any{{"product_id": pid, "qty": "1"}}, "payment_method": "cod", "submit": false})
		testkit.Status(t, rec, 201)
		return testkit.JSON[idOnly](t, rec).ID
	}
	o1, o2 := inBranch(b1), inBranch(b2)
	w.env.Drain(t)
	p1, p2 := w.theProposal(pilot.RuleConfirmNewDraft, o1), w.theProposal(pilot.RuleConfirmNewDraft, o2)
	if p1.BranchID == nil || *p1.BranchID != b1 || p2.BranchID == nil || *p2.BranchID != b2 {
		t.Fatalf("branches %v %v", p1.BranchID, p2.BranchID)
	}
	mgr, _ := w.member("ctg.manager@pilot.test", []string{"branch_manager"}, b1)
	got := w.proposalList(mgr, "")
	if len(got.Data) != 1 || got.Data[0].ID != p1.ID {
		t.Fatalf("the Chattogram manager sees %+v", got.Data)
	}
	if rec := w.env.Do(t, "GET", "/v1/pilot/proposals/"+p2.ID.String(), mgr, nil); rec.Code != 404 {
		t.Fatalf("another branch's proposal by id: %d", rec.Code)
	}
	if rec := w.env.Do(t, "GET", "/v1/pilot/proposals?status=bogus", w.owner, nil); rec.Code != 400 {
		t.Fatalf("a bad status filter: %d", rec.Code)
	}
	if v := w.proposalList(w.owner, "?status=dry_run&limit=1"); len(v.Data) != 1 || v.NextBefore == nil || len(v.Rules) == 0 {
		t.Fatalf("a page %+v", v)
	}

	other := testkit.NewTenant(t, w.env.DB)
	if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(w.ctx, `SELECT count(*) FROM pilot.proposals`).Scan(&n); err != nil || n != 0 {
			t.Errorf("another workspace sees %d proposals (%v)", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE pilot.proposals SET status='queued' WHERE tenant_id=$1`, w.tid)
		if err != nil {
			return err
		}
		_, err = tx.Exec(w.ctx, `INSERT INTO pilot.proposals (id, tenant_id, action, rule, dedupe_key, source_event_id, source_event_type, input,
				status, mode, outcome, dry_run, two_step, reasons, policy_version, created_at, updated_at)
			VALUES ($1, $2, 'sales.order.confirm', 'confirm_new_draft', 'x', $1, 'sales.order.created', '{}', 'queued', 'act', 'act', false, false,
				'{}', 1, now(), now())`, ids.New(), w.tid)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Fatalf("another workspace wrote a proposal into this one: %v", err)
	}
	if p := w.proposal(p1.ID); p.Status != pilot.StatusDryRun {
		t.Fatalf("changed from another workspace: %+v", p)
	}
}
