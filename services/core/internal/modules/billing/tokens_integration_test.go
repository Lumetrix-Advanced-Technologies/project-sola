package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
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

func TestTokensAPIRolesPackPurchaseAndRefund(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.tokenMode(nil, contracts.TokenModeShadow)
	for _, role := range []string{rbac.Owner, rbac.Admin, rbac.Accountant} {
		testkit.Status(t, h.do("GET", "/v1/billing/tokens", h.token(tid, role), nil), 200)
	}
	for _, role := range []string{rbac.Sales, rbac.Viewer} {
		testkit.Status(t, h.do("GET", "/v1/billing/tokens", h.token(tid, role), nil), 403)
	}
	testkit.Status(t, h.do("POST", "/v1/billing/tokens/packs/pack_1k/checkout", h.token(tid, rbac.Admin), nil), 403)
	testkit.Status(t, h.do("POST", "/v1/billing/tokens/packs/pack_9k/checkout", h.token(tid), nil), 404)

	rec := h.do("POST", "/v1/billing/tokens/packs/pack_5k/checkout", h.token(tid), map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[PackCheckoutResult](t, rec)
	inv := res.Invoice
	if inv.Kind != KindTokens || inv.AmountMinor != 47_500 || inv.Currency != "BDT" || inv.LegalIssuer.Name != "Lumetrix · Owletly team" ||
		res.NextAction.Type != NextRedirect || inv.TaxMinor <= 0 || inv.NetMinor+inv.TaxMinor != inv.AmountMinor {
		t.Fatalf("pack invoice %+v next %+v", inv, res.NextAction)
	}
	// a second click reuses the open invoice
	rec = h.do("POST", "/v1/billing/tokens/packs/pack_5k/checkout", h.token(tid), map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	again := testkit.JSON[PackCheckoutResult](t, rec)
	if again.Invoice.ID != inv.ID {
		t.Fatal("a second checkout of the same pack opened a second invoice")
	}
	h.complete(payment.NameNagad, again.NextAction.URL, payment.OutcomeApprove)
	var pack Bucket
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourcePack {
			pack = b
		}
	}
	if pack.TokensGranted != 5_000 || pack.ValueMinor != inv.NetMinor || pack.Account != contracts.AccountNagad || pack.Holder != contracts.HolderLumetrix ||
		!pack.ExpiresAt.Equal(h.env.Clock.Now().AddDate(0, 0, 365)) {
		t.Fatalf("pack bucket %+v (invoice net %d)", pack, inv.NetMinor)
	}
	if got := h.sub(tid); got.Status != StatusTrialing {
		t.Fatalf("a pack never changes the subscription: %+v", got)
	}
	if len(h.notices(tid, "tokens_added")) != 1 {
		t.Fatal("owner notice")
	}
	h.mustCharge(tid, contracts.ActionAIChat, "msg:1", 140) // 2,100: the free starts (2,000), then 100 of the pack
	view := testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	if view.Balance.Available != 4_900 || len(view.Packs) != 6 || len(view.Tiers) == 0 || view.Mode != contracts.TokenModeShadow {
		t.Fatalf("tokens view %+v", view)
	}
	if len(view.Last30Days) != 1 || view.Last30Days[0].Action != contracts.ActionAIChat || view.Last30Days[0].Tokens != 2_100 {
		t.Fatalf("last 30 days %+v", view.Last30Days)
	}
	usage := testkit.JSON[TokenUsageView](t, h.do("GET", "/v1/billing/tokens/usage", h.token(tid, rbac.Accountant), nil))
	if usage.Timezone != "Asia/Dhaka" || len(usage.Days) != 1 || usage.Days[0].Count != 1 {
		t.Fatalf("usage %+v", usage)
	}
	testkit.Status(t, h.do("GET", "/v1/billing/tokens/usage?from=2026-13-01", h.token(tid), nil), 400)
	st := testkit.JSON[TokenStatement](t, h.do("GET", "/v1/billing/tokens/statement", h.token(tid), nil))
	if len(st.Rows) < 4 {
		t.Fatalf("statement %+v", st.Rows)
	}
	// a refund (credit note) of the pack removes its remaining tokens and reverses their deferred revenue
	in, _ := json.Marshal(map[string]any{"invoice_id": inv.ID, "amount_minor": inv.AmountMinor, "reference": "NG-REFUND-1", "reason": "unused pack, 7-day cooling off",
		"off_platform": true})
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in))); err != nil {
		t.Fatal(err)
	}
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourcePack && (b.State != BucketRefunded || b.TokensLeft != 0) {
			t.Fatalf("refunded pack %+v", b)
		}
	}
	rep := h.revenueBetween(h.env.Clock.Now().Add(-time.Hour), h.env.Clock.Now().Add(time.Hour))
	if len(rep.Tokens.Rows) != 1 {
		t.Fatalf("revenue %+v", rep.Tokens)
	}
	row := rep.Tokens.Rows[0]
	if row.Account != contracts.AccountNagad || row.DeferredInMinor != inv.NetMinor || row.LiabilityMinor != 0 ||
		row.UsageRevenueMinor+row.RefundedMinor != inv.NetMinor || row.TokensUsed != 100 {
		t.Fatalf("pack revenue %+v", row)
	}
	h.checkLedger(tid)
}

