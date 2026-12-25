package pilot_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func (w *world) gates() map[string]module.LiveGate {
	w.t.Helper()
	out := map[string]module.LiveGate{}
	for _, g := range alpha.ModuleGates(w.ctx, w.env.Deps.Platform.Registry) {
		if g.Module == pilot.ModuleID {
			out[g.Key] = g
		}
	}
	if len(out) != 3 {
		w.t.Fatalf("pilot's live gates %v", out)
	}
	return out
}

func (w *world) gate(key string, ok bool, detail string) module.LiveGate {
	w.t.Helper()
	g := w.gates()[key]
	if g.OK != ok || !g.Blocking || !strings.Contains(g.Detail, detail) {
		w.t.Fatalf("%s = %+v, want ok %v with %q", key, g, ok, detail)
	}
	return g
}

// setSMS stands in for an owner verifying a number and switching SMS alerts on in notify's settings (the code itself
// goes to the phone: notify's own test covers that flow).
func (w *world) setSMS(verified, alerts bool) {
	w.t.Helper()
	if err := w.env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO notify.preferences (id, tenant_id, user_id, sms_phone, sms_phone_verified_at, sms_alerts, created_at, updated_at)
			VALUES ($1, $2, $3, '+8801711000123', CASE WHEN $4 THEN now() END, $5, now(), now())
			ON CONFLICT (tenant_id, user_id) DO UPDATE SET sms_phone_verified_at = EXCLUDED.sms_phone_verified_at, sms_alerts = EXCLUDED.sms_alerts`,
			ids.New(), w.tid, w.ownerID, verified, alerts)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

// suppress runs one of notify's suppression actions as an operator would from ops.
func (w *world) suppress(key string, input map[string]any) {
	w.t.Helper()
	raw, _ := json.Marshal(input)
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: key, Input: raw, Actor: audit.System("test"), Confirm: true}, nil); err != nil {
		w.t.Fatalf("%s: %v", key, err)
	}
}

// globalRow writes (on) or deletes (off) pilot.enabled's global row straight in platform.feature_flags.
func (w *world) globalRow(on bool) {
	w.t.Helper()
	if err := w.env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		if !on {
			_, err := tx.Exec(w.ctx, `DELETE FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NULL`, pilot.FlagEnabled)
			return err
		}
		_, err := tx.Exec(w.ctx, `INSERT INTO platform.feature_flags (key, tenant_id, enabled, updated_by) VALUES ($1, NULL, true, 'test')
			ON CONFLICT (key, tenant_id) DO UPDATE SET enabled = true`, pilot.FlagEnabled)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

// The autopilot's live gates (task C9, `owletly alpha status` and `alpha graduate`):
//
//   - pilot.policies_all_off_at_graduation passes while every policy is off (the workspace's own pilot.enabled does
//     not matter), fails once one is in dry run or the flag is on at the global layer, and passes again after the
//     one-tap stop, and fails when the global row cannot be read;
//   - pilot.redteam_actions_green is the red team's self-check, green;
//   - pilot.owner_phone_verified_for_money_out passes while no workspace lets the autopilot ask to send money out, fails
//     once sending a purchase order asks for approval and no owner can be reached by SMS (no verified phone, then SMS
//     alerts off, then a number that replied STOP), and passes once the owner's verified phone has SMS alerts on and
//     takes them; a paused or dry-run policy does not count.
func TestLiveGates(t *testing.T) {
	w := newWorld(t)
	w.plan("alpha")
	w.gate(pilot.GatePoliciesOff, true, "every policy is off")
	w.gate(pilot.GateRedTeam, true, "0 outside the catalogue, 0 above policy")
	w.gate(pilot.GateOwnerPhone, true, "no workspace lets the autopilot ask to send money out")

	// a dry run is not off
	w.put(w.owner, "sales.order.confirm", map[string]any{"mode": "dry_run"}, 200, "")
	w.gate(pilot.GatePoliciesOff, false, "1 policy(ies) in 1 workspace(s) are not off")
	w.gate(pilot.GateOwnerPhone, true, "no workspace")

	// money out that asks: an owner must be reachable by SMS
	w.put(w.owner, "stock.purchase_order.send", map[string]any{"mode": "approve"}, 200, "")
	w.gate(pilot.GatePoliciesOff, false, "2 policy(ies) in 1 workspace(s)")
	w.gate(pilot.GateOwnerPhone, false, "pilot-test (no owner with a verified phone)")
	w.setSMS(true, false)
	w.gate(pilot.GateOwnerPhone, false, "pilot-test (a verified phone with SMS alerts off)")
	w.setSMS(true, true)
	w.gate(pilot.GateOwnerPhone, true, "1 workspace(s) let the autopilot ask to send money out")
	// the verified number replied STOP: no alert SMS reaches it, whatever the settings say
	w.suppress("notify.suppression_add", map[string]any{"channel": "sms", "address": "+8801711000123", "reason": "unsubscribe"})
	w.gate(pilot.GateOwnerPhone, false, "pilot-test (a verified phone that takes no SMS alerts")
	w.suppress("notify.suppression_remove", map[string]any{"channel": "sms", "address": "+8801711000123"})
	w.gate(pilot.GateOwnerPhone, true, "1 workspace(s)")
	w.setSMS(false, false)
	w.gate(pilot.GateOwnerPhone, false, "no owner with a verified phone")

	// the one-tap stop switches every policy off: both gates pass again
	if rec := w.env.Do(t, "POST", "/v1/pilot/stop", w.owner, map[string]any{"reason": "before graduation"}); rec.Code != 200 {
		t.Fatalf("stop %d %s", rec.Code, rec.Body)
	}
	w.gate(pilot.GatePoliciesOff, true, "every policy is off")
	w.gate(pilot.GateOwnerPhone, true, "no workspace")

	// the flag on for every workspace is not how the beta ships
	if err := w.env.Deps.Flags.Set(w.ctx, nil, pilot.FlagEnabled, true, "test"); err != nil {
		t.Fatal(err)
	}
	w.gate(pilot.GatePoliciesOff, false, "pilot.enabled is on at the global layer")
	if err := w.env.Deps.Flags.Clear(w.ctx, nil, pilot.FlagEnabled); err != nil {
		t.Fatal(err)
	}
	// the gate reads the global row itself, in its own transaction, not the flag store's answer (which falls back to
	// the default, off, when its read fails): a row written behind the store's back is seen
	w.globalRow(true)
	w.gate(pilot.GatePoliciesOff, false, "pilot.enabled is on at the global layer")
	w.globalRow(false)
	w.gate(pilot.GatePoliciesOff, true, "every policy is off")
	w.flag(true) // the workspace's own override: reported, not failing (every policy is off)
	w.gate(pilot.GatePoliciesOff, true, "have it on for themselves")
	// the global row cannot be read: the gate fails, it does not fall back to the default (off) and pass
	restore := pilot.BreakGlobalFlagRead()
	t.Cleanup(restore)
	w.gate(pilot.GatePoliciesOff, false, "the policies or the flag could not be read")
	restore()
	w.gate(pilot.GatePoliciesOff, true, "every policy is off")
}
