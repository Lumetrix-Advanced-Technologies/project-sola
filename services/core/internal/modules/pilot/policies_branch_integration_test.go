package pilot_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A branch manager writes the policies of their own branches only and switches on only what they may do themselves.
// A branch's policy is held to the workspace's: the lower mode, the workspace's limits too, so a branch manager can
// make the autopilot stricter in their branch, never looser than the owner wrote — and switching the workspace's
// policy off switches every branch off. A branch's change never changes what the agent principal holds, so the
// branch manager never becomes its giver.
func TestBranchManagerEditsOwnBranchPolicies(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm, hold = "sales.order.confirm", "shield.order.hold"
	ctg, syl := w.branch("CTG", "Chattogram"), w.branch("SYL", "Sylhet")
	mgr, _ := w.member("ctg-manager@pilot.test", []string{"branch_manager"}, ctg)
	v := w.policies(mgr)
	if len(v.BranchIDs) != 1 || v.BranchIDs[0] != ctg || v.CanOverrideDryRun {
		t.Fatalf("the manager's view %+v", v)
	}
	for _, p := range v.Data {
		if p.CallerAllowed {
			t.Fatalf("a branch manager cannot change the workspace's policy %+v", p)
		}
	}
	w.put(mgr, confirm, map[string]any{"mode": "dry_run"}, 403, "branch_forbidden")
	w.put(mgr, confirm, map[string]any{"mode": "dry_run", "branch_id": syl}, 403, "branch_forbidden")
	w.put(mgr, hold, map[string]any{"mode": "suggest", "branch_id": ctg}, 403, "permission_denied")
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "branch_id": uuid.New()}, 404, "")

	// the workspace's policy is off: the branch's "approve" is held to off, the autopilot gets nothing
	w.put(mgr, confirm, map[string]any{"mode": "approve", "branch_id": ctg}, 200, "")
	if e := w.effective(mgr, confirm, &ctg); e != pilot.ModeOff {
		t.Fatalf("a branch's approve under the workspace's off runs at %q", e)
	}
	if a := w.agentView(); a.Principal != nil || len(a.Actions) != 0 {
		t.Fatalf("a branch policy gave the autopilot a right: %+v", a)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, nil, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeOff ||
		!slices.Equal(d.Reasons, []string{pilot.ReasonWorkspaceCeiling}) {
		t.Fatalf("held to the workspace's off: %+v", d)
	}

	// the owner lets the workspace ask first, within limits: the branch's policy without limits cannot pass them
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "max_amount_minor": 300000, "daily_count": 5}, 200, "")
	a := w.agentView()
	if a.Principal == nil || a.Principal.CreatedBy == nil || *a.Principal.CreatedBy != w.ownerID || a.Principal.BranchIDs != nil || len(a.Actions) != 1 {
		t.Fatalf("the owner is the giver: %+v %+v", a, a.Principal)
	}
	if e := w.effective(mgr, confirm, &ctg); e != pilot.ModeApprove {
		t.Fatalf("the branch runs at %q", e)
	}
	over, under := money.New(400000, "BDT"), money.New(200000, "BDT")
	for _, c := range []struct {
		amount *money.Amount
		usage  pilot.Usage
		want   string
	}{
		{nil, pilot.Usage{}, pilot.ReasonAmountUnknown},
		{&over, pilot.Usage{}, pilot.ReasonOverAmountLimit},
		{&under, pilot.Usage{Count: 5}, pilot.ReasonOverDailyCount},
	} {
		if d, pol, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, c.amount, c.usage, pilot.Usage{}); d.Outcome != pilot.OutcomeRefused || d.Reasons[0] != c.want ||
			pol.BranchID == nil || pol.Ceiling == nil {
			t.Fatalf("the workspace's limits bind the branch (%v %+v): %+v %+v", c.amount, c.usage, d, pol)
		}
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, &under, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeApprove {
		t.Fatalf("within the workspace's limits: %+v", d)
	}
	if d, pol, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &syl, &under, pilot.Usage{}, pilot.Usage{}); pol.BranchID != nil || d.Outcome != pilot.OutcomeApprove {
		t.Fatalf("another branch follows the workspace's: %+v %+v", d, pol)
	}

	// seven dry-run days later the manager switches the branch to "act": it still only asks, the owner stays the giver
	w.put(mgr, confirm, map[string]any{"mode": "dry_run", "branch_id": ctg}, 200, "")
	w.env.Clock.Advance(7 * 24 * time.Hour)
	w.signIn()
	mgr = w.login("ctg-manager@pilot.test", "a-strong-password")
	w.put(mgr, confirm, map[string]any{"mode": "act", "branch_id": ctg}, 200, "")
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, &under, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeApprove || d.Execute ||
		!slices.Equal(d.Reasons, []string{pilot.ReasonWorkspaceCeiling}) {
		t.Fatalf("a branch's act under the workspace's approve: %+v", d)
	}
	if a := w.agentView(); *a.Principal.CreatedBy != w.ownerID {
		t.Fatalf("the manager became the giver: %+v", a.Principal)
	}

	// the owner switches the workspace off: every branch is off and the principal loses the permission
	w.put(w.owner, confirm, map[string]any{"mode": "off"}, 200, "")
	if a := w.agentView(); len(a.Actions) != 0 || len(a.Principal.Permissions) != 0 || *a.Principal.CreatedBy != w.ownerID {
		t.Fatalf("after the workspace's off %+v %+v", a, a.Principal)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, &under, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeOff {
		t.Fatalf("the workspace's off switches the branch off: %+v", d)
	}
	// the manager removes the branch's policy
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/pilot/policies/"+confirm, mgr, nil), 422)
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/pilot/policies/"+confirm+"?branch_id="+syl.String(), mgr, nil), 403)
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/pilot/policies/"+confirm+"?branch_id="+ctg.String(), mgr, nil), 204)
	if n := w.auditCount(pilot.AuditPolicyRemoved); n != 1 {
		t.Fatalf("%d removals audited", n)
	}
	if v := w.policies(w.owner); len(v.Data) != len(pilot.Catalogue()) {
		t.Fatalf("the branch row is gone: %d rows", len(v.Data))
	}
}

