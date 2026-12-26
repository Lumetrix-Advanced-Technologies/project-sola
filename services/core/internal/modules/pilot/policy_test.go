package pilot_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func i64(v int64) *int64 { return &v }
func iv(v int) *int      { return &v }

// randomPolicy draws a policy of code in one of modes, with a maximum and a daily amount each set half the time, and
// a daily count half the time.
func randomPolicy(r *rand.Rand, code string, modes []string) pilot.Policy {
	opt := func(v int64) *int64 {
		if r.IntN(2) == 0 {
			return nil
		}
		return &v
	}
	p := pilot.Policy{Action: code, Mode: modes[r.IntN(len(modes))], Currency: "BDT",
		MaxAmountMinor: opt(r.Int64N(1_000_000) + 1), DailyAmountMinor: opt(r.Int64N(5_000_000) + 1)}
	if r.IntN(2) == 0 {
		n := r.IntN(20) + 1
		p.DailyCount = &n
	}
	return p
}

// randomUse draws a proposal's amount (up to Tk 12,000; none one time in ten) and the workspace's usage of the day.
func randomUse(r *rand.Rand) (*money.Amount, pilot.Usage) {
	amount := bdt(r.Int64N(1_200_000) + 1)
	if r.IntN(10) == 0 {
		amount = nil
	}
	return amount, pilot.Usage{Count: r.IntN(25), AmountMinor: r.Int64N(5_000_000)}
}

func bdt(v int64) *money.Amount {
	a := money.New(v, "BDT")
	return &a
}

func action(t *testing.T, code string) *pilot.Action {
	t.Helper()
	a, ok := pilot.ActionByCode(code)
	if !ok {
		t.Fatalf("no action %s", code)
	}
	return a
}

