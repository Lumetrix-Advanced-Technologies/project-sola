package pilot_test

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

// history writes n past proposals of action, as the runtime would have recorded them, daysAgo workspace days before
// the clock's day (0: today, before now), each of amount minor (0: none).
func (w *world) history(action, status, outcome string, dryRun bool, daysAgo, n int, minor int64) {
	w.t.Helper()
	at := clock.StartOfDayIn(w.env.Clock.Now(), clock.Dhaka).AddDate(0, 0, -daysAgo).Add(time.Hour)
	if daysAgo == 0 {
		at = w.env.Clock.Now().Add(-time.Minute)
	}
	mode := pilot.ModeAct
	if dryRun {
		mode = pilot.ModeDryRun
	}
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		for i := 0; i < n; i++ {
			var amount *int64
			var cur *string
			if minor > 0 {
				amount, cur = &minor, new(string)
				*cur = "BDT"
			}
			if _, err := tx.Exec(w.ctx, `INSERT INTO pilot.proposals (id, tenant_id, action, rule, dedupe_key, source_event_id, source_event_type,
					input, amount_minor, currency, status, mode, outcome, dry_run, two_step, reasons, policy_version, created_at, updated_at)
				VALUES ($1,$2,$3,'history',$4,$5,'test.history','{}',$6,$7,$8,$9,$10,$11,false,'{}',1,$12,$12)`,
				ids.New(), w.tid, action, ids.New().String(), ids.New(), amount, cur, status, mode, outcome, dryRun, at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		w.t.Fatal(err)
	}
}

type policyRow struct {
	pilot.Policy
	EffectiveMode string `json:"effective_mode"`
}

// workspacePolicy is the workspace's policy of action as GET /v1/pilot/policies lists it.
func (w *world) workspacePolicy(action string) policyRow {
	w.t.Helper()
	v := testkit.JSON[struct {
		Data []policyRow `json:"data"`
	}](w.t, w.env.Do(w.t, "GET", "/v1/pilot/policies", w.owner, nil))
	for _, p := range v.Data {
		if p.Action == action && p.BranchID == nil {
			return p
		}
	}
	w.t.Fatalf("no workspace policy %s", action)
	return policyRow{}
}

type sentMessage struct{ to, channel, subject, body string }

// sent are the messages notify queued with a template, oldest first; body is the stored copy and the stop link notify
// keeps apart from it until the message is sent (BUG-1416).
func (w *world) sent(template string) []sentMessage {
	w.t.Helper()
	var out []sentMessage
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(w.ctx, `SELECT recipient, channel, subject, body_text || coalesce(' ' || (links->>'stop_url'), '') FROM notify.messages
			WHERE tenant_id=$1 AND template=$2 ORDER BY created_at, id`, w.tid, template)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m sentMessage
			if err := rows.Scan(&m.to, &m.channel, &m.subject, &m.body); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// twoStepSessionOf turns two-step login on for a signed-in member and returns their two-step session.
func (w *world) twoStepSessionOf(token, password string) string {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/v1/identity/mfa/totp/setup", token, map[string]string{"password": password})
	testkit.Status(w.t, rec, 200)
	secret := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](w.t, rec).Secret
	code, err := auth.TOTPCode(secret, w.env.Clock.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	rec = w.env.Do(w.t, "POST", "/v1/identity/mfa/totp/enable", token, map[string]string{"code": code})
	testkit.Status(w.t, rec, 200)
	return testkit.JSON[struct {
		Session struct {
			AccessToken string `json:"access_token"`
		} `json:"session"`
	}](w.t, rec).Session.AccessToken
}

// The one-tap stop: every policy (the workspace's and a branch's) off and the flag off in one call by an admin, each
// policy's change audited, the agent principal narrowed to nothing; a queued proposal is skipped when its job runs and
// a new event proposes nothing. Nobody without pilot.stop stops it. Only an owner releases it: the flag comes back as
// the workspace had it and every policy stays off.
func TestStopSwitchesEverythingOff(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm, send = "sales.order.confirm", "stock.purchase_order.send"
	adminToken, _ := w.member("admin@pilot.test", []string{"admin"})
	accountant, _ := w.member("books@pilot.test", []string{"accountant"})
	br := w.branch("CTG", "Chattogram")
	w.actNow(confirm, nil)
	w.put(w.owner, confirm, map[string]any{"mode": "approve", "branch_id": br}, 200, "")
	w.put(w.owner, send, map[string]any{"mode": "dry_run"}, 200, "")
	pid := w.product("STOP-1")
	queued := w.draftOrder(pid)
	w.env.Drain(t)
	p := w.theProposal(pilot.RuleConfirmNewDraft, queued)
	if p.Status != pilot.StatusQueued || len(w.agentView().Actions) == 0 {
		t.Fatalf("before the stop %+v", p)
	}

	if rec := w.env.Do(t, "POST", "/v1/pilot/stop", accountant, nil); rec.Code != 403 {
		t.Fatalf("an accountant stopped it: %d %s", rec.Code, rec.Body)
	}
	before := w.auditCount(pilot.AuditPolicyChanged)
	rec := w.env.Do(t, "POST", "/v1/pilot/stop", adminToken, map[string]any{"reason": "it confirmed the wrong orders"})
	testkit.Status(t, rec, 200)
	v := testkit.JSON[pilot.StopView](t, rec)
	if v.Enabled || v.Stop == nil || v.Stop.PoliciesOff != 3 || v.Stop.Via != pilot.StopViaConsole || v.Stop.FlagBefore != "on" {
		t.Fatalf("stop %+v %+v", v, v.Stop)
	}
	if got := w.auditCount(pilot.AuditPolicyChanged) - before; got != 3 || w.auditCount(pilot.AuditStopped) != 1 {
		t.Fatalf("%d policy changes audited, %d stops", got, w.auditCount(pilot.AuditStopped))
	}
	for _, pol := range w.policies(w.owner).Data {
		if pol.Mode != pilot.ModeOff {
			t.Fatalf("still on after the stop: %+v", pol)
		}
	}
	if a := w.agentView(); a.Enabled || len(a.Actions) != 0 || (a.Principal != nil && len(a.Principal.Permissions) != 0) {
		t.Fatalf("agent after the stop %+v", a)
	}
	w.runJobs()
	if got := w.proposal(p.ID); got.Status != pilot.StatusSkipped || w.order(queued).Status != "draft" {
		t.Fatalf("queued proposal after the stop %+v, order %s", got, w.order(queued).Status)
	}
	o := w.draftOrder(pid)
	w.env.Drain(t)
	if ps := w.proposalsAbout(pilot.RuleConfirmNewDraft, o); len(ps) != 0 {
		t.Fatalf("a stopped autopilot proposed %+v", ps)
	}
	pv := testkit.JSON[pilot.PoliciesView](t, w.env.Do(t, "GET", "/v1/pilot/policies", w.owner, nil))
	if pv.Stopped == nil || !pv.CanStop || !pv.CanRelease || pv.Enabled {
		t.Fatalf("policies after the stop %+v", pv)
	}

	// the release is an owner's; the flag comes back, the policies stay off
	if rec := w.env.Do(t, "POST", "/v1/pilot/release", adminToken, nil); rec.Code != 403 || testkit.ProblemCode(rec) != "owner_only" {
		t.Fatalf("an admin released it: %d %s", rec.Code, rec.Body)
	}
	rec = w.env.Do(t, "POST", "/v1/pilot/release", w.owner, nil)
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[pilot.StopView](t, rec); !v.Enabled || v.Stop == nil || v.Stop.ReleasedAt == nil {
		t.Fatalf("release %+v", v)
	}
	if pol := w.workspacePolicy(confirm); pol.Mode != pilot.ModeOff {
		t.Fatalf("a release switched a policy on: %+v", pol)
	}
	if rec := w.env.Do(t, "POST", "/v1/pilot/release", w.owner, nil); rec.Code != 409 || testkit.ProblemCode(rec) != "not_stopped" {
		t.Fatalf("second release %d %s", rec.Code, rec.Body)
	}
	if w.auditCount(pilot.AuditReleased) != 1 {
		t.Fatal("the release is not audited")
	}

	// a workspace the platform had not switched on stays off after a stop and its release
	if err := w.env.Deps.Flags.Clear(w.ctx, &w.tid, pilot.FlagEnabled); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, w.env.Do(t, "POST", "/v1/pilot/stop", w.owner, nil), 200)
	rec = w.env.Do(t, "POST", "/v1/pilot/release", w.owner, nil)
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[pilot.StopView](t, rec); v.Enabled || v.Stop.FlagBefore != "unset" {
		t.Fatalf("release of a workspace with the platform's flag %+v", v)
	}
}

// A stop clears every policy's dry-run record: after the release, "act" needs seven new dry-run days or an owner's
// override, for a policy that had done its seven days and acted, and for one that had done them and asked since
// (switching a policy off clears its record by itself, BUG-1410).
func TestStopClearsTheDryRun(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm, publish = "sales.order.confirm", "connect.listing_draft.publish"
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run"}, 200, "")
	w.put(w.owner, publish, map[string]any{"mode": "dry_run"}, 200, "")
	w.env.Clock.Advance(7 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, confirm, map[string]any{"mode": "act"}, 200, "") // seven days done: act without an override
	if p := w.put(w.owner, publish, map[string]any{"mode": "approve"}, 200, ""); p.DryRunStartedAt == nil || !p.DryRunDone(w.env.Clock.Now()) {
		t.Fatalf("the dry run's record before the stop %+v", p)
	}

	rec := w.env.Do(t, "POST", "/v1/pilot/stop", w.owner, nil)
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[pilot.StopView](t, rec); v.Stop == nil || v.Stop.PoliciesOff != 2 {
		t.Fatalf("stop %+v", v)
	}
	for _, code := range []string{confirm, publish} {
		if pol := w.workspacePolicy(code); pol.Mode != pilot.ModeOff || pol.DryRunStartedAt != nil || pol.DryRunEndedAt != nil {
			t.Fatalf("%s after the stop %+v", code, pol)
		}
	}
	testkit.Status(t, w.env.Do(t, "POST", "/v1/pilot/release", w.owner, nil), 200)
	for _, code := range []string{confirm, publish} {
		w.put(w.owner, code, map[string]any{"mode": "act"}, 409, "dry_run_required")
	}
	// the owner's override still works, audited; or seven new dry-run days
	if p := w.put(w.owner, confirm, map[string]any{"mode": "act", "override_dry_run": true, "override_reason": "checked"}, 200, ""); p.ActOverrideAt == nil {
		t.Fatalf("override after the release %+v", p)
	}
	w.put(w.owner, publish, map[string]any{"mode": "dry_run"}, 200, "")
	w.env.Clock.Advance(7 * 24 * time.Hour)
	w.signIn()
	w.put(w.owner, publish, map[string]any{"mode": "act"}, 200, "")
}

var stopLinkRe = regexp.MustCompile(`/public/v1/pilot/stop/[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// The daily digest fans out per workspace at its local digest hour (once a day), tells each owner and admin by email
// what the autopilot did — done, waiting, the dry run's would-haves, the largest items — with their own stop link; a
// workspace with nothing to tell gets nothing. The stop link's GET changes nothing, its POST stops the autopilot in that
// person's name; a tampered link, an approval link and an expired one do nothing.
func TestDigestFansOutAndItsLinkStops(t *testing.T) {
	w := newWorld(t)
	const confirm = "sales.order.confirm"
	_, adminID := w.member("admin@pilot.test", []string{"admin"})
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run"}, 200, "")
	pid := w.product("DIGEST-1")
	w.draftOrder(pid)
	w.draftOrder(pid)
	w.env.Drain(t)
	// a second workspace with activity, and its local digest hour
	other := testkit.NewTenant(t, w.env.DB)
	if err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO pilot.proposals (id, tenant_id, action, rule, dedupe_key, source_event_id, source_event_type, input,
				status, mode, outcome, dry_run, two_step, reasons, policy_version, created_at, updated_at)
			VALUES ($1,$2,'sales.order.confirm','history','k',$3,'test','{}','executed','act','act',false,false,'{}',1,$4,$4)`,
			ids.New(), other, ids.New(), w.env.Clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 13:00 in Dhaka: past the digest's hours (09:00, or a late run until noon)
	w.env.Clock.Set(clock.StartOfDayIn(w.env.Clock.Now(), clock.Dhaka).Add(13 * time.Hour))
	w.signIn()
	if n, err := w.pilot.FanOutDigests(w.ctx); err != nil || n != 0 {
		t.Fatalf("fan-out at 13:00: %d %v", n, err)
	}
	// the next morning at 09:15 in Dhaka: one digest per active workspace
	w.env.Clock.Set(clock.StartOfDayIn(w.env.Clock.Now(), clock.Dhaka).AddDate(0, 0, 1).Add(9*time.Hour + 15*time.Minute))
	w.signIn()
	if n, err := w.pilot.FanOutDigests(w.ctx); err != nil || n != 2 {
		t.Fatalf("fan-out at 09:15: %d %v", n, err)
	}
	if n := w.env.RunJobs(t, pilot.JobDigestWorkspace); n != 2 {
		t.Fatalf("%d digests ran, want 2", n)
	}
	var owner, admin *sentMessage
	for _, m := range w.sent(pilot.DigestTemplate) {
		if m.channel != "email" {
			continue
		}
		switch m.to {
		case "owner@pilot.test":
			owner = &m
		case "admin@pilot.test":
			admin = &m
		}
	}
	// below the ERP tier the dry run rehearses an approval: it would have asked about both (a Bangladeshi workspace: in Bangla)
	if owner == nil || admin == nil || !strings.Contains(owner.body, "ড্রাই রান, কিছুই চালানো হয়নি: 2 (নিজে করত 0টি, জিজ্ঞেস করত 2টি)") {
		t.Fatalf("digests %+v %+v", owner, admin)
	}
	ownLink, adminLink := stopLinkRe.FindString(owner.body), stopLinkRe.FindString(admin.body)
	if ownLink == "" || adminLink == "" || ownLink == adminLink {
		t.Fatalf("stop links %q %q", ownLink, adminLink)
	}
	// the same day again: nobody gets a second digest
	if _, err := w.pilot.FanOutDigests(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.env.RunJobs(t, pilot.JobDigestWorkspace)
	if countTo(w.sent(pilot.DigestTemplate), "owner@pilot.test", "email") != 1 {
		t.Fatalf("a second digest the same day: %+v", w.sent(pilot.DigestTemplate))
	}

	// the stop link: a GET shows, a POST stops in the admin's name
	if rec := w.link("GET", adminLink, "", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Stop the autopilot now") {
		t.Fatalf("stop page %d %s", rec.Code, rec.Body)
	}
	if !w.env.Deps.Flags.Enabled(w.ctx, w.tid, pilot.FlagEnabled) {
		t.Fatal("a GET stopped the autopilot")
	}
	exp := w.env.Clock.Now().Add(time.Hour)
	for _, bad := range []string{tamper.Symbol(adminLink), pilot.StopPath + url.PathEscape(w.pilot.DecideToken(w.tid, adminID, exp)),
		pilot.StopPath + url.PathEscape(w.pilot.StopToken(w.tid, adminID, w.env.Clock.Now().Add(-time.Minute)))} {
		if rec := w.link("POST", bad, "", "application/json"); rec.Code != 404 {
			t.Fatalf("POST %s = %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec := w.link("POST", adminLink, "", "application/json")
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[pilot.StopLinkView](t, rec); !v.Done || v.Enabled || !v.Stopped {
		t.Fatalf("stopped by link %+v", v)
	}
	if pol := w.workspacePolicy(confirm); pol.Mode != pilot.ModeOff {
		t.Fatalf("policy after the link's stop %+v", pol)
	}
	var stoppedBy uuid.UUID
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT stopped_by FROM pilot.stops WHERE tenant_id=$1 AND via='link'`, w.tid).Scan(&stoppedBy)
	}); err != nil || stoppedBy != adminID {
		t.Fatalf("stopped by %s (%v), want the admin %s", stoppedBy, err, adminID)
	}
	if rec := w.link("POST", adminLink, "", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Stopped") {
		t.Fatalf("a second tap %d %s", rec.Code, rec.Body)
	}
}

// The hourly fan-out drifts (each run is scheduled an hour after the last one finished), so it may skip 09:00 (BUG-1427):
// a run until noon still sends the day's digest, once, and later runs that day send nothing more.
func TestDigestCatchesUpAMissedHour(t *testing.T) {
	w := newWorld(t)
	day := clock.StartOfDayIn(w.env.Clock.Now(), clock.Dhaka)
	w.env.Clock.Set(day.Add(14 * time.Hour))
	w.signIn()
	w.put(w.owner, "sales.order.confirm", map[string]any{"mode": "dry_run"}, 200, "")
	w.draftOrder(w.product("DIGEST-LATE"))
	w.env.Drain(t)
	at := func(d time.Duration) int {
		t.Helper()
		w.env.Clock.Set(day.AddDate(0, 0, 1).Add(d))
		n, err := w.pilot.FanOutDigests(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		w.env.RunJobs(t, pilot.JobDigestWorkspace)
		return n
	}
	if n := at(8*time.Hour + 59*time.Minute + 55*time.Second); n != 0 {
		t.Fatalf("fan-out at 08:59:55: %d", n)
	}
	// the next run lands just after 10:00: hour 9 never ran, the digest still goes
	if n := at(10*time.Hour + 5*time.Second); n != 1 || countTo(w.sent(pilot.DigestTemplate), "owner@pilot.test", "email") != 1 {
		t.Fatalf("fan-out at 10:00:05: %d, digests %+v", n, w.sent(pilot.DigestTemplate))
	}
	at(11*time.Hour + 10*time.Second)
	if n := countTo(w.sent(pilot.DigestTemplate), "owner@pilot.test", "email"); n != 1 {
		t.Fatalf("%d digests after a second late run, want 1", n)
	}
	if n := at(12*time.Hour + 10*time.Second); n != 0 {
		t.Fatalf("fan-out at 12:00: %d", n)
	}
}

func countTo(ms []sentMessage, to, channel string) int {
	n := 0
	for _, m := range ms {
		if m.to == to && m.channel == channel {
			n++
		}
	}
	return n
}

// The anomaly stop, each trigger in its own workspace: a day of decisions above max(3 × the seven-day baseline, the
// limit, 10), one amount above twice the largest approved, a day's amount above three times its baseline. The proposal
// that tips it is refused with the trigger, the action is paused (off, the owner's mode kept), and its job opens an ops
// incident (once: a retried job finds it again), tells the owners and narrows the agent principal; nothing more is
// proposed until an owner resumes it. A dry run with the same numbers never pauses, but its would_have is refused with
// the trigger.
func TestAnomalyStopPausesOpensAnIncidentAndResumes(t *testing.T) {
	const confirm = "sales.order.confirm"
	order := func(w *world, pid uuid.UUID, qty string) uuid.UUID {
		rec := w.env.Do(w.t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual",
			"customer":         map[string]any{"name": "Rahima Khatun", "phone": "01712345678"},
			"shipping_address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
			"lines":            []map[string]any{{"product_id": pid, "qty": qty}}, "payment_method": "cod", "submit": false})
		testkit.Status(w.t, rec, 201)
		o := testkit.JSON[idOnly](w.t, rec).ID
		w.env.Drain(w.t)
		return o
	}
	for _, c := range []struct {
		name, reason string
		setup        func(w *world)
		qty          string
	}{
		{"day count", pilot.ReasonAnomalyDayCount, func(w *world) {
			w.history(confirm, pilot.StatusExecuted, pilot.OutcomeAct, false, 3, 7, 120000) // a baseline of one a day
			w.history(confirm, pilot.StatusExecuted, pilot.OutcomeAct, false, 0, 10, 120000)
		}, "1"},
		{"single amount", pilot.ReasonAnomalySingleAmount, func(w *world) {
			w.history(confirm, pilot.StatusExecuted, pilot.OutcomeAct, false, 2, 1, 300000) // the largest approved: Tk 3,000
		}, "6"},
		{"day amount", pilot.ReasonAnomalyDayAmount, func(w *world) {
			w.history(confirm, pilot.StatusExecuted, pilot.OutcomeAct, false, 4, 7, 100000) // Tk 1,000 a day
			w.history(confirm, pilot.StatusExecuted, pilot.OutcomeAct, false, 0, 2, 225000)
		}, "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.plan("alpha")
			pid := w.product("ANOM-" + strings.ReplaceAll(c.name, " ", ""))
			c.setup(w)
			// in dry run the same day never pauses, but its would_have says a live run would have refused it
			w.put(w.owner, confirm, map[string]any{"mode": "dry_run"}, 200, "")
			dry := w.theProposal(pilot.RuleConfirmNewDraft, order(w, pid, c.qty))
			if dry.Status != pilot.StatusDryRun || dry.WouldHave != pilot.OutcomeRefused || !slices.Contains(dry.Reasons, c.reason) ||
				w.workspacePolicy(confirm).PausedAt != nil || w.auditCount(pilot.AuditPolicyPaused) != 0 {
				t.Fatalf("dry run %+v", dry)
			}
			w.actNow(confirm, nil)
			o := order(w, pid, c.qty)
			p := w.theProposal(pilot.RuleConfirmNewDraft, o)
			if p.Status != pilot.StatusRefused || p.Outcome != pilot.OutcomeRefused || !slices.Contains(p.Reasons, c.reason) {
				t.Fatalf("the proposal that tipped it %+v", p)
			}
			pol := w.workspacePolicy(confirm)
			if pol.PausedAt == nil || pol.PausedReason == nil || *pol.PausedReason != c.reason || pol.Mode != pilot.ModeAct ||
				pol.EffectiveMode != pilot.ModeOff || pol.PausedDetail["baseline_days"] != float64(7) {
				t.Fatalf("paused policy %+v", pol)
			}
			if w.auditCount(pilot.AuditPolicyPaused) != 1 {
				t.Fatal("the pause is not audited")
			}
			// its job: the incident, the owners told, the principal narrowed
			if n := w.env.RunJobs(t, pilot.JobAnomaly); n != 1 {
				t.Fatalf("%d anomaly jobs ran", n)
			}
			pol = w.workspacePolicy(confirm)
			if pol.PausedIncident == nil || !strings.HasPrefix(*pol.PausedIncident, "INC-") {
				t.Fatalf("no incident on the pause %+v", pol)
			}
			var module, source string
			if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
				return tx.QueryRow(w.ctx, `SELECT i.module_id, m.source FROM platform.incidents i JOIN ops.incident_meta m ON m.incident_id = i.id
					WHERE i.code=$1 AND i.tenant_id=$2`, *pol.PausedIncident, w.tid).Scan(&module, &source)
			}); err != nil || module != pilot.ModuleID || source != "module" {
				t.Fatalf("incident %s: module %q source %q %v", *pol.PausedIncident, module, source, err)
			}
			// a retry of the job after the incident was opened but before its code was kept opens no second one
			code := *pol.PausedIncident
			if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
				_, err := tx.Exec(w.ctx, `UPDATE pilot.policies SET paused_incident = NULL WHERE tenant_id = $1 AND id = $2`, w.tid, *pol.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := w.pilot.RunAnomaly(w.ctx, w.tid, *pol.ID, p.ID); err != nil {
				t.Fatal(err)
			}
			var incidents int
			if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
				return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.incidents WHERE tenant_id = $1 AND module_id = $2`, w.tid, pilot.ModuleID).Scan(&incidents)
			}); err != nil {
				t.Fatal(err)
			}
			if pol = w.workspacePolicy(confirm); incidents != 1 || pol.PausedIncident == nil || *pol.PausedIncident != code {
				t.Fatalf("after a retry: %d incidents, the pause's %v (was %s)", incidents, pol.PausedIncident, code)
			}
			if got := countTo(w.sent(pilot.AnomalyTemplate), "owner@pilot.test", "email"); got != 1 {
				t.Fatalf("%d anomaly emails to the owner", got)
			}
			if a := w.agentView(); slices.Contains(a.Actions, confirm) {
				t.Fatalf("the agent still runs the paused action: %+v", a)
			}
			// paused: nothing more is proposed
			if ps := w.proposalsAbout(pilot.RuleConfirmNewDraft, order(w, pid, "1")); len(ps) != 0 {
				t.Fatalf("a paused action proposed %+v", ps)
			}
			// resumed by the owner: it runs at its mode again, without its seven days anew
			rec := w.env.Do(t, "POST", "/v1/pilot/policies/"+confirm+"/resume", w.owner, nil)
			testkit.Status(t, rec, 200)
			if v := testkit.JSON[policyRow](t, rec); v.PausedAt != nil || v.EffectiveMode != pilot.ModeAct {
				t.Fatalf("resumed %+v", v)
			}
			if rec := w.env.Do(t, "POST", "/v1/pilot/policies/"+confirm+"/resume", w.owner, nil); rec.Code != 409 {
				t.Fatalf("resume twice %d", rec.Code)
			}
			if w.auditCount(pilot.AuditPolicyResumed) != 1 || !slices.Contains(w.agentView().Actions, confirm) {
				t.Fatal("the resume is not audited, or the agent was not given the action again")
			}
		})
	}
}

