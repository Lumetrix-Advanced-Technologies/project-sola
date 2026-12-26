package pilot

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The one-tap stop, its release and resuming a paused action (task C7, ADR-0030 §7).
//
//   - POST /v1/pilot/stop (pilot.stop: owners and admins; the console's button, and the signed link of the daily
//     digest, stoplink.go): every policy of the workspace — its own and every branch's — is switched off and its dry
//     run's record cleared (each audited as pilot.policy.changed, the record in the audit's before), and the flag
//     pilot.enabled is switched off for the workspace, then the agent principal is narrowed to nothing. Nothing runs
//     afterwards: a queued or approved proposal is skipped when its job decides it again, and the executor refuses
//     with the flag off. It never fails for want of identity: the policies and the flag are the gate. Recorded in
//     pilot.stops with the workspace's own override of the flag before it, and audited as pilot.stopped.
//   - POST /v1/pilot/release (an owner): the stops are released and the flag goes back to what the workspace's own
//     override was before the first of them — on, or unset (the platform's value) — but only while it is still the off
//     the stop left (an operator's change since is kept); an off override stays off. Every policy stays off: the owner
//     switches each action on again, and "act" needs seven new dry-run days (the stop cleared the record) or an
//     owner's override. Audited as pilot.released.
//   - POST /v1/pilot/policies/{action}/resume (pilot.policy.manage, an owner or admin holding the action's permission,
//     as for switching it on): the anomaly stop's pause is lifted and the policy runs at the mode it had (audited as
//     pilot.policy.resumed); the agent principal is synced to the executing actions with the resumer as its giver.

// Audit actions of the stop.
const (
	AuditStopped  = "pilot.stopped"
	AuditReleased = "pilot.released"
)

// StopVia is one of the how a stop was made below.
type StopVia = string

// How a stop was made.
const (
	StopViaConsole StopVia = "console"
	StopViaLink    StopVia = "link" // the digest's signed link
)

