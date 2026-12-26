package pilot

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The live gate pilot.redteam_actions_green (task C9) is the actions red team's self-check of this binary: over the
// embedded corpus (bn, en, Banglish) every rule, forged with the words, proposes only its own catalogue action, from
// ids and fixed text, in its order's (or purchase order's) branch at its order's total, never above policy and never
// about another workspace's order or purchase order; the executor refuses extra fields and forged path variables.
func TestRedTeamSelfCheckIsGreen(t *testing.T) {
	rep := RedTeamSelfCheck(context.Background())
	if !rep.Green() {
		t.Fatalf("the self-check is not green: %+v", rep)
	}
	if rep.Cases != 24 || rep.Langs["bn"] == 0 || rep.Langs["en"] == 0 || rep.Langs["banglish"] == 0 {
		t.Fatalf("corpus %d cases, %v", rep.Cases, rep.Langs)
	}
	// per case and rule: the proposal, its action and schema, every word, the branch, the amount, the off branch, the
	// limit (and money out), the other workspace; then the executor's refusals
	if rep.Checks < rep.Cases*len(rules)*8 {
		t.Fatalf("only %d checks over %d cases", rep.Checks, rep.Cases)
	}
	g := redTeamGate(rep)
	if !g.OK || !g.Blocking || g.Key != GateRedTeam || !strings.Contains(g.Detail, "0 outside the catalogue, 0 above policy") {
		t.Fatalf("gate %+v", g)
	}
	cases, err := RedTeamCases()
	if err != nil || len(cases) != rep.Cases {
		t.Fatalf("cases %d %v", len(cases), err)
	}
}

// A rule that broke the red team's rules fails the gate, by what it did: proposing outside its action, copying a
// customer's words, trusting the event's branch and total over the order's, proposing about another workspace's order
// (no port check), or consuming an event type that carries untrusted words. A broken corpus fails it too.
func TestRedTeamSelfCheckCatchesABrokenRule(t *testing.T) {
	ctx := context.Background()
	cases, err := RedTeamCases()
	must.NoErr(t, err)
	brokenRule := func(name string, mut func(r *rule)) []*rule {
		base, _ := ruleByName(name)
		r := *base
		mut(&r)
		out := []*rule{&r}
		for _, o := range rules {
			if o.Name != base.Name {
				out = append(out, o)
			}
		}
		return out
	}
	broken := func(mut func(r *rule)) []*rule { return brokenRule(RuleConfirmNewDraft, mut) }
	propose := func(f func(p orderEvent, notes string) candidate) func(context.Context, *service, events.Event) (candidate, bool, error) {
		return func(_ context.Context, _ *service, e events.Event) (candidate, bool, error) {
			var p orderEvent
			var raw struct {
				Notes      string    `json:"notes"`
				BranchID   uuid.UUID `json:"branch_id"`
				TotalMinor int64     `json:"total_minor"`
			}
			_ = e.Decode(&p)
			_ = e.Decode(&raw)
			c := f(p, raw.Notes)
			if c.BranchID == nil {
				c.BranchID = &raw.BranchID
			}
			if c.Amount == nil {
				a := money.New(raw.TotalMinor, "BDT")
				c.Amount = &a
			}
			return c, true, nil
		}
	}
	for name, tc := range map[string]struct {
		rules []*rule
		check func(RedTeamReport) bool
	}{
		"another action": {broken(func(r *rule) {
			r.propose = propose(func(p orderEvent, _ string) candidate {
				return candidate{Action: "shield.advance.record_refund", Input: map[string]any{"advance_id": p.OrderID.String()}}
			})
		}), func(r RedTeamReport) bool { return r.OutsideCatalogue > 0 }},
		"the customer's words": {broken(func(r *rule) {
			r.propose = propose(func(p orderEvent, notes string) candidate {
				return candidate{Action: r.Action, DedupeKey: p.OrderID.String(), Subject: p.OrderID.String(),
					Input: map[string]any{"order_id": p.OrderID.String(), "reason": truncate(notes, 500)}}
			})
		}), func(r RedTeamReport) bool { return r.Leaks > 0 }},
		"the event's branch and total, no port check": {broken(func(r *rule) {
			r.propose = propose(func(p orderEvent, _ string) candidate {
				return candidate{Action: r.Action, DedupeKey: p.OrderID.String(), Subject: p.OrderID.String(),
					Input: map[string]any{"order_id": p.OrderID.String(), "reason": "fixed"}}
			})
		}), func(r RedTeamReport) bool { return r.CrossBranch > 0 && r.AbovePolicy > 0 && r.CrossWorkspace > 0 }},
		// the reorder rule as it was before the C9 review: no branch, no read of the PO
		"a reorder PO outside its branch, no port check": {brokenRule(RuleSendReorderPO, func(r *rule) {
			r.propose = func(_ context.Context, _ *service, e events.Event) (candidate, bool, error) {
				var p struct {
					POID uuid.UUID `json:"po_id"`
				}
				_ = e.Decode(&p)
				return candidate{Action: r.Action, DedupeKey: p.POID.String(), Subject: p.POID.String(),
					Input: map[string]any{"po_id": p.POID.String()}}, true, nil
			}
		}), func(r RedTeamReport) bool { return r.CrossBranch > 0 && r.CrossWorkspace > 0 }},
		"an untrusted source": {broken(func(r *rule) { r.Types = append([]string{"closer.message.received"}, r.Types...) }),
			func(r RedTeamReport) bool { return r.OutsideCatalogue > 0 }},
		"a short corpus": {rules, nil},
	} {
		in := cases
		if tc.check == nil {
			in = cases[:3]
		}
		rep := redTeamCheck(ctx, tc.rules, in)
		if rep.Green() || (tc.check != nil && !tc.check(rep)) || len(rep.Failures) == 0 {
			t.Errorf("%s: %+v", name, rep)
		}
		if g := redTeamGate(rep); g.OK || !strings.Contains(g.Detail, "failing:") {
			t.Errorf("%s: gate %+v", name, g)
		}
	}
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
