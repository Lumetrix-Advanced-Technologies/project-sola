package pilot

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func ptr[T any](v T) *T { return &v }

// The anomaly stop's rule (task C7): each trigger, against the rolling seven-day baseline, the policy's own day limits
// and the floors (ten decisions a day, the two-step threshold), in its order: one amount, the day's count, the day's
// amount.
func TestAnomalyOfEachTrigger(t *testing.T) {
	tk := func(minor int64) *money.Amount { a := money.New(minor, "BDT"); return &a }
	ws := Policy{Mode: ModeAct, Currency: "BDT"}
	cases := []struct {
		name   string
		pol    Policy
		amount *money.Amount
		st     anomalyStats
		want   string
	}{
		{"a quiet day", ws, tk(120000), anomalyStats{BaselineCount: 70, BaselineAmount: 8400000, DayCount: 9, DayAmount: 1080000, Largest: 300000}, ""},
		{"no history: ten a day is never an anomaly", ws, nil, anomalyStats{DayCount: 9}, ""},
		{"no history: the eleventh is", ws, nil, anomalyStats{DayCount: 10}, ReasonAnomalyDayCount},
		{"above three times the baseline", ws, nil, anomalyStats{BaselineCount: 70, DayCount: 30}, ReasonAnomalyDayCount},
		{"at three times the baseline", ws, nil, anomalyStats{BaselineCount: 70, DayCount: 29}, ""},
		{"the policy's day limit is the owner's word", Policy{Mode: ModeAct, Currency: "BDT", DailyCount: ptr(50)}, nil,
			anomalyStats{BaselineCount: 70, DayCount: 40}, ""},
		{"one amount above twice the largest approved", ws, tk(700000), anomalyStats{Largest: 300000}, ReasonAnomalySingleAmount},
		{"twice the largest, but under the two-step threshold", ws, tk(450000), anomalyStats{Largest: 100000}, ""},
		{"no approved amount yet: no amount rule", ws, tk(9000000), anomalyStats{}, ""},
		{"the day's amount above three times its baseline", ws, tk(200000),
			anomalyStats{BaselineCount: 14, BaselineAmount: 1400000, DayCount: 3, DayAmount: 450000, Largest: 200000}, ReasonAnomalyDayAmount},
		{"the day's amount under the floor", ws, tk(100000),
			anomalyStats{BaselineCount: 14, BaselineAmount: 70000, DayCount: 3, DayAmount: 300000, Largest: 200000}, ""},
		{"the policy's day amount limit is the owner's word", Policy{Mode: ModeAct, Currency: "BDT", DailyAmountMinor: ptr(int64(5000000))}, tk(200000),
			anomalyStats{BaselineCount: 14, BaselineAmount: 1400000, DayCount: 3, DayAmount: 450000, Largest: 200000}, ""},
	}
	for _, c := range cases {
		hit := anomalyOf(c.pol, c.amount, c.st)
		got := ""
		if hit != nil {
			got = hit.Reason
			if hit.Detail["baseline_days"] != anomalyBaselineDays {
				t.Errorf("%s: detail %v", c.name, hit.Detail)
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q (%+v)", c.name, got, c.want, hit)
		}
	}
	// the owner's words for each trigger, in English and Bangla
	for _, r := range []string{ReasonAnomalySingleAmount, ReasonAnomalyDayCount, ReasonAnomalyDayAmount} {
		en, bn := anomalyText(r, map[string]any{"amount_minor": float64(700000), "largest_approved_minor": float64(300000), "currency": "BDT",
			"day_count": float64(31), "baseline_per_day": 4.29, "day_amount_minor": float64(650000)})
		if en == "" || bn == "" || strings.Contains(en+bn, "?") {
			t.Errorf("%s: %q / %q", r, en, bn)
		}
	}
}

// A paused action runs at off in the workspace and every branch below it, with reason action_paused, whatever its mode;
// the gate leaves it out.
func TestPausedPolicyRunsAtOff(t *testing.T) {
	a, _ := ActionByCode("sales.order.confirm")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	br := ids.New()
	paused := Policy{ID: ptr(ids.New()), Action: a.Code, Mode: ModeAct, Currency: "BDT", PausedAt: &now, PausedReason: ptr(ReasonAnomalyDayCount)}
	branch := Policy{ID: ptr(ids.New()), Action: a.Code, BranchID: &br, Mode: ModeAct, Currency: "BDT"}
	rows := []Policy{paused, branch}
	for _, pol := range []Policy{resolvePolicy(rows, a.Code, nil, "BDT"), resolvePolicy(rows, a.Code, &br, "BDT")} {
		d := pol.Decide(a, nil, now, Env{Loc: clock.Dhaka, ActEntitled: true})
		if pol.EffectiveMode() != ModeOff || d.Outcome != OutcomeOff || d.Execute || len(d.Reasons) != 1 || d.Reasons[0] != ReasonPaused {
			t.Fatalf("paused %+v decided %+v", pol, d)
		}
	}
	if got := executingActions(rows); len(got) != 0 {
		t.Fatalf("a paused action in the gate: %v", got)
	}
	paused.PausedAt, paused.PausedReason = nil, nil
	if got := executingActions([]Policy{paused, branch}); len(got) != 1 || got[0] != a.Code {
		t.Fatalf("resumed, not in the gate: %v", got)
	}
}

// The digest's stop link and an approval link are signed under their own purposes: neither works as the other, and a
// stop link expires.
func TestStopLinkTokenHasItsOwnPurpose(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	s := &service{d: &module.Deps{Config: config.Config{LinkSecret: "a-link-secret-0123456789abcdefgh"}, Clock: clock.NewFixed(now)}}
	tid, user := ids.New(), ids.New()
	exp := now.Add(StopLinkTTL)
	stopTok := s.signedToken(purposeStopLink, tid, user, exp)
	if gt, gu, ok := s.parseSigned(purposeStopLink, stopTok, now); !ok || gt != tid || gu != user {
		t.Fatalf("stop token %v %v %v", gt, gu, ok)
	}
	if _, _, ok := s.parseToken(stopTok, now); ok {
		t.Fatal("a stop link decided an approval")
	}
	if _, _, ok := s.parseSigned(purposeStopLink, s.decideToken(tid, user, exp), now); ok {
		t.Fatal("an approval link stopped the autopilot")
	}
	if _, _, ok := s.parseSigned(purposeStopLink, stopTok, exp); ok {
		t.Fatal("an expired stop link worked")
	}
	if u := s.stopURL(tid, user, exp); !strings.Contains(u, StopPath+stopTok) {
		t.Fatalf("stop url %q", u)
	}
}

// The digest's data: the counts, the largest items in English and Bangla with their amounts, and the paused actions.
func TestDigestData(t *testing.T) {
	a := money.New(120000, "BDT")
	d := Digest{Date: "2026-12-25", Done: 3, Failed: 1, Waiting: 2, DryRun: 5, WouldAct: 4, WouldAsk: 1, Pending: 2,
		Paused: []string{"sales.order.confirm"}, Top: []digestItem{{Action: "sales.order.confirm", Amount: &a, Status: StatusExecuted}}}
	got := d.data()
	if got["done"] != "3" || got["failed"] != "1" || got["waiting"] != "2" || got["dry_run"] != "5" || got["would_act"] != "4" ||
		got["would_approve"] != "1" || got["pending"] != "2" || got["total"] != "11" || got["paused"] != "Confirm an order" ||
		got["paused_bn"] != titleBN["sales.order.confirm"] || !strings.Contains(got["lines"], "Confirm an order, "+a.Format()+": done") ||
		!strings.Contains(got["lines_bn"], titleBN["sales.order.confirm"]) {
		t.Fatalf("digest data %v", got)
	}
	if (Digest{}).total() != 0 {
		t.Fatal("an empty digest counts something")
	}
}
