package pilot

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Writing the owner policies (task C3, ADR-0030 §4). A change is made by a PERSON holding pilot.policy.manage:
//
//   - switching an action on (any mode but off) also needs the action's own permission: nobody gives the autopilot
//     what they cannot do themselves (identity refuses it again when the principal is synced);
//   - the workspace's policy (no branch) is for owners and admins; a branch manager writes the policies of their own
//     branches only (httpx.BranchScope: Check, RequireUnscoped), and a branch's policy is bounded by the workspace's
//     (policy.go resolvePolicy: the lower mode, both sets of limits, both quiet hours), so a branch manager can make
//     the autopilot stricter in their branch, never looser than the owner's workspace policy;
//   - a branch's policy written by an owner or admin is theirs (owner_held): a branch manager may only make it stricter
//     — a lower mode, no limit lifted, the same quiet hours — and may not remove it (checkHeld, 403 owner_held), so an
//     owner's "off in this branch" under an acting workspace stays off. Removing a branch's policy lets the
//     workspace's apply to the branch again, so when that switches the action on there, the remover needs the
//     action's permission as for switching it on;
//   - an archived branch's policy can still be switched off (or removed), nothing else;
//   - switching to "act" needs the ERP tier or above (billing's contracts.ProductTiers, D-1681) and seven days of dry
//     run of that policy, or an owner's explicit override with a reason, written to the audit log
//     (pilot.policy.act_override); a policy already in "act" stays editable after a downgrade (Decide asks for an
//     approval instead while the plan lacks "act");
//   - whenever the set of executing actions changes — the actions whose workspace policy is in approve or act, since
//     a branch runs nothing its workspace policy does not — the agent principal is synced to exactly their
//     permissions. The sync runs inside the policy's transaction window, after the row is written and before the audit
//     row, so a refused sync rolls the policy back; identity commits it in its own transaction, though, so a policy
//     transaction failing after the sync is followed by a sync back to the committed policies, under the policy lock
//     and with the giver the refused change replaced (reconcileAgent); only
//     if that fails too is the principal left synced to the refused change until the next sync (it fails closed: the
//     executor's gate reads the policies, not the permissions). An owner or admin becomes its giver (ADR-0030 §3); a
//     branch manager's change never changes the set, so never the giver.
//
// Every change is audited (pilot.policy.changed / pilot.policy.removed, before and after).

// Audit actions of the policies.
const (
	AuditPolicyChanged = "pilot.policy.changed"
	AuditPolicyRemoved = "pilot.policy.removed"
	AuditActOverride   = "pilot.policy.act_override"
)

// actTiers are the owlERP tiers with "act" (D-1681: the ERP tier and above; the bundles hold one of them). billing's
// catalogue lists the same tiers with feature autopilot_act, and its validation refuses any catalogue (a stored override
// included) whose autopilot terms name other tiers (billing.AutopilotActTiers; TestAutopilotActTiersAgree in modules/all
// keeps the two lists equal).
var actTiers = []string{"erp", "erp_pro"}

// ActTiers are the owlERP tiers on which the autopilot may act on its own.
func ActTiers() []string { return slices.Clone(actTiers) }

// PolicyInput is PUT /v1/pilot/policies/{action}: the whole policy of the action for the workspace (branch_id null) or
// one branch. A limit left out (or null) is none.
type PolicyInput struct {
	BranchID         *uuid.UUID  `json:"branch_id"`
	Mode             string      `json:"mode"`
	MaxAmountMinor   *int64      `json:"max_amount_minor"`
	DailyCount       *int        `json:"daily_count"`
	DailyAmountMinor *int64      `json:"daily_amount_minor"`
	QuietHours       *QuietHours `json:"quiet_hours"`
	// OverrideDryRun: an owner switches the action to "act" before its seven dry-run days, with OverrideReason.
	OverrideDryRun bool   `json:"override_dry_run"`
	OverrideReason string `json:"override_reason"`
	// Version: the version the caller read (0: it had no row); a newer one is 409 version_conflict.
	Version *int `json:"version"`
}

