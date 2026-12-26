package pilot

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Owner policies (task C3, ADR-0030 §4): per catalogue action — and, for track B's branches, per branch — the mode the
// autopilot works in, its limits and its quiet hours. Every action ships "off" (no row = off, D-1681). This file is
// the pure part: the policy, its resolution for an action and a branch, and Decide, the one function that says what
// the autopilot does with one proposal. The writes, the seven-dry-run-days rule and the plan gate are policies.go.
//
// The hard rules live in Decide, not in data: a money-out action is never "act" above the two-step threshold
// (D-1681: Tk 5,000 or the currency's equivalent, twoStepThresholds), whatever the policy says; "act" needs the ERP
// tier or above (D-1681) and otherwise asks for an approval; a limit refuses rather than asks, so the autopilot
// never goes past what the owner wrote.
//
// A branch's own policy is bounded by the workspace's (its ceiling): the branch runs at the lower of the two modes,
// both sets of limits apply and both quiet hours hold. A branch policy can make the autopilot stricter for a branch,
// never looser than the owner's workspace policy; switching the workspace's policy off switches the action off in
// every branch.

// DryRunDays is how long an action must run in "dry_run" before it may "act" (D-1681), unless an owner overrides it
// (audited as pilot.policy.act_override).
const DryRunDays = 7

// PilotProposalOutcome is one of the constants below.
type PilotProposalOutcome = string

// Outcomes of a decision: what the autopilot does with a proposal (in dry run: what it would have done).
const (
	OutcomeOff                          = "off"     // the policy is off: nothing, not even a record
	OutcomeSuggest PilotProposalOutcome = "suggest" // shown to a person, who runs it themselves
	OutcomeApprove PilotProposalOutcome = "approve" // runs once a person approves it
	OutcomeAct     PilotProposalOutcome = "act"     // runs now (or when the quiet hours end) and is reported
	OutcomeRefused PilotProposalOutcome = "refused" // past a limit the owner set, or nothing to weigh it by: not done, not asked
)

// Reasons a decision gives for an outcome below the policy's mode.
const (
	ReasonAmountUnknown    = "amount_unknown"     // an amount limit or the money-out rule needs the amount and the proposal has none
	ReasonCurrencyMismatch = "currency_mismatch"  // the amount is in another currency than the policy's limits
	ReasonOverAmountLimit  = "over_amount_limit"  // above the per-action amount limit
	ReasonOverDailyCount   = "over_daily_count"   // the day's count limit is reached
	ReasonOverDailyAmount  = "over_daily_amount"  // the day's amount limit would be passed
	ReasonTwoStep          = "two_step_threshold" // money out above the two-step threshold: a person approves, with two-step login (C7)
	ReasonPlanWithoutAct   = "plan_without_act"   // the workspace's plan is below the ERP tier: "act" asks for an approval
	ReasonQuietHours       = "quiet_hours"        // inside the policy's quiet hours: "act" waits until they end
	ReasonWorkspaceCeiling = "workspace_ceiling"  // a branch's policy held to the lower mode of the workspace's
	ReasonPaused           = "action_paused"      // the anomaly stop paused the action (task C7): off until a person resumes it
)

// modeRank orders the modes from doing nothing to acting alone; a branch runs at the lower of its own mode and the
// workspace's (Policy.EffectiveMode). An unknown mode ranks as off.
var modeRank = map[string]int{ModeOff: 0, ModeDryRun: 1, ModeSuggest: 2, ModeApprove: 3, ModeAct: 4}

// lowerMode is the lower of two modes (a on a tie).
func lowerMode(a, b string) string {
	if modeRank[b] < modeRank[a] {
		return b
	}
	return a
}