// A pack refund follows the amount refunded (review 2026-12-11, S3): a partial refund removes the tokens it paid for and
// reverses that much deferred revenue; a refund beyond the tokens' unspent value reverses revenue already recognised
// (usage). BUG: any refund wiped every remaining token, and a full refund after spending left the spent part booked as
// revenue.
func TestTokensPackRefundsFollowTheAmountRefunded(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.tokenMode(nil, contracts.TokenModeShadow)
	rec := h.do("POST", "/v1/billing/tokens/packs/pack_5k/checkout", h.token(tid), map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	co := testkit.JSON[PackCheckoutResult](t, rec)
	inv := co.Invoice
	h.complete(payment.NameNagad, co.NextAction.URL, payment.OutcomeApprove)
	pack := func() Bucket {
		for _, b := range h.bucketsOf(tid) {
			if b.Source == SourcePack {
				return b
			}
		}
		t.Fatal("no pack bucket")
		return Bucket{}
	}
	v, g := pack().ValueMinor, pack().TokensGranted
	h.mustCharge(tid, contracts.ActionAIChat, "msg:1", 140) // the free starts (2,000), then 100 of the pack
	used := pack()
	refund := func(amount int64, ref string) CreditNote {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"invoice_id": inv.ID, "amount_minor": amount, "reference": ref, "reason": "goodwill", "off_platform": true})
		out, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in)))
		if err != nil {
			t.Fatal(err)
		}
		return out.(CreditNote)
	}
	// (a) Tk 100 back: only the tokens it paid for go, with that much deferred revenue
	cn1 := refund(10_000, "NG-REFUND-1")
	removed := cn1.NetMinor * g / v
	after := pack()
	if after.State != BucketOpen || after.TokensLeft != used.TokensLeft-removed || after.ValueLeftMinor != used.ValueLeftMinor-cn1.NetMinor {
		t.Fatalf("partial refund: %d net removes %d tokens; before %+v after %+v", cn1.NetMinor, removed, used, after)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "msg:2", 10) // spending after a partial refund still recognises its value
	now := h.env.Clock.Now()
	rep := h.revenueBetween(now.Add(-time.Hour), now.Add(time.Hour))
	row := rep.Tokens.Rows[0]
	if row.RefundedMinor != cn1.NetMinor || row.RevenueReversedMinor != 0 || row.LiabilityMinor != pack().ValueLeftMinor {
		t.Fatalf("revenue after the partial refund %+v", row)
	}
	// (b) the rest: every remaining token goes; the part already spent is revenue reversed
	cn2 := refund(inv.AmountMinor-10_000, "NG-REFUND-2")
	if p := pack(); p.State != BucketRefunded || p.TokensLeft != 0 || p.ValueLeftMinor != 0 {
		t.Fatalf("fully refunded pack %+v", p)
	}
	rep = h.revenueBetween(now.Add(-time.Hour), now.Add(time.Hour))
	row = rep.Tokens.Rows[0]
	if cn1.NetMinor+cn2.NetMinor != v || row.RefundedMinor+row.RevenueReversedMinor != v || row.LiabilityMinor != 0 ||
		row.RevenueReversedMinor != row.UsageRevenueMinor || row.UsageRevenueMinor <= 0 {
		t.Fatalf("every taka returned: nothing left as revenue or liability %+v", row)
	}
	h.checkLedger(tid)
}