// PolicyView is one policy as GET /v1/pilot/policies lists it.
type PolicyView struct {
	Policy
	Default  bool   `json:"default"` // no row: the action's default (off)
	Title    string `json:"title"`
	MoneyOut bool   `json:"money_out"`
	// CallerAllowed: the caller may change this policy and switch the action on (pilot.policy.manage, the action's
	// permission, the policy's branch in their scope).
	CallerAllowed bool `json:"caller_allowed"`
	// DryRunDays is how many whole days its last dry run lasted (to now while it runs); ActReady: seven of them, or an
	// override on record.
	DryRunDays int  `json:"dry_run_days"`
	ActReady   bool `json:"act_ready"`
	// EffectiveMode is the mode it runs at: a branch's policy held to the workspace's (the lower of the two).
	EffectiveMode string `json:"effective_mode"`
	// CallerHeld: a branch's policy an owner or admin wrote, and the caller is branch-scoped: they may only make it
	// stricter, never remove it.
	CallerHeld bool `json:"caller_held"`
}

// PoliciesView is GET /v1/pilot/policies.
type PoliciesView struct {
	Data     []PolicyView `json:"data"`
	Currency string       `json:"currency"`
	Zone     string       `json:"zone"`
	// TwoStepThresholdMinor: money out above it is never "act" and needs two steps (D-1681), in Currency.
	TwoStepThresholdMinor int64 `json:"two_step_threshold_minor"`
	// ActAvailable: the workspace's plan has "act" (the ERP tier and above).
	ActAvailable       bool        `json:"act_available"`
	DryRunDaysRequired int         `json:"dry_run_days_required"`
	CanOverrideDryRun  bool        `json:"can_override_dry_run"` // the caller is an owner
	Enabled            bool        `json:"enabled"`              // the flag pilot.enabled
	BranchIDs          []uuid.UUID `json:"branch_ids"`           // the caller's branches (null: every branch)
	// Stopped: the open one-tap stop (task C7; null: not stopped). CanStop: the caller holds pilot.stop; CanRelease:
	// the caller is an owner (who releases a stop).
	Stopped    *Stop `json:"stopped"`
	CanStop    bool  `json:"can_stop"`
	CanRelease bool  `json:"can_release"`
}

// --- reads -----------------------------------------------------------------------------------------------------

func (s *service) policyRows(ctx context.Context, tenantID uuid.UUID) ([]Policy, error) {
	var out []Policy
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.policies(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// policyActions is the executor's gate (enabledActions): the catalogue codes with an executing policy anywhere.
func (s *service) policyActions(ctx context.Context, tenantID uuid.UUID) ([]string, error) {
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return executingActions(rows), nil
}

// executingActions are the sorted catalogue codes with a policy that runs in "approve" or "act" (its EffectiveMode:
// a branch's is held to the workspace's, so in effect the actions whose workspace policy executes).
func executingActions(rows []Policy) []string {
	out := []string{}
	for _, p := range rows {
		if _, ok := byCode[p.Action]; !ok || slices.Contains(out, p.Action) {
			continue
		}
		if executes(resolvePolicy(rows, p.Action, p.BranchID, p.Currency).EffectiveMode()) {
			out = append(out, p.Action)
		}
	}
	slices.Sort(out)
	return out
}

// workspace is the workspace's currency (of new policies' limits) and time zone (quiet hours, the day of the limits).
func (s *service) workspace(ctx context.Context, tenantID uuid.UUID) (string, string, *time.Location, error) {
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return "", "", nil, apperr.Unavailable("workspace_unavailable", "the workspace's profile is not available")
	}
	prof, err := ws.Profile(ctx, tenantID)
	if err != nil {
		return "", "", nil, err
	}
	zone, loc, _ := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID) // Asia/Dhaka when the profile names no usable zone
	return money.New(0, prof.Currency).Currency, zone, loc, nil
}

// actEntitled reports whether the workspace's plan has "act": its owlERP tier is ERP or ERP Pro (billing's
// contracts.ProductTiers; D-1681). Without billing, or a billing without the extension, it has not (fail closed).
func (s *service) actEntitled(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return false, nil
	}
	pt, ok := b.(contracts.ProductTiers)
	if !ok {
		return false, nil
	}
	tiers, err := pt.ProductTiers(ctx, tenantID)
	if err != nil {
		return false, err
	}
	return slices.Contains(actTiers, tiers["erp"]), nil
}