// QuietHours is a daily window ("HH:MM", the workspace's time zone, may wrap past midnight) in which the autopilot does
// not act on its own: an "act" waits until the window ends (clock.QuietUntil, notify's rule).
type QuietHours struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// Policy is one owner policy: an action's mode and limits for the whole workspace (BranchID nil) or for one branch.
// A policy without a row is the default: mode off, no limits (ID nil).
type Policy struct {
	ID       *uuid.UUID `json:"id"`
	Action   string     `json:"action"`
	BranchID *uuid.UUID `json:"branch_id"`
	Mode     PilotMode  `json:"mode"`
	// Currency is the currency of the amount limits (the workspace's when the policy was written).
	Currency       string `json:"currency"`
	MaxAmountMinor *int64 `json:"max_amount_minor"` // per action: a proposal above it is refused
	// DailyCount / DailyAmountMinor: per calendar day in the workspace's zone, at most this many / this much in all,
	// counted over the whole workspace for its policy and over that branch for a branch's (Env.Usage, Env.BranchUsage).
	DailyCount       *int        `json:"daily_count"`
	DailyAmountMinor *int64      `json:"daily_amount_minor"`
	QuietHours       *QuietHours `json:"quiet_hours"`
	// DryRunStartedAt / DryRunEndedAt: the last dry run (D-1681: seven days of it before "act").
	DryRunStartedAt *time.Time `json:"dry_run_started_at,omitempty"`
	DryRunEndedAt   *time.Time `json:"dry_run_ended_at,omitempty"`
	// ActOverrideAt / ActOverrideBy: an owner switched it to "act" without the seven dry-run days (audited).
	ActOverrideAt *time.Time `json:"act_override_at,omitempty"`
	ActOverrideBy *uuid.UUID `json:"act_override_by,omitempty"`
	// OwnerHeld: last written by an owner or admin (an unscoped caller; the workspace's policy always is). A branch
	// manager may then only make it stricter and may not remove it (policies.go checkHeld).
	OwnerHeld bool `json:"owner_held"`
	// PausedAt / PausedReason / PausedDetail / PausedIncident: the anomaly stop (task C7, anomaly.go) paused the
	// action after an unusual day (the workspace's policy only): it runs at off, in every branch too, until an owner or
	// admin resumes it; the mode and limits are kept. PausedIncident is the ops incident it opened ("INC-NNNN").
	PausedAt       *time.Time     `json:"paused_at,omitempty"`
	PausedReason   *AnomalyReason `json:"paused_reason,omitempty"`
	PausedDetail   map[string]any `json:"paused_detail,omitempty" ts:"Record<string, number | string>"`
	PausedIncident *string        `json:"paused_incident,omitempty"`
	Version        int            `json:"version"`
	UpdatedBy      *uuid.UUID     `json:"updated_by,omitempty"`
	CreatedAt      *time.Time     `json:"created_at,omitempty"`
	UpdatedAt      *time.Time     `json:"updated_at,omitempty"`
	// Ceiling is the workspace's policy bounding a branch's own (set by resolvePolicy, never stored; nil for the
	// workspace's policy): the lower mode, its limits and its quiet hours apply too.
	Ceiling *Policy `json:"ceiling,omitempty" ts:"-"`
}

// EffectiveMode is the mode the policy runs at: its own, held to its ceiling's (the workspace's) when it has one; off
// while the anomaly stop has the action paused (its own row or its ceiling).
func (p Policy) EffectiveMode() string {
	if p.paused() {
		return ModeOff
	}
	if p.Ceiling == nil {
		return p.Mode
	}
	return lowerMode(p.Mode, p.Ceiling.Mode)
}

// paused reports whether the anomaly stop paused the action: the policy's own row, or the workspace's above it.
func (p Policy) paused() bool {
	return p.PausedAt != nil || (p.Ceiling != nil && p.Ceiling.PausedAt != nil)
}

// rehearsedMode is the mode a dry run rehearses: the mode the policy runs at once its dry run ends, i.e. its
// EffectiveMode with dry_run read as "act" on either side. The workspace's own dry run rehearses "act"; a branch at
// approve (or suggest) under a workspace in dry run rehearses approve (suggest), since that is what it runs at once the
// workspace acts; a branch in dry run under a workspace at approve rehearses approve. So the shadow log and the seven
// days of evidence (task C6) show what the policy would really do.
func (p Policy) rehearsedMode() string {
	if p.Ceiling == nil {
		return rehearse(p.Mode)
	}
	return lowerMode(rehearse(p.Mode), rehearse(p.Ceiling.Mode))
}

// rehearse is the mode a dry run stands in for: "act" (its graduation); every other mode is itself.
func rehearse(m string) string {
	if m == ModeDryRun {
		return ModeAct
	}
	return m
}

// defaultPolicy is an action's policy before anyone wrote one: off (D-1681).
func defaultPolicy(code string, branchID *uuid.UUID, currency string) Policy {
	return Policy{Action: code, BranchID: branchID, Mode: ModeOff, Currency: currency}
}

// executes reports whether a mode runs actions: "approve" (after a person approves) and "act". The executor's gate
// (service.enabled) and the agent principal's permissions follow exactly these modes.
func executes(mode string) bool { return mode == ModeApprove || mode == ModeAct }

// validMode reports whether m is a mode.
func validMode(m string) bool { return slices.Contains(Modes, m) }