// Money out above the two-step threshold, in a workspace with two owners and admins: the policy's writer cannot approve
// it, even with two-step login (they may still reject it); the other approver does, with two-step login.
func TestTwoStepMoneyOutNeedsAnotherApprover(t *testing.T) {
	w := newWorld(t)
	const send = "stock.purchase_order.send"
	adminToken, adminID := w.member("admin@pilot.test", []string{"admin"})
	w.put(w.owner, send, map[string]any{"mode": "approve"}, 200, "")
	newPO := func() pilot.Proposal {
		po := idOnly{ID: w.reorderPOAs(w.owner, nil)}
		if err := w.pilot.HandleEvent(w.ctx, pilot.RuleSendReorderPO, w.sameEvent(ids.New(), "stock.purchase_order.created",
			map[string]any{"po_id": po.ID, "origin": "reorder"})); err != nil {
			t.Fatal(err)
		}
		return w.theProposal(pilot.RuleSendReorderPO, po.ID)
	}
	p := newPO()
	a := w.approvalOf(p.ID)
	if !a.TwoStep || a.PolicyBy == nil || *a.PolicyBy != w.ownerID {
		t.Fatalf("approval %+v", a)
	}
	ownerMFA := w.twoStepSession()
	got := testkit.JSON[pilot.ApprovalView](t, w.env.Do(t, "GET", "/v1/pilot/approvals/"+a.ID.String(), ownerMFA, nil))
	if got.CallerCanDecide || got.Blocked != "different_approver" {
		t.Fatalf("the policy's writer may decide it: %+v", got)
	}
	w.decide(ownerMFA, a.ID, "approve", nil, 403, "different_approver_required")
	// the admin, signed in with two-step login, approves it; without it they cannot
	w.decide(adminToken, a.ID, "approve", nil, 403, "mfa_required")
	adminMFA := w.twoStepSessionOf(adminToken, "a-strong-password")
	if v := w.decide(adminMFA, a.ID, "approve", nil, 200, ""); v.Status != pilot.ApprovalApproved || v.DecidedBy == nil || *v.DecidedBy != adminID {
		t.Fatalf("the admin's approval %+v", v)
	}
	// the writer may still reject one
	p2 := newPO()
	if v := w.decide(ownerMFA, w.approvalOf(p2.ID).ID, "reject", nil, 200, ""); v.Status != pilot.ApprovalRejected {
		t.Fatalf("the writer's rejection %+v", v)
	}
}