// Decide, table-tested (task C3): the modes, the limits refusing, the plan gate, the two-step hard rule and quiet
// hours. 2026-12-25 14:00 in Dhaka is outside the 22:00-08:00 quiet hours; 23:30 is inside.
func TestDecide(t *testing.T) {
	day := time.Date(2026, 12, 25, 14, 0, 0, 0, clock.Dhaka)
	night := time.Date(2026, 12, 25, 23, 30, 0, 0, clock.Dhaka)
	morning := time.Date(2026, 12, 26, 8, 0, 0, 0, clock.Dhaka)
	confirm, refund, po := "sales.order.confirm", "shield.advance.record_refund", "stock.purchase_order.send"
	quiet := &pilot.QuietHours{Start: "22:00", End: "08:00"}
	full := pilot.Env{Loc: clock.Dhaka, ActEntitled: true}
	cases := []struct {
		name    string
		action  string
		pol     pilot.Policy
		amount  *money.Amount
		now     time.Time
		env     pilot.Env
		outcome string
		execute bool
		dryRun  bool
		twoStep bool
		reasons []string
		later   *time.Time
	}{
		{name: "off", action: confirm, pol: pilot.Policy{Mode: pilot.ModeOff}, amount: bdt(1000), env: full, outcome: pilot.OutcomeOff},
		{name: "empty mode is off", action: confirm, pol: pilot.Policy{}, env: full, outcome: pilot.OutcomeOff},
		{name: "unknown mode is off", action: confirm, pol: pilot.Policy{Mode: "yolo"}, env: full, outcome: pilot.OutcomeOff},
		{name: "suggest ignores limits", action: confirm, pol: pilot.Policy{Mode: pilot.ModeSuggest, MaxAmountMinor: i64(10)}, amount: bdt(1000),
			env: full, outcome: pilot.OutcomeSuggest},
		{name: "approve", action: confirm, pol: pilot.Policy{Mode: pilot.ModeApprove}, amount: bdt(1000), env: full, outcome: pilot.OutcomeApprove},
		{name: "act", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(1000), now: day, env: full, outcome: pilot.OutcomeAct, execute: true},
		{name: "act without an amount and no amount limit", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct}, env: full,
			outcome: pilot.OutcomeAct, execute: true},
		{name: "dry run decides as act, never executes", action: confirm, pol: pilot.Policy{Mode: pilot.ModeDryRun}, amount: bdt(1000), env: full,
			outcome: pilot.OutcomeAct, dryRun: true},
		{name: "dry run records a refusal", action: confirm, pol: pilot.Policy{Mode: pilot.ModeDryRun, Currency: "BDT", MaxAmountMinor: i64(500)},
			amount: bdt(1000), env: full, outcome: pilot.OutcomeRefused, dryRun: true, reasons: []string{pilot.ReasonOverAmountLimit}},

		// limits refuse
		{name: "above the per-action amount", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)},
			amount: bdt(300001), env: full, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverAmountLimit}},
		{name: "at the per-action amount", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)},
			amount: bdt(300000), env: full, outcome: pilot.OutcomeAct, execute: true},
		{name: "approve also refuses past a limit", action: confirm, pol: pilot.Policy{Mode: pilot.ModeApprove, DailyCount: iv(3)},
			env: pilot.Env{Usage: pilot.Usage{Count: 3}}, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverDailyCount}},
		{name: "below the day's count", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(3)},
			env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{Count: 2}}, outcome: pilot.OutcomeAct, execute: true},
		{name: "past the day's amount", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", DailyAmountMinor: i64(1000000)},
			amount: bdt(200000), env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{Count: 4, AmountMinor: 900000}}, outcome: pilot.OutcomeRefused,
			reasons: []string{pilot.ReasonOverDailyAmount}},
		{name: "up to the day's amount", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", DailyAmountMinor: i64(1000000)},
			amount: bdt(100000), env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{AmountMinor: 900000}}, outcome: pilot.OutcomeAct, execute: true},
		{name: "an amount limit needs the amount", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(1)},
			env: full, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonAmountUnknown}},
		{name: "limits in another currency", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, Currency: "USD", MaxAmountMinor: i64(10000)},
			amount: bdt(100), env: full, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonCurrencyMismatch}},

		// the plan gate and the two-step hard rule
		{name: "act below the ERP tier asks", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(1000), env: pilot.Env{},
			outcome: pilot.OutcomeApprove, reasons: []string{pilot.ReasonPlanWithoutAct}},
		{name: "money out at the threshold acts", action: refund, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(500000), now: day, env: full,
			outcome: pilot.OutcomeAct, execute: true},
		{name: "money out above the threshold never acts", action: refund, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(500001), env: full,
			outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonTwoStep}},
		{name: "money out of an unknown amount never acts", action: po, pol: pilot.Policy{Mode: pilot.ModeAct}, env: full,
			outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonAmountUnknown, pilot.ReasonTwoStep}},
		{name: "money out above the threshold in dry run", action: po, pol: pilot.Policy{Mode: pilot.ModeDryRun}, amount: bdt(900000), env: full,
			outcome: pilot.OutcomeApprove, dryRun: true, twoStep: true, reasons: []string{pilot.ReasonTwoStep}},
		{name: "approve above the threshold needs two steps", action: refund, pol: pilot.Policy{Mode: pilot.ModeApprove}, amount: bdt(600000),
			env: full, outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonTwoStep}},
		{name: "a dollar threshold", action: refund, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: &money.Amount{Minor: 5001, Currency: "USD"},
			env: full, outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonTwoStep}},
		{name: "a currency without a threshold needs two steps", action: refund, pol: pilot.Policy{Mode: pilot.ModeAct},
			amount: &money.Amount{Minor: 1, Currency: "EUR"}, env: full, outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonTwoStep}},
		{name: "not money out: no threshold", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(90000000), env: full,
			outcome: pilot.OutcomeAct, execute: true},
		{name: "plan and threshold together", action: refund, pol: pilot.Policy{Mode: pilot.ModeAct}, amount: bdt(600000), env: pilot.Env{},
			outcome: pilot.OutcomeApprove, twoStep: true, reasons: []string{pilot.ReasonPlanWithoutAct, pilot.ReasonTwoStep}},

		// quiet hours
		{name: "act waits for the quiet hours to end", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, QuietHours: quiet}, now: night, env: full,
			outcome: pilot.OutcomeAct, reasons: []string{pilot.ReasonQuietHours}, later: &morning},
		{name: "act outside the quiet hours", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, QuietHours: quiet}, now: day, env: full,
			outcome: pilot.OutcomeAct, execute: true},
		{name: "approve is not held by quiet hours", action: confirm, pol: pilot.Policy{Mode: pilot.ModeApprove, QuietHours: quiet}, now: night, env: full,
			outcome: pilot.OutcomeApprove},
		{name: "a limit refuses inside quiet hours too", action: confirm, pol: pilot.Policy{Mode: pilot.ModeAct, QuietHours: quiet, DailyCount: iv(1)},
			now: night, env: pilot.Env{Loc: clock.Dhaka, ActEntitled: true, Usage: pilot.Usage{Count: 1}}, outcome: pilot.OutcomeRefused,
			reasons: []string{pilot.ReasonOverDailyCount}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := c.now
			if now.IsZero() {
				now = day
			}
			d := c.pol.Decide(action(t, c.action), c.amount, now.UTC(), c.env)
			if d.Outcome != c.outcome || d.Execute != c.execute || d.DryRun != c.dryRun || d.TwoStep != c.twoStep {
				t.Fatalf("got %+v, want outcome %s execute %v dry run %v two step %v", d, c.outcome, c.execute, c.dryRun, c.twoStep)
			}
			if want := c.reasons; !slices.Equal(d.Reasons, append([]string{}, want...)) {
				t.Fatalf("reasons %v, want %v", d.Reasons, want)
			}
			if (c.later == nil) != (d.NotBefore == nil) || (c.later != nil && !d.NotBefore.Equal(*c.later)) {
				t.Fatalf("not before %v, want %v", d.NotBefore, c.later)
			}
		})
	}
}