// resolvePolicy is the policy that governs action in a branch: the branch's own when it has one, bounded by the
// workspace's (Ceiling: the workspace's row, else the default, off); else the workspace's; else the default (off).
// branchID nil is the workspace (a proposal with no branch).
func resolvePolicy(rows []Policy, action string, branchID *uuid.UUID, currency string) Policy {
	var ws, own *Policy
	for i := range rows {
		p := &rows[i]
		if p.Action != action {
			continue
		}
		switch {
		case p.BranchID == nil:
			ws = p
		case branchID != nil && *p.BranchID == *branchID:
			own = p
		}
	}
	ceiling := defaultPolicy(action, nil, currency)
	if ws != nil {
		ceiling = *ws
		ceiling.Ceiling = nil
	}
	if own != nil {
		out := *own
		out.Ceiling = &ceiling
		return out
	}
	if ws != nil {
		return ceiling
	}
	return defaultPolicy(action, branchID, currency)
}

// dryRunFor is how long the policy's last dry run lasted (to now while it runs); 0 without one.
func (p Policy) dryRunFor(now time.Time) time.Duration {
	if p.DryRunStartedAt == nil {
		return 0
	}
	end := now
	if p.Mode != ModeDryRun && p.DryRunEndedAt != nil {
		end = *p.DryRunEndedAt
	}
	if end.Before(*p.DryRunStartedAt) {
		return 0
	}
	return end.Sub(*p.DryRunStartedAt)
}

// dryRunDone reports whether the policy ran DryRunDays in dry run (D-1681's condition for "act").
func (p Policy) dryRunDone(now time.Time) bool {
	return p.dryRunFor(now) >= DryRunDays*24*time.Hour
}

// Usage is what an action already did in the workspace's current day (from its proposals, task C4): the count of
// actions run or approved and their amount, in the policy's currency. The workspace's limits count the whole
// workspace's day (Env.Usage), a branch policy's own limits that branch's (Env.BranchUsage).
type Usage struct {
	Count       int   `json:"count"`
	AmountMinor int64 `json:"amount_minor"`
}

// Env is what a decision needs besides the policy: the workspace's time zone (quiet hours), whether its plan has
// "act" (the ERP tier and above, D-1681) and the day's usage: the workspace's, and the proposal's branch's for a
// branch policy's own limits.
type Env struct {
	Loc         *time.Location
	ActEntitled bool
	Usage       Usage
	BranchUsage Usage
}

// Decision is what the autopilot does with one proposal.
type Decision struct {
	Action string `json:"action"`
	Mode   string `json:"mode"` // the policy's mode
	// Outcome is what happens: off, suggest, approve, act or refused. In dry run it is what WOULD have happened.
	Outcome string `json:"outcome"`
	DryRun  bool   `json:"dry_run"`
	// Execute: run it now, as the agent principal (only an "act" outside quiet hours and not in dry run). An
	// "approve" runs after its approval (task C5), never from the decision.
	Execute bool `json:"execute"`
	// NotBefore: an "act" inside the quiet hours runs when they end.
	NotBefore *time.Time `json:"not_before,omitempty"`
	// TwoStep: money out above the two-step threshold (or of an unknown amount): the approval needs a session with
	// two-step login and, with two owners or admins, a different approver (task C7).
	TwoStep bool     `json:"two_step"`
	Reasons []string `json:"reasons"`
}