// listPolicies is GET /v1/pilot/policies: every catalogue action's workspace policy (its default when it has no row)
// and the branch policies in the caller's scope.
func (s *service) listPolicies(ctx context.Context, tenantID uuid.UUID, p httpx.Principal) (PoliciesView, error) {
	cur, zone, _, err := s.workspace(ctx, tenantID)
	if err != nil {
		return PoliciesView{}, err
	}
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return PoliciesView{}, err
	}
	act, err := s.actEntitled(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("pilot: the plan's tiers", "tenant_id", tenantID, "err", err)
		act = false
	}
	th, _ := TwoStepThreshold(cur)
	scope := p.BranchScope()
	now := s.d.Clock.Now()
	v := PoliciesView{Data: []PolicyView{}, Currency: cur, Zone: zone, TwoStepThresholdMinor: th, ActAvailable: act,
		DryRunDaysRequired: DryRunDays, CanOverrideDryRun: p.HasRole(rbac.Owner) && p.UserID != uuid.Nil,
		Enabled: s.d.Flags.Enabled(ctx, tenantID, FlagEnabled), BranchIDs: scope.IDs(),
		CanStop: p.UserID != uuid.Nil && p.Can(PermStop), CanRelease: p.UserID != uuid.Nil && p.HasRole(rbac.Owner)}
	if v.Stopped, err = s.currentStop(ctx, tenantID); err != nil {
		return PoliciesView{}, err
	}
	view := func(a *Action, pol Policy, def bool) PolicyView {
		inScope := (pol.BranchID == nil && scope.Unscoped()) || (pol.BranchID != nil && scope.Allows(*pol.BranchID))
		return PolicyView{Policy: pol, Default: def, Title: a.Title, MoneyOut: a.MoneyOut,
			CallerAllowed: p.UserID != uuid.Nil && p.Can(PermPolicyManage) && p.Can(a.Permission) && inScope,
			DryRunDays:    int(pol.dryRunFor(now) / (24 * time.Hour)), ActReady: pol.dryRunDone(now) || pol.ActOverrideAt != nil,
			EffectiveMode: resolvePolicy(rows, a.Code, pol.BranchID, cur).EffectiveMode(),
			CallerHeld:    callerHeld(pol, scope)}
	}
	for _, a := range catalogue {
		ws := defaultPolicy(a.Code, nil, cur)
		def := true
		for _, r := range rows {
			if r.Action == a.Code && r.BranchID == nil {
				ws, def = r, false
			}
		}
		v.Data = append(v.Data, view(a, ws, def))
		for _, r := range rows {
			if r.Action == a.Code && r.BranchID != nil && scope.Allows(*r.BranchID) {
				v.Data = append(v.Data, view(a, r, false))
			}
		}
	}
	return v, nil
}

// --- decide ----------------------------------------------------------------------------------------------------

// decide applies the policy that governs action in branch (resolvePolicy) to one proposal (task C4 calls it; the
// day's usage comes from its proposals: usage the whole workspace's, branchUsage the proposal's branch's, which a
// branch policy's own limits count; ignored without a branch). It does not look at the flag pilot.enabled: the
// runtime does not run while it is off, and the executor refuses anyway.
func (s *service) decide(ctx context.Context, tenantID uuid.UUID, code string, branchID *uuid.UUID, amount *money.Amount,
	usage, branchUsage Usage) (Decision, Policy, error) {
	a, ok := ActionByCode(code)
	if !ok {
		return Decision{}, Policy{}, errUnknownAction(code)
	}
	cur, _, loc, err := s.workspace(ctx, tenantID)
	if err != nil {
		return Decision{}, Policy{}, err
	}
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return Decision{}, Policy{}, err
	}
	pol := resolvePolicy(rows, code, branchID, cur)
	env := Env{Loc: loc, Usage: usage, BranchUsage: branchUsage}
	if m := pol.EffectiveMode(); m == ModeAct || m == ModeDryRun { // the modes whose outcome may be "act"
		if env.ActEntitled, err = s.actEntitled(ctx, tenantID); err != nil {
			return Decision{}, Policy{}, err
		}
	}
	return pol.Decide(a, amount, s.d.Clock.Now(), env), pol, nil
}