// The execution rate: a workspace's action over its rate, or every workspace over the global ceiling, waits — its job
// is scheduled again and the proposal stays queued — and runs once a token is back.
func TestExecutionRateDefersAndRuns(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	w.actNow(confirm, nil)
	pid := w.product("RATE-1")
	for _, scope := range []string{"action", "global"} {
		one := cache.Rate{Limit: 1, Per: time.Minute, Burst: 1}
		wide := cache.Rate{Limit: 1000, Per: time.Minute, Burst: 1000}
		restore := pilot.SetRates(one, wide)
		if scope == "global" {
			restore()
			restore = pilot.SetRates(wide, one)
		}
		w.env.Clock.Advance(2 * time.Minute) // every bucket full again
		w.signIn()
		a, b := w.draftOrder(pid), w.draftOrder(pid)
		w.env.Drain(t)
		w.runJobs()
		pa, pb := w.theProposal(pilot.RuleConfirmNewDraft, a), w.theProposal(pilot.RuleConfirmNewDraft, b)
		if done := []bool{pa.Status == pilot.StatusExecuted, pb.Status == pilot.StatusExecuted}; done[0] == done[1] {
			t.Fatalf("%s rate: %s and %s, want one executed and one waiting", scope, pa.Status, pb.Status)
		}
		waiting := pb
		if pb.Status == pilot.StatusExecuted {
			waiting = pa
		}
		if waiting.Status != pilot.StatusQueued || waiting.Attempts != 0 {
			t.Fatalf("%s rate: the waiting proposal %+v", scope, waiting)
		}
		w.env.Clock.Advance(2 * time.Minute)
		w.signIn()
		w.runJobs()
		if got := w.proposal(waiting.ID); got.Status != pilot.StatusExecuted {
			t.Fatalf("%s rate: after a token came back %+v", scope, got)
		}
		restore()
	}
}