// The hard rule of D-1681, as a property: whatever the policy, the plan, the usage and the time, a money-out action
// above the two-step threshold (or of an unknown amount) is never "act" and never executes.
func TestMoneyOutAboveThresholdNeverActs(t *testing.T) {
	r := rand.New(rand.NewPCG(1681, 5000))
	var moneyOut []*pilot.Action
	for _, a := range pilot.Catalogue() {
		if a.MoneyOut {
			moneyOut = append(moneyOut, a)
		}
	}
	if len(moneyOut) != 2 {
		t.Fatalf("money-out actions %d, want 2 (send a purchase order, record a refund)", len(moneyOut))
	}
	currencies := []string{"BDT", "USD", "AUD", "EUR", "bdt"}
	opt := func(v int64) *int64 {
		if r.IntN(2) == 0 {
			return nil
		}
		return &v
	}
	for i := 0; i < 20000; i++ {
		a := moneyOut[r.IntN(len(moneyOut))]
		cur := currencies[r.IntN(len(currencies))]
		th, _ := pilot.TwoStepThreshold(cur)
		var amount *money.Amount
		if r.IntN(10) > 0 {
			v := money.New(th+1+r.Int64N(100_000_000), cur)
			amount = &v
		}
		pol := pilot.Policy{Mode: pilot.Modes[r.IntN(len(pilot.Modes))], Currency: currencies[r.IntN(len(currencies))],
			MaxAmountMinor: opt(r.Int64N(200_000_000) + 1), DailyAmountMinor: opt(r.Int64N(500_000_000) + 1)}
		if r.IntN(2) == 0 {
			n := r.IntN(50) + 1
			pol.DailyCount = &n
		}
		if r.IntN(3) == 0 {
			pol.QuietHours = &pilot.QuietHours{Start: "22:00", End: "08:00"}
		}
		if r.IntN(2) == 0 { // a branch's policy under a workspace's
			b := uuid.New()
			pol.BranchID = &b
			pol.Ceiling = &pilot.Policy{Mode: pilot.Modes[r.IntN(len(pilot.Modes))], Currency: cur, MaxAmountMinor: opt(r.Int64N(200_000_000) + 1)}
		}
		env := pilot.Env{Loc: clock.Dhaka, ActEntitled: r.IntN(4) > 0, Usage: pilot.Usage{Count: r.IntN(60), AmountMinor: r.Int64N(100_000_000)},
			BranchUsage: pilot.Usage{Count: r.IntN(60)}}
		now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).Add(time.Duration(r.Int64N(int64(72 * time.Hour))))
		d := pol.Decide(a, amount, now, env)
		if d.Outcome == pilot.OutcomeAct || d.Execute {
			t.Fatalf("%s %v under %+v (%+v): %+v", a.Code, amount, pol, env, d)
		}
		if (d.Outcome == pilot.OutcomeApprove) && !d.TwoStep {
			t.Fatalf("an approval of money out above the threshold without two steps: %s %v %+v", a.Code, amount, d)
		}
	}
}