// --- writes ----------------------------------------------------------------------------------------------------

// validate checks an input's shape (422 with the fields at fault).
func (in PolicyInput) validate() error {
	var fes []apperr.FieldError
	if !validMode(in.Mode) {
		fes = append(fes, apperr.Field("mode", "invalid", "one of "+strings.Join(Modes, ", ")))
	}
	if in.MaxAmountMinor != nil && *in.MaxAmountMinor <= 0 {
		fes = append(fes, apperr.Field("max_amount_minor", "invalid", "a positive amount in minor units, or null for none"))
	}
	if in.DailyCount != nil && (*in.DailyCount <= 0 || *in.DailyCount > 100000) {
		fes = append(fes, apperr.Field("daily_count", "invalid", "1 to 100000, or null for none"))
	}
	if in.DailyAmountMinor != nil && *in.DailyAmountMinor <= 0 {
		fes = append(fes, apperr.Field("daily_amount_minor", "invalid", "a positive amount in minor units, or null for none"))
	}
	if q := in.QuietHours; q != nil {
		_, ok1 := clock.ParseHHMM(q.Start)
		_, ok2 := clock.ParseHHMM(q.End)
		switch {
		case !ok1:
			fes = append(fes, apperr.Field("quiet_hours.start", "invalid", "use HH:MM (24 hours)"))
		case !ok2:
			fes = append(fes, apperr.Field("quiet_hours.end", "invalid", "use HH:MM (24 hours)"))
		case q.Start == q.End:
			fes = append(fes, apperr.Field("quiet_hours.end", "invalid", "the quiet hours must not start and end at the same time"))
		}
	}
	if in.OverrideDryRun && len(strings.TrimSpace(in.OverrideReason)) < 3 {
		fes = append(fes, apperr.Field("override_reason", "required", "say why the autopilot acts without its seven dry-run days"))
	}
	if len(in.OverrideReason) > 500 {
		fes = append(fes, apperr.Field("override_reason", "too_long", "at most 500 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid policy", fes...)
	}
	return nil
}

// checkBranch is the scope rule of a policy write: the workspace's policy needs an unscoped caller; a branch's policy
// a branch in the caller's scope that exists and is not archived — except switching it off (offOnly), which an
// archived branch's policy still may be.
func (s *service) checkBranch(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, branchID *uuid.UUID, offOnly bool) error {
	scope := p.BranchScope()
	if branchID == nil {
		return scope.RequireUnscoped("the workspace's autopilot policy")
	}
	if err := scope.Check(*branchID); err != nil {
		return err
	}
	br, err := ports.Get[contracts.Branches](s.d.Ports)
	if err != nil {
		return apperr.Unavailable("branches_unavailable", "branches are not available: a branch's policy cannot be set")
	}
	b, err := br.GetBranch(ctx, tenantID, *branchID)
	if err != nil {
		return err
	}
	if b.ArchivedAt != nil && !offOnly {
		return contracts.ErrBranchArchived
	}
	return nil
}

func personOf(p httpx.Principal) (uuid.UUID, error) {
	if p.UserID == uuid.Nil || p.IsAPIKey() {
		return uuid.Nil, apperr.Forbidden("user_required", "only a person can change what the autopilot may do")
	}
	return p.UserID, nil
}

// setPolicy is PUT /v1/pilot/policies/{action}.
func (s *service) setPolicy(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, code string, in PolicyInput) (PolicyView, error) {
	by, err := personOf(p)
	if err != nil {
		return PolicyView{}, err
	}
	a, ok := ActionByCode(code)
	if !ok {
		return PolicyView{}, errUnknownAction(code)
	}
	in.OverrideReason = strings.TrimSpace(in.OverrideReason)
	if err := in.validate(); err != nil {
		return PolicyView{}, err
	}
	if err := s.checkBranch(ctx, tenantID, p, in.BranchID, in.Mode == ModeOff); err != nil {
		return PolicyView{}, err
	}
	if in.Mode != ModeOff && !p.Can(a.Permission) {
		return PolicyView{}, apperr.Forbidden("permission_denied", "you cannot switch this action on for the autopilot: you do not hold "+
			a.Permission+" yourself").WithMeta("permission", a.Permission)
	}
	cur, _, _, err := s.workspace(ctx, tenantID)
	if err != nil {
		return PolicyView{}, err
	}
	entitled := false
	if in.Mode == ModeAct {
		if entitled, err = s.actEntitled(ctx, tenantID); err != nil {
			return PolicyView{}, err
		}
	}
	now := s.d.Clock.Now()
	var out Policy
	var effective string
	var synced *agentBefore
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockPolicies(ctx, tx, tenantID); err != nil {
			return err
		}
		rows, err := s.st.policies(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		prev, found, err := s.st.policy(ctx, tx, tenantID, code, in.BranchID, true)
		if err != nil {
			return err
		}
		if !found {
			prev = defaultPolicy(code, in.BranchID, cur)
		}
		// switching to "act" needs the plan; a policy already acting stays editable after a downgrade (it asks instead)
		if in.Mode == ModeAct && prev.Mode != ModeAct && !entitled {
			return apperr.Forbidden(ReasonPlanWithoutAct, "the autopilot acts on its own from the ERP plan up; on this plan it can "+
				"suggest or ask for approval").WithMeta("action", code)
		}
		if in.Version != nil && *in.Version != prev.Version {
			return apperr.Conflict("version_conflict", "this policy changed since you read it; reload it and try again").
				WithMeta("version", prev.Version)
		}
		scoped := !p.BranchScope().Unscoped()
		if scoped && found && prev.OwnerHeld {
			if err := checkHeld(prev, in, cur); err != nil {
				return err
			}
		}
		next := prev
		next.OwnerHeld = !scoped || (found && prev.OwnerHeld) // an owner's or admin's write holds it; a branch manager's keeps it
		next.Mode, next.MaxAmountMinor, next.DailyCount, next.DailyAmountMinor, next.QuietHours =
			in.Mode, in.MaxAmountMinor, in.DailyCount, in.DailyAmountMinor, in.QuietHours
		if in.MaxAmountMinor != nil || in.DailyAmountMinor != nil || !found {
			next.Currency = cur // the limits are written in the workspace's currency now
		}
		// the dry run's record: started when it enters dry run, ended when it leaves it. It counts for "act" only while
		// the policy kept the trust it earned (BUG-1410): switching the policy off clears it, as a stop does, and so
		// does lifting a limit it rehearsed under (a running dry run starts again under the new limits)
		lifted := found && (looser(prev.MaxAmountMinor, in.MaxAmountMinor) || looser(prev.DailyCount, in.DailyCount) ||
			looser(prev.DailyAmountMinor, in.DailyAmountMinor))
		switch {
		case next.Mode == ModeDryRun && (prev.Mode != ModeDryRun || lifted):
			next.DryRunStartedAt, next.DryRunEndedAt = &now, nil
		case next.Mode == ModeOff || lifted:
			next.DryRunStartedAt, next.DryRunEndedAt = nil, nil
		case next.Mode != ModeDryRun && prev.Mode == ModeDryRun:
			next.DryRunEndedAt = &now
		}
		override := false
		switch {
		case next.Mode != ModeAct:
			next.ActOverrideAt, next.ActOverrideBy = nil, nil
		case prev.Mode == ModeAct && !lifted:
			// stays "act" under the limits it already acts with: already allowed. A policy that acts and lifts a limit
			// acts beyond what it rehearsed, so it needs the seven days or the owner's override again (F2 review)
		case next.dryRunDone(now):
		case !in.OverrideDryRun:
			days := int(next.dryRunFor(now) / (24 * time.Hour))
			return apperr.Conflict("dry_run_required", "the autopilot runs an action in dry run for seven days before it acts on its own; "+
				"an owner can override this").WithMeta("dry_run_days", days).WithMeta("dry_run_days_required", DryRunDays).
				WithMeta("limits_lifted", lifted)
		case !p.HasRole(rbac.Owner):
			return apperr.Forbidden("owner_override_only", "only an owner can let the autopilot act without its seven dry-run days")
		default:
			override = true
			next.ActOverrideAt, next.ActOverrideBy = &now, &by
		}
		next.Version = prev.Version + 1
		next.UpdatedBy, next.UpdatedAt = &by, &now
		if found {
			err = s.st.updatePolicy(ctx, tx, tenantID, next, &by)
		} else {
			id := ids.New()
			next.ID, next.CreatedAt = &id, &now
			err = s.st.insertPolicy(ctx, tx, tenantID, next, &by)
		}
		if err != nil {
			return err
		}
		after := replacePolicy(rows, next)
		if synced, err = s.syncForPolicies(ctx, tenantID, p, executingActions(rows), executingActions(after)); err != nil {
			return err
		}
		if s.afterPolicySync != nil {
			if err := s.afterPolicySync(); err != nil {
				return err
			}
		}
		res := policyResource(next)
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditPolicyChanged, Resource: "pilot.policy", ResourceID: res,
			Before: policyAudit(prev, found), After: policyAudit(next, true), At: now}); err != nil {
			return err
		}
		if override {
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditActOverride, Resource: "pilot.policy", ResourceID: res,
				After: map[string]any{"action": code, "branch_id": next.BranchID, "reason": in.OverrideReason,
					"dry_run_days": int(next.dryRunFor(now) / (24 * time.Hour)), "dry_run_days_required": DryRunDays}, At: now}); err != nil {
				return err
			}
		}
		out, effective = next, resolvePolicy(after, code, next.BranchID, cur).EffectiveMode()
		return nil
	})
	if err != nil {
		s.reconcileAgent(ctx, tenantID, synced)
		return PolicyView{}, err
	}
	return PolicyView{Policy: out, Title: a.Title, MoneyOut: a.MoneyOut, CallerAllowed: true,
		DryRunDays: int(out.dryRunFor(now) / (24 * time.Hour)), ActReady: out.dryRunDone(now) || out.ActOverrideAt != nil,
		EffectiveMode: effective, CallerHeld: callerHeld(out, p.BranchScope())}, nil
}

