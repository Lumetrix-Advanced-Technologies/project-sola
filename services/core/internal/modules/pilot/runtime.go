package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The runtime (task C4, ADR-0030 §5): source event → rule → proposal → decision → execution, each step recorded on the
// proposal (pilot.proposals), never a direct write to another module's schema.
//
//  1. A durable subscription per rule (pilot__<rule>, rules.go) reads its source event. Nothing happens while the flag
//     pilot.enabled is off, or when the action's policy is off ("off: nothing, not even a record").
//  2. The rule proposes one catalogue action. In ONE transaction, serialised per workspace and action so the day's
//     usage counts every earlier proposal, the owner policy decides (Policy.Decide, task C3) and the proposal is
//     inserted with what was decided — queued (act), awaiting_approval, suggested, dry_run or refused, with the
//     amount and the reasons — unique per rule and dedupe key, so a redelivered event proposes nothing more. A queued
//     proposal's job (pilot.execute) is enqueued in the same transaction, to run now or when the quiet hours end; an
//     awaiting_approval one gets its approval and the job that tells its approvers (task C5, approvals.go).
//  3. The job claims the proposal: a queued one is decided again (the policy, the plan or the day may have changed;
//     a change records what it now is, reason policy_changed) and its rule's condition re-checked (skipped,
//     no_longer_applies); then it is marked executing and run through the executor (execute.go) as the agent
//     principal with Idempotency-Key "pilot:<proposal id>". An approved proposal (task C5) runs when the policy
//     decided again still says approve or act (not a dry run, within the limits), whatever the quiet hours.
//  4. The outcome is written on the proposal: executed (2xx), failed (the command's own refusal or error, its status
//     and problem) or refused (the executor refused before the call). A failure is final: the runtime never runs a
//     proposal again once it has an outcome, and a new attempt is a new proposal. The only retry is a proposal left
//     executing by a crash or an error writing its outcome: its job resumes it under the same idempotency key, so a
//     command that ran is replayed rather than run twice — within the key's 24 hours (replayWindow); after that it is
//     failed with reason outcome_unknown and never run again. A crash DURING the call leaves the key in progress (the
//     middleware stores the answer only after the command), so the resume is answered by the idempotency store, not
//     the command: failed, outcome_unknown, never run again (idempotencyAnswer). The key's scope is the workspace and
//     the agent ("agent:pilot", httpx.Principal.Subject), not the principal's id, so a principal revoked and created
//     again between the attempts still replays.

// JobExecute is the job that executes one queued proposal (unique per proposal and run time).
const JobExecute = "pilot.execute"

// replayWindow is how long after its first attempt an interrupted execution may be resumed: within the 24 hours the
// idempotency store keeps the command's answer, with an hour's margin.
const replayWindow = 23 * time.Hour

type executeJob struct {
	ProposalID uuid.UUID `json:"proposal_id"`
}

// decisionInputs is what a decision needs besides the day's usage, read before the proposal's transaction.
type decisionInputs struct {
	rows     []Policy
	currency string
	loc      *time.Location
	entitled bool
}

func (s *service) decisionInputs(ctx context.Context, tenantID uuid.UUID) (decisionInputs, error) {
	cur, _, loc, err := s.workspace(ctx, tenantID)
	if err != nil {
		return decisionInputs{}, err
	}
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return decisionInputs{}, err
	}
	entitled, err := s.actEntitled(ctx, tenantID)
	if err != nil {
		return decisionInputs{}, err
	}
	return decisionInputs{rows: rows, currency: cur, loc: loc, entitled: entitled}, nil
}

// decideIn applies pol to one proposal inside the proposal's transaction (lockAction held): the day's usage of the
// workspace and of the branch, in the workspace's zone, from the proposals (exclude: the one decided again).
func (s *service) decideIn(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Action, pol Policy, amount *money.Amount,
	branchID *uuid.UUID, in decisionInputs, now time.Time, exclude uuid.UUID) (Decision, error) {
	dry := pol.EffectiveMode() == ModeDryRun
	from := clock.StartOfDayIn(now, in.loc)
	to := from.AddDate(0, 0, 1)
	env := Env{Loc: in.loc, ActEntitled: in.entitled}
	var err error
	if env.Usage, err = s.st.usage(ctx, tx, tenantID, a.Code, nil, from, to, dry, exclude); err != nil {
		return Decision{}, err
	}
	if branchID != nil {
		if env.BranchUsage, err = s.st.usage(ctx, tx, tenantID, a.Code, branchID, from, to, dry, exclude); err != nil {
			return Decision{}, err
		}
	}
	return pol.Decide(a, amount, now, env), nil
}