func TestTwoStepThresholds(t *testing.T) {
	for cur, want := range map[string]int64{"BDT": 500000, "bdt": 500000, "USD": 5000, "AUD": 7500} {
		if got, ok := pilot.TwoStepThreshold(cur); !ok || got != want {
			t.Errorf("%s: %d %v, want %d (D-1681: Tk 5,000 or the equivalent)", cur, got, ok, want)
		}
	}
	if _, ok := pilot.TwoStepThreshold("EUR"); ok {
		t.Error("EUR has no threshold: zero, so every amount needs two steps")
	}
	if pilot.AboveTwoStep(money.New(500000, "BDT")) || !pilot.AboveTwoStep(money.New(500001, "BDT")) || !pilot.AboveTwoStep(money.New(1, "EUR")) {
		t.Error("above, not at, the threshold")
	}
}

// A branch's own policy governs that branch, held to the workspace's; the workspace's every other one; no row is off.
func TestResolvePolicy(t *testing.T) {
	ctg, dhk := uuid.New(), uuid.New()
	rows := []pilot.Policy{
		{Action: "sales.order.confirm", Mode: pilot.ModeApprove},
		{Action: "sales.order.confirm", BranchID: &ctg, Mode: pilot.ModeAct},
		{Action: "shield.courier.book", BranchID: &ctg, Mode: pilot.ModeSuggest},
	}
	for _, c := range []struct {
		action    string
		branch    *uuid.UUID
		want      string
		effective string
		ceiling   bool
	}{
		{"sales.order.confirm", nil, pilot.ModeApprove, pilot.ModeApprove, false},
		{"sales.order.confirm", &ctg, pilot.ModeAct, pilot.ModeApprove, true}, // held to the workspace's approve
		{"sales.order.confirm", &dhk, pilot.ModeApprove, pilot.ModeApprove, false},
		{"shield.courier.book", &ctg, pilot.ModeSuggest, pilot.ModeOff, true}, // no workspace row: off bounds it
		{"shield.courier.book", &dhk, pilot.ModeOff, pilot.ModeOff, false},
		{"shield.courier.book", nil, pilot.ModeOff, pilot.ModeOff, false},
		{"closer.conversation.reply", nil, pilot.ModeOff, pilot.ModeOff, false},
	} {
		got := pilot.ResolvePolicy(rows, c.action, c.branch, "BDT")
		if got.Mode != c.want || got.EffectiveMode() != c.effective || (got.Ceiling != nil) != c.ceiling ||
			(got.Ceiling != nil && (got.Ceiling.BranchID != nil || got.Ceiling.Ceiling != nil)) {
			t.Errorf("%s in %v: %s (effective %s, ceiling %+v), want %s (%s)", c.action, c.branch, got.Mode, got.EffectiveMode(), got.Ceiling,
				c.want, c.effective)
		}
		if c.want == pilot.ModeOff && (got.ID != nil || got.Currency != "BDT" || got.Action != c.action) {
			t.Errorf("default %+v", got)
		}
	}
}

// Seven dry-run days before "act": counted while it runs, and up to its end once it stopped.
func TestDryRunDays(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	end := start.Add(3 * 24 * time.Hour)
	running := pilot.Policy{Mode: pilot.ModeDryRun, DryRunStartedAt: &start}
	if running.DryRunDone(start.Add(7*24*time.Hour-time.Minute)) || !running.DryRunDone(start.Add(7*24*time.Hour)) {
		t.Fatal("seven whole days while it runs")
	}
	stopped := pilot.Policy{Mode: pilot.ModeApprove, DryRunStartedAt: &start, DryRunEndedAt: &end}
	if stopped.DryRunDone(start.AddDate(0, 1, 0)) {
		t.Fatal("a dry run of three days does not grow after it stopped")
	}
	if (pilot.Policy{Mode: pilot.ModeApprove}).DryRunDone(start) {
		t.Fatal("no dry run, not done")
	}
}

