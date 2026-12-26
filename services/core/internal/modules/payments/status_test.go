package payments

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
)

var gateNow = time.Date(2026, 2, 10, 9, 0, 0, 0, time.UTC)

// A sandbox-run reference is the logbook heading of a run of THIS provider, dated today or earlier — where "today" is
// the operator's local date: one day past the UTC date passes (Dhaka is already on tomorrow's date from 18:00 UTC).
func TestParseSandboxRun(t *testing.T) {
	good := []string{
		"2026-01-20 stripe — Connect Standard, Billing, 3-DS renewal, disputes, payouts",
		"## 2026-01-20 stripe — Connect Standard",  // the heading pasted with its markdown marker
		"2026-02-10 stripe - today's run (hyphen)", // today, a plain hyphen
		"2026-02-01 stripe – en dash",
		"2026-02-11 stripe — today east of UTC", // one day past the UTC date: today in Dhaka or Sydney
	}
	for _, ref := range good {
		got, err := ParseSandboxRun("stripe", ref, gateNow)
		if err != nil || strings.HasPrefix(got, "## ") || !strings.HasPrefix(got, "2026-") {
			t.Fatalf("%q: %q %v", ref, got, err)
		}
	}
	bad := map[string]string{
		"":                                     "required",
		"   ":                                  "required",
		"stripe run of January":                "invalid",
		"2026-01-20 bkash — sale, two refunds": "invalid", // another provider's run
		"2026-02-12 stripe — two days ahead":   "invalid", // beyond the one-day slack: no time zone is there yet
		"2026-13-40 stripe — bad date":         "invalid",
		"2026-01-20 Stripe — capitalised provider":        "invalid",
		"2026-01-20 stripe —   ":                          "invalid",
		"2026-01-20 stripe — " + strings.Repeat("x", 300): "too_long",
	}
	for ref, code := range bad {
		_, err := ParseSandboxRun("stripe", ref, gateNow)
		if err == nil {
			t.Fatalf("%q accepted", ref)
		}
		if fe := apperr.From(err).Fields; len(fe) != 1 || fe[0].Field != "sandbox_run" || fe[0].Code != code {
			t.Fatalf("%q: want field sandbox_run %s, got %+v", ref, code, err)
		}
	}
	if _, err := liveRailProvider("nagad"); err == nil { // D-1120: billing's rail, never a Flow B live rail
		t.Fatal("nagad accepted as a live rail")
	}
	if p, err := liveRailProvider(" Stripe "); err != nil || p != "stripe" {
		t.Fatalf("stripe: %q %v", p, err)
	}
	if _, err := checkLiveRailReason("", true); err == nil {
		t.Fatal("an empty close reason accepted")
	}
	if r, err := checkLiveRailReason("  ", false); err != nil || r != "" {
		t.Fatalf("an empty open note: %q %v", r, err)
	}
}

func gateByKey(t *testing.T, gates []module.LiveGate, key string) module.LiveGate {
	t.Helper()
	for _, g := range gates {
		if g.Key == key {
			return g
		}
	}
	t.Fatalf("no gate %s in %+v", key, gates)
	return module.LiveGate{}
}

// The rail gate: live money requested anywhere (the global flag or a workspace override) needs the rail's recorded run.
func TestRailGate(t *testing.T) {
	open := map[string]LiveRail{"stripe": {Provider: "stripe", SandboxRun: "2026-01-20 stripe — run", OpenedBy: "ops", OpenedAt: gateNow}}
	off, global, tenants := liveModeRequested{}, liveModeRequested{Global: true}, liveModeRequested{Tenants: 2}
	if g := railGate("bkash", open, off); !g.OK || !strings.Contains(g.Detail, "closed") {
		t.Fatalf("closed rail, flag off: %+v", g)
	}
	if g := railGate("bkash", open, global); g.OK || !g.Blocking || !strings.Contains(g.Detail, "on globally") || !strings.Contains(g.Detail, "payments.open_live_rail") {
		t.Fatalf("closed rail, flag on: %+v", g)
	}
	if g := railGate("bkash", open, tenants); g.OK || !strings.Contains(g.Detail, "on for 2 workspace(s)") {
		t.Fatalf("closed rail, tenant flags on: %+v", g)
	}
	if g := railGate("stripe", open, global); !g.OK || !strings.Contains(g.Detail, "open for live money") || !strings.Contains(g.Detail, "2026-01-20 stripe — run") {
		t.Fatalf("open rail, flag on: %+v", g)
	}
	if g := railGate("stripe", open, off); !g.OK || !strings.Contains(g.Detail, "no live money yet") {
		t.Fatalf("open rail, flag off: %+v", g)
	}
	if s := (liveModeRequested{Global: true, Tenants: 1}).String(); s != "on globally and for 1 workspace(s)" {
		t.Fatal(s)
	}
}

