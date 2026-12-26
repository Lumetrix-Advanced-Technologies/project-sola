package pilot_test

import (
	"encoding/json"
	"errors"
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
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type policiesView struct {
	Data []struct {
		pilot.Policy
		Default       bool   `json:"default"`
		CallerAllowed bool   `json:"caller_allowed"`
		DryRunDays    int    `json:"dry_run_days"`
		ActReady      bool   `json:"act_ready"`
		EffectiveMode string `json:"effective_mode"`
		CallerHeld    bool   `json:"caller_held"`
	} `json:"data"`
	Currency              string      `json:"currency"`
	Zone                  string      `json:"zone"`
	TwoStepThresholdMinor int64       `json:"two_step_threshold_minor"`
	ActAvailable          bool        `json:"act_available"`
	DryRunDaysRequired    int         `json:"dry_run_days_required"`
	CanOverrideDryRun     bool        `json:"can_override_dry_run"`
	BranchIDs             []uuid.UUID `json:"branch_ids"`
}

func (w *world) policies(token string) policiesView {
	w.t.Helper()
	return testkit.JSON[policiesView](w.t, w.env.Do(w.t, "GET", "/v1/pilot/policies", token, nil))
}

func (w *world) put(token, action string, body map[string]any, want int, code string) pilot.Policy {
	w.t.Helper()
	rec := w.env.Do(w.t, "PUT", "/v1/pilot/policies/"+action, token, body)
	if rec.Code != want || (code != "" && testkit.ProblemCode(rec) != code) {
		w.t.Fatalf("PUT %s %v = %d %s, want %d %s", action, body, rec.Code, rec.Body, want, code)
	}
	if want != 200 {
		return pilot.Policy{}
	}
	return testkit.JSON[pilot.Policy](w.t, rec)
}

// plan puts the workspace on a billing plan (alpha: owlERP's top plan tier, so "act" is available).
func (w *world) plan(code string) {
	w.t.Helper()
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: "billing.set_plan", TenantID: &w.tid,
		Input: json.RawMessage(`{"plan_code":"` + code + `","reason":"pilot test"}`), Actor: audit.System("test"), Confirm: true}, nil); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) agentView() pilot.AgentView {
	w.t.Helper()
	return testkit.JSON[pilot.AgentView](w.t, w.env.Do(w.t, "GET", "/v1/pilot/agent", w.owner, nil))
}

