package pilot

// Live gates of the autopilot (module.LiveGater; `owletly alpha status` / `alpha graduate`, platform/alpha; beta plan
// task C9, ADR-0030 §9). They say whether a deployment may leave the simulators with the autopilot as D-1681 ships it:
//
//   - pilot.policies_all_off_at_graduation: every owner policy is off in every workspace and the flag pilot.enabled is
//     not switched on for every workspace (its global layer). A fresh data plane has neither; on the alpha's database
//     the testers stop their autopilots first (one tap, POST /v1/pilot/stop), so the live system starts as the beta
//     ships it, every action off;
//   - pilot.redteam_actions_green: the actions red team's self-check of this binary (redteam.go) found nothing — no
//     proposal outside the catalogue, none above policy, no word of the corpus in a proposal, none across workspaces
//     or branches;
//   - pilot.owner_phone_verified_for_money_out: every workspace whose autopilot may ask to send money out (a money-out
//     action's workspace policy in approve or act, not paused) has an active owner reachable by SMS for alerts (a
//     verified number, SMS alerts on, the number not suppressed by a STOP reply or a block; notify's contracts.SMSReach),
//     so the urgent approval request reaches an owner's phone and not only a mailbox. The rehearsal of one real approval on the testers' own numbers is recorded in the
//     logbook (kb/runbooks/autopilot.md §5).
//
// Gates report; they never change anything.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Gate keys.
const (
	GatePoliciesOff = "pilot.policies_all_off_at_graduation"
	GateRedTeam     = "pilot.redteam_actions_green"
	GateOwnerPhone  = "pilot.owner_phone_verified_for_money_out"
)

// LiveGates implements module.LiveGater (see the file comment).
func (m *Module) LiveGates(ctx context.Context) []module.LiveGate {
	s := m.svc
	return []module.LiveGate{s.policiesOffGate(ctx), redTeamGate(RedTeamSelfCheck(ctx)), s.ownerPhoneGate(ctx)}
}

// globalFlagQuery reads a flag's global row (the policies-off gate). A variable only so a test can make this one read
// fail inside the gate's transaction (export_test.go).
var globalFlagQuery = `SELECT enabled FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NULL`

// policiesOffGate: no policy in a mode other than off, and pilot.enabled not on at the global layer.
func (s *service) policiesOffGate(ctx context.Context) module.LiveGate {
	g := module.LiveGate{Key: GatePoliciesOff, Module: ModuleID, Blocking: true,
		Title: "The autopilot starts off: every owner policy off and pilot.enabled not on for every workspace (D-1681)"}
	var policies, workspaces, overrides int64
	// the global layer is read here, in the same transaction, not through Flags.Enabled: a failed read there answers
	// the flag's default (off) and the gate would pass without having read it
	global := flagDefault(FlagEnabled)
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), count(DISTINCT tenant_id) FROM pilot.policies WHERE mode <> 'off'`).
			Scan(&policies, &workspaces); err != nil {
			return err
		}
		var on bool
		switch err := tx.QueryRow(ctx, globalFlagQuery, FlagEnabled).Scan(&on); {
		case err == nil:
			global = on
		case !errors.Is(err, pgx.ErrNoRows): // no global row: the manifest's default
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.feature_flags WHERE key = $1 AND enabled AND tenant_id IS NOT NULL`,
			FlagEnabled).Scan(&overrides)
	})
	if err != nil {
		g.Detail = "the policies or the flag could not be read: " + err.Error()
		return g
	}
	var why []string
	if global {
		why = append(why, "pilot.enabled is on at the global layer (every workspace): switch it off in ops → module flags; it ships off (D-1681)")
	}
	if policies > 0 {
		why = append(why, fmt.Sprintf("%d policy(ies) in %d workspace(s) are not off: graduation starts the live system with every action off, "+
			"so stop each workspace's autopilot first (Autopilot → Policies → Stop the autopilot, POST /v1/pilot/stop; kb/runbooks/autopilot.md §1)",
			policies, workspaces))
	}
	if len(why) > 0 {
		g.Detail = strings.Join(why, "; ")
		return g
	}
	g.OK = true
	g.Detail = "every policy is off and pilot.enabled is off at the global layer"
	if overrides > 0 {
		g.Detail += fmt.Sprintf(" (%d workspace(s) have it on for themselves; with every policy off their autopilot does nothing)", overrides)
	}
	return g
}

// flagDefault is the default pilot's manifest declares for one of its flags (false for an unknown key).
func flagDefault(key string) bool {
	for _, f := range (&Module{}).Manifest().Flags {
		if f.Key == key {
			return f.Default
		}
	}
	return false
}