// The platform Stripe gates: keys present, the key's mode consistent with what is open, the Connect endpoint secret
// present.
func TestStripeGates(t *testing.T) {
	none, open := map[string]LiveRail{}, map[string]LiveRail{"stripe": {Provider: "stripe"}}
	off, on := liveModeRequested{}, liveModeRequested{Global: true}
	test := StripePlatform{SecretKey: "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", ConnectWebhookSecret: "whsec_Qm9ndXM", Mode: "test"}
	live := StripePlatform{SecretKey: "sk_live_Qm9ndXNLZXlGb3JUZXN0cw", ConnectWebhookSecret: "whsec_Qm9ndXM", Mode: "live"}

	// nothing configured: reported, not blocking; mode and Connect secret pass (nothing to be consistent with)
	g := stripeGates(StripePlatform{Mode: "test"}, none, off)
	if k := gateByKey(t, g, "payments.stripe_keys"); k.OK || k.Blocking || !strings.Contains(k.Detail, "OWLETLY_STRIPE_SECRET_KEY") {
		t.Fatalf("no keys, rail closed: %+v", k)
	}
	if m := gateByKey(t, g, "payments.stripe_mode"); !m.OK {
		t.Fatalf("no key: %+v", m)
	}
	if c := gateByKey(t, g, "payments.stripe_connect_secret"); !c.OK {
		t.Fatalf("no key: %+v", c)
	}
	// nothing configured while the Stripe rail is open: the keys block
	if k := gateByKey(t, stripeGates(StripePlatform{}, open, off), "payments.stripe_keys"); k.OK || !k.Blocking {
		t.Fatalf("no keys, rail open: %+v", k)
	}
	// test key, rail closed: everything passes
	g = stripeGates(test, none, off)
	for _, key := range []string{"payments.stripe_keys", "payments.stripe_mode", "payments.stripe_connect_secret"} {
		if x := gateByKey(t, g, key); !x.OK {
			t.Fatalf("test key, rail closed: %+v", x)
		}
	}
	// test key while the rail is open and live money is requested: the mode blocks
	if m := gateByKey(t, stripeGates(test, open, on), "payments.stripe_mode"); m.OK || !m.Blocking || !strings.Contains(m.Detail, "TEST key") {
		t.Fatalf("test key, live wanted: %+v", m)
	}
	// a live key while the rail is closed, or the flag off: blocks (every request would be refused)
	if m := gateByKey(t, stripeGates(live, none, on), "payments.stripe_mode"); m.OK || !strings.Contains(m.Detail, "not open") {
		t.Fatalf("live key, rail closed: %+v", m)
	}
	if m := gateByKey(t, stripeGates(live, open, off), "payments.stripe_mode"); m.OK || !strings.Contains(m.Detail, "payments.live_mode is off") {
		t.Fatalf("live key, flag off: %+v", m)
	}
	// live key, rail open, flag on: passes
	if m := gateByKey(t, stripeGates(live, open, on), "payments.stripe_mode"); !m.OK || m.Detail != "live key with live mode" {
		t.Fatalf("live key, live wanted: %+v", m)
	}

	// a key without the Connect endpoint secret: webhooks could not be verified
	noConnect := test
	noConnect.ConnectWebhookSecret = ""
	g = stripeGates(noConnect, none, off)
	if c := gateByKey(t, g, "payments.stripe_connect_secret"); c.OK || !c.Blocking || !strings.Contains(c.Detail, "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET") {
		t.Fatalf("no Connect secret: %+v", c)
	}
	if k := gateByKey(t, g, "payments.stripe_keys"); k.OK {
		t.Fatalf("keys without the Connect secret are not configured: %+v", k)
	}
	if stripeKeyMode("") != "" || stripeKeyMode("rk_live_x") != "live" || stripeKeyMode("sk_test_x") != "test" {
		t.Fatal("key modes")
	}
}