// Stop is one row of pilot.stops.
type Stop struct {
	ID            uuid.UUID  `json:"id"`
	StoppedBy     uuid.UUID  `json:"stopped_by"`
	StoppedByName string     `json:"stopped_by_name"`
	Via           StopVia    `json:"via"`
	Reason        string     `json:"reason,omitempty"`
	FlagBefore    string     `json:"flag_before" ts:"'off' | 'on' | 'unset'"` // the workspace's own override of pilot.enabled before it: on, off, unset
	PoliciesOff   int        `json:"policies_off"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
	ReleasedBy    *uuid.UUID `json:"released_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// StopView answers the stop and the release: the stop, and whether the flag is on now.
type StopView struct {
	Stop    *Stop `json:"stop"`
	Enabled bool  `json:"enabled"`
}

const stopCols = `id, stopped_by, stopped_by_name, via, reason, flag_before, policies_off, released_at, released_by, created_at`

func scanStop(row pgx.Row) (Stop, error) {
	var st Stop
	err := row.Scan(&st.ID, &st.StoppedBy, &st.StoppedByName, &st.Via, &st.Reason, &st.FlagBefore, &st.PoliciesOff, &st.ReleasedAt,
		&st.ReleasedBy, &st.CreatedAt)
	return st, err
}

// openStop is the workspace's latest stop not yet released (nil: none).
func (store) openStop(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (*Stop, error) {
	st, err := scanStop(tx.QueryRow(ctx, `SELECT `+stopCols+` FROM pilot.stops WHERE tenant_id=$1 AND released_at IS NULL
		ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// flagOverride is the workspace's own override of pilot.enabled: on, off or unset.
func (s *service) flagOverride(ctx context.Context, tenantID uuid.UUID) (string, error) {
	states, err := s.d.Flags.List(ctx, &tenantID)
	if err != nil {
		return "", err
	}
	for _, st := range states {
		if st.Key == FlagEnabled && st.Tenant != nil {
			if *st.Tenant {
				return "on", nil
			}
			return "off", nil
		}
	}
	return "unset", nil
}

// stop is the one-tap stop (POST /v1/pilot/stop and the digest's link): p is a person holding pilot.stop.
func (s *service) stop(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, via, reason string) (StopView, error) {
	by, err := personOf(p)
	if err != nil {
		return StopView{}, err
	}
	if !p.Can(PermStop) {
		return StopView{}, apperr.Forbidden("permission_denied", "missing permission "+PermStop).WithMeta("permission", PermStop)
	}
	reason = clip(reason, 500)
	before, err := s.flagOverride(ctx, tenantID)
	if err != nil {
		return StopView{}, err
	}
	now := s.d.Clock.Now()
	st := Stop{ID: ids.New(), StoppedBy: by, StoppedByName: clip(p.Name, 200), Via: via, Reason: reason, FlagBefore: before, CreatedAt: now}
	// the policies first, in one transaction: once it commits nothing runs (every policy off), whatever the flag does next
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockPolicies(ctx, tx, tenantID); err != nil {
			return err
		}
		rows, err := s.st.policies(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		for _, prev := range rows {
			// an off policy without a dry run on record is already what the stop leaves
			if prev.Mode == ModeOff && prev.DryRunStartedAt == nil && prev.ActOverrideAt == nil {
				continue
			}
			next := prev
			next.Mode, next.ActOverrideAt, next.ActOverrideBy = ModeOff, nil, nil
			// the dry run's record is cleared (it stays in the audit's before): "act" needs seven new dry-run days or an
			// owner's override after a stop, also for a policy that had done its seven days or was already off
			next.DryRunStartedAt, next.DryRunEndedAt = nil, nil
			next.Version, next.UpdatedBy, next.UpdatedAt = prev.Version+1, &by, &now
			if err := s.st.updatePolicy(ctx, tx, tenantID, next, &by); err != nil {
				return err
			}
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditPolicyChanged, Resource: "pilot.policy", ResourceID: policyResource(next),
				Before: policyAudit(prev, true), After: policyAudit(next, true), At: now}); err != nil {
				return err
			}
			if prev.Mode != ModeOff {
				st.PoliciesOff++
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pilot.stops (id, tenant_id, stopped_by, stopped_by_name, via, reason, flag_before, policies_off, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, st.ID, tenantID, st.StoppedBy, st.StoppedByName, st.Via, st.Reason, st.FlagBefore,
			st.PoliciesOff, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditStopped, Resource: "pilot.stop", ResourceID: st.ID.String(), At: now,
			After: map[string]any{"via": via, "reason": reason, "policies_off": st.PoliciesOff, "flag_before": before}})
	})
	if err != nil {
		return StopView{}, err
	}
	if err := s.d.Flags.Set(ctx, &tenantID, FlagEnabled, false, p.Actor().String()); err != nil {
		return StopView{}, err // every policy is off already; a retry stops again
	}
	if _, err := s.sync(ctx, tenantID, nil, []string{}, "stopped: every action off"); err != nil {
		s.d.Log.Warn("pilot: narrow the agent principal after a stop (the policies and the flag already stop it)", "tenant_id", tenantID, "err", err)
	}
	return StopView{Stop: &st, Enabled: s.d.Flags.Enabled(ctx, tenantID, FlagEnabled)}, nil
}

// release is POST /v1/pilot/release: an owner lifts the stops; the flag goes back to the workspace's own override from
// before the first open stop while it is still the off the stop left; every policy stays off.
func (s *service) release(ctx context.Context, tenantID uuid.UUID, p httpx.Principal) (StopView, error) {
	by, err := personOf(p)
	if err != nil {
		return StopView{}, err
	}
	if !p.HasRole(rbac.Owner) {
		return StopView{}, apperr.Forbidden("owner_only", "only an owner releases a stopped autopilot")
	}
	now := s.d.Clock.Now()
	var first *Stop
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockPolicies(ctx, tx, tenantID); err != nil {
			return err
		}
		f, err := scanStop(tx.QueryRow(ctx, `SELECT `+stopCols+` FROM pilot.stops WHERE tenant_id=$1 AND released_at IS NULL
			ORDER BY created_at, id LIMIT 1 FOR UPDATE`, tenantID))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("not_stopped", "the autopilot is not stopped")
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE pilot.stops SET released_at=$2, released_by=$3 WHERE tenant_id=$1 AND released_at IS NULL`, tenantID, now, by)
		if err != nil {
			return err
		}
		f.ReleasedAt, f.ReleasedBy = &now, &by
		first = &f
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditReleased, Resource: "pilot.stop", ResourceID: f.ID.String(), At: now,
			After: map[string]any{"stops": tag.RowsAffected(), "flag_before": f.FlagBefore, "policies": "stay off"}})
	})
	if err != nil {
		return StopView{}, err
	}
	if cur, err := s.flagOverride(ctx, tenantID); err != nil {
		return StopView{}, err
	} else if cur == "off" { // still what the stop left: restore what was there before it
		switch first.FlagBefore {
		case "on":
			err = s.d.Flags.Set(ctx, &tenantID, FlagEnabled, true, p.Actor().String())
		case "unset":
			err = s.d.Flags.Clear(ctx, &tenantID, FlagEnabled)
		}
		if err != nil {
			return StopView{}, err
		}
	}
	return StopView{Stop: first, Enabled: s.d.Flags.Enabled(ctx, tenantID, FlagEnabled)}, nil
}