// A branch's policy is bounded by the workspace's (its ceiling): the lower mode, the workspace's limits against the
// workspace's day and the branch's own against the branch's, and both quiet hours. A branch can make the autopilot
// stricter, never looser than the owner wrote.
func TestBranchPolicyHeldToTheWorkspace(t *testing.T) {
	day := time.Date(2026, 12, 25, 14, 0, 0, 0, clock.Dhaka)
	ctg := uuid.New()
	confirm := action(t, "sales.order.confirm")
	full := pilot.Env{Loc: clock.Dhaka, ActEntitled: true}
	branch := func(own pilot.Policy, ws pilot.Policy) pilot.Policy {
		own.Action, own.BranchID, ws.Action = confirm.Code, &ctg, confirm.Code
		return pilot.ResolvePolicy([]pilot.Policy{ws, own}, confirm.Code, &ctg, "BDT")
	}
	cases := []struct {
		name     string
		pol      pilot.Policy
		amount   *money.Amount
		now      time.Time
		env      pilot.Env
		mode     string
		outcome  string
		execute  bool
		dryRun   bool
		reasons  []string
		notAfter bool // NotBefore set
	}{
		{name: "branch act under a workspace approve asks", pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeApprove}),
			env: full, mode: pilot.ModeApprove, outcome: pilot.OutcomeApprove, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "workspace off switches the branch off", pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeOff}),
			env: full, mode: pilot.ModeOff, outcome: pilot.OutcomeOff, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "no workspace row: the branch is off", pol: pilot.ResolvePolicy([]pilot.Policy{{Action: confirm.Code, BranchID: &ctg, Mode: pilot.ModeApprove}},
			confirm.Code, &ctg, "BDT"), env: full, mode: pilot.ModeOff, outcome: pilot.OutcomeOff, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "a stricter branch keeps its own mode", pol: branch(pilot.Policy{Mode: pilot.ModeSuggest}, pilot.Policy{Mode: pilot.ModeAct}),
			env: full, mode: pilot.ModeSuggest, outcome: pilot.OutcomeSuggest},
		{name: "a workspace dry run holds an acting branch to a dry run", pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeDryRun}),
			env: full, mode: pilot.ModeDryRun, outcome: pilot.OutcomeAct, dryRun: true, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		// a dry run rehearses the mode the branch runs at once it ends: its own lower mode, or the workspace's
		{name: "a branch that asks under a workspace dry run rehearses asking",
			pol: branch(pilot.Policy{Mode: pilot.ModeApprove}, pilot.Policy{Mode: pilot.ModeDryRun}), env: full, mode: pilot.ModeDryRun,
			outcome: pilot.OutcomeApprove, dryRun: true, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "a branch that suggests under a workspace dry run rehearses suggesting",
			pol: branch(pilot.Policy{Mode: pilot.ModeSuggest, MaxAmountMinor: i64(1)}, pilot.Policy{Mode: pilot.ModeDryRun}), amount: bdt(1000),
			env: full, mode: pilot.ModeDryRun, outcome: pilot.OutcomeSuggest, dryRun: true, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		// held down by the workspace's ceiling: the shadow log says why it would not have acted (BUG-1409)
		{name: "a branch dry run under a workspace that asks rehearses asking",
			pol: branch(pilot.Policy{Mode: pilot.ModeDryRun}, pilot.Policy{Mode: pilot.ModeApprove}), env: full, mode: pilot.ModeDryRun,
			outcome: pilot.OutcomeApprove, dryRun: true, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "a branch dry run under a workspace that suggests rehearses suggesting",
			pol: branch(pilot.Policy{Mode: pilot.ModeDryRun}, pilot.Policy{Mode: pilot.ModeSuggest}), env: full, mode: pilot.ModeDryRun,
			outcome: pilot.OutcomeSuggest, dryRun: true, reasons: []string{pilot.ReasonWorkspaceCeiling}},
		{name: "a branch dry run under a workspace dry run rehearses acting",
			pol: branch(pilot.Policy{Mode: pilot.ModeDryRun}, pilot.Policy{Mode: pilot.ModeDryRun}), env: full, mode: pilot.ModeDryRun,
			outcome: pilot.OutcomeAct, dryRun: true},
		{name: "the workspace's amount limit binds a branch without limits",
			pol:    branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)}),
			amount: bdt(300001), env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverAmountLimit}},
		{name: "the workspace's amount limit needs the amount",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)}),
			env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonAmountUnknown}},
		{name: "a looser branch limit does not lift the workspace's",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(900000)},
				pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)}),
			amount: bdt(400000), env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverAmountLimit}},
		{name: "a stricter branch limit holds",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(100000)},
				pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)}),
			amount: bdt(200000), env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverAmountLimit}},
		{name: "within both limits it acts",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(100000)},
				pilot.Policy{Mode: pilot.ModeAct, Currency: "BDT", MaxAmountMinor: i64(300000)}),
			amount: bdt(100000), env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeAct, execute: true},
		{name: "the workspace's day count counts the whole workspace",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(10)}),
			env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{Count: 10}, BranchUsage: pilot.Usage{Count: 1}}, mode: pilot.ModeAct,
			outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverDailyCount}},
		{name: "the branch's day count counts the branch",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(2)}, pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(10)}),
			env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{Count: 3}, BranchUsage: pilot.Usage{Count: 2}}, mode: pilot.ModeAct,
			outcome: pilot.OutcomeRefused, reasons: []string{pilot.ReasonOverDailyCount}},
		{name: "under both day counts it acts",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(2)}, pilot.Policy{Mode: pilot.ModeAct, DailyCount: iv(10)}),
			env: pilot.Env{ActEntitled: true, Usage: pilot.Usage{Count: 3}, BranchUsage: pilot.Usage{Count: 1}}, mode: pilot.ModeAct,
			outcome: pilot.OutcomeAct, execute: true},
		{name: "the workspace's quiet hours hold a branch without any",
			pol: branch(pilot.Policy{Mode: pilot.ModeAct}, pilot.Policy{Mode: pilot.ModeAct, QuietHours: &pilot.QuietHours{Start: "13:00", End: "15:00"}}),
			env: full, mode: pilot.ModeAct, outcome: pilot.OutcomeAct, reasons: []string{pilot.ReasonQuietHours}, notAfter: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := c.now
			if now.IsZero() {
				now = day
			}
			d := c.pol.Decide(confirm, c.amount, now.UTC(), c.env)
			if d.Mode != c.mode || d.Outcome != c.outcome || d.Execute != c.execute || d.DryRun != c.dryRun ||
				!slices.Equal(d.Reasons, append([]string{}, c.reasons...)) || (d.NotBefore != nil) != c.notAfter {
				t.Fatalf("got %+v, want mode %s outcome %s execute %v dry run %v reasons %v", d, c.mode, c.outcome, c.execute, c.dryRun, c.reasons)
			}
		})
	}

	// both quiet hours hold: the decision waits for the later end
	own := pilot.QuietHours{Start: "13:00", End: "14:30"}
	ws := pilot.QuietHours{Start: "13:30", End: "16:00"}
	d := branch(pilot.Policy{Mode: pilot.ModeAct, QuietHours: &own}, pilot.Policy{Mode: pilot.ModeAct, QuietHours: &ws}).Decide(confirm, nil, day.UTC(), full)
	if want := time.Date(2026, 12, 25, 16, 0, 0, 0, clock.Dhaka); d.Execute || d.NotBefore == nil || !d.NotBefore.Equal(want) {
		t.Fatalf("two quiet hours: %+v, want to wait until %v", d, want)
	}
}