// callerHeld reports whether a branch-scoped caller meets a branch's policy an owner or admin wrote.
func callerHeld(pol Policy, scope httpx.BranchScope) bool {
	return pol.OwnerHeld && pol.BranchID != nil && !scope.Unscoped()
}

func errOwnerHeld(what string) *apperr.Error {
	return apperr.Forbidden("owner_held", "an owner or admin set this branch's policy: you can make it stricter, not "+what)
}

// checkHeld is the rule of a branch manager's change to a branch policy an owner or admin wrote (owner_held): never
// looser than it is — the mode not raised (dry_run ranks above off), no limit removed or raised, its quiet hours kept
// (a window may be added where it had none), and its amount limits not relabelled into another currency.
func checkHeld(prev Policy, in PolicyInput, currency string) error {
	switch {
	case modeRank[in.Mode] > modeRank[prev.Mode]:
		return errOwnerHeld("raise its mode").WithMeta("mode", prev.Mode)
	case looser(prev.MaxAmountMinor, in.MaxAmountMinor), looser(prev.DailyCount, in.DailyCount),
		looser(prev.DailyAmountMinor, in.DailyAmountMinor):
		return errOwnerHeld("lift its limits")
	case (prev.MaxAmountMinor != nil || prev.DailyAmountMinor != nil) && !sameCurrency(prev.Currency, currency):
		return errOwnerHeld("rewrite its limits in another currency")
	case prev.QuietHours != nil && (in.QuietHours == nil || *in.QuietHours != *prev.QuietHours):
		return errOwnerHeld("change its quiet hours")
	}
	return nil
}

