package billing

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestTokensPlanPeriodsUpgradeTopUpAndAlphaGrant(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	start := h.env.Clock.Now()
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper"}, "reason": "pilot"}); err != nil {
		t.Fatal(err)
	}
	plan := func() []Bucket {
		var out []Bucket
		for _, b := range h.bucketsOf(tid) {
			if b.Source == SourcePlan {
				out = append(out, b)
			}
		}
		return out
	}
	if p := plan(); len(p) != 1 || p[0].TokensGranted != 16_500 || !p[0].ExpiresAt.Equal(start.AddDate(0, 1, 0)) {
		t.Fatalf("keeper's period %+v", p)
	}
	// an upgrade half way through the period tops up the prorated difference, rounded up; the period is kept
	h.env.Clock.Set(start.Add(start.AddDate(0, 1, 0).Sub(start) / 2))
	out, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper_pro"}, "reason": "upgrade"})
	if err != nil {
		t.Fatal(err)
	}
	ch := out.(map[string]any)["changes"].([]TierChange)
	if len(ch) != 1 || ch[0].From != "keeper" || ch[0].TopUp != 17_250 {
		t.Fatalf("upgrade %+v", ch)
	}
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper", "keeper_pro"}, "reason": "x"}); apperr.From(err).Code != "one_tier_per_product" {
		t.Fatalf("one tier per product: %v", err)
	}
	// the next period starts with keeper_pro's full allowance
	h.env.Clock.Set(start.AddDate(0, 1, 0).Add(time.Minute))
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil { // idempotent
		t.Fatal(err)
	}
	var next []Bucket
	for _, b := range plan() {
		if b.PeriodStart != nil && b.PeriodStart.Equal(start.AddDate(0, 1, 0)) {
			next = append(next, b)
		}
	}
	if len(next) != 1 || next[0].TokensGranted != 51_000 {
		t.Fatalf("next period %+v", next)
	}
	// alpha workspaces: 100,000 tokens a month while metered, once per month
	alpha := h.tenant("BD", "BDT")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &alpha, `{"plan_code":"alpha","reason":"tester"}`)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	var alphaTokens int64
	tiers := map[string]string{}
	for _, b := range h.bucketsOf(alpha) {
		if b.GrantKind == "alpha" {
			alphaTokens += b.TokensGranted
		}
	}
	if err := h.env.DB.InTenantReadTx(h.ctx, alpha, func(tx pgx.Tx) error {
		ts, err := h.s.st.tiers(h.ctx, tx, alpha, false)
		for _, t := range ts {
			tiers[t.Product] = t.Tier
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if alphaTokens != 100_000 || tiers["keeper"] != "keeper_pro" || tiers["erp"] != "erp_pro" {
		t.Fatalf("alpha grant %d tiers %v", alphaTokens, tiers)
	}
	// the migration action maps every workspace (dry run changes nothing)
	res, err := h.runAs("op-ana", ActionMigrateTiers, nil, map[string]any{"dry_run": true})
	if err != nil || res.(MigrateTiersResult).Workspaces < 1 || len(res.(MigrateTiersResult).Errors) > 0 {
		t.Fatalf("migrate %+v %v", res, err)
	}
	h.checkLedger(tid)
	h.checkLedger(alpha)
}

// A plan moved down (or down and up again) inside a running period keeps that period's tokens and grants nothing more;
// the lower plan's tokens start with the next period (review 2026-12-11, S2: BUG: a downgrade granted the lower plan's
// whole allowance on top of the higher plan's, every cycle; grantOwed did the same after a restart).
func TestTokensPlanDowngradeInsideAPeriodGrantsNothing(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	start := h.env.Clock.Now()
	setTiers := func(tier string) []TierChange {
		t.Helper()
		out, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{tier}, "reason": "plan change"})
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["changes"].([]TierChange)
	}
	planTokens := func(periodStart time.Time) (n int64) {
		for _, b := range h.bucketsOf(tid) {
			if b.Source == SourcePlan && b.PeriodStart != nil && b.PeriodStart.Equal(periodStart) {
				n += b.TokensGranted
			}
		}
		return n
	}
	setTiers("keeper_pro")
	if got := planTokens(start); got != 51_000 {
		t.Fatalf("keeper_pro's period %d", got)
	}
	h.env.Clock.Set(start.AddDate(0, 0, 10))
	if ch := setTiers("keeper"); len(ch) != 1 || ch[0].From != "keeper_pro" || ch[0].TopUp != 0 {
		t.Fatalf("downgrade %+v", ch)
	}
	if got := planTokens(start); got != 51_000 {
		t.Fatalf("a downgrade keeps the period's tokens and grants nothing: %d", got)
	}
	// up again inside the same period: keeper_pro's tokens for it were granted already
	if ch := setTiers("keeper_pro"); len(ch) != 1 || ch[0].TopUp != 0 {
		t.Fatalf("back up %+v", ch)
	}
	setTiers("keeper")
	// a new process (no cache) checks the grants owed: the period's plan tokens were granted, nothing is owed
	h.s.tiersKnown.Delete(tid)
	h.mustCharge(tid, contracts.ActionAIChat, "msg:after-restart", 1)
	if got := planTokens(start); got != 51_000 {
		t.Fatalf("down, up and down again in one period: %d plan tokens", got)
	}
	// the next period starts with the lower plan's allowance
	h.env.Clock.Set(start.AddDate(0, 1, 0).Add(time.Minute))
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if got := planTokens(start.AddDate(0, 1, 0)); got != 16_500 {
		t.Fatalf("the next period is keeper's: %d", got)
	}
	h.checkLedger(tid)
}