// statusOf is the status a decision gives a proposal.
func statusOf(d Decision) string {
	switch {
	case d.Outcome == OutcomeOff:
		return StatusSkipped
	case d.DryRun:
		return StatusDryRun
	case d.Outcome == OutcomeRefused:
		return StatusRefused
	case d.Outcome == OutcomeSuggest:
		return StatusSuggested
	case d.Outcome == OutcomeApprove:
		return StatusAwaitingApproval
	}
	return StatusQueued // act: now, or when the quiet hours end
}

// applyDecision writes a decision onto a proposal (an off decision keeps the earlier mode and outcome: the row says
// what it was, and skipped with policy_changed says why it did not run).
func applyDecision(p *Proposal, d Decision, pol Policy) {
	p.Status = statusOf(d)
	if d.Outcome != OutcomeOff {
		p.Mode, p.Outcome, p.DryRun, p.TwoStep, p.NotBefore = d.Mode, d.Outcome, d.DryRun, d.TwoStep, d.NotBefore
		p.Reasons = append([]string{}, d.Reasons...)
	}
	p.PolicyID, p.PolicyVersion = pol.ID, pol.Version
}

// onEvent is a rule's handler: propose, decide and record, once per rule and dedupe key.
func (s *service) onEvent(ctx context.Context, r *rule, e events.Event) error {
	if e.TenantID == uuid.Nil || !s.d.Flags.Enabled(ctx, e.TenantID, FlagEnabled) {
		return nil
	}
	// only the rule's own source types (the bus filters by type; a rule never reads another event's payload, so a
	// customer's words in a closer message never reach one, whatever ids they carry: the actions red team, task C7)
	if !slices.Contains(r.Types, e.Type) {
		return nil
	}
	c, ok, err := r.propose(ctx, s, e)
	if err != nil || !ok {
		return err
	}
	a, ok := ActionByCode(c.Action)
	if !ok || a.Code != r.Action {
		s.d.Log.Error("pilot: a rule proposed outside its action", "rule", r.Name, "action", c.Action)
		return nil
	}
	if _, _, err := a.request(c.Input); err != nil { // the rules build valid input (rules_test.go); never a broken proposal
		s.d.Log.Error("pilot: a rule built an input outside the action's schema", "rule", r.Name, "action", a.Code, "err", err)
		return nil
	}
	in, err := s.decisionInputs(ctx, e.TenantID)
	if err != nil {
		return err
	}
	pol := resolvePolicy(in.rows, a.Code, c.BranchID, in.currency)
	if pol.EffectiveMode() == ModeOff {
		return nil // off: nothing, not even a record
	}
	now := s.d.Clock.Now()
	p := Proposal{ID: ids.New(), Action: a.Code, Rule: r.Name, DedupeKey: c.DedupeKey, SourceEventID: e.ID, SourceEventType: e.Type,
		Subject: c.Subject, BranchID: c.BranchID, Input: c.Input, CreatedAt: now, UpdatedAt: now}
	if c.Amount != nil {
		minor, cur := c.Amount.Minor, c.Amount.Currency
		p.AmountMinor, p.Currency = &minor, &cur
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		if err := s.st.lockAction(ctx, tx, e.TenantID, a.Code); err != nil {
			return err
		}
		d, err := s.decideIn(ctx, tx, e.TenantID, a, pol, c.Amount, c.BranchID, in, now, uuid.Nil)
		if err != nil {
			return err
		}
		applyDecision(&p, d, pol)
		// the anomaly stop (task C7, anomaly.go): a decision to act or approve on an unusual day is refused; a live one
		// pauses the action, a dry run's only records that it would have been refused (its would_have)
		var hit *anomalyHit
		if d.Outcome == OutcomeAct || d.Outcome == OutcomeApprove {
			if hit, err = s.checkAnomaly(ctx, tx, e.TenantID, a, pol, c.Amount, in.loc, now, d.DryRun); err != nil {
				return err
			}
			if hit != nil {
				p.Outcome, p.NotBefore = OutcomeRefused, nil
				if !d.DryRun {
					p.Status = StatusRefused
				}
				p.Reasons = appendReason(p.Reasons, hit.Reason)
			}
		}
		inserted, err := s.st.insertProposal(ctx, tx, e.TenantID, p)
		if err != nil || !inserted { // not inserted: this rule already proposed it (a redelivery)
			return err
		}
		if hit != nil && !d.DryRun {
			return s.pauseForAnomaly(ctx, tx, e.TenantID, pol, p, *hit, now)
		}
		switch p.Status {
		case StatusQueued:
			return s.enqueue(ctx, tx, p, now)
		case StatusAwaitingApproval: // its approval, and telling the approvers (task C5, approvals.go)
			return s.openApproval(ctx, tx, e.TenantID, p, pol, now)
		}
		return nil
	})
}