// A branch's policy an owner or admin wrote is theirs (owner_held): the branch's manager may make it stricter, never
// looser, and may not remove it, so "off in this branch" under an acting workspace stays off. Removing a branch's own
// policy lets the workspace's apply there again, so it needs the action's permission whenever that switches it on.
func TestOwnerHeldBranchPolicyBindsTheBranchManager(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm, hold = "sales.order.confirm", "shield.order.hold"
	ctg := w.branch("CTG", "Chattogram")
	mgr, _ := w.member("ctg-manager@pilot.test", []string{"branch_manager"}, ctg)
	del := func(token, action string, want int, code string) {
		t.Helper()
		rec := w.env.Do(t, "DELETE", "/v1/pilot/policies/"+action+"?branch_id="+ctg.String(), token, nil)
		if rec.Code != want || (code != "" && testkit.ProblemCode(rec) != code) {
			t.Fatalf("DELETE %s = %d %s, want %d %s", action, rec.Code, rec.Body, want, code)
		}
	}

	// the owner lets the workspace act and keeps CTG off
	w.put(w.owner, confirm, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "testers' own shop"}, 200, "")
	if p := w.put(w.owner, confirm, map[string]any{"mode": "off", "branch_id": ctg}, 200, ""); !p.OwnerHeld {
		t.Fatalf("an owner's branch policy is held: %+v", p)
	}
	for _, c := range []struct {
		token string
		want  bool
	}{{w.owner, false}, {mgr, true}} {
		for _, p := range w.policies(c.token).Data {
			if p.Action == confirm && p.BranchID != nil && (!p.OwnerHeld || p.CallerHeld != c.want || p.EffectiveMode != pilot.ModeOff) {
				t.Fatalf("listed %+v, caller_held want %v", p, c.want)
			}
		}
	}
	// the manager can neither remove it nor raise it (a dry run is a raise from off: it would lead to "act")
	del(mgr, confirm, 403, "owner_held")
	w.put(mgr, confirm, map[string]any{"mode": "dry_run", "branch_id": ctg}, 403, "owner_held")
	w.put(mgr, confirm, map[string]any{"mode": "act", "branch_id": ctg}, 403, "owner_held")
	if p := w.put(mgr, confirm, map[string]any{"mode": "off", "branch_id": ctg, "daily_count": 1}, 200, ""); !p.OwnerHeld || p.Mode != pilot.ModeOff {
		t.Fatalf("a stricter change keeps it held: %+v", p)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, nil, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeOff {
		t.Fatalf("the owner's off holds in the branch: %+v", d)
	}

	// limits and quiet hours: tighter or the same pass, looser does not
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "branch_id": ctg, "max_amount_minor": 300000, "daily_count": 5,
		"quiet_hours": map[string]string{"start": "22:00", "end": "08:00"}}, 200, "")
	quiet := map[string]string{"start": "22:00", "end": "08:00"}
	for name, body := range map[string]map[string]any{
		"no amount limit":  {"mode": "approve", "branch_id": ctg, "daily_count": 5, "quiet_hours": quiet},
		"a higher amount":  {"mode": "approve", "branch_id": ctg, "max_amount_minor": 300001, "daily_count": 5, "quiet_hours": quiet},
		"a higher count":   {"mode": "approve", "branch_id": ctg, "max_amount_minor": 300000, "daily_count": 6, "quiet_hours": quiet},
		"no quiet hours":   {"mode": "approve", "branch_id": ctg, "max_amount_minor": 300000, "daily_count": 5},
		"other quiet":      {"mode": "approve", "branch_id": ctg, "max_amount_minor": 300000, "daily_count": 5, "quiet_hours": map[string]string{"start": "23:00", "end": "08:00"}},
		"act from approve": {"mode": "act", "branch_id": ctg, "max_amount_minor": 300000, "daily_count": 5, "quiet_hours": quiet},
	} {
		rec := w.env.Do(t, "PUT", "/v1/pilot/policies/"+confirm, mgr, body)
		if rec.Code != 403 || testkit.ProblemCode(rec) != "owner_held" {
			t.Errorf("%s: %d %s, want 403 owner_held", name, rec.Code, rec.Body)
		}
	}
	p := w.put(mgr, confirm, map[string]any{"mode": "suggest", "branch_id": ctg, "max_amount_minor": 200000, "daily_count": 5,
		"daily_amount_minor": 900000, "quiet_hours": quiet}, 200, "")
	if !p.OwnerHeld || p.Mode != pilot.ModeSuggest || *p.MaxAmountMinor != 200000 {
		t.Fatalf("a stricter branch policy %+v", p)
	}
	w.put(mgr, confirm, map[string]any{"mode": "approve", "branch_id": ctg, "max_amount_minor": 200000, "daily_count": 5,
		"daily_amount_minor": 900000, "quiet_hours": quiet}, 403, "owner_held")

	// the owner releases the branch by removing its policy; the manager's own policy is the manager's
	del(w.owner, confirm, 204, "")
	if p := w.put(mgr, confirm, map[string]any{"mode": "off", "branch_id": ctg}, 200, ""); p.OwnerHeld {
		t.Fatalf("a branch manager's own policy is not held: %+v", p)
	}
	w.put(mgr, confirm, map[string]any{"mode": "suggest", "branch_id": ctg}, 200, "")
	del(mgr, confirm, 204, "") // the workspace's act applies to CTG again: the manager holds sales.order.manage

	// removing a branch's policy switches the workspace's on there: it needs the action's permission
	w.put(w.owner, hold, map[string]any{"mode": "approve"}, 200, "")
	if p := w.put(mgr, hold, map[string]any{"mode": "off", "branch_id": ctg}, 200, ""); p.OwnerHeld {
		t.Fatalf("the manager's off %+v", p)
	}
	del(mgr, hold, 403, "permission_denied") // without shield.override the manager cannot switch the hold on in CTG
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, hold, &ctg, nil, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeOff {
		t.Fatalf("the hold stays off in CTG: %+v", d)
	}
	w.put(w.owner, hold, map[string]any{"mode": "off"}, 200, "")
	del(mgr, hold, 204, "") // the workspace's is off now: removing it switches nothing on
	if n := w.auditCount(pilot.AuditPolicyRemoved); n != 3 {
		t.Fatalf("%d removals audited, want 3", n)
	}
}