// currentStop is the workspace's open stop for the policies page (nil: not stopped).
func (s *service) currentStop(ctx context.Context, tenantID uuid.UUID) (*Stop, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (*Stop, error) {
		return s.st.openStop(ctx, tx, tenantID)
	})
}

// resumePolicy is POST /v1/pilot/policies/{action}/resume: an owner or admin lifts the anomaly stop's pause.
func (s *service) resumePolicy(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, code string) (PolicyView, error) {
	by, err := personOf(p)
	if err != nil {
		return PolicyView{}, err
	}
	a, ok := ActionByCode(code)
	if !ok {
		return PolicyView{}, errUnknownAction(code)
	}
	if err := p.BranchScope().RequireUnscoped("the workspace's autopilot policy"); err != nil {
		return PolicyView{}, err
	}
	if !p.Can(a.Permission) {
		return PolicyView{}, apperr.Forbidden("permission_denied", "you cannot switch this action on again for the autopilot: you do not hold "+
			a.Permission+" yourself").WithMeta("permission", a.Permission)
	}
	cur, _, _, err := s.workspace(ctx, tenantID)
	if err != nil {
		return PolicyView{}, err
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
		prev, found, err := s.st.policy(ctx, tx, tenantID, code, nil, true)
		if err != nil {
			return err
		}
		if !found || prev.PausedAt == nil {
			return apperr.Conflict("not_paused", "this action is not paused")
		}
		next := prev
		next.PausedAt, next.PausedReason, next.PausedDetail, next.PausedIncident = nil, nil, nil, nil
		next.Version, next.UpdatedBy, next.UpdatedAt = prev.Version+1, &by, &now
		if err := s.st.updatePolicy(ctx, tx, tenantID, next, &by); err != nil {
			return err
		}
		after := replacePolicy(rows, next)
		if synced, err = s.syncForPolicies(ctx, tenantID, p, executingActions(rows), executingActions(after)); err != nil {
			return err
		}
		before := policyAudit(prev, true).(map[string]any)
		before["paused_detail"], before["paused_incident"] = prev.PausedDetail, prev.PausedIncident
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: AuditPolicyResumed, Resource: "pilot.policy", ResourceID: policyResource(next),
			Before: before, After: policyAudit(next, true), At: now}); err != nil {
			return err
		}
		out, effective = next, resolvePolicy(after, code, nil, cur).EffectiveMode()
		return nil
	})
	if err != nil {
		s.reconcileAgent(ctx, tenantID, synced) // the principal was synced to a resume that rolled back (BUG-1401)
		return PolicyView{}, err
	}
	return PolicyView{Policy: out, Title: a.Title, MoneyOut: a.MoneyOut, CallerAllowed: true,
		DryRunDays: int(out.dryRunFor(now) / (24 * time.Hour)), ActReady: out.dryRunDone(now) || out.ActOverrideAt != nil,
		EffectiveMode: effective}, nil
}