func (w *world) auditCount(action string) int {
	w.t.Helper()
	n := 0
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE tenant_id=$1 AND action=$2`, w.tid, action).Scan(&n)
	}); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// signIn gives the owner a fresh session (after the clock moved past the last one).
func (w *world) signIn() {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@pilot.test", "password": "long-enough-pass"})
	testkit.Status(w.t, rec, 200)
	w.owner = testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](w.t, rec).AccessToken
}

// member invites a member with roles (and branches) and signs them in.
func (w *world) member(email string, roles []string, branches ...uuid.UUID) (string, uuid.UUID) {
	w.t.Helper()
	body := map[string]any{"email": email, "name": email, "roles": roles, "password": "a-strong-password"}
	if len(branches) > 0 {
		body["branch_ids"] = branches
	}
	inv := testkit.JSON[struct {
		Member struct {
			UserID uuid.UUID `json:"user_id"`
		} `json:"member"`
	}](w.t, w.env.Do(w.t, "POST", "/v1/identity/users", w.owner, body))
	rec := w.env.Do(w.t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": "a-strong-password"})
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](w.t, rec).AccessToken, inv.Member.UserID
}

// login signs a member in again (after the clock moved past their session).
func (w *world) login(email, password string) string {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": password})
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](w.t, rec).AccessToken
}

// effective is the mode a listed policy runs at (the workspace's, or a branch's held to it).
func (w *world) effective(token, action string, branch *uuid.UUID) string {
	w.t.Helper()
	for _, p := range w.policies(token).Data {
		if p.Action == action && ((branch == nil && p.BranchID == nil) || (branch != nil && p.BranchID != nil && *p.BranchID == *branch)) {
			return p.EffectiveMode
		}
	}
	w.t.Fatalf("no policy %s in %v", action, branch)
	return ""
}

func (w *world) branch(code, district string) uuid.UUID {
	w.t.Helper()
	b := testkit.JSON[idOnly](w.t, w.env.Do(w.t, "POST", "/v1/stock/branches", w.owner, map[string]any{"code": code, "name": "Branch " + code,
		"address": map[string]any{"line1": "1 Main Road", "district": district, "division": district}}))
	if b.ID == uuid.Nil {
		w.t.Fatal("no branch")
	}
	return b.ID
}

// Every policy ships off; "act" needs the ERP tier and seven dry-run days; the executor's gate and the agent principal
// follow the executing modes; quiet hours hold an "act"; every change is audited.
func TestPoliciesFromOffToAct(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	v := w.policies(w.owner)
	if len(v.Data) != len(pilot.Catalogue()) || v.Currency != "BDT" || v.TwoStepThresholdMinor != 500000 || v.DryRunDaysRequired != 7 ||
		v.ActAvailable || !v.CanOverrideDryRun || v.BranchIDs != nil || v.Zone != "Asia/Dhaka" {
		t.Fatalf("policies %+v", v)
	}
	for _, p := range v.Data {
		if !p.Default || p.Mode != pilot.ModeOff || p.ID != nil || p.BranchID != nil || !p.CallerAllowed {
			t.Fatalf("not off by default: %+v", p)
		}
	}

	// below the ERP tier there is no "act"; dry run is there
	w.put(w.owner, confirm, map[string]any{"mode": "act"}, 403, "plan_without_act")
	p := w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "version": 0}, 200, "")
	if p.ID == nil || p.Version != 1 || p.DryRunStartedAt == nil || p.Currency != "BDT" {
		t.Fatalf("dry run %+v", p)
	}
	if a := w.agentView(); a.Principal != nil || len(a.Actions) != 0 {
		t.Fatalf("a dry run gives the autopilot nothing: %+v", a)
	}
	order := w.draftOrder(w.product("PILOT-POL"))
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: confirm,
		Input: map[string]any{"order_id": order.String()}}); err == nil {
		t.Fatal("a dry-run action executed")
	}

	w.plan("alpha")
	if !w.policies(w.owner).ActAvailable {
		t.Fatal("the alpha holds ERP Pro: act is available")
	}
	w.env.Clock.Advance(6 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "act"}, 409, "dry_run_required")
	w.env.Clock.Advance(24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "act", "version": 0}, 409, "version_conflict")
	p = w.put(w.owner, confirm, map[string]any{"mode": "act", "version": 1, "daily_count": 50}, 200, "")
	if p.Version != 2 || p.DryRunEndedAt == nil || p.ActOverrideAt != nil || p.DailyCount == nil || *p.DailyCount != 50 {
		t.Fatalf("act %+v", p)
	}
	a := w.agentView()
	if a.Principal == nil || !a.Active || len(a.Actions) != 1 || a.Actions[0] != confirm || len(a.Principal.Permissions) != 1 ||
		a.Principal.Permissions[0] != "sales.order.manage" || a.Principal.CreatedBy == nil || *a.Principal.CreatedBy != w.ownerID {
		t.Fatalf("the agent after act %+v %+v", a, a.Principal)
	}
	if out, _ := w.run(confirm, map[string]any{"order_id": order.String()}); !out.OK {
		t.Fatalf("an acting policy's action: %+v %+v", out, out.Error)
	}
	if v := w.policies(w.owner); v.Data[1].Action != confirm || v.Data[1].Default || v.Data[1].DryRunDays != 7 || !v.Data[1].ActReady {
		t.Fatalf("listed %+v", v.Data[1])
	}

	d, _, err := w.pilot.Decide(w.ctx, w.tid, confirm, nil, nil, pilot.Usage{}, pilot.Usage{})
	if err != nil || d.Outcome != pilot.OutcomeAct || !d.Execute {
		t.Fatalf("decide %+v %v", d, err)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, confirm, nil, nil, pilot.Usage{Count: 50}, pilot.Usage{}); d.Outcome != pilot.OutcomeRefused {
		t.Fatalf("the day's count: %+v", d)
	}
	now := w.env.Clock.Now().In(clock.Dhaka)
	quiet := map[string]string{"start": now.Add(-time.Hour).Format("15:04"), "end": now.Add(time.Hour).Format("15:04")}
	// quiet hours on an acting policy keep it acting; leaving out its day's count would lift that limit (a new dry run)
	w.put(w.owner, confirm, map[string]any{"mode": "act", "quiet_hours": quiet}, 409, "dry_run_required")
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 50, "quiet_hours": quiet}, 200, "")
	d, _, _ = w.pilot.Decide(w.ctx, w.tid, confirm, nil, nil, pilot.Usage{}, pilot.Usage{})
	if d.Outcome != pilot.OutcomeAct || d.Execute || d.NotBefore == nil || !d.NotBefore.After(w.env.Clock.Now()) {
		t.Fatalf("inside the quiet hours %+v", d)
	}

	// off again: the principal holds nothing, the executor refuses
	w.put(w.owner, confirm, map[string]any{"mode": "off"}, 200, "")
	if a := w.agentView(); len(a.Actions) != 0 || a.Principal == nil || len(a.Principal.Permissions) != 0 {
		t.Fatalf("after off %+v", a)
	}
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: confirm,
		Input: map[string]any{"order_id": w.draftOrder(w.product("PILOT-POL2")).String()}}); err == nil {
		t.Fatal("an action switched off executed")
	}
	if n := w.auditCount(pilot.AuditPolicyChanged); n != 4 {
		t.Fatalf("%d pilot.policy.changed rows, want 4", n)
	}
	// off cleared the dry run (BUG-1410): the seven days of a month ago do not let it act again
	if v := w.policies(w.owner); v.Data[1].DryRunDays != 0 || v.Data[1].ActReady || v.Data[1].DryRunStartedAt != nil {
		t.Fatalf("after off %+v", v.Data[1])
	}
	w.env.Clock.Advance(30 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "act"}, 409, "dry_run_required")
}

// A policy write that synced the agent principal and then failed (its audit row, say) rolls back, and the principal is
// synced back to the committed policies (BUG-1401): it never keeps the rolled-back change's permissions, whether the
// change switched an action on or off.
func TestRolledBackPolicyWriteSyncsTheAgentBack(t *testing.T) {
	w := newWorld(t)
	const confirm, book = "sales.order.confirm", "shield.courier.book"
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	perms := func() []string {
		a := w.agentView()
		if a.Principal == nil {
			return nil
		}
		return a.Principal.Permissions
	}
	if got := perms(); !slices.Equal(got, []string{"sales.order.manage"}) {
		t.Fatalf("after approve %v", got)
	}
	restore := w.pilot.FailAfterPolicySync(errors.New("the audit log is unavailable"))
	rec := w.env.Do(t, "PUT", "/v1/pilot/policies/"+book, w.owner, map[string]any{"mode": "approve"})
	if rec.Code < 500 {
		t.Fatalf("a failed write answered %d %s", rec.Code, rec.Body)
	}
	if got := perms(); !slices.Equal(got, []string{"sales.order.manage"}) {
		t.Fatalf("the rolled-back switch-on left the principal with %v", got)
	}
	if rec := w.env.Do(t, "PUT", "/v1/pilot/policies/"+confirm, w.owner, map[string]any{"mode": "off"}); rec.Code < 500 {
		t.Fatalf("a failed write answered %d %s", rec.Code, rec.Body)
	}
	restore()
	if got := perms(); !slices.Equal(got, []string{"sales.order.manage"}) || w.workspacePolicy(confirm).Mode != pilot.ModeApprove {
		t.Fatalf("the rolled-back switch-off: principal %v, policy %+v", got, w.workspacePolicy(confirm))
	}
	if pol := w.workspacePolicy(book); pol.Mode != pilot.ModeOff {
		t.Fatalf("the failed write was kept: %+v", pol)
	}
}

// The sync back after a rolled-back policy write (F2 review of BUG-1401): it puts back the giver the refused change
// replaced, leaves a principal the refused change made without a permission, reads the policies under the policy
// lock (a write holding it is waited for, never synced back to the older set) and undoes nothing a later sync changed.
func TestRolledBackSyncPutsBackTheGiverUnderTheLock(t *testing.T) {
	w := newWorld(t)
	const confirm, book, hold = "sales.order.confirm", "shield.courier.book", "shield.order.hold"
	_, adminID := w.member("admin@pilot.test", []string{"admin"})
	agent := func() contracts.AgentPrincipal {
		a := w.agentView()
		if a.Principal == nil {
			t.Fatal("no agent principal")
		}
		return *a.Principal
	}
	giver := func(a contracts.AgentPrincipal) uuid.UUID {
		if a.CreatedBy == nil {
			return uuid.Nil
		}
		return *a.CreatedBy
	}
	// no principal before: the one the refused change made keeps no permission
	reconcile, err := w.pilot.RolledBackSync(w.ctx, w.tid, w.ownerID, confirm)
	if err != nil {
		t.Fatal(err)
	}
	if a := agent(); !slices.Equal(a.Permissions, []string{"sales.order.manage"}) {
		t.Fatalf("the refused change's sync %v", a.Permissions)
	}
	reconcile()
	if a := agent(); len(a.Permissions) != 0 {
		t.Fatalf("a principal made by a rolled-back write kept %v", a.Permissions)
	}
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
	if a := agent(); giver(a) != w.ownerID || !slices.Equal(a.Permissions, []string{"sales.order.manage"}) {
		t.Fatalf("after the owner's approve %+v", a)
	}
	// an admin's refused change: the permissions and the owner as giver come back
	if reconcile, err = w.pilot.RolledBackSync(w.ctx, w.tid, adminID, confirm, book); err != nil {
		t.Fatal(err)
	}
	if a := agent(); giver(a) != adminID {
		t.Fatalf("the admin's sync kept the giver %v", giver(a))
	}
	reconcile()
	if a := agent(); giver(a) != w.ownerID || !slices.Equal(a.Permissions, []string{"sales.order.manage"}) {
		t.Fatalf("after the sync back: giver %v (owner %v), %v", giver(a), w.ownerID, a.Permissions)
	}
	// a write holding the policy lock when the sync back starts: the sync back waits for it and undoes nothing of it
	if reconcile, err = w.pilot.RolledBackSync(w.ctx, w.tid, adminID, confirm, book); err != nil {
		t.Fatal(err)
	}
	inside, release := make(chan struct{}), make(chan struct{})
	restore := w.pilot.PauseAfterPolicySync(inside, release)
	put := make(chan int, 1)
	go func() {
		put <- w.env.Do(t, "PUT", "/v1/pilot/policies/"+hold, w.owner, map[string]any{"mode": "approve"}).Code
	}()
	<-inside
	done := make(chan struct{})
	go func() {
		reconcile()
		close(done)
	}()
	waited := true
	select {
	case <-done:
		waited = false
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if code := <-put; code != 200 {
		t.Fatalf("the concurrent write answered %d", code)
	}
	<-done
	restore()
	if !waited {
		t.Fatal("the sync back did not wait for the policy write holding the lock")
	}
	if a := agent(); giver(a) != w.ownerID || !slices.Equal(a.Permissions, []string{"sales.order.manage", "shield.override"}) {
		t.Fatalf("the concurrent write's sync was undone: giver %v, %v", giver(a), a.Permissions)
	}
}

// The dry run's seven days count for "act" only while the policy keeps the limits it rehearsed (BUG-1410): lifting a
// limit after the dry run clears its record, and lifting one during the dry run starts it again. Approving in between
// keeps the record (a person watched every action).
func TestDryRunCountsOnlyUnderItsLimits(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	w.plan("alpha")
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "daily_count": 5}, 200, "")
	w.env.Clock.Advance(7 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 5}, 200, "")
	w.env.Clock.Advance(20 * 24 * time.Hour)
	w.signIn()
	if v := w.policies(w.owner); !v.Data[1].ActReady || v.Data[1].DryRunDays != 7 {
		t.Fatalf("approving after the dry run keeps it: %+v", v.Data[1])
	}
	// a stricter limit keeps it too
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 3}, 200, "")
	if v := w.policies(w.owner); !v.Data[1].ActReady {
		t.Fatalf("a stricter limit cleared the dry run: %+v", v.Data[1])
	}
	// lifting it in the same write as "act" is refused, and clears the record for good
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 50}, 409, "dry_run_required")
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "daily_count": 50}, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 50}, 409, "dry_run_required")
	if v := w.policies(w.owner); v.Data[1].ActReady || v.Data[1].DryRunStartedAt != nil {
		t.Fatalf("a lifted limit kept the dry run: %+v", v.Data[1])
	}
	// a dry run whose limit is lifted while it runs starts again
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "daily_count": 50}, 200, "")
	w.env.Clock.Advance(5 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run"}, 200, "") // no count limit at all
	w.env.Clock.Advance(3 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "act"}, 409, "dry_run_required")
	w.env.Clock.Advance(4 * 24 * time.Hour)
	w.signIn()
	if p := w.put(w.owner, confirm, map[string]any{"mode": "act"}, 200, ""); p.Mode != pilot.ModeAct || p.ActOverrideAt != nil {
		t.Fatalf("seven days under the limits it acts with: %+v", p)
	}
	// a policy already acting keeps acting under a stricter limit, but lifting one needs the seven days again or the
	// owner's audited override (F2 review: it would otherwise act under limits it never rehearsed)
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 5}, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 5, "max_amount_minor": 100000}, 200, "")
	for _, lift := range []map[string]any{
		{"mode": "act", "max_amount_minor": 100000},                   // the count limit removed
		{"mode": "act", "daily_count": 6, "max_amount_minor": 100000}, // raised
		{"mode": "act", "daily_count": 5, "max_amount_minor": 100001}, // the amount limit raised
	} {
		w.put(w.owner, confirm, lift, 409, "dry_run_required")
	}
	if v := w.policies(w.owner); v.Data[1].Mode != pilot.ModeAct || *v.Data[1].DailyCount != 5 || *v.Data[1].MaxAmountMinor != 100000 {
		t.Fatalf("a refused lift changed the policy: %+v", v.Data[1])
	}
	admin, _ := w.member("admin@pilot.test", []string{"admin"})
	w.put(admin, confirm, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "busy season"}, 403, "owner_override_only")
	before := w.auditCount(pilot.AuditActOverride)
	p := w.put(w.owner, confirm, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "busy season"}, 200, "")
	if p.Mode != pilot.ModeAct || p.DailyCount != nil || p.ActOverrideAt == nil || w.auditCount(pilot.AuditActOverride) != before+1 {
		t.Fatalf("the owner's override for the lifted limits %+v", p)
	}
	// dropping to approve with the lifted limits is always allowed
	w.put(w.owner, confirm, map[string]any{"mode": "act", "daily_count": 2}, 200, "")
	w.put(w.owner, confirm, map[string]any{"mode": "approve"}, 200, "")
}

// An owner may let an action act without its seven dry-run days, with a reason, in the audit log; an admin may not.
// Money out above the two-step threshold is still never "act".
func TestActOverrideIsTheOwnersAndMoneyOutStaysTwoStep(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const refund = "shield.advance.record_refund"
	admin, _ := w.member("admin@pilot.test", []string{"admin"})
	if w.policies(admin).CanOverrideDryRun {
		t.Fatal("an admin cannot override the dry run")
	}
	w.put(admin, refund, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "we trust it"}, 403, "owner_override_only")
	w.put(w.owner, refund, map[string]any{"mode": "act", "override_dry_run": true}, 400, "validation_failed")
	p := w.put(w.owner, refund, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "testers' own shop"}, 200, "")
	if p.ActOverrideAt == nil || p.ActOverrideBy == nil || *p.ActOverrideBy != w.ownerID {
		t.Fatalf("override %+v", p)
	}
	if n := w.auditCount(pilot.AuditActOverride); n != 1 {
		t.Fatalf("%d act_override rows", n)
	}
	var reason string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT after->>'reason' FROM platform.audit_log WHERE tenant_id=$1 AND action=$2`, w.tid, pilot.AuditActOverride).Scan(&reason)
	}); err != nil || reason != "testers' own shop" {
		t.Fatalf("the override's reason %q %v", reason, err)
	}
	above, at := money.New(500001, "BDT"), money.New(500000, "BDT")
	if d, _, err := w.pilot.Decide(w.ctx, w.tid, refund, nil, &above, pilot.Usage{}, pilot.Usage{}); err != nil || d.Outcome != pilot.OutcomeApprove || !d.TwoStep || d.Execute {
		t.Fatalf("money out above the threshold under act: %+v %v", d, err)
	}
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, refund, nil, &at, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeAct || !d.Execute {
		t.Fatalf("money out at the threshold: %+v", d)
	}
	// back on a plan below the ERP tier, an acting policy asks instead
	w.plan("free")
	if d, _, _ := w.pilot.Decide(w.ctx, w.tid, refund, nil, &at, pilot.Usage{}, pilot.Usage{}); d.Outcome != pilot.OutcomeApprove || d.Reasons[0] != pilot.ReasonPlanWithoutAct {
		t.Fatalf("below the ERP tier: %+v", d)
	}
	// it stays editable in "act" (a limit changes; it keeps asking); switching to "act" again needs the plan
	if p := w.put(w.owner, refund, map[string]any{"mode": "act", "daily_count": 3}, 200, ""); p.Mode != pilot.ModeAct || p.DailyCount == nil ||
		*p.DailyCount != 3 || p.ActOverrideAt == nil {
		t.Fatalf("an acting policy edited after the downgrade %+v", p)
	}
	if v := w.policies(w.owner); v.ActAvailable {
		t.Fatal("the free plan has no act")
	}
	w.put(w.owner, refund, map[string]any{"mode": "approve"}, 200, "")
	w.put(w.owner, refund, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "again"}, 403, "plan_without_act")
}