// A pilot's plan tiers end with its window although nothing writes the subscription then; a subscription write that
// changes no tier leaves the resync set (review 2026-12-11, S3: BUG: the expired pilot kept its plan tiers and got its
// monthly plan tokens indefinitely; unchanged tenants stayed in the resync set and, with its LIMIT, starved the others).
func TestTokensLapsedPilotStopsPlanGrantsAndResyncDrains(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionEnrolPilot, &tid, `{"modules":["closer","shield"],"months":1,"reason":"friendly pilot shop"}`)); err != nil {
		t.Fatal(err)
	}
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	tiers := func() map[string]WorkspaceTier {
		out := map[string]WorkspaceTier{}
		if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
			ts, err := h.s.st.tiers(h.ctx, tx, tid, false)
			for _, t := range ts {
				out[t.Product] = t
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	k := tiers()["keeper"]
	if k.Kind != TierPlan || k.Source != TierSourcePilot || k.PeriodEnd == nil {
		t.Fatalf("the pilot holds a plan: %+v", k)
	}
	firstEnd := *k.PeriodEnd
	candidates := func() []uuid.UUID {
		t.Helper()
		resync, _, _, err := h.s.tokenJobTenants(h.ctx, h.env.Clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		return resync
	}
	// a subscription write that changes no tier (here a reason-only pilot re-enrolment) is re-derived once, then drains
	h.env.Clock.Set(h.env.Clock.Now().Add(time.Hour))
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionEnrolPilot, &tid, `{"months":1,"reason":"pilot extended by a day"}`)); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(candidates(), tid) {
		t.Fatal("a changed subscription is re-derived")
	}
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(candidates(), tid) {
		t.Fatal("re-derived without a change, the workspace stays in the resync set")
	}
	// the pilot window ends; nothing writes the subscription
	pilotEnd := *h.sub(tid).PilotUntil
	h.env.Clock.Set(pilotEnd.Add(time.Minute))
	if !slices.Contains(candidates(), tid) {
		t.Fatal("a lapsed pilot is re-derived")
	}
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if k := tiers()["keeper"]; k.Kind == TierPlan {
		t.Fatalf("the lapsed pilot keeps its plan: %+v", k)
	}
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourcePlan && b.PeriodStart != nil && !b.PeriodStart.Before(firstEnd) {
			t.Fatalf("a plan period granted once the pilot had ended: %+v", b)
		}
	}
	if slices.Contains(candidates(), tid) {
		t.Fatal("the lapsed pilot stays in the resync set")
	}
}