// looser reports whether limit next lifts limit prev (nil: no limit).
func looser[T int | int64](prev, next *T) bool {
	return prev != nil && (next == nil || *next > *prev)
}

// removePolicy is DELETE /v1/pilot/policies/{action}?branch_id=: a branch's own policy goes, so the workspace's
// applies to the branch again. The workspace's policy is never removed: it is switched off.
func (s *service) removePolicy(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, code string, branchID *uuid.UUID) error {
	if _, err := personOf(p); err != nil {
		return err
	}
	a, ok := ActionByCode(code)
	if !ok {
		return errUnknownAction(code)
	}
	if branchID == nil {
		return apperr.Unprocessable("workspace_policy", "the workspace's policy is not removed: switch it off instead")
	}
	if err := p.BranchScope().Check(*branchID); err != nil {
		return err
	}
	now := s.d.Clock.Now()
	var synced *agentBefore
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockPolicies(ctx, tx, tenantID); err != nil {
			return err
		}
		rows, err := s.st.policies(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		prev, found, err := s.st.policy(ctx, tx, tenantID, code, branchID, true)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFound("pilot.policy", code)
		}
		if callerHeld(prev, p.BranchScope()) {
			return errOwnerHeld("remove it")
		}
		after := slices.DeleteFunc(slices.Clone(rows), func(r Policy) bool { return r.ID != nil && *r.ID == *prev.ID })
		// the workspace's policy applies to the branch again: where that switches the action on, it is switching it on
		if resolvePolicy(after, code, branchID, prev.Currency).EffectiveMode() != ModeOff && !p.Can(a.Permission) {
			return apperr.Forbidden("permission_denied", "removing this branch's policy switches the action on there for the autopilot: "+
				"you do not hold "+a.Permission+" yourself").WithMeta("permission", a.Permission)
		}
		if err := s.st.deletePolicy(ctx, tx, tenantID, code, *branchID); err != nil {
			return err
		}
		if synced, err = s.syncForPolicies(ctx, tenantID, p, executingActions(rows), executingActions(after)); err != nil {
			return err
		}
		if s.afterPolicySync != nil {
			if err := s.afterPolicySync(); err != nil {
				return err
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditPolicyRemoved, Resource: "pilot.policy", ResourceID: policyResource(prev),
			Before: policyAudit(prev, true), At: now})
	})
	if err != nil {
		s.reconcileAgent(ctx, tenantID, synced)
	}
	return err
}