// enqueue schedules a queued proposal's job: now, or when its quiet hours end (one job per proposal and run time).
func (s *service) enqueue(ctx context.Context, tx pgx.Tx, p Proposal, now time.Time) error {
	at := now
	if p.NotBefore != nil && p.NotBefore.After(now) {
		at = *p.NotBefore
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobExecute, RunAt: at, Payload: jobs.MustJSON(executeJob{ProposalID: p.ID}),
		UniqueKey: fmt.Sprintf("pilot:execute:%s:%d", p.ID, at.Unix())})
	return err
}

// runExecute is the job pilot.execute: claim, execute, record.
func (s *service) runExecute(ctx context.Context, j jobs.Job) error {
	var in executeJob
	if err := j.Decode(&in); err != nil || j.TenantID == nil || in.ProposalID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("pilot: bad execute job payload: %v", err))
	}
	tid := *j.TenantID
	p, run, err := s.claim(ctx, tid, in.ProposalID)
	var limited *errRateLimited
	if errors.As(err, &limited) { // the workspace's action, or every workspace, is at its rate (task C7): run it later
		at := s.d.Clock.Now().Add(limited.retryAfter)
		_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobExecute, TenantID: &tid, RunAt: at,
			Payload: jobs.MustJSON(executeJob{ProposalID: in.ProposalID}), UniqueKey: fmt.Sprintf("pilot:execute:%s:%d", in.ProposalID, at.Unix())})
		return err
	}
	if err != nil {
		if j.IsLastAttempt() || jobs.IsPermanent(err) { // no job is left to run it: never left queued or executing for good
			s.abandon(ctx, tid, in.ProposalID, err)
		}
		return err
	}
	if !run {
		return nil
	}
	out, xerr := s.execute(ctx, tid, ExecRequest{ProposalID: p.ID, Action: p.Action, Input: p.Input})
	if err := s.record(ctx, tid, p, out, xerr); err != nil {
		if j.IsLastAttempt() { // never left executing for good: the outcome is unknown, it is never run again
			s.giveUp(ctx, tid, p.ID, err)
		}
		return err
	}
	return nil
}

