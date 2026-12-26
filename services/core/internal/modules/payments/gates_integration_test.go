package payments_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func gateOf(t *testing.T, gates []module.LiveGate, key string) module.LiveGate {
	t.Helper()
	for _, g := range gates {
		if g.Key == key {
			if g.Module != payments.ModuleID {
				t.Fatalf("gate %s reported for module %q", key, g.Module)
			}
			return g
		}
	}
	t.Fatalf("no gate %s in %+v", key, gates)
	return module.LiveGate{}
}

// railAction runs a live-rail action (global scope: no tenant) and returns the result or the error.
func railAction(h *harness, key string, input map[string]any) (map[string]any, error) {
	raw, _ := json.Marshal(input)
	out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: key, Input: raw, Actor: audit.Actor{Type: "platform_admin", ID: "ops-1", Name: "Ops lead"}})
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

// The live rails (beta plan A5): an operator opens a rail by naming its recorded sandbox run; the rail gates follow the
// record and the payments.live_mode flag; a provider account connected on the simulator fails its gate until it is gone.
func TestLiveRailsAndGates(t *testing.T) {
	h := newHarness(t)
	gates := h.mod.LiveGates(h.ctx)
	// the manifest advertises the actions (global, dangerous) and every known rail has a gate
	var specs []string
	for _, a := range h.mod.Manifest().Actions {
		if a.Key == payments.ActionOpenLiveRail || a.Key == payments.ActionCloseLiveRail {
			if a.Scope != module.ScopeGlobal || !a.Dangerous {
				t.Fatalf("live-rail action %+v", a)
			}
			specs = append(specs, a.Key)
		}
	}
	if len(specs) != 2 {
		t.Fatalf("live-rail actions in the manifest: %v", specs)
	}
	for _, p := range []string{"bkash", "stripe", "sslcommerz"} {
		if g := gateOf(t, gates, "payments.live_rail."+p); !g.OK || !strings.Contains(g.Detail, "closed") {
			t.Fatalf("fresh database, rail %s: %+v", p, g)
		}
	}
	if g := gateOf(t, gates, "payments.no_simulated_accounts"); !g.OK {
		t.Fatalf("no accounts yet: %+v", g)
	}
	if g := gateOf(t, gates, "payments.stripe_keys"); g.OK || g.Blocking {
		t.Fatalf("no platform keys in the test settings, rail closed: %+v", g)
	}

	// the flag on without a recorded run: every rail blocks
	h.setFlag(t, nil, payments.FlagLiveMode, true)
	gates = h.mod.LiveGates(h.ctx)
	for _, p := range []string{"bkash", "stripe", "sslcommerz"} {
		if g := gateOf(t, gates, "payments.live_rail."+p); g.OK || !g.Blocking || !strings.Contains(g.Detail, "on globally") {
			t.Fatalf("flag on, no run, rail %s: %+v", p, g)
		}
	}

	// refused payloads: another provider's run, a future date, Nagad (D-1120), a missing reference
	for name, in := range map[string]map[string]any{
		"other provider": {"provider": "bkash", "sandbox_run": "2026-01-20 stripe — Connect Standard"},
		"future":         {"provider": "bkash", "sandbox_run": "2099-01-01 bkash — sale"},
		"nagad":          {"provider": "nagad", "sandbox_run": "2026-01-20 nagad — Flow A"},
		"no reference":   {"provider": "bkash"},
		"prose":          {"provider": "bkash", "sandbox_run": "we ran it last week"},
	} {
		if _, err := railAction(h, payments.ActionOpenLiveRail, in); err == nil || apperr.From(err).Status() >= 500 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if rails, err := h.mod.LiveRails(h.ctx); err != nil || len(rails) != 0 {
		t.Fatalf("a refused open left a record: %+v %v", rails, err)
	}

	// open bKash with its run: its gate passes, the others still block; the record is audited
	res, err := railAction(h, payments.ActionOpenLiveRail, map[string]any{"provider": "bkash",
		"sandbox_run": "## 2026-01-15 bkash — sale, two partial refunds, lost refund answer, IPN held then confirmed", "reason": "first BD rail"})
	must.NoErr(t, err)
	rail := res["rail"].(map[string]any)
	if rail["provider"] != "bkash" || rail["sandbox_run"] != "2026-01-15 bkash — sale, two partial refunds, lost refund answer, IPN held then confirmed" ||
		rail["opened_by"] != "platform_admin:ops-1 (Ops lead)" || rail["reason"] != "first BD rail" || res["live_mode_flag"] != true {
		t.Fatalf("open result %+v", res)
	}
	gates = h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.live_rail.bkash"); !g.OK || !strings.Contains(g.Detail, "open for live money") || !strings.Contains(g.Detail, "2026-01-15 bkash") {
		t.Fatalf("bkash open: %+v", g)
	}
	if g := gateOf(t, gates, "payments.live_rail.stripe"); g.OK {
		t.Fatalf("stripe still closed: %+v", g)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE action = 'payments.live_rail.opened' AND resource_id = 'bkash'`); n != 1 {
		t.Fatalf("audit rows %d", n)
	}
	// opening again with a later run replaces the record
	if _, err := railAction(h, payments.ActionOpenLiveRail, map[string]any{"provider": "bkash", "sandbox_run": "2026-01-22 bkash — v2 Auth & Capture"}); err != nil {
		t.Fatal(err)
	}
	rails, err := h.mod.LiveRails(h.ctx)
	if err != nil || len(rails) != 1 || rails[0].SandboxRun != "2026-01-22 bkash — v2 Auth & Capture" || rails[0].Reason != "" {
		t.Fatalf("replaced record %+v %v", rails, err)
	}

	// the flag off: an open rail reports its run, a closed one is simply closed (nothing blocks)
	h.setFlag(t, nil, payments.FlagLiveMode, false)
	gates = h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.live_rail.bkash"); !g.OK || !strings.Contains(g.Detail, "no live money yet") {
		t.Fatalf("bkash open, flag off: %+v", g)
	}
	if g := gateOf(t, gates, "payments.live_rail.stripe"); !g.OK {
		t.Fatalf("stripe closed, flag off: %+v", g)
	}
	// a workspace's own override of the flag counts as live money requested
	bd := h.tenant(t, "BD")
	h.setFlag(t, &bd, payments.FlagLiveMode, true)
	gates = h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.live_rail.sslcommerz"); g.OK || !strings.Contains(g.Detail, "on for 1 workspace(s)") {
		t.Fatalf("tenant flag on, sslcommerz closed: %+v", g)
	}
	if g := gateOf(t, gates, "payments.live_rail.bkash"); !g.OK || !strings.Contains(g.Detail, "on for 1 workspace(s)") {
		t.Fatalf("tenant flag on, bkash open: %+v", g)
	}

	// close bKash: a reason is required; the record goes and the gate blocks again for the workspace's flag
	if _, err := railAction(h, payments.ActionCloseLiveRail, map[string]any{"provider": "bkash"}); err == nil {
		t.Fatal("close without a reason")
	}
	res, err = railAction(h, payments.ActionCloseLiveRail, map[string]any{"provider": "bkash", "reason": "run invalidated by BUG-1234"})
	if err != nil || res["closed"] != true {
		t.Fatalf("close %+v %v", res, err)
	}
	if res, err = railAction(h, payments.ActionCloseLiveRail, map[string]any{"provider": "bkash", "reason": "again"}); err != nil || res["closed"] != false {
		t.Fatalf("close a closed rail %+v %v", res, err)
	}
	if g := gateOf(t, h.mod.LiveGates(h.ctx), "payments.live_rail.bkash"); g.OK {
		t.Fatalf("bkash closed with the workspace flag on: %+v", g)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE action = 'payments.live_rail.closed'`); n != 1 {
		t.Fatalf("close audit rows %d", n)
	}
	h.setFlag(t, &bd, payments.FlagLiveMode, false)

	// a provider account connected on the simulator fails its gate until it is purged with its workspace
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", h.owner(t, au), nil), 200)
	if g := gateOf(t, h.mod.LiveGates(h.ctx), "payments.no_simulated_accounts"); g.OK || !g.Blocking || !strings.Contains(g.Detail, "1 provider account(s)") {
		t.Fatalf("simulated account: %+v", g)
	}
}