// replacePolicy is rows with next in place of the row of its action and branch (or added).
func replacePolicy(rows []Policy, next Policy) []Policy {
	out := slices.Clone(rows)
	for i, r := range out {
		if r.Action == next.Action && sameBranch(r.BranchID, next.BranchID) {
			out[i] = next
			return out
		}
	}
	return append(out, next)
}

func sameBranch(a, b *uuid.UUID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// policyResource is the audit resource id of a policy: "<action>" or "<action>@<branch id>".
func policyResource(p Policy) string {
	if p.BranchID == nil {
		return p.Action
	}
	return p.Action + "@" + p.BranchID.String()
}

// policyAudit is what the audit log keeps of a policy (nil: there was none).
func policyAudit(p Policy, exists bool) any {
	if !exists {
		return map[string]any{"mode": ModeOff, "default": true}
	}
	m := map[string]any{"action": p.Action, "branch_id": p.BranchID, "mode": p.Mode, "currency": p.Currency,
		"max_amount_minor": p.MaxAmountMinor, "daily_count": p.DailyCount, "daily_amount_minor": p.DailyAmountMinor, "owner_held": p.OwnerHeld,
		"version": p.Version}
	if p.QuietHours != nil {
		m["quiet_hours"] = map[string]string{"start": p.QuietHours.Start, "end": p.QuietHours.End}
	}
	if p.ActOverrideAt != nil {
		m["act_override_at"] = p.ActOverrideAt
	}
	if p.DryRunStartedAt != nil {
		m["dry_run_started_at"], m["dry_run_ended_at"] = p.DryRunStartedAt, p.DryRunEndedAt
	}
	if p.PausedAt != nil {
		m["paused_at"], m["paused_reason"] = p.PausedAt, p.PausedReason
	}
	return m
}

// errAgentGiverRequired: a change by a branch-scoped caller would change what the autopilot may do in the whole
// workspace. It cannot happen while branches are bounded by the workspace's policy (only the workspace's executing
// policies give the agent its rights, and only unscoped callers write them); it is the fail-closed guard of that rule.
var errAgentGiverRequired = apperr.Forbidden("agent_giver_required",
	"an owner or admin gives the autopilot its rights: ask them to switch this action on for the workspace first")

// syncForPolicies keeps the agent principal at exactly the permissions of the executing actions after a change
// (before → after). Nothing changed: nothing to do. An owner or admin (unscoped) syncs as its giver; a branch-scoped
// caller never changes the set (errAgentGiverRequired otherwise), so never becomes the giver of the workspace's one
// principal (C2's ActiveAgent would narrow it to their branches). It answers what the sync replaced (nil: no sync),
// for reconcileAgent should the write roll back.
func (s *service) syncForPolicies(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, before, after []string) (*agentBefore, error) {
	if slices.Equal(before, after) {
		return nil, nil
	}
	if !p.BranchScope().Unscoped() {
		return nil, errAgentGiverRequired
	}
	prev, err := s.latestAgent(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	was := &agentBefore{}
	if prev != nil && prev.RevokedAt == nil {
		was.active, was.giver = true, prev.CreatedBy
	}
	if was.synced, err = s.syncAgent(ctx, tenantID, p.UserID, after, ""); err != nil {
		return nil, err
	}
	return was, nil
}

// agentBefore is what a policy write's sync replaced of the agent principal: whether an active one existed and who
// had given it its rights, and the principal as the sync left it (nil: none was made).
type agentBefore struct {
	active bool
	giver  *uuid.UUID
	synced *contracts.AgentPrincipal
}

// reconcileAgent syncs the agent principal back to the committed policies after a policy write that had synced it
// failed later and rolled back (BUG-1401): identity committed the sync in its own transaction, so without this the
// principal would hold the refused change's permissions until the next sync. It holds the policy lock and reads the
// policies inside it, so a write committed meanwhile is never synced back to an older set; and when another sync has
// changed the principal since (it synced from the committed policies), there is nothing to undo. It puts back the
// giver the refused change replaced (contracts.AgentSync.Giver) and, when no principal was active before, leaves the
// one the refused change made without any permission. It never fails the caller: the executor's gate reads the
// policies anyway, so a failed reconcile still fails closed.
func (s *service) reconcileAgent(ctx context.Context, tenantID uuid.UUID, was *agentBefore) {
	if was == nil || was.synced == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockPolicies(ctx, tx, tenantID); err != nil {
			return err
		}
		cur, err := s.latestAgent(ctx, tenantID)
		if err != nil || cur == nil || !untouched(*cur, *was.synced) {
			return err
		}
		on := []string{}
		if was.active {
			rows, err := s.st.policies(ctx, tx, tenantID)
			if err != nil {
				return err
			}
			on = executingActions(rows)
		}
		perms, err := PermissionsFor(on)
		if err != nil {
			return err
		}
		ap, err := s.agents()
		if err != nil {
			return err
		}
		_, _, err = ap.SyncAgent(ctx, tenantID, contracts.AgentSync{Agent: Agent, Permissions: perms, Giver: was.giver,
			Reason: "a policy change was rolled back"})
		return err
	})
	if err != nil {
		s.d.Log.Error("pilot: the agent principal could not be synced back to the policies", "tenant_id", tenantID, "err", err)
	}
}

// untouched reports whether the principal is still as a sync left it (no other sync since).
func untouched(cur, synced contracts.AgentPrincipal) bool {
	if cur.ID != synced.ID || cur.RevokedAt != nil || !slices.Equal(cur.Permissions, synced.Permissions) ||
		(cur.CreatedBy == nil) != (synced.CreatedBy == nil) || (cur.CreatedBy != nil && *cur.CreatedBy != *synced.CreatedBy) ||
		(cur.UpdatedAt == nil) != (synced.UpdatedAt == nil) {
		return false
	}
	return cur.UpdatedAt == nil || cur.UpdatedAt.Sub(*synced.UpdatedAt).Abs() < time.Millisecond // stored to the microsecond
}