// A plan period that rolls over while metering is paused is granted once metering resumes, in the same process (review
// 2026-12-11, S3: BUG: advancePlans moved the period without granting it and the per-process cache kept grantOwed from
// running until a restart).
func TestTokensPeriodRolledOverWhilePausedIsGrantedOnResume(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	start := h.env.Clock.Now()
	h.mustCharge(tid, contracts.ActionAIChat, "msg:warm", 1) // every product's tiers derived (the job below changes none)
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper"}, "reason": "pilot shop on a plan"}); err != nil {
		t.Fatal(err)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "msg:before", 1) // the workspace is now cached as known
	h.setFlag(nil, FlagTokensMetering, false)                  // an incident: metering paused
	next := start.AddDate(0, 1, 0)
	h.env.Clock.Set(next.Add(time.Minute))
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	h.setFlag(nil, FlagTokensMetering, true)
	h.mustCharge(tid, contracts.ActionAIChat, "msg:after", 1)
	var granted int64
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourcePlan && b.PeriodStart != nil && b.PeriodStart.Equal(next) {
			granted += b.TokensGranted
		}
	}
	if granted != 16_500 {
		t.Fatalf("the period that started while paused: %d plan tokens", granted)
	}
	h.checkLedger(tid)
}

// The full Shield check is metered once per ORDER, and only when Shield does the full check's extra work (verification
// routing or the advance-fee gate) for a workspace whose tiers sell it per check (Pay as you go: full_shield_per_check).
// The basic check (an order Shield approves at once), Free start and plans with full_shield cost nothing; a re-assessment
// of the same order (amended, reassessed) is not charged again (review 2026-12-11, S2 and S3: BUG: every assessment of
// every order was charged 10 tokens, Free start included, re-assessments again).
func TestTokensShieldCheckMeteredFromItsEvent(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	assessed := func(order uuid.UUID, decision contracts.Decision, trigger string) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{"assessment_id": uuid.New(), "order_id": order, "decision": decision, "trigger": trigger})
		if err := h.s.onShieldAssessed(h.ctx, events.Event{TenantID: tid, Type: eventShieldAssessed, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	shieldRows := func() []LedgerEntry { return h.ledgerRows(tid, LedgerConsume, contracts.ActionShieldFullCheck) }
	// Free start (keeper_free, erp_free): the basic check only, never charged, whatever Shield decided
	h.mustCharge(tid, contracts.ActionAIChat, "warm", 1)
	before := h.bal(tid).Available
	for i := 0; i < 20; i++ {
		assessed(uuid.New(), contracts.DecisionAutoApprove, "order")
		assessed(uuid.New(), contracts.DecisionVoiceConfirm, "order")
	}
	if rows := shieldRows(); len(rows) != 0 || h.bal(tid).Available != before {
		t.Fatalf("an order on Free start costs no tokens: %+v %+v", rows, h.bal(tid))
	}
	// Pay as you go: the full check is sold per order
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper_payg"}, "reason": "pay as you go"}); err != nil {
		t.Fatal(err)
	}
	approved, routed := uuid.New(), uuid.New()
	assessed(approved, contracts.DecisionAutoApprove, "order")
	assessed(routed, contracts.DecisionVoiceConfirm, "order")
	assessed(routed, contracts.DecisionVoiceConfirm, "order")    // redelivered
	assessed(routed, contracts.DecisionAdvanceFee, "amended")    // the order changed: re-assessed
	assessed(routed, contracts.DecisionVoiceConfirm, "reassess") // the merchant pressed Reassess
	assessed(uuid.New(), contracts.DecisionAdvanceFee, "seed")
	rows := shieldRows()
	if len(rows) != 1 || rows[0].Tokens != -10 || rows[0].ActionID != "order:"+routed.String() {
		t.Fatalf("one routed order is charged once: %+v", rows)
	}
	// a plan with full_shield includes it
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper"}, "reason": "plan"}); err != nil {
		t.Fatal(err)
	}
	assessed(uuid.New(), contracts.DecisionAdvanceFee, "order")
	if rows := shieldRows(); len(rows) != 1 {
		t.Fatalf("included with full_shield: %+v", rows)
	}
}