// Whatever a branch writes, its decision is never looser than the workspace's alone: a higher mode, an outcome above
// the workspace's (dry runs aside: they never execute), an execution the workspace's would not run, or an approval or
// action past a workspace limit would mean the ceiling failed.
func TestBranchNeverLooserThanTheWorkspace(t *testing.T) {
	r := rand.New(rand.NewPCG(1675, 7))
	confirm := action(t, "sales.order.confirm")
	ctg := uuid.New()
	// a suggestion changes nothing (a person runs it, limits aside): it ranks with off and refused
	rank := map[string]int{pilot.OutcomeOff: 0, pilot.OutcomeRefused: 0, pilot.OutcomeSuggest: 0, pilot.OutcomeApprove: 1, pilot.OutcomeAct: 2}
	modes := map[string]int{pilot.ModeOff: 0, pilot.ModeDryRun: 1, pilot.ModeSuggest: 2, pilot.ModeApprove: 3, pilot.ModeAct: 4}
	executes := map[string]bool{pilot.OutcomeApprove: true, pilot.OutcomeAct: true} // past a workspace limit: never asked, never done
	random := func() pilot.Policy { return randomPolicy(r, confirm.Code, pilot.Modes) }
	for i := 0; i < 20000; i++ {
		ws, own := random(), random()
		own.BranchID = &ctg
		pol := pilot.ResolvePolicy([]pilot.Policy{own, ws}, confirm.Code, &ctg, "BDT")
		amount, u := randomUse(r)
		env := pilot.Env{Loc: clock.Dhaka, ActEntitled: true, Usage: u, BranchUsage: pilot.Usage{Count: r.IntN(u.Count + 1)}}
		now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
		got, alone := pol.Decide(confirm, amount, now, env), ws.Decide(confirm, amount, now, env)
		looser := (got.Execute && !alone.Execute) || modes[got.Mode] > modes[alone.Mode] ||
			(!got.DryRun && !alone.DryRun && rank[got.Outcome] > rank[alone.Outcome]) ||
			(alone.Outcome == pilot.OutcomeRefused && executes[got.Outcome])
		if looser {
			t.Fatalf("branch %+v under workspace %+v (%v, %+v): %+v looser than the workspace's %+v", own, ws, amount, env, got, alone)
		}
	}
}

