package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Integration tests of the action tokens (ADR-0027 §Confirmation): spending order and expiry, idempotent charges, no
// double spend under concurrency, reservations, the bounded overdraft, shadow and enforce, fail open, the kill
// switches, packs paid through the rails with their revenue, refunds, ops grants with a second approver, adjustments,
// plan periods and the alpha grant, notices, forced RLS and isolation, the append-only ledger, the API and its roles.

func (h *harness) tokens() contracts.Tokens {
	h.t.Helper()
	tok, err := ports.Get[contracts.Tokens](h.env.Deps.Ports)
	if err != nil {
		h.t.Fatal(err)
	}
	return tok
}

// tokenMode sets tokens.mode globally (tid nil) or for one workspace.
func (h *harness) tokenMode(tid *uuid.UUID, mode string, extra ...map[string]any) {
	h.t.Helper()
	tokens := map[string]any{"mode": mode}
	for _, e := range extra {
		for k, v := range e {
			tokens[k] = v
		}
	}
	if tid == nil {
		h.setSettings(map[string]any{"tokens": tokens})
		return
	}
	if _, err := h.env.Deps.Settings.Set(h.ctx, tid, ModuleID, map[string]any{"tokens": tokens}, "test"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) bal(tid uuid.UUID) contracts.TokenBalance {
	h.t.Helper()
	b, err := h.tokens().Balance(h.ctx, tid)
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

func (h *harness) charge(tid uuid.UUID, action, id string, units int64) (contracts.TokenResult, error) {
	return h.tokens().Charge(h.ctx, tid, contracts.TokenCharge{Action: action, ActionID: id, Units: units})
}

func (h *harness) mustCharge(tid uuid.UUID, action, id string, units int64) contracts.TokenResult {
	h.t.Helper()
	r, err := h.charge(tid, action, id, units)
	if err != nil {
		h.t.Fatalf("charge %s %s: %v", action, id, err)
	}
	return r
}

func opCtx(ctx context.Context, id string) context.Context {
	return audit.WithActor(ctx, audit.Actor{Type: audit.ActorPlatformAdmin, ID: id, Name: id})
}

func (h *harness) runAs(op, key string, tid *uuid.UUID, input any) (any, error) {
	h.t.Helper()
	b, _ := json.Marshal(input)
	return h.mod.RunAction(opCtx(h.ctx, op), actionCall(key, tid, string(b)))
}

// grantTokens grants zero-value tokens through the ops action.
func (h *harness) grantTokens(tid uuid.UUID, tokens int64) GrantResult {
	h.t.Helper()
	out, err := h.runAs("op-ana", ActionGrantTokens, &tid, map[string]any{"tokens": tokens, "kind": "goodwill", "reason": "test grant"})
	if err != nil {
		h.t.Fatal(err)
	}
	return out.(GrantResult)
}

func (h *harness) bucketsOf(tid uuid.UUID) []Bucket {
	h.t.Helper()
	var out []Bucket
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		var err error
		out, err = h.s.st.buckets(h.ctx, tx, tid, false, 500)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// emptyFreeStart starts metering for a workspace and empties its Free start buckets (adjust_tokens), so a test starts
// from a known balance.
func (h *harness) emptyFreeStart(tid uuid.UUID) {
	h.t.Helper()
	if _, err := h.tokens().Balance(h.ctx, tid); err != nil {
		h.t.Fatal(err)
	}
	if err := h.s.ensureTiers(h.ctx, tid); err != nil {
		h.t.Fatal(err)
	}
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourceFreeStart && b.TokensLeft > 0 {
			if _, err := h.runAs("op-ana", ActionAdjustTokens, &tid, map[string]any{"bucket_id": b.ID, "tokens": -b.TokensLeft, "reason": "test baseline"}); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	if b := h.bal(tid); b.Available != 0 {
		h.t.Fatalf("baseline balance %+v", b)
	}
}

// checkLedger proves the balance is derived: every bucket's tokens_left is the sum of its ledger rows, and its deferred
// value is its value less what its rows recognised (or reversed).
func (h *harness) checkLedger(tid uuid.UUID) {
	h.t.Helper()
	err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT b.id, b.tokens_left, b.value_left_minor, b.value_minor,
			coalesce(sum(l.tokens), 0),
			coalesce(sum(CASE WHEN l.kind IN ('consume','settle','expire') THEN l.value_minor
				WHEN l.kind = 'refund' AND l.action <> 'revenue_reversal' THEN -l.value_minor ELSE 0 END), 0)
			FROM billing.token_buckets b LEFT JOIN billing.token_ledger l ON l.tenant_id = b.tenant_id AND l.bucket_id = b.id
			WHERE b.tenant_id = $1 GROUP BY b.id`, tid)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var left, valueLeft, value, sum, recognised int64
			if err := rows.Scan(&id, &left, &valueLeft, &value, &sum, &recognised); err != nil {
				return err
			}
			if sum != left || value-recognised != valueLeft {
				return fmt.Errorf("bucket %s: left %d vs ledger %d; value %d − %d vs value left %d", id, left, sum, value, recognised, valueLeft)
			}
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) ledgerRows(tid uuid.UUID, kind, action string) []LedgerEntry {
	h.t.Helper()
	var out []LedgerEntry
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		var err error
		out, err = scanLedger(tx.Query(h.ctx, `SELECT `+ledgerCols+` FROM billing.token_ledger WHERE tenant_id=$1 AND kind=$2
			AND ($3 = '' OR action = $3) ORDER BY at, id`, tid, kind, action))
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestTokensChargeEnforceShadowDebtAndReplay(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)

	// a new workspace (trial) holds the Free start of its products: owlKEEPER 1,500 + owlERP 500 tokens, once
	r := h.mustCharge(tid, contracts.ActionAIChat, "msg:1", 1)
	if !r.Metered || r.Charged != 15 || r.Available != 1_985 || r.Mode != contracts.TokenModeEnforce {
		t.Fatalf("first chat %+v", r)
	}
	again := h.mustCharge(tid, contracts.ActionAIChat, "msg:1", 1)
	if !again.Replayed || again.Charged != 15 || again.Available != 1_985 {
		t.Fatalf("a retried action charges once: %+v", again)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "bulk", 132) // 1,980
	if _, err := h.charge(tid, contracts.ActionAIChat, "msg:2", 1); !contracts.IsTokensExhausted(err) {
		t.Fatalf("enforce at 5 tokens: %v", err)
	}
	if rows := h.ledgerRows(tid, LedgerConsume, contracts.ActionAIChat); len(rows) != 3 { // msg:1 + bulk across 2 free-start buckets
		t.Fatalf("a refusal writes nothing: %d consume rows", len(rows))
	}
	// an action already started completes: the shortfall (at most its own tokens) is a debt
	r, err := h.tokens().Charge(h.ctx, tid, contracts.TokenCharge{Action: contracts.ActionAIChat, ActionID: "msg:3", Started: true})
	if err != nil || r.Charged != 5 || r.Debt != 10 || r.Available != 0 {
		t.Fatalf("started at 5 tokens: %+v %v", r, err)
	}
	// the next tokens added repay it first
	h.grantTokens(tid, 100)
	if b := h.bal(tid); b.Available != 90 || b.Debt != 0 || b.Left != 90 {
		t.Fatalf("after the grant %+v", b)
	}
	if rows := h.ledgerRows(tid, LedgerConsume, actionOverdraft); len(rows) != 1 || rows[0].Tokens != -10 {
		t.Fatalf("repayment rows %+v", rows)
	}
	// shadow: metered and shown, never refused; the refusal that enforce would make is recorded
	h.tokenMode(&tid, contracts.TokenModeShadow)
	r, err = h.charge(tid, contracts.ActionAIChat, "msg:4", 10)
	if err != nil || !r.WouldRefuse || r.Charged != 90 || r.Available != 0 || r.Mode != contracts.TokenModeShadow {
		t.Fatalf("shadow beyond the balance %+v %v", r, err)
	}
	if rows := h.ledgerRows(tid, LedgerWouldRefuse, ""); len(rows) != 1 || rows[0].Tokens != -60 {
		t.Fatalf("would_refuse rows %+v", rows)
	}
	h.checkLedger(tid)
	if n := h.auditCount("billing.tokens.granted"); n != 1 {
		t.Fatalf("grant audits %d", n)
	}
	if got := count(h.events(tid), EventTokensGranted); got != 3 { // two free starts and the grant
		t.Fatalf("granted events %d", got)
	}
}

// A debt repaid in parts from the same bucket (review 2026-12-11, S1): reservations hold part of a bucket, so a
// repayment can be partial while the bucket it drew from still has tokens; the next repayment takes from the same bucket
// first. BUG: every repayment of one debt from one bucket had the same ledger key (consume, overdraft, debt id, bucket),
// so the second one hit the unique index and its whole transaction rolled back: releases, settles, the hold sweep, ops
// grants and pack payments (grantBucket repays debts) failed for the workspace from then on.
func TestTokensDebtRepaidInPartsFromTheSameBucket(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 400) // bucket A
	tok := h.tokens()
	wa := contracts.ActionWhatsAppMarketing
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:1", Units: 2}); err != nil { // holds 224 of A
		t.Fatal(err)
	}
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:2", Units: 1}); err != nil { // holds 112 of A
		t.Fatal(err)
	}
	r, err := tok.Charge(h.ctx, tid, contracts.TokenCharge{Action: contracts.ActionAIChat, ActionID: "msg:big", Units: 20, Started: true})
	if err != nil || r.Charged != 64 || r.Debt != 236 {
		t.Fatalf("started beyond the balance %+v %v", r, err)
	}
	// the first repayment is partial: 112 tokens freed, 236 owed; A keeps 224 (still held by bc:1)
	if r, err := tok.Release(h.ctx, tid, wa, "bc:2"); err != nil || r.FailOpen {
		t.Fatalf("release %+v %v", r, err)
	}
	if b := h.bal(tid); b.Debt != 124 || b.Left != 224 || b.Held != 224 {
		t.Fatalf("after the first repayment %+v", b)
	}
	// a pack is paid: its grant repays the rest of the debt, from A first (grants are spent before packs)
	op, err := h.s.tokenOpFor(h.ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	pack := Bucket{ID: uuid.New(), TenantID: tid, Source: SourcePack, Pack: "pack_1k", TokensGranted: 1_000, ValueMinor: 9_000, Currency: "BDT",
		Holder: contracts.HolderLumetrix, Account: contracts.AccountBkash, ExpiresAt: h.env.Clock.Now().AddDate(0, 0, 365)}
	if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error { _, err := h.s.grantBucket(h.ctx, tx, op, pack); return err }); err != nil {
		t.Fatalf("a pack payment after a partial repayment: %v", err)
	}
	if b := h.bal(tid); b.Debt != 0 || b.Left != 1_100 || b.Available != 876 {
		t.Fatalf("after the pack %+v", b)
	}
	// and the workspace's other token operations keep working: the broadcast settles from A and the pack
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: wa, ActionID: "bc:1", Units: 2}); err != nil || r.FailOpen || r.Charged != 224 {
		t.Fatalf("settle %+v %v", r, err)
	}
	var repaid int64
	rows := h.ledgerRows(tid, LedgerConsume, actionOverdraft)
	for _, row := range rows {
		repaid += -row.Tokens
	}
	if len(rows) != 2 || repaid != 236 {
		t.Fatalf("two repayments of 236 in all: %+v", rows)
	}
	if b := h.bal(tid); b.Available != 876 || b.Held != 0 || b.Debt != 0 {
		t.Fatalf("final balance %+v", b)
	}
	h.checkLedger(tid)
}

// An action charged in one step and later settled under the same id (an AI chat metered before closer held its chats,
// whose turn is retried after the change) is charged once: the settle replays the charge (review 2026-12-11).
func TestTokensSettleAfterAChargeOfTheSameActionIsAReplay(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 100)
	h.mustCharge(tid, contracts.ActionAIChat, "msg:old", 1)
	r, err := h.tokens().Settle(h.ctx, tid, contracts.TokenSettle{Action: contracts.ActionAIChat, ActionID: "msg:old", Units: 1})
	if err != nil || !r.Replayed || r.Charged != 15 || h.bal(tid).Available != 85 {
		t.Fatalf("settle after a charge %+v %v; balance %+v", r, err, h.bal(tid))
	}
	h.checkLedger(tid)
}

func TestTokensModesAndKillSwitches(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	r := h.mustCharge(tid, contracts.ActionAIChat, "msg:off", 1)
	if r.Metered || r.Reason != contracts.TokenReasonModeOff {
		t.Fatalf("off by default: %+v", r)
	}
	h.tokenMode(nil, contracts.TokenModeEnforce, map[string]any{"unmetered_actions": []any{"whatsapp_utility"}})
	if r := h.mustCharge(tid, contracts.ActionWhatsAppUtility, "wa:1", 1); r.Metered || r.Reason != contracts.TokenReasonUnmetered {
		t.Fatalf("kill list %+v", r)
	}
	if r := h.mustCharge(tid, contracts.ActionSMS, "sms:1", 1); r.Metered || r.Reason != contracts.TokenReasonComingSoon {
		t.Fatalf("coming soon %+v", r)
	}
	h.setFlag(&tid, flagMeterPrefix+contracts.ActionAIChat, false)
	if r := h.mustCharge(tid, contracts.ActionAIChat, "msg:flag", 1); r.Metered || r.Reason != contracts.TokenReasonUnmetered {
		t.Fatalf("per-action flag %+v", r)
	}
	h.setFlag(&tid, flagMeterPrefix+contracts.ActionAIChat, true)
	h.setFlag(nil, FlagTokensMetering, false)
	if r := h.mustCharge(tid, contracts.ActionAIChat, "msg:kill", 1); r.Metered || r.Reason != contracts.TokenReasonMeteringPaused {
		t.Fatalf("kill switch %+v", r)
	}
	h.setFlag(nil, FlagTokensMetering, true)
	if r := h.mustCharge(tid, contracts.ActionAIChat, "msg:on", 1); !r.Metered || r.Charged != 15 {
		t.Fatalf("metered again %+v", r)
	}
	if _, err := h.charge(tid, "teleport", "x:1", 1); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("an unknown action is the caller's error: %v", err)
	}
}

func TestTokensSpendingOrderExpiryAndBreakage(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	// plan tokens roll over since D-1131 (TestTokensPlanRollover); this test checks expiry and breakage without it
	h.setSettings(map[string]any{"pricing": map[string]any{"buckets": map[string]any{"plan_rollover": map[string]any{"enabled": false}}}})
	start := h.env.Clock.Now()
	h.mustCharge(tid, contracts.ActionAIChat, "warm", 1) // free starts: 1,985 left
	h.grantTokens(tid, 100)
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": []string{"keeper"}, "reason": "pilot shop"}); err != nil {
		t.Fatal(err)
	}
	// a paid pack bucket (as a paid invoice creates it): 1,000 tokens worth Tk 90 net
	op, err := h.s.tokenOpFor(h.ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	pack := Bucket{ID: uuid.New(), TenantID: tid, Source: SourcePack, Pack: "pack_1k", TokensGranted: 1_000, ValueMinor: 9_000, Currency: "BDT",
		Holder: contracts.HolderLumetrix, Account: contracts.AccountBkash, ExpiresAt: start.AddDate(0, 0, 365)}
	if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error { _, err := h.s.grantBucket(h.ctx, tx, op, pack); return err }); err != nil {
		t.Fatal(err)
	}
	if b := h.bal(tid); b.Available != 1_985+100+16_500+1_000 {
		t.Fatalf("balance %+v", b)
	}
	left := func() map[string]int64 {
		out := map[string]int64{}
		for _, b := range h.bucketsOf(tid) {
			out[b.Source] += b.TokensLeft
		}
		return out
	}
	h.mustCharge(tid, contracts.ActionAIChat, "a", 133) // 1,995: the free starts (1,985), then 10 of the grant
	if l := left(); l[SourceFreeStart] != 0 || l[SourceGrant] != 90 || l[SourcePlan] != 16_500 || l[SourcePack] != 1_000 {
		t.Fatalf("free start first, then grants: %v", l)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "b", 7) // 105: the grant's 90, then 15 of the plan
	if l := left(); l[SourceGrant] != 0 || l[SourcePlan] != 16_485 || l[SourcePack] != 1_000 {
		t.Fatalf("then the plan, packs last: %v", l)
	}
	// the plan's tokens end with their period (rollover off here); breakage only for paid buckets
	h.env.Clock.Set(start.AddDate(0, 1, 0).Add(time.Hour))
	if err := h.s.runTokensExpireJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if l := left(); l[SourcePlan] != 0 || l[SourcePack] != 1_000 {
		t.Fatalf("after the period: %v", l)
	}
	r := h.mustCharge(tid, contracts.ActionAIChat, "c", 1)
	exp := h.ledgerRows(tid, LedgerExpire, "")
	if r.Charged != 15 || len(exp) == 0 || exp[len(exp)-1].ValueMinor != 0 {
		t.Fatalf("pack spent %+v; expiries %+v", r, exp)
	}
	used := h.ledgerRows(tid, LedgerConsume, "")
	if v := used[len(used)-1].ValueMinor; v != 9_000-(985*9_000)/1_000 {
		t.Fatalf("usage revenue at the pack's value per token: %d", v)
	}
	h.env.Clock.Set(start.AddDate(0, 0, 366))
	if err := h.s.runTokensExpireJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	rep := h.revenueBetween(start.Add(-time.Hour), start.AddDate(0, 0, 367))
	if len(rep.Tokens.Rows) != 1 {
		t.Fatalf("token revenue rows %+v", rep.Tokens.Rows)
	}
	row := rep.Tokens.Rows[0]
	if row.Holder != contracts.HolderLumetrix || row.Account != contracts.AccountBkash || row.DeferredInMinor != 9_000 ||
		row.UsageRevenueMinor+row.BreakageMinor != 9_000 || row.BreakageMinor != (985*9_000)/1_000 || row.LiabilityMinor != 0 {
		t.Fatalf("revenue %+v", row)
	}
	mid := h.revenueBetween(start.Add(-time.Hour), start.AddDate(0, 1, 2))
	if mid.Tokens.Rows[0].LiabilityMinor != 9_000-mid.Tokens.Rows[0].UsageRevenueMinor {
		t.Fatalf("liability before expiry %+v", mid.Tokens.Rows[0])
	}
	if len(rep.Tokens.Promotional) == 0 {
		t.Fatal("free start, grants and plan tokens are promotional")
	}
	if got := count(h.events(tid), EventTokensExpired); got < 2 {
		t.Fatalf("expired events %d", got)
	}
	h.checkLedger(tid)
}

func TestTokensConcurrentChargesNeverSpendATokenTwice(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 100)
	var wg sync.WaitGroup
	results := make([]contracts.TokenResult, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = h.charge(tid, contracts.ActionAIChat, "msg:same", 1)
		}(i)
	}
	wg.Wait()
	if b := h.bal(tid); b.Available != 85 {
		t.Fatalf("the same action from 8 goroutines charges once: %+v", b)
	}
	var ok, refused int
	var mu sync.Mutex
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := h.charge(tid, contracts.ActionAIChat, fmt.Sprintf("msg:%d", i), 1)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case contracts.IsTokensExhausted(err):
				refused++
			default:
				t.Errorf("charge: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 || refused != 7 {
		t.Fatalf("85 tokens pay 5 chats of 15: ok %d refused %d", ok, refused)
	}
	if b := h.bal(tid); b.Available != 10 || b.Left != 10 {
		t.Fatalf("balance %+v", b)
	}
	h.checkLedger(tid)
}

func TestTokensReservations(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 500)
	tok := h.tokens()
	wa := contracts.ActionWhatsAppMarketing
	r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:1", Units: 3})
	if err != nil || r.Held != 336 || r.Available != 164 {
		t.Fatalf("reserve %+v %v", r, err)
	}
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:2", Units: 2}); !contracts.IsTokensExhausted(err) {
		t.Fatalf("a broadcast is never half-sent: %v", err)
	}
	if r, _ := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:1", Units: 3}); !r.Replayed || r.Held != 336 {
		t.Fatalf("replayed reserve %+v", r)
	}
	r, err = tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: wa, ActionID: "bc:1", Units: 2})
	if err != nil || r.Charged != 224 || r.Available != 276 {
		t.Fatalf("settle 2 of 3 %+v %v", r, err)
	}
	if r, _ := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: wa, ActionID: "bc:1", Units: 2}); !r.Replayed || r.Charged != 224 {
		t.Fatalf("replayed settle %+v", r)
	}
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:3", Units: 1}); err != nil {
		t.Fatal(err)
	}
	if r, err := tok.Release(h.ctx, tid, wa, "bc:3"); err != nil || r.Available != 276 {
		t.Fatalf("release %+v %v", r, err)
	}
	if r, _ := tok.Release(h.ctx, tid, wa, "bc:3"); !r.Replayed {
		t.Fatalf("replayed release %+v", r)
	}
	// a hold that is never settled is released by the sweeper
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: wa, ActionID: "bc:4", Units: 1, TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if b := h.bal(tid); b.Held != 112 || b.Available != 164 {
		t.Fatalf("held %+v", b)
	}
	h.env.Clock.Set(h.env.Clock.Now().Add(2 * time.Minute))
	if err := h.s.runTokensSweepJob(h.ctx, jobs.Job{}); err != nil {
		t.Fatal(err)
	}
	if b := h.bal(tid); b.Held != 0 || b.Available != 276 {
		t.Fatalf("after the sweep %+v", b)
	}
	// settling after the hold expired: the action happened, it is charged
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: wa, ActionID: "bc:4", Units: 1}); err != nil || r.Charged != 112 {
		t.Fatalf("late settle %+v %v", r, err)
	}
	// more than the balance, never reserved: the overdraft is bounded by this action and repaid later
	r, err = tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: wa, ActionID: "bc:5", Units: 2})
	if err != nil || r.Charged != 164 || r.Debt != 60 || r.Available != 0 {
		t.Fatalf("settle beyond the balance %+v %v", r, err)
	}
	h.checkLedger(tid)
}

func TestTokensRLSIsolationAndAppendOnlyLedger(t *testing.T) {
	h := newHarness(t)
	a, b := h.tenant("BD", "BDT"), h.tenant("AU", "AUD")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.mustCharge(a, contracts.ActionAIChat, "msg:a", 1)
	h.mustCharge(b, contracts.ActionAIChat, "msg:b", 1)
	if _, err := h.tokens().Reserve(h.ctx, a, contracts.TokenCharge{Action: contracts.ActionWhatsAppMarketing, ActionID: "bc:a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runAs("op-ana", ActionGrantTokens, &a, map[string]any{"tokens": 60_000, "kind": "pilot", "reason": "pilot shop"}); err != nil {
		t.Fatal(err)
	}
	tables := []string{"workspace_tiers", "token_buckets", "token_ledger", "token_reservations", "token_grant_requests"}
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		for _, tbl := range tables {
			var rls, forced bool
			if err := tx.QueryRow(h.ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = ('billing.' || $1)::regclass`, tbl).
				Scan(&rls, &forced); err != nil {
				return err
			}
			if !rls || !forced {
				return fmt.Errorf("billing.%s: rls %v forced %v", tbl, rls, forced)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// workspace b sees none of a's rows, and cannot write rows for a
	err = h.env.DB.InTenantReadTx(h.ctx, b, func(tx pgx.Tx) error {
		for _, tbl := range tables {
			var n int
			if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM billing.`+tbl+` WHERE tenant_id = $1`, a).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return fmt.Errorf("billing.%s: workspace b sees %d rows of a", tbl, n)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.env.DB.InTenantTx(h.ctx, b, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO billing.token_buckets (id, tenant_id, source, tokens_granted, tokens_left, expires_at, created_by,
			created_at, updated_at) VALUES ($1, $2, 'grant', 1000000, 1000000, now() + interval '1 day', 'x', now(), now())`, uuid.New(), a)
		return err
	})
	if err == nil {
		t.Fatal("a workspace wrote a bucket for another")
	}
	if ba, bb := h.bal(a), h.bal(b); ba.Available == bb.Available || bb.Held != 0 {
		t.Fatalf("balances are per workspace: a %+v b %+v", ba, bb)
	}
	// the ledger is append-only for the application (even a platform transaction marked as a purge)
	for _, stmt := range []string{`UPDATE billing.token_ledger SET tokens = tokens + 1 WHERE tenant_id = $1`,
		`DELETE FROM billing.token_ledger WHERE tenant_id = $1`} {
		err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(h.ctx, `SELECT set_config('owletly.purge_tenant', $1, true)`, a.String()); err != nil {
				return err
			}
			_, err := tx.Exec(h.ctx, stmt, a)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// only the owner's marked whole-workspace purge (devprune, alpha graduation) deletes a workspace's rows
	owner, err := pgx.Connect(h.ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(h.ctx)
	if _, err := owner.Exec(h.ctx, `DELETE FROM billing.token_ledger WHERE tenant_id = $1`, a); err == nil {
		t.Fatal("the owner deleted ledger rows without marking a purge")
	}
	tx, err := owner.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(h.ctx) }()
	if _, err := tx.Exec(h.ctx, `SELECT set_config('owletly.purge_tenant', $1, true)`, a.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(h.ctx, `UPDATE billing.token_ledger SET tokens = 0 WHERE tenant_id = $1`, a); err == nil {
		t.Fatal("a purge never updates the ledger")
	}
	if _, err := tx.Exec(h.ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	tx, err = owner.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(h.ctx, `SELECT set_config('owletly.purge_tenant', $1, true)`, a.String()); err != nil {
		t.Fatal(err)
	}
	if tag, err := tx.Exec(h.ctx, `DELETE FROM billing.token_ledger WHERE tenant_id = $1`, a); err != nil || tag.RowsAffected() == 0 {
		t.Fatalf("the marked purge: %v", err)
	}
	if _, err := tx.Exec(h.ctx, `DELETE FROM billing.token_ledger WHERE tenant_id = $1`, b); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("a purge of a never deletes b's rows: %v", err)
	}
	_ = tx.Rollback(h.ctx)
}