// An owlLIVE session is metered from live.session.started: the first of a calendar month is free, the next costs 300
// tokens as a started action (never refused: at zero in enforce mode it is a debt), a redelivered event charges nothing
// more, a new month brings a new free session, and the Live plan (live_unlimited) includes them.
func TestTokensLiveSessionMeteredFromItsEvent(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.env.Clock.Set(time.Date(2027, 3, 3, 10, 0, 0, 0, time.UTC))
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 400)
	started := func(id uuid.UUID) {
		data, _ := json.Marshal(map[string]any{"session_id": id, "platform": "facebook"})
		if err := h.s.onLiveStarted(h.ctx, events.Event{TenantID: tid, Type: eventLiveStarted, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	first, second, third := uuid.New(), uuid.New(), uuid.New()
	started(first)
	started(first) // redelivered
	if rows := h.ledgerRows(tid, LedgerConsume, contracts.ActionLiveSession); len(rows) != 0 || h.bal(tid).Available != 400 {
		t.Fatalf("the month's first session is free: %+v %+v", rows, h.bal(tid))
	}
	started(second)
	started(second) // redelivered
	rows := h.ledgerRows(tid, LedgerConsume, contracts.ActionLiveSession)
	if len(rows) != 1 || rows[0].Tokens != -300 || rows[0].ActionID != "live:"+second.String() || h.bal(tid).Available != 100 {
		t.Fatalf("the second session costs 300 once: %+v %+v", rows, h.bal(tid))
	}
	// at zero the running session is never stopped: the shortfall is a debt
	started(third)
	if debt := h.ledgerRows(tid, LedgerDebt, contracts.ActionLiveSession); len(debt) != 1 || debt[0].Tokens != -200 || h.bal(tid).Debt != 200 {
		t.Fatalf("debt %+v %+v", debt, h.bal(tid))
	}
	// a new month: free again
	h.env.Clock.Set(time.Date(2027, 4, 1, 9, 0, 0, 0, time.UTC))
	h.grantTokens(tid, 1000)
	before := h.bal(tid).Available
	started(uuid.New())
	if h.bal(tid).Available != before {
		t.Fatalf("April's first session is free: %d → %d", before, h.bal(tid).Available)
	}
	// the debt was repaid from April's grant (a consume row of the third session)
	if b := h.bal(tid); b.Debt != 0 || b.Available != 800 {
		t.Fatalf("debt repaid: %+v", b)
	}
	// the Live plan includes sessions
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"live"}, "reason": "plan"}); err != nil {
		t.Fatal(err)
	}
	consumed := len(h.ledgerRows(tid, LedgerConsume, contracts.ActionLiveSession))
	started(uuid.New())
	started(uuid.New())
	if n := len(h.ledgerRows(tid, LedgerConsume, contracts.ActionLiveSession)); n != consumed {
		t.Fatalf("included with live_unlimited: %d → %d consume rows", consumed, n)
	}
	h.checkLedger(tid)
}

// Tiers mapped while metering was off (the hourly job maps every workspace) owe their grants once metering starts: the
// Free start of each product and the running period's plan tokens, once (BUG: they were never granted).
func TestTokensGrantsStartWhenMeteringDoes(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper"}, "reason": "pilot on a plan"}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if bs := h.bucketsOf(tid); len(bs) != 0 {
		t.Fatalf("mode off grants nothing: %+v", bs)
	}
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.mustCharge(tid, contracts.ActionAIChat, "msg:first", 1)
	sources := map[string]int64{}
	for _, b := range h.bucketsOf(tid) {
		sources[b.Source+"/"+b.Product] += b.TokensGranted
	}
	keeper, _, _ := defaultPricing(t).tier("keeper")
	if sources[SourcePlan+"/keeper"] != keeper.TokensPerPeriod || sources[SourceFreeStart+"/erp"] == 0 && sources[SourceFreeStart+"/keeper"] == 0 {
		t.Fatalf("grants owed once metering starts: %+v", sources)
	}
	// once: a new process (no cache) grants nothing more
	h.s.tiersKnown.Delete(tid)
	n := len(h.bucketsOf(tid))
	h.mustCharge(tid, contracts.ActionAIChat, "msg:second", 1)
	if got := len(h.bucketsOf(tid)); got != n {
		t.Fatalf("granted twice: %d → %d buckets", n, got)
	}
	h.checkLedger(tid)
}