// claim decides whether a proposal's job runs it now (run true: it is marked executing).
func (s *service) claim(ctx context.Context, tid, id uuid.UUID) (Proposal, bool, error) {
	p, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (Proposal, error) {
		return s.st.proposal(ctx, tx, tid, id, false)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return Proposal{}, false, nil
		}
		return Proposal{}, false, err
	}
	if p.Status != StatusQueued && p.Status != StatusExecuting {
		return p, false, nil // it has its outcome: never again
	}
	a, ok := ActionByCode(p.Action)
	if !ok {
		return p, false, jobs.Permanent(errUnknownAction(p.Action))
	}
	if err := s.takeRate(ctx, tid, a.Code); err != nil {
		return p, false, err
	}
	// read before the transaction (ports): the rule's condition and the decision's inputs
	applies := true
	var in decisionInputs
	if p.Status == StatusQueued {
		if r, ok := ruleByName(p.Rule); ok && r.still != nil {
			var err error
			if applies, err = r.still(ctx, s, tid, p); err != nil {
				return p, false, err
			}
		}
		var err error
		if in, err = s.decisionInputs(ctx, tid); err != nil {
			return p, false, err
		}
	}
	run := false
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := s.st.lockAction(ctx, tx, tid, p.Action); err != nil {
			return err
		}
		cur, err := s.st.proposal(ctx, tx, tid, id, true)
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		switch {
		case cur.Status == StatusExecuting:
			// interrupted (a crash, or its outcome could not be written): resume under the same idempotency key, which
			// replays a command that already ran — only while the key's answer is kept
			if cur.StartedAt != nil && now.Sub(*cur.StartedAt) > replayWindow {
				cur.Status = StatusFailed
				cur.Reasons = appendReason(cur.Reasons, ReasonOutcomeUnknown)
				cur.Error = &CallError{Code: ReasonOutcomeUnknown,
					Message: "the action's execution was interrupted and is too old to be resumed safely; check whether it ran"}
				cur.UpdatedAt = now
				return s.st.updateProposal(ctx, tx, tid, cur)
			}
		case cur.Status != StatusQueued:
			return nil
		case !applies:
			cur.Status, cur.Reasons, cur.UpdatedAt = StatusSkipped, appendReason(cur.Reasons, ReasonNoLongerApplies), now
			return s.st.updateProposal(ctx, tx, tid, cur)
		default:
			pol := resolvePolicy(in.rows, a.Code, cur.BranchID, in.currency)
			var amount *money.Amount
			if cur.AmountMinor != nil && cur.Currency != nil {
				m := money.New(*cur.AmountMinor, *cur.Currency)
				amount = &m
			}
			d, err := s.decideIn(ctx, tx, tid, a, pol, amount, cur.BranchID, in, now, cur.ID)
			if err != nil {
				return err
			}
			// a person approved it (task C5): it runs now if the policy still lets it run at all — "approve" or "act",
			// not a dry run, within the limits — whatever the quiet hours (they hold the autopilot alone)
			ap, approved, err := s.st.approvalOf(ctx, tx, tid, cur.ID)
			if err != nil {
				return err
			}
			if approved = approved && ap.Status == ApprovalApproved; approved && !d.DryRun &&
				(d.Outcome == OutcomeApprove || d.Outcome == OutcomeAct) {
				d.Execute, d.NotBefore = true, nil
			}
			if !d.Execute {
				applyDecision(&cur, d, pol)
				if cur.Status != StatusQueued {
					cur.Reasons = appendReason(cur.Reasons, ReasonPolicyChanged)
				}
				if pol.paused() { // the anomaly stop paused the action meanwhile (task C7)
					cur.Reasons = appendReason(cur.Reasons, ReasonPaused)
				}
				cur.UpdatedAt = now
				if err := s.st.updateProposal(ctx, tx, tid, cur); err != nil {
					return err
				}
				switch cur.Status {
				case StatusQueued: // still inside the quiet hours: run when they end
					return s.enqueue(ctx, tx, cur, now)
				case StatusAwaitingApproval: // an "act" the policy now asks about first
					return s.openApproval(ctx, tx, tid, cur, pol, now)
				}
				return nil
			}
			applyDecision(&cur, d, pol)
		}
		cur.Status, cur.Attempts, cur.UpdatedAt = StatusExecuting, cur.Attempts+1, now
		if cur.StartedAt == nil {
			cur.StartedAt = &now
		}
		if err := s.st.updateProposal(ctx, tx, tid, cur); err != nil {
			return err
		}
		p, run = cur, true
		return nil
	})
	return p, run, err
}