// With the live hub (Stripe test keys against a fake): the platform gates read the keys in use; a live key without an
// open rail blocks; a recorded run, the flag and a live key together pass.
func TestLiveGatesPlatformStripe(t *testing.T) {
	h, _ := newLiveHarness(t)
	gates := h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.stripe_keys"); !g.OK || !strings.Contains(g.Detail, "test key") {
		t.Fatalf("test keys: %+v", g)
	}
	if g := gateOf(t, gates, "payments.stripe_mode"); !g.OK || g.Detail != "test key with test mode" {
		t.Fatalf("test mode: %+v", g)
	}
	if g := gateOf(t, gates, "payments.stripe_connect_secret"); !g.OK {
		t.Fatalf("connect secret: %+v", g)
	}
	if g := gateOf(t, gates, "payments.no_simulated_accounts"); !g.OK {
		t.Fatalf("live hub, no simulated accounts: %+v", g)
	}
	// a live key configured while the Stripe rail is closed: every Stripe request would be refused
	h.setPlatformStripe(t, "sk_live_platform_0123456789abcdef", whsec, "")
	if g := gateOf(t, h.mod.LiveGates(h.ctx), "payments.stripe_mode"); g.OK || !g.Blocking || !strings.Contains(g.Detail, "LIVE key") {
		t.Fatalf("live key, rail closed: %+v", g)
	}
	// the rail opened with its run and the flag on: live key with live mode
	_, err := railAction(h, payments.ActionOpenLiveRail, map[string]any{"provider": "stripe",
		"sandbox_run": "2026-01-20 stripe — Connect Standard controller, Billing, 3-DS renewal, disputes, payouts"})
	must.NoErr(t, err)
	if g := gateOf(t, h.mod.LiveGates(h.ctx), "payments.stripe_mode"); g.OK || !strings.Contains(g.Detail, "payments.live_mode is off") {
		t.Fatalf("live key, rail open, flag off: %+v", g)
	}
	h.setFlag(t, nil, payments.FlagLiveMode, true)
	gates = h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.stripe_mode"); !g.OK || g.Detail != "live key with live mode" {
		t.Fatalf("live key, rail open, flag on: %+v", g)
	}
	if g := gateOf(t, gates, "payments.stripe_keys"); !g.OK || !g.Blocking {
		t.Fatalf("keys block once the rail is open: %+v", g)
	}
	if g := gateOf(t, gates, "payments.live_rail.stripe"); !g.OK {
		t.Fatalf("stripe rail: %+v", g)
	}
	// back to a test key with live money requested on the open rail: blocks
	h.setPlatformStripe(t, "sk_test_platform_0123456789abcdef", whsec, "")
	if g := gateOf(t, h.mod.LiveGates(h.ctx), "payments.stripe_mode"); g.OK || !strings.Contains(g.Detail, "TEST key") {
		t.Fatalf("test key, live wanted: %+v", g)
	}
	// the Connect endpoint secret missing with a key present: blocks
	h.setPlatformStripe(t, "sk_test_platform_0123456789abcdef", "", "")
	gates = h.mod.LiveGates(h.ctx)
	if g := gateOf(t, gates, "payments.stripe_connect_secret"); g.OK || !g.Blocking {
		t.Fatalf("no Connect secret: %+v", g)
	}
	if g := gateOf(t, gates, "payments.stripe_keys"); g.OK {
		t.Fatalf("keys without the Connect secret: %+v", g)
	}
}
