package billing

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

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