// Token packs are sold only while the workspace's tokens are metered, and with real money only at approved prices
// (review 2026-12-11, S3: BUG: packs could be bought at the unapproved proposal prices, and while nothing was metered,
// so their expiry ran on tokens that could not be used).
func TestTokenPacksAreSoldOnlyMeteredAndAtApprovedPrices(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	checkout := func() *httptest.ResponseRecorder {
		return h.do("POST", "/v1/billing/tokens/packs/pack_1k/checkout", h.token(tid), map[string]any{"provider": "bkash"})
	}
	// tokens.mode off (the default): nothing is metered, nothing is sold
	rec := checkout()
	if rec.Code != 422 || testkit.ProblemCode(rec) != "tokens_not_metered" {
		t.Fatalf("mode off: %d %s", rec.Code, rec.Body.String())
	}
	h.tokenMode(nil, contracts.TokenModeShadow)
	// an operator's price edit makes the catalogue a proposal again (ops.md §9.1)
	proposal := pricingDefaults()
	proposal["status"], proposal["approved_by"], proposal["approved_on"] = CatalogProposal, nil, nil
	h.setSettings(map[string]any{"pricing": proposal})
	rec = checkout() // sandbox money: the proposal prices exercise the flow
	testkit.Status(t, rec, 200)
	open := testkit.JSON[PackCheckoutResult](t, rec).Invoice
	// live money at proposal prices: refused, and the open pack invoice cannot be paid either
	h.s.integrationsLive = func() bool { return true }
	h.setSettings(map[string]any{"mode": ModeLive})
	h.setFlag(nil, FlagLiveMode, true)
	rec = checkout()
	if rec.Code != 422 || testkit.ProblemCode(rec) != "pricing_not_approved" {
		t.Fatalf("live at proposal prices: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do("POST", "/v1/billing/invoices/"+open.ID.String()+"/pay", h.token(tid), map[string]any{"provider": "bkash"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "pricing_not_approved" {
		t.Fatalf("paying an open pack invoice at proposal prices: %d %s", rec.Code, rec.Body.String())
	}
	// the founders' approval (the default since D-1130): on sale with live money
	h.setSettings(map[string]any{"pricing": pricingDefaults()})
	testkit.Status(t, checkout(), 200)
}

// The workspace's own token views name "Owletly team" for an operator's grant or correction and show a neutral reason;
// the operator's identity and internal note stay in ops and the audit log (review 2026-12-11, S4: BUG: the statement
// and the buckets showed every owner, admin and accountant the operator's id, name and internal reason).
func TestTokenViewsHideOperatorsFromTheWorkspace(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.emptyFreeStart(tid)
	opx := audit.Actor{Type: audit.ActorPlatformAdmin, ID: "0b9d4f5e-op", Name: "Rahim Operator"}
	run := func(key string, input map[string]any) any {
		t.Helper()
		b, _ := json.Marshal(input)
		out, err := h.mod.RunAction(audit.WithActor(h.ctx, opx), actionCall(key, &tid, string(b)))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	g := run(ActionGrantTokens, map[string]any{"tokens": 1_000, "kind": "compensation", "reason": "INC-42 outage, internal ticket OPS-7"}).(GrantResult)
	run(ActionAdjustTokens, map[string]any{"bucket_id": g.Bucket.ID, "tokens": -100, "reason": "suspected abuse: clawback per incident INC-42"})
	leaks := func(s string) bool {
		return strings.Contains(s, "Rahim") || strings.Contains(s, "0b9d4f5e") || strings.Contains(s, "platform_admin") || strings.Contains(s, "INC-42")
	}
	for _, role := range []string{rbac.Owner, rbac.Accountant} {
		st := h.do("GET", "/v1/billing/tokens/statement", h.token(tid, role), nil)
		testkit.Status(t, st, 200)
		view := h.do("GET", "/v1/billing/tokens", h.token(tid, role), nil)
		testkit.Status(t, view, 200)
		if leaks(st.Body.String()) || leaks(view.Body.String()) {
			t.Fatalf("%s sees the operator: %s\n%s", role, st.Body.String(), view.Body.String())
		}
		if !strings.Contains(st.Body.String(), "Owletly team") {
			t.Fatalf("the statement names the Owletly team: %s", st.Body.String())
		}
	}
	// ops keeps the raw rows
	raw, _ := json.Marshal(run(ActionTokenStatemnt, map[string]any{}))
	if !strings.Contains(string(raw), "Rahim Operator") || !strings.Contains(string(raw), "INC-42") {
		t.Fatalf("ops statement %s", raw)
	}
}

func TestTokensOpsGrantsNeedASecondApproverAboveTheThreshold(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.emptyFreeStart(tid)
	out, err := h.runAs("op-ana", ActionGrantTokens, &tid, map[string]any{"tokens": 60_000, "kind": "compensation", "reason": "INC-0042 outage"})
	if err != nil {
		t.Fatal(err)
	}
	g := out.(GrantResult)
	if g.Status != "pending_approval" || g.Request == nil || h.bal(tid).Available != 0 {
		t.Fatalf("above 50,000 the grant waits %+v", g)
	}
	if _, err := h.runAs("op-ana", ActionApproveGrant, &tid, map[string]any{"request_id": g.Request.ID, "decision": "approve"}); apperr.From(err).Code != "second_approver_required" {
		t.Fatalf("self-approval: %v", err)
	}
	list, err := h.runAs("op-bo", ActionListGrants, nil, map[string]any{})
	if err != nil || len(list.([]GrantRequest)) != 1 {
		t.Fatalf("waiting grants %v %v", list, err)
	}
	out, err = h.runAs("op-bo", ActionApproveGrant, &tid, map[string]any{"request_id": g.Request.ID, "decision": "approve", "note": "checked INC-0042"})
	if err != nil || out.(GrantResult).Status != "granted" || h.bal(tid).Available != 60_000 {
		t.Fatalf("second approver %+v %v", out, err)
	}
	if _, err := h.runAs("op-bo", ActionApproveGrant, &tid, map[string]any{"request_id": g.Request.ID, "decision": "approve"}); !apperr.IsConflict(err) {
		t.Fatalf("decided twice: %v", err)
	}
	if h.auditCount("billing.tokens.grant_requested") != 1 || h.auditCount("billing.tokens.grant_approved") != 1 {
		t.Fatal("grants are audited")
	}
	// adjustments: never below zero; a paid pack is refunded, not adjusted
	var grant Bucket
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourceGrant {
			grant = b
		}
	}
	if _, err := h.runAs("op-ana", ActionAdjustTokens, &tid, map[string]any{"bucket_id": grant.ID, "tokens": -60_001, "reason": "typo"}); apperr.From(err).Code != "below_zero" {
		t.Fatalf("below zero: %v", err)
	}
	if _, err := h.runAs("op-ana", ActionAdjustTokens, &tid, map[string]any{"bucket_id": grant.ID, "tokens": -10_000, "reason": "granted too many"}); err != nil {
		t.Fatal(err)
	}
	if b := h.bal(tid); b.Available != 50_000 {
		t.Fatalf("after the correction %+v", b)
	}
	if h.auditCount("billing.tokens.adjusted") < 2 {
		t.Fatal("adjustments are audited")
	}
	h.checkLedger(tid)
}

// Tokens are added only by a grant, under the second-approver threshold, which counts the operators' grants to the
// workspace over the last 24 hours (review 2026-12-11, S2: BUG: billing.adjust_tokens added up to 10,000,000 tokens with
// no second operator, and a big grant split into pieces of 50,000 never needed one).
func TestTokensAdjustmentsOnlyRemoveAndSplitGrantsNeedASecondApprover(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.emptyFreeStart(tid)
	g := h.grantTokens(tid, 30_000)
	if g.Status != "granted" {
		t.Fatalf("first grant %+v", g)
	}
	if _, err := h.runAs("op-ana", ActionAdjustTokens, &tid, map[string]any{"bucket_id": g.Bucket.ID, "tokens": 10_000_000, "reason": "fix"}); err == nil {
		t.Fatal("a positive adjustment added tokens")
	}
	if b := h.bal(tid); b.Available != 30_000 {
		t.Fatalf("balance %+v", b)
	}
	// a second 30,000 within 24 hours: 60,000 in a day is above the 50,000 threshold
	if g := h.grantTokens(tid, 30_000); g.Status != "pending_approval" {
		t.Fatalf("a split grant needs a second approver: %+v", g)
	}
	if b := h.bal(tid); b.Available != 30_000 {
		t.Fatalf("nothing granted while it waits: %+v", b)
	}
	// the next day the window has passed
	h.env.Clock.Set(h.env.Clock.Now().Add(25 * time.Hour))
	if g := h.grantTokens(tid, 30_000); g.Status != "granted" {
		t.Fatalf("a day later %+v", g)
	}
	// the schema itself refuses a positive correction
	for _, a := range tokenActionSpecs() {
		if a.Key == ActionAdjustTokens {
			tok := a.InputSchema["properties"].(map[string]any)["tokens"].(map[string]any)
			if tok["maximum"] != -1 {
				t.Fatalf("adjust_tokens schema %+v", tok)
			}
		}
	}
}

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