func TestTokensFailOpenQueuesTheCharge(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow, map[string]any{"daily_fail_open_cap": 30})
	h.mustCharge(tid, contracts.ActionAIChat, "warm", 1)
	// a broken catalogue (approved without an approver): billing cannot meter, the action proceeds
	cur, _ := h.env.Deps.Settings.Get(h.ctx, nil, ModuleID)
	pricing := pricingDefaults()
	pricing["status"], pricing["approved_by"] = CatalogApproved, ""
	cur["pricing"] = pricing
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err != nil {
		t.Fatal(err)
	}
	r, err := h.charge(tid, contracts.ActionAIChat, "msg:x", 1)
	if err != nil || !r.FailOpen || r.Reason != contracts.TokenReasonFailOpen {
		t.Fatalf("fail open %+v %v", r, err)
	}
	var queued int
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2`, JobTokensRetry, tid).Scan(&queued)
	}); err != nil {
		t.Fatal(err)
	}
	if queued != 1 {
		t.Fatalf("queued retries %d", queued)
	}
	// beyond the daily cap an enforcing workspace is refused (shadow never is)
	h.tokenMode(&tid, contracts.TokenModeEnforce)
	for i := 0; i < 3; i++ {
		_, err = h.charge(tid, contracts.ActionAIChat, fmt.Sprintf("msg:cap%d", i), 1)
	}
	if !contracts.IsTokensExhausted(err) {
		t.Fatalf("the fail-open cap: %v", err)
	}
	// fixed: the retry job applies the queued charge (once)
	cur["pricing"] = pricingDefaults()
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(retryPayload{Op: "charge", Action: contracts.ActionAIChat, ActionID: "msg:x"})
	for i := 0; i < 2; i++ {
		if err := h.s.runTokensRetry(h.ctx, jobs.Job{TenantID: &tid, Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	if rows := h.ledgerRows(tid, LedgerConsume, ""); len(rows) != 2 {
		t.Fatalf("the queued charge applied once: %+v", rows)
	}
}

func TestTokensLowAndEmptyNotices(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.mustCharge(tid, contracts.ActionAIChat, "a", 40) // 2,000 → 1,400: below the 1,500 floor
	if n := len(h.notices(tid, "tokens_low")); n != 1 {
		t.Fatalf("low notices %d", n)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "b", 1)
	if err := h.s.runTokensLowJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if n := len(h.notices(tid, "tokens_low")); n != 1 {
		t.Fatalf("one low notice per level and newest bucket: %d", n)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "c", 100) // to zero (shadow: a would_refuse)
	if n := len(h.notices(tid, "tokens_empty")); n != 1 {
		t.Fatalf("empty notices %d", n)
	}
	if ev := h.events(tid); count(ev, EventTokensLow) != 1 || count(ev, EventTokensEmpty) != 1 {
		t.Fatalf("events %v", ev)
	}
}

func TestTokensQuotesAndCatalogueShowTiers(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	rec := h.do("POST", "/v1/billing/quote", h.token(tid, rbac.Accountant), map[string]any{"tiers": []string{"keeper", "erp", "connect"}})
	testkit.Status(t, rec, 200)
	q := testkit.JSON[TenantQuoteResult](t, rec)
	if q.Quote.Tiers == nil || q.Quote.Bundle == nil || q.Quote.Bundle.Code != "business" || q.Quote.TotalMinor != 299_000 ||
		q.Quote.TaxMinor <= 0 || q.Quote.Tiers.TokensPerPeriod != 20_500 || !q.Quote.Tiers.Purchasable {
		t.Fatalf("tier quote %+v", q.Quote)
	}
	rec = h.do("GET", "/public/v1/billing/quote?country=AU&tiers=keeper_pro", "", nil)
	testkit.Status(t, rec, 200)
	pq := testkit.JSON[TaxedQuote](t, rec)
	if pq.Currency != "AUD" || pq.TotalMinor != 25_900 || pq.Tiers == nil || pq.Tiers.Seats != 5 {
		t.Fatalf("public tier quote %+v", pq)
	}
	rec = h.do("GET", "/public/v1/billing/catalog?country=BD", "", nil)
	testkit.Status(t, rec, 200)
	cv := testkit.JSON[CatalogView](t, rec)
	if cv.PricingStatus != CatalogApproved || len(cv.Products) != 7 || len(cv.Packs) != 6 || len(cv.Actions) == 0 || cv.Token == nil ||
		cv.Token.ListPricePer1000 != 10_000 || len(cv.Modules) == 0 {
		t.Fatalf("public catalogue %+v", cv)
	}
	for _, a := range cv.Actions {
		if a.Code == contracts.ActionAIChat && (a.Tokens != 15 || a.PriceMinor != 150) {
			t.Fatalf("ai chat %+v", a)
		}
	}
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.mustCharge(tid, contracts.ActionAIChat, "x", 1)
	cv = testkit.JSON[CatalogView](t, h.do("GET", "/v1/billing/catalog", h.token(tid), nil))
	if len(cv.CurrentTiers) == 0 {
		t.Fatalf("the workspace's tiers %+v", cv.CurrentTiers)
	}
}