// The dry run's shadow log: every dry-run proposal says what it would have done (would_have), and GET /v1/pilot/shadow
// sums them per action and outcome with their amounts — here one it would have run and one a limit would have refused.
func TestShadowLogWithAmounts(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	w.put(w.owner, confirm, map[string]any{"mode": "dry_run", "max_amount_minor": 200000}, 200, "")
	pid := w.product("SHADOW-1")
	small := w.draftOrder(pid)
	big := testkit.JSON[idOnly](t, w.env.Do(t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual",
		"customer":         map[string]any{"name": "Karim", "phone": "01812345678"},
		"shipping_address": map[string]any{"line1": "Road 1", "area": "Gulshan", "district": "Dhaka"},
		"lines":            []map[string]any{{"product_id": pid, "qty": "3"}}, "payment_method": "cod", "submit": false})).ID
	w.env.Drain(t)
	ps, pb := w.theProposal(pilot.RuleConfirmNewDraft, small), w.theProposal(pilot.RuleConfirmNewDraft, big)
	if ps.WouldHave != pilot.OutcomeAct || pb.WouldHave != pilot.OutcomeRefused || !slices.Contains(pb.Reasons, pilot.ReasonOverAmountLimit) {
		t.Fatalf("would have: %+v / %+v", ps, pb)
	}
	rec := w.env.Do(t, "GET", "/v1/pilot/shadow?days=7", w.owner, nil)
	testkit.Status(t, rec, 200)
	v := testkit.JSON[pilot.ShadowView](t, rec)
	if v.Days != 7 || v.Currency != "BDT" || len(v.Actions) != 1 || len(v.Items) != 2 {
		t.Fatalf("shadow %+v", v)
	}
	sa := v.Actions[0]
	if sa.Action != confirm || sa.Total != 2 || sa.Mode != pilot.ModeDryRun || sa.ActReady ||
		sa.WouldHave["act"].Count != 1 || sa.WouldHave["act"].AmountMinor != *ps.AmountMinor ||
		sa.WouldHave["refused"].Count != 1 || sa.WouldHave["refused"].LargestMinor != *pb.AmountMinor {
		t.Fatalf("shadow action %+v", sa)
	}
	if rec := w.env.Do(t, "GET", "/v1/pilot/shadow?days=99", w.owner, nil); rec.Code != 422 && rec.Code != 400 {
		t.Fatalf("days=99: %d", rec.Code)
	}
}