// Decide is the owner policy applied to one proposal of action a, of amount (nil: the proposal carries none), at now.
// It is pure. A branch's policy runs at its EffectiveMode (held to the workspace's, reason workspace_ceiling), and the
// workspace's limits and quiet hours apply to it as well as its own. In order:
//
//  0. a paused action (the anomaly stop, task C7): off, reason action_paused.
//  1. off: nothing. suggest: a suggestion (no limit applies: a person runs it). dry_run decides as the mode it
//     rehearses would (rehearsedMode: "act", or a branch's own lower mode under a workspace in dry run) and marks the
//     decision a dry run, so the shadow log (task C6) shows what the policy would have done.
//  2. limits (approve, act, dry run): an amount limit or a money-out action needs the amount, in the policy's
//     currency for the limits; above the per-action limit, at the day's count, or past the day's amount → refused.
//  3. act: below the ERP tier → approve (plan_without_act); money out above the two-step threshold, or of an unknown
//     amount → approve with two steps (the hard rule of D-1681: never "act" there); inside the quiet hours → act at
//     their end (NotBefore), else act now.
//  4. approve: money out above the threshold needs two steps.
func (p Policy) Decide(a *Action, amount *money.Amount, now time.Time, env Env) Decision {
	mode := p.EffectiveMode()
	d := Decision{Action: a.Code, Mode: mode, Reasons: []string{}}
	if p.paused() { // the anomaly stop: nothing until a person resumes it
		d.Mode, d.Outcome, d.Reasons = ModeOff, OutcomeOff, []string{ReasonPaused}
		return d
	}
	if mode != p.Mode {
		d.Reasons = append(d.Reasons, ReasonWorkspaceCeiling)
	}
	target := mode
	switch mode {
	case ModeOff, "":
		d.Mode, d.Outcome = ModeOff, OutcomeOff
		return d
	case ModeSuggest:
		d.Outcome = OutcomeSuggest
		return d
	case ModeDryRun:
		d.DryRun, target = true, p.rehearsedMode()
		// a branch dry run held down by the workspace (a dry run under a workspace that asks or suggests rehearses the
		// workspace's mode, not "act"): the shadow log says why it would not have acted
		if p.Ceiling != nil && modeRank[target] < modeRank[rehearse(p.Mode)] && !slices.Contains(d.Reasons, ReasonWorkspaceCeiling) {
			d.Reasons = append(d.Reasons, ReasonWorkspaceCeiling)
		}
		if target == ModeSuggest { // a branch that only suggests under a workspace in dry run: so would it then
			d.Outcome = OutcomeSuggest
			return d
		}
	case ModeApprove, ModeAct:
	default: // an unknown mode never runs anything
		d.Mode, d.Outcome = ModeOff, OutcomeOff
		return d
	}
	refuse := func(reason string) Decision {
		d.Outcome, d.Execute, d.NotBefore = OutcomeRefused, false, nil
		d.Reasons = append(d.Reasons, reason)
		return d
	}
	if c := p.Ceiling; c != nil {
		if r := c.limitRefusal(amount, env.Usage); r != "" {
			return refuse(r)
		}
	}
	usage := env.Usage
	if p.BranchID != nil {
		usage = env.BranchUsage
	}
	if r := p.limitRefusal(amount, usage); r != "" {
		return refuse(r)
	}
	twoStep := a.MoneyOut && (amount == nil || AboveTwoStep(*amount))
	d.TwoStep = twoStep
	if target == ModeApprove {
		d.Outcome = OutcomeApprove
		if twoStep {
			d.Reasons = append(d.Reasons, ReasonTwoStep)
		}
		return d
	}
	// target act
	switch {
	case !env.ActEntitled:
		d.Outcome = OutcomeApprove
		d.Reasons = append(d.Reasons, ReasonPlanWithoutAct)
		if twoStep {
			d.Reasons = append(d.Reasons, ReasonTwoStep)
		}
		return d
	case twoStep: // the hard rule: money out above the threshold is never "act"
		if amount == nil {
			d.Reasons = append(d.Reasons, ReasonAmountUnknown)
		}
		d.Outcome = OutcomeApprove
		d.Reasons = append(d.Reasons, ReasonTwoStep)
		return d
	}
	d.Outcome = OutcomeAct
	windows := []*QuietHours{p.QuietHours}
	if p.Ceiling != nil {
		windows = append(windows, p.Ceiling.QuietHours)
	}
	for _, q := range windows { // both the branch's and the workspace's quiet hours hold: it waits for the later end
		if q == nil {
			continue
		}
		if until, quiet := clock.QuietUntil(now, env.Loc, q.Start, q.End); quiet && (d.NotBefore == nil || until.After(*d.NotBefore)) {
			d.NotBefore = &until
		}
	}
	if d.NotBefore != nil {
		d.Reasons = append(d.Reasons, ReasonQuietHours)
	}
	d.Execute = !d.DryRun && d.NotBefore == nil
	return d
}

// limitRefusal is the reason the policy's limits refuse a proposal of amount given the day's usage ("" if none): an
// amount limit needs the amount, in the policy's currency; above the per-action amount, at the day's count, or past
// the day's amount.
func (p Policy) limitRefusal(amount *money.Amount, usage Usage) string {
	limited := p.MaxAmountMinor != nil || p.DailyAmountMinor != nil
	switch {
	case amount == nil && limited:
		return ReasonAmountUnknown
	case amount != nil && limited && !sameCurrency(amount.Currency, p.Currency):
		return ReasonCurrencyMismatch
	case amount != nil && p.MaxAmountMinor != nil && amount.Minor > *p.MaxAmountMinor:
		return ReasonOverAmountLimit
	case p.DailyCount != nil && usage.Count >= *p.DailyCount:
		return ReasonOverDailyCount
	case amount != nil && p.DailyAmountMinor != nil && usage.AmountMinor+amount.Minor > *p.DailyAmountMinor:
		return ReasonOverDailyAmount
	}
	return ""
}

func sameCurrency(a, b string) bool {
	return a != "" && money.New(0, a).Currency == money.New(0, b).Currency
}