// record writes an execution's outcome on its proposal. A refusal before the call that is the platform's (5xx: a port
// or the database unavailable) is returned, so the job resumes the proposal; every other answer is final.
func (s *service) record(ctx context.Context, tid uuid.UUID, p Proposal, out Outcome, xerr error) error {
	if xerr != nil && apperr.From(xerr).Status() >= 500 {
		return xerr
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := s.st.proposal(ctx, tx, tid, p.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != StatusExecuting {
			return nil
		}
		now := s.d.Clock.Now()
		cur.AgentID, cur.Replayed, cur.Error, cur.UpdatedAt = out.AgentID, out.Replayed, out.Error, now
		switch {
		case xerr != nil:
			cur.Status = StatusRefused
			if cur.Attempts > 1 { // an earlier, interrupted attempt may have run it: the outcome is not known
				cur.Status, cur.Reasons = StatusFailed, appendReason(cur.Reasons, ReasonOutcomeUnknown)
			}
		case out.OK:
			st := out.Status
			cur.Status, cur.HTTPStatus, cur.ExecutedAt = StatusExecuted, &st, &now
		case out.Error != nil && idempotencyAnswer(out.Error.Code):
			// the idempotency store answered, not the command: a call interrupted mid-way (a crash between the key's
			// claim and its stored answer) leaves the key in progress for its 24 hours, and the command may have
			// committed. Never recorded as the command's own failure, never run again.
			st := out.Status
			cur.Status, cur.HTTPStatus, cur.Reasons = StatusFailed, &st, appendReason(cur.Reasons, ReasonOutcomeUnknown)
			cur.Error = &CallError{Status: out.Error.Status, Code: ReasonOutcomeUnknown,
				Message: "the action's earlier attempt was interrupted while the command ran (" + out.Error.Code + "); check whether it ran"}
		default:
			st := out.Status
			cur.Status, cur.HTTPStatus = StatusFailed, &st
		}
		return s.st.updateProposal(ctx, tx, tid, cur)
	})
}

// idempotencyAnswer reports whether a problem code is the idempotency middleware's (httpx.Idempotency) rather than the
// command's: the key still in progress, used with another request, or an answer not kept for replay.
func idempotencyAnswer(code string) bool {
	switch code {
	case "idempotency_in_progress", "idempotency_key_reused", "idempotent_secret_not_replayable":
		return true
	}
	return false
}

// giveUp fails a proposal its job could not record (best effort, after the job's last attempt).
func (s *service) giveUp(ctx context.Context, tid, id uuid.UUID, cause error) {
	ctx = context.WithoutCancel(ctx)
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := s.st.proposal(ctx, tx, tid, id, true)
		if err != nil || cur.Status != StatusExecuting {
			return err
		}
		cur.Status, cur.Reasons, cur.UpdatedAt = StatusFailed, appendReason(cur.Reasons, ReasonOutcomeUnknown), s.d.Clock.Now()
		cur.Error = &CallError{Code: ReasonOutcomeUnknown, Message: "the action's outcome could not be recorded; check whether it ran"}
		return s.st.updateProposal(ctx, tx, tid, cur)
	})
	if err != nil {
		s.d.Log.Error("pilot: fail an unrecorded proposal", "proposal_id", id, "cause", cause, "err", err)
	}
}

// abandon closes a proposal whose job ran out of attempts (or failed for good) before the call (BUG-1413): the claim
// kept failing — the rule's re-check, the decision's inputs or its transaction. A queued proposal never ran: refused
// (execution_unavailable), so it no longer holds the day's budget; one left executing by an earlier attempt may have
// run: failed with outcome_unknown (giveUp). Either way it is never run again.
func (s *service) abandon(ctx context.Context, tid, id uuid.UUID, cause error) {
	ctx = context.WithoutCancel(ctx)
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := s.st.proposal(ctx, tx, tid, id, true)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		now := s.d.Clock.Now()
		switch cur.Status {
		case StatusQueued:
			cur.Status, cur.Reasons, cur.UpdatedAt = StatusRefused, appendReason(cur.Reasons, ReasonExecutionUnavailable), now
			cur.Error = &CallError{Code: ReasonExecutionUnavailable,
				Message: "the autopilot could not prepare this action before its job ran out of attempts; it did not run"}
		case StatusExecuting:
			cur.Status, cur.Reasons, cur.UpdatedAt = StatusFailed, appendReason(cur.Reasons, ReasonOutcomeUnknown), now
			cur.Error = &CallError{Code: ReasonOutcomeUnknown, Message: "the action's resumption could not be prepared; check whether it ran"}
		default:
			return nil
		}
		return s.st.updateProposal(ctx, tx, tid, cur)
	})
	if err != nil {
		s.d.Log.Error("pilot: close a proposal its job gave up on", "proposal_id", id, "cause", cause, "err", err)
	}
}

func appendReason(rs []string, r string) []string {
	for _, v := range rs {
		if v == r {
			return rs
		}
	}
	return append(append([]string{}, rs...), r)
}