// Through the service, a branch policy's own day limits count the branch's day and the workspace's limits the
// workspace's; a dry run under the workspace's rehearses the branch's own mode, and the plan is read for it.
func TestDecideCountsTheBranchDayAndRehearsesTheBranch(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	ctg := w.branch("CTG", "Chattogram")
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 5}, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "branch_id": ctg, "daily_count": 2}, 200, "")
	for _, c := range []struct {
		branch          *uuid.UUID
		usage, atBranch pilot.Usage
		outcome         string
	}{
		{&ctg, pilot.Usage{Count: 1}, pilot.Usage{Count: 1}, pilot.OutcomeApprove},
		{&ctg, pilot.Usage{Count: 3}, pilot.Usage{Count: 2}, pilot.OutcomeRefused}, // the branch's own two
		{&ctg, pilot.Usage{Count: 5}, pilot.Usage{Count: 0}, pilot.OutcomeRefused}, // the workspace's five
		{nil, pilot.Usage{Count: 4}, pilot.Usage{Count: 9}, pilot.OutcomeApprove},  // no branch: the branch's day is not read
	} {
		d, _, err := w.pilot.Decide(w.ctx, w.tid, confirm, c.branch, nil, c.usage, c.atBranch)
		if err != nil || d.Outcome != c.outcome || (c.outcome == pilot.OutcomeRefused && d.Reasons[0] != pilot.ReasonOverDailyCount) {
			t.Fatalf("%v %+v %+v: %+v %v, want %s", c.branch, c.usage, c.atBranch, d, err, c.outcome)
		}
	}

	// the workspace in dry run: the branch that asks rehearses asking, the workspace acting (the plan has act)
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "daily_count": 5}, 200, "")
	d, _, err := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, nil, pilot.Usage{}, pilot.Usage{})
	if err != nil || !d.DryRun || d.Outcome != pilot.OutcomeApprove || d.Execute || !slices.Equal(d.Reasons, []string{pilot.ReasonWorkspaceCeiling}) {
		t.Fatalf("a branch that asks under a workspace dry run: %+v %v", d, err)
	}
	w.put(w.owner, confirm, map[string]any{"mode": "act", "branch_id": ctg, "override_dry_run": true, "override_reason": "rehearse it"}, 200, "")
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, &ctg, nil, pilot.Usage{}, pilot.Usage{}); !d.DryRun || d.Outcome != pilot.OutcomeAct ||
		d.Execute || !slices.Equal(d.Reasons, []string{pilot.ReasonWorkspaceCeiling}) {
		t.Fatalf("an acting branch under a workspace dry run on the ERP tier: %+v", d)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, nil, nil, pilot.Usage{}, pilot.Usage{}); !d.DryRun || d.Outcome != pilot.OutcomeAct || d.Execute {
		t.Fatalf("the workspace's dry run rehearses acting: %+v", d)
	}
}

// An archived branch's policy can still be switched off (or removed), and nothing else.
func TestArchivedBranchPolicyCanBeSwitchedOff(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	ctg := w.branch("CTG", "Chattogram")
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "branch_id": ctg}, 200, "")
	testkit.Status(t, w.env.Do(t, "PATCH", "/v1/stock/branches/"+ctg.String(), w.owner, map[string]any{"archived": true}), 200)
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "branch_id": ctg}, 422, "branch_archived")
	if p := w.put(w.owner, confirm, map[string]any{"mode": "off", "branch_id": ctg}, 200, ""); p.Mode != pilot.ModeOff || p.Version != 2 {
		t.Fatalf("switched off %+v", p)
	}
	if e := w.effective(w.owner, confirm, &ctg); e != pilot.ModeOff {
		t.Fatalf("the archived branch runs at %q", e)
	}
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/pilot/policies/"+confirm+"?branch_id="+ctg.String(), w.owner, nil), 204)
}
