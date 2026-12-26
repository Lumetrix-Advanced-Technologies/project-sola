package billing

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The founders' fix of 2026-12-12 (ADR-0027 §2): a customer conversation is an AUTO-REPLY (rules and templates, no AI
// model: 3 tokens) or an AI CHAT (an AI model wrote a reply: 15 tokens), charged at the highest type used in it, never
// both. closer holds each turn under its own id ("turn:…") and settles it to the conversation ("msg:…") as the type its
// reply was. BUG before: every agent conversation was charged as an AI chat (15 tokens), templates included, and a
// conversation charged both actions would have cost 18.

// convTokens sums what a conversation's charge rows took (consume, settle and debt rows under its action id).
func (h *harness) convTokens(tid uuid.UUID, actionID string) (total int64, byAction map[string]int64) {
	h.t.Helper()
	byAction = map[string]int64{}
	must.NoErr(h.t, h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT action, coalesce(-sum(tokens), 0) FROM billing.token_ledger WHERE tenant_id = $1 AND action_id = $2
			AND kind IN ('consume', 'settle', 'debt') GROUP BY action`, tid, actionID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a string
			var n int64
			if err := rows.Scan(&a, &n); err != nil {
				return err
			}
			byAction[a] = n
			total += n
		}
		return rows.Err()
	}))
	return total, byAction
}

func TestTokensConversationChargedAtTheHighestTypeNeverBoth(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 100)
	tok := h.tokens()
	chat, auto := contracts.ActionAIChat, contracts.ActionAutoReply

	// a turn that may use the model holds an AI chat under its own id while it runs …
	r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:c1", HoldID: "turn:c1", Units: 1})
	if err != nil || r.Held != 15 || r.Available != 85 || r.Billed != "" {
		t.Fatalf("hold %+v %v", r, err)
	}
	// … and its templates answered: the conversation is an auto-reply (3), never an AI chat; the hold is freed
	r, err = tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: auto, ActionID: "msg:c1", HoldAction: chat, HoldID: "turn:c1"})
	if err != nil || r.Charged != 3 || r.Billed != auto || r.Available != 97 {
		t.Fatalf("template-only turn %+v %v", r, err)
	}
	if b := h.bal(tid); b.Held != 0 || b.Available != 97 {
		t.Fatalf("the hold is freed: %+v", b)
	}
	if total, _ := h.convTokens(tid, "msg:c1"); total != 3 {
		t.Fatalf("a conversation answered by templates costs 3, never 15: %d", total)
	}

	// the model answers later in the same conversation: the upgrade holds and charges only the difference
	r, err = tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:c1", HoldID: "turn:c1b", Units: 1})
	if err != nil || r.Held != 12 || r.Tokens != 12 || r.Billed != auto {
		t.Fatalf("upgrade hold %+v %v", r, err)
	}
	r, err = tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: chat, ActionID: "msg:c1", HoldAction: chat, HoldID: "turn:c1b"})
	if err != nil || r.Charged != 12 || r.Billed != chat || r.Available != 85 {
		t.Fatalf("upgrade %+v %v", r, err)
	}
	if total, by := h.convTokens(tid, "msg:c1"); total != 15 || by[auto] != 3 || by[chat] != 12 {
		t.Fatalf("an upgraded conversation totals 15, never 18: %d %v", total, by)
	}
	up := h.ledgerRows(tid, LedgerSettle, chat)
	if len(up) != 1 || up[0].ActionID != "msg:c1" || up[0].Reason != "upgrade from auto_reply" {
		t.Fatalf("the upgrade row %+v", up)
	}

	// replays and later auto-replies of the conversation never charge it again
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: chat, ActionID: "msg:c1", HoldAction: chat, HoldID: "turn:c1b"}); err != nil ||
		!r.Replayed || r.Available != 85 {
		t.Fatalf("a retried upgrade %+v %v", r, err)
	}
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: auto, ActionID: "msg:c1", HoldAction: auto, HoldID: "turn:c1c"}); err != nil ||
		!r.Replayed || r.Billed != chat || r.Available != 85 { // replays the auto-reply's first 3, adds nothing
		t.Fatalf("an auto-reply of an AI chat %+v %v", r, err)
	}
	if r, err := h.charge(tid, chat, "msg:c1", 1); err != nil || !r.Replayed || r.Available != 85 {
		t.Fatalf("a charge of the same AI chat %+v %v", r, err)
	}
	for _, a := range contracts.ConversationActions {
		r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: a, ActionID: "msg:c1", HoldID: "turn:c1d-" + a, Units: 1})
		if err != nil || !r.Replayed || r.Held != 0 || r.Billed != chat {
			t.Fatalf("a hold of %s in a paid AI chat %+v %v", a, r, err)
		}
	}
	if b := h.bal(tid); b.Available != 85 || b.Held != 0 {
		t.Fatalf("balance %+v", b)
	}

	// an AI chat from the start: an auto-reply in it later costs nothing
	h.mustCharge(tid, chat, "msg:c2", 1)
	if r := h.mustCharge(tid, auto, "msg:c2", 1); !r.Replayed || r.Charged != 0 || r.Billed != chat || r.Available != 70 {
		t.Fatalf("an auto-reply in an AI chat %+v", r)
	}
	// a conversation answered only by templates stays an auto-reply
	if r := h.mustCharge(tid, auto, "msg:c3", 1); r.Charged != 3 || r.Billed != auto || r.Available != 67 {
		t.Fatalf("an auto-reply %+v", r)
	}

	// billing history: per conversation, once, under what it is billed as
	usage := testkit.JSON[TokenUsageView](t, h.do("GET", "/v1/billing/tokens/usage", h.token(tid), nil))
	got := map[string]ActionUsage{}
	for _, u := range usage.Totals {
		got[u.Action] = u
	}
	if got[chat].Count != 2 || got[chat].Tokens != 30 || got[auto].Count != 1 || got[auto].Tokens != 3 || len(got) != 2 {
		t.Fatalf("usage: AI chats c1 and c2 (30 tokens), the auto-reply c3 (3): %+v", usage.Totals)
	}
	st := testkit.JSON[TokenStatement](t, h.do("GET", "/v1/billing/tokens/statement", h.token(tid), nil))
	seen := map[string]int{}
	for _, row := range st.Rows {
		if row.Kind != LedgerConsume && row.Kind != LedgerSettle {
			continue
		}
		want := map[string]string{"msg:c1": chat, "msg:c2": chat, "msg:c3": auto}[row.ActionID]
		if want == "" {
			continue
		}
		seen[row.ActionID]++
		if row.Billed != want || row.Upgrade != (row.ActionID == "msg:c1" && row.Action == chat) {
			t.Fatalf("statement row %+v: billed %q (want %q)", row, row.Billed, want)
		}
	}
	if seen["msg:c1"] != 2 || seen["msg:c2"] != 1 || seen["msg:c3"] != 1 {
		t.Fatalf("statement rows %v", seen)
	}
	view := testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	for _, u := range view.Last30Days {
		if u.Action == chat && (u.Count != 2 || u.Tokens != 30) || u.Action == auto && (u.Count != 1 || u.Tokens != 3) {
			t.Fatalf("last 30 days %+v", view.Last30Days)
		}
	}
	h.checkLedger(tid)
}

// At a low balance (enforce) an upgrade needs only the difference, and an AI chat that cannot be paid leaves room for an
// auto-reply: closer then answers with templates (ADR-0027 §5, "never block order taking").
func TestTokensConversationHoldsOnlyWhatItHasNotPaid(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 15)
	tok := h.tokens()
	chat, auto := contracts.ActionAIChat, contracts.ActionAutoReply
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: auto, ActionID: "msg:u1", HoldAction: auto, HoldID: "turn:u1"}); err != nil ||
		r.Charged != 3 || r.Available != 12 {
		t.Fatalf("auto-reply %+v %v", r, err)
	}
	// 12 tokens pay the upgrade (15 − 3), not a new AI chat
	if r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:u1", HoldID: "turn:u1b", Units: 1}); err != nil ||
		r.Held != 12 || r.Available != 0 {
		t.Fatalf("upgrade hold at 12 tokens %+v %v", r, err)
	}
	if _, err := tok.Release(h.ctx, tid, chat, "turn:u1b"); err != nil {
		t.Fatal(err)
	}
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:u2", HoldID: "turn:u2", Units: 1}); !contracts.IsTokensExhausted(err) {
		t.Fatalf("a new AI chat at 12 tokens: %v", err)
	}
	r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: auto, ActionID: "msg:u2", HoldID: "turn:u2", Units: 1})
	if err != nil || r.Held != 3 || r.Available != 9 {
		t.Fatalf("an auto-reply instead %+v %v", r, err)
	}
	if r, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: auto, ActionID: "msg:u2", HoldAction: auto, HoldID: "turn:u2"}); err != nil ||
		r.Charged != 3 || r.Available != 9 {
		t.Fatalf("settle the auto-reply %+v %v", r, err)
	}
	// 9 tokens cannot pay an upgrade (12): the conversation stays an auto-reply
	if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:u2", HoldID: "turn:u2b", Units: 1}); !contracts.IsTokensExhausted(err) {
		t.Fatalf("an upgrade at 9 tokens: %v", err)
	}
	if total, _ := h.convTokens(tid, "msg:u2"); total != 3 {
		t.Fatalf("u2 %d", total)
	}
	// an operator stopped metering auto-replies: a turn that held an AI chat and was answered by templates charges
	// nothing and its hold is freed at once (not when it expires)
	h.setFlag(&tid, flagMeterPrefix+auto, false)
	h.grantTokens(tid, 15)
	if r, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:u3", HoldID: "turn:u3", Units: 1}); err != nil || r.Held != 15 {
		t.Fatalf("hold %+v %v", r, err)
	}
	r, err = tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: auto, ActionID: "msg:u3", HoldAction: chat, HoldID: "turn:u3"})
	if err != nil || r.Metered || r.Reason != contracts.TokenReasonUnmetered {
		t.Fatalf("an unmetered auto-reply %+v %v", r, err)
	}
	if b := h.bal(tid); b.Held != 0 || b.Available != 24 {
		t.Fatalf("the AI-chat hold is freed: %+v", b)
	}
	h.checkLedger(tid)
}

// Concurrency: turns of one conversation upgrading it at once (a retried turn, an operator's reprocess) charge the
// difference once; an auto-reply racing an AI chat on a fresh conversation totals 15 whichever comes first.
func TestTokensConcurrentConversationUpgradesChargeTheDifferenceOnce(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeEnforce)
	h.emptyFreeStart(tid)
	h.grantTokens(tid, 200)
	tok := h.tokens()
	chat, auto := contracts.ActionAIChat, contracts.ActionAutoReply
	h.mustCharge(tid, auto, "msg:cc", 1)
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			hold := fmt.Sprintf("turn:cc%d", i)
			if _, err := tok.Reserve(h.ctx, tid, contracts.TokenCharge{Action: chat, ActionID: "msg:cc", HoldID: hold, Units: 1}); err != nil {
				errs <- err
				return
			}
			if _, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: chat, ActionID: "msg:cc", HoldAction: chat, HoldID: hold}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a := auto
			if i%2 == 1 {
				a = chat
			}
			hold := fmt.Sprintf("turn:race%d", i)
			if _, err := tok.Settle(h.ctx, tid, contracts.TokenSettle{Action: a, ActionID: "msg:race", HoldAction: a, HoldID: hold}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if total, by := h.convTokens(tid, "msg:cc"); total != 15 || by[chat] != 12 {
		t.Fatalf("8 parallel upgrades: %d %v", total, by)
	}
	if total, by := h.convTokens(tid, "msg:race"); total != 15 {
		t.Fatalf("an auto-reply racing an AI chat: %d %v", total, by)
	}
	if b := h.bal(tid); b.Available != 170 || b.Held != 0 {
		t.Fatalf("balance after 2 conversations of 15: %+v", b)
	}
	if rows := h.ledgerRows(tid, LedgerSettle, chat); !slices2(rows, func(e LedgerEntry) bool {
		return e.ActionID != "msg:cc" || strings.HasPrefix(e.Reason, reasonUpgradePrefix)
	}) {
		t.Fatalf("upgrade rows %+v", rows)
	}
	h.checkLedger(tid)
}

func slices2(rows []LedgerEntry, ok func(LedgerEntry) bool) bool {
	for _, r := range rows {
		if !ok(r) {
			return false
		}
	}
	return true
}