// Forced RLS: another workspace's transaction neither sees nor writes this workspace's policies.
func TestPoliciesRowLevelSecurity(t *testing.T) {
	w := newWorld(t)
	w.put(w.owner, "sales.order.confirm", map[string]any{"mode": "dry_run"}, 200, "")
	other := testkit.NewTenant(t, w.env.DB)
	count := func(tenant uuid.UUID) int {
		n := -1
		if err := w.env.DB.InTenantReadTx(w.ctx, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM pilot.policies`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(other); n != 0 {
		t.Fatalf("another workspace sees %d policies", n)
	}
	if err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		tag, err := tx.Exec(w.ctx, `UPDATE pilot.policies SET mode='act' WHERE tenant_id=$1`, w.tid)
		if err == nil && tag.RowsAffected() != 0 {
			t.Errorf("another workspace updated %d policies", tag.RowsAffected())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO pilot.policies (id, tenant_id, action, mode, currency, created_at, updated_at)
			VALUES ($1, $2, 'shield.order.hold', 'act', 'BDT', now(), now())`, ids.New(), w.tid)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Fatalf("another workspace inserted a policy into this one: %v", err)
	}
	if n := count(w.tid); n != 1 {
		t.Fatalf("own policies %d", n)
	}
	if v := w.policies(w.owner); v.Data[1].Mode != pilot.ModeDryRun {
		t.Fatalf("the policy changed: %+v", v.Data[1])
	}
	var forced bool
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT bool_and(relforcerowsecurity AND relrowsecurity) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'pilot' AND c.relkind = 'r'`).Scan(&forced)
	}); err != nil || !forced {
		t.Fatalf("every pilot table forces RLS: %v %v", forced, err)
	}
}

// The writes' validation, and only people write policies.
func TestPolicyValidation(t *testing.T) {
	w := newWorld(t)
	for name, body := range map[string]map[string]any{
		"mode":         {"mode": "autopilot"},
		"amount":       {"mode": "approve", "max_amount_minor": 0},
		"day count":    {"mode": "approve", "daily_count": -1},
		"day amount":   {"mode": "approve", "daily_amount_minor": -5},
		"quiet format": {"mode": "approve", "quiet_hours": map[string]string{"start": "9pm", "end": "08:00"}},
		"quiet empty":  {"mode": "approve", "quiet_hours": map[string]string{"start": "22:00", "end": "22:00"}},
	} {
		rec := w.env.Do(t, "PUT", "/v1/pilot/policies/sales.order.confirm", w.owner, body)
		if rec.Code != 400 || testkit.ProblemCode(rec) != "validation_failed" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	w.put(w.owner, "sales.order.refund_everything", map[string]any{"mode": "approve"}, 400, "unknown_action")
	viewer, _ := w.member("viewer@pilot.test", []string{"viewer"})
	if v := w.policies(viewer); len(v.Data) == 0 || v.Data[0].CallerAllowed {
		t.Fatalf("a viewer reads, never changes: %+v", v)
	}
	w.put(viewer, "sales.order.confirm", map[string]any{"mode": "off"}, 403, "permission_denied")
	// an API key holding pilot.policy.manage is not a person
	key := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](t, w.env.Do(t, "POST", "/v1/identity/api-keys", w.owner, map[string]any{"name": "ops script", "roles": []string{"admin"}}))
	if key.Secret == "" {
		t.Fatal("no key")
	}
	w.put(key.Secret, "sales.order.confirm", map[string]any{"mode": "dry_run"}, 403, "user_required")
}