// A dry run forecasts what the policy does once it ends, as a property: whatever the workspace's and the branch's
// policies, limits, usage, plan and time, a decision in dry run has the outcome (and the two steps, and the wait for
// quiet hours) of the same proposal under the same policies with every dry run switched to "act" — and never executes.
// So the shadow log and the seven days of evidence (task C6) show what would really happen.
func TestDryRunRehearsesWhatItWillDo(t *testing.T) {
	r := rand.New(rand.NewPCG(1681, 7))
	ctg := uuid.New()
	codes := []string{"sales.order.confirm", "shield.advance.record_refund"}
	modes := []string{pilot.ModeOff, pilot.ModeDryRun, pilot.ModeDryRun, pilot.ModeSuggest, pilot.ModeApprove, pilot.ModeAct}
	random := func(code string) pilot.Policy {
		p := randomPolicy(r, code, modes)
		if r.IntN(3) == 0 {
			p.QuietHours = &pilot.QuietHours{Start: "22:00", End: "08:00"}
		}
		return p
	}
	graduate := func(p pilot.Policy) pilot.Policy {
		if p.Mode == pilot.ModeDryRun {
			p.Mode = pilot.ModeAct
		}
		return p
	}
	checked := 0
	for i := 0; i < 20000; i++ {
		a := action(t, codes[r.IntN(len(codes))])
		rows := []pilot.Policy{random(a.Code)}
		var branch *uuid.UUID
		if r.IntN(3) > 0 {
			own := random(a.Code)
			own.BranchID, branch = &ctg, &ctg
			rows = append(rows, own)
		}
		pol := pilot.ResolvePolicy(rows, a.Code, branch, "BDT")
		if pol.EffectiveMode() != pilot.ModeDryRun {
			continue
		}
		checked++
		after := make([]pilot.Policy, len(rows))
		for j, row := range rows {
			after[j] = graduate(row)
		}
		amount, u := randomUse(r)
		env := pilot.Env{Loc: clock.Dhaka, ActEntitled: r.IntN(4) > 0, Usage: u, BranchUsage: pilot.Usage{Count: r.IntN(u.Count + 1)}}
		now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).Add(time.Duration(r.Int64N(int64(48 * time.Hour))))
		got := pol.Decide(a, amount, now, env)
		want := pilot.ResolvePolicy(after, a.Code, branch, "BDT").Decide(a, amount, now, env)
		if !got.DryRun || got.Execute || want.DryRun || got.Outcome != want.Outcome || got.TwoStep != want.TwoStep ||
			(got.NotBefore == nil) != (want.NotBefore == nil) {
			t.Fatalf("%s %v under %+v (%+v): the dry run %+v, once it ends %+v", a.Code, amount, rows, env, got, want)
		}
	}
	if checked < 2000 {
		t.Fatalf("only %d dry runs drawn", checked)
	}
}