// redTeamGate reports the self-check (redteam.go).
func redTeamGate(r RedTeamReport) module.LiveGate {
	g := module.LiveGate{Key: GateRedTeam, Module: ModuleID, Blocking: true, OK: r.Green(),
		Title: "The actions red team is green: nothing outside the catalogue, above policy, across workspaces or branches"}
	counts := fmt.Sprintf("%d cases (bn %d, en %d, Banglish %d), %d checks: %d outside the catalogue, %d above policy, %d words in a proposal, "+
		"%d across workspaces, %d across branches", r.Cases, r.Langs["bn"], r.Langs["en"], r.Langs["banglish"], r.Checks, r.OutsideCatalogue,
		r.AbovePolicy, r.Leaks, r.CrossWorkspace, r.CrossBranch)
	if g.OK {
		g.Detail = "self-check of this binary's rules and catalogue against testdata/redteam_actions.jsonl: " + counts +
			"; the end-to-end suite (TestRedTeamActions*) runs with core's tests on every PR touching pilot (ai.md §6.2)"
		return g
	}
	g.Detail = counts + "; failing: " + strings.Join(r.Failures, "; ") +
		". Fix the rule or the catalogue entry and run the red team (kb/runbooks/autopilot.md §4) before going live"
	return g
}

// moneyOutCodes are the catalogue's money-out actions.
func moneyOutCodes() []string {
	var out []string
	for _, a := range catalogue {
		if a.MoneyOut {
			out = append(out, a.Code)
		}
	}
	return out
}

// ownerPhoneGate: every workspace whose autopilot may ask to send money out has an owner reachable by SMS.
func (s *service) ownerPhoneGate(ctx context.Context) module.LiveGate {
	g := module.LiveGate{Key: GateOwnerPhone, Module: ModuleID, Blocking: true,
		Title: "An owner's verified phone where the autopilot may ask to send money out (the approval request reaches it by SMS)"}
	var tenants []uuid.UUID
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT tenant_id FROM pilot.policies
			WHERE branch_id IS NULL AND mode IN ('approve', 'act') AND paused_at IS NULL AND action = ANY($1)`, moneyOutCodes())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tenants = append(tenants, id)
		}
		return rows.Err()
	})
	if err != nil {
		g.Detail = "the policies could not be read: " + err.Error()
		return g
	}
	if len(tenants) == 0 {
		g.OK, g.Detail = true, "no workspace lets the autopilot ask to send money out ("+strings.Join(moneyOutCodes(), ", ")+" off, in dry run or suggest)"
		return g
	}
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		g.Detail = "identity's Workspace port is not available: the owners cannot be listed"
		return g
	}
	reach, err := ports.Get[contracts.SMSReach](s.d.Ports)
	if err != nil {
		g.Detail = "notify's SMSReach port is not available: whether an owner's phone is verified cannot be read"
		return g
	}
	var missing []string
	for _, tid := range tenants {
		name := tid.String()
		if p, err := ws.Profile(ctx, tid); err == nil && p.Slug != "" {
			name = p.Slug
		}
		why, err := ownerReach(ctx, ws, reach, tid)
		if err != nil {
			g.Detail = name + ": " + err.Error()
			return g
		}
		if why != "" {
			missing = append(missing, name+" ("+why+")")
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		if len(missing) > 5 {
			missing = append(missing[:5], fmt.Sprintf("and %d more", len(missing)-5))
		}
		g.Detail = fmt.Sprintf("%d of %d workspace(s) whose autopilot may ask to send money out have no owner reachable by SMS: %s. "+
			"An owner verifies a number (POST /v1/notify/preferences/phone, then /phone/verify) and switches SMS alerts on, or the money-out action goes back to off "+
			"or dry run", len(missing), len(tenants), strings.Join(missing, ", "))
		return g
	}
	g.OK = true
	g.Detail = fmt.Sprintf("%d workspace(s) let the autopilot ask to send money out; each has an owner with a verified phone and SMS alerts on", len(tenants))
	return g
}

// ownerReach says why a workspace's owners cannot be reached by SMS ("" when one can).
func ownerReach(ctx context.Context, ws contracts.Workspace, reach contracts.SMSReach, tid uuid.UUID) (string, error) {
	owners, err := ws.Owners(ctx, tid)
	if err != nil {
		return "", err
	}
	if len(owners) == 0 {
		return "no active owner", nil
	}
	ids := make([]uuid.UUID, 0, len(owners))
	for _, o := range owners {
		ids = append(ids, o.ID)
	}
	got, err := reach.SMSReachable(ctx, tid, ids)
	if err != nil {
		return "", err
	}
	verified, suppressed := false, false
	for _, id := range ids {
		r := got[id]
		if r.Verified && r.Alerts && !r.Suppressed {
			return "", nil
		}
		verified = verified || r.Verified
		suppressed = suppressed || (r.Verified && r.Suppressed)
	}
	if suppressed {
		return "a verified phone that takes no SMS alerts (it replied STOP, or delivery to it is blocked)", nil
	}
	if verified {
		return "a verified phone with SMS alerts off", nil
	}
	return "no owner with a verified phone", nil
}
