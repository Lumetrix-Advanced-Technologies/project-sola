package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Integration tests of the founders' answers of 2026-12-11 (D-1130 to D-1136): plan tokens roll over once (capped,
// valued from the paid period), an untouched pack is refundable within 3 business days, product tiers are on sale
// through the modular envelope (purchase, upgrade now, downgrade at the period end, renewal), and the alpha still buys
// nothing.

func (h *harness) planBuckets(tid uuid.UUID) (rollover, plan []Bucket) {
	h.t.Helper()
	for _, b := range h.bucketsOf(tid) {
		switch {
		case b.Source != SourcePlan:
		case b.isRollover():
			rollover = append(rollover, b)
		default:
			plan = append(plan, b)
		}
	}
	return rollover, plan
}

func (h *harness) setTiers(tid uuid.UUID, tiers ...string) {
	h.t.Helper()
	if _, err := h.runAs("op-ana", ActionSetTiers, &tid, map[string]any{"tiers": tiers, "reason": "test tiers"}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) expireJob() {
	h.t.Helper()
	if err := h.s.runTokensExpireJob(h.ctx, jobs.Job{}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) grantJob() {
	h.t.Helper()
	if err := h.s.runTokensGrantJob(h.ctx, jobs.Job{}); err != nil {
		h.t.Fatal(err)
	}
}

// D-1131: unused plan tokens carry over ONCE, at most one month's allowance of the plan held, spent first; a plan that
// ended carries nothing. BUG (before): every unused plan token expired at the period end.
func TestTokensPlanRollover(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.tokenMode(nil, contracts.TokenModeShadow)
	h.emptyFreeStart(tid)
	start := h.env.Clock.Now()
	h.setTiers(tid, "keeper")
	h.mustCharge(tid, contracts.ActionAIChat, "p1", 100) // 1,500 of the period's 16,500
	before := h.bal(tid)

	// the period ends: 15,000 carry over into a rollover bucket that ends with the following period
	h.env.Clock.Set(start.AddDate(0, 1, 0).Add(time.Hour))
	h.expireJob()
	roll, plan := h.planBuckets(tid)
	if len(roll) != 1 || roll[0].TokensGranted != 15_000 || roll[0].TokensLeft != 15_000 || !roll[0].ExpiresAt.Equal(start.AddDate(0, 2, 0)) ||
		roll[0].ValueMinor != 0 {
		t.Fatalf("rollover %+v", roll)
	}
	if len(plan) != 1 || plan[0].State != BucketExpired || plan[0].TokensLeft != 0 {
		t.Fatalf("the period's bucket closes empty: %+v", plan)
	}
	if rows := h.ledgerRows(tid, LedgerAdjust, actionRollover); len(rows) != 1 || rows[0].Tokens != -15_000 {
		t.Fatalf("rollover ledger %+v", rows)
	}
	if rows := h.ledgerRows(tid, LedgerExpire, ""); len(rows) != 0 {
		t.Fatalf("nothing expired: %+v", rows)
	}
	if b := h.bal(tid); b.Left != before.Left {
		t.Fatalf("the balance never jumps across the period end: %d → %d", before.Left, b.Left)
	}
	// a retried run carries nothing twice
	h.expireJob()
	if roll, _ := h.planBuckets(tid); len(roll) != 1 {
		t.Fatalf("rolled over twice: %+v", roll)
	}
	// the next period starts; rolled-over tokens are spent first
	h.grantJob()
	h.mustCharge(tid, contracts.ActionAIChat, "p2", 1)
	roll, plan = h.planBuckets(tid)
	open := slices.IndexFunc(plan, func(b Bucket) bool { return b.State == BucketOpen })
	if roll[0].TokensLeft != 15_000-15 || open < 0 || plan[open].TokensLeft != 16_500 {
		t.Fatalf("spent from the rollover first: rollover %+v plan %+v", roll, plan)
	}
	view := testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	if !view.PlanRollover.Enabled || !slices.ContainsFunc(view.Buckets, func(b Bucket) bool { return b.Rollover && b.TokensLeft == 14_985 }) {
		t.Fatalf("the view marks rolled-over tokens: %+v", view.Buckets)
	}

	// the plan moves down to Keeper inside a Keeper Pro period: at its end at most one month of KEEPER carries over;
	// the rollover bucket itself never rolls over again
	h.setTiers(tid, "keeper_pro") // an upgrade inside the period: a prorated top-up
	h.setTiers(tid, "keeper")
	second := start.AddDate(0, 2, 0).Add(2 * time.Hour)
	h.env.Clock.Set(second)
	h.expireJob()
	roll, _ = h.planBuckets(tid)
	var fresh Bucket
	for _, b := range roll {
		if b.State == BucketOpen {
			fresh = b
		}
	}
	if fresh.TokensGranted != 16_500 || !fresh.ExpiresAt.Equal(start.AddDate(0, 3, 0)) {
		t.Fatalf("capped at one month's allowance of the plan held: %+v", roll)
	}
	exp := h.ledgerRows(tid, LedgerExpire, "")
	var expired int64
	for _, r := range exp {
		expired -= r.Tokens
	}
	if expired != 14_985+(16_500+h.topUp(tid)-16_500) {
		t.Fatalf("expired %d (the first rollover's 14,985 and what exceeded the cap)", expired)
	}
	// the plan ends (back to Free start): nothing carries over
	h.grantJob()
	h.setTiers(tid, "keeper_free")
	h.env.Clock.Set(start.AddDate(0, 3, 0).Add(3 * time.Hour))
	h.expireJob()
	for _, b := range h.bucketsOf(tid) {
		if b.isRollover() && b.CreatedAt.After(second) {
			t.Fatalf("a plan that ended carried tokens over: %+v", b)
		}
	}
	h.checkLedger(tid)
}

// topUp is the upgrade top-up the second period got (its plan bucket granted beyond the period's own grant).
func (h *harness) topUp(tid uuid.UUID) int64 {
	h.t.Helper()
	var n int64
	for _, b := range h.bucketsOf(tid) {
		if b.Source == SourcePlan && !b.isRollover() && b.Tier == "keeper_pro" {
			n += b.TokensGranted
		}
	}
	return n
}

// D-1133: an untouched pack is refundable on the owner's request within 3 business days of its purchase (Bangladesh:
// Sunday to Thursday, in Dhaka time); its tokens leave at once and the money goes back to the wallet that paid, with a
// credit note. A used pack, a late request, a second request and other roles are refused.
func TestTokensUntouchedPackRefundWithinThreeBusinessDays(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.tokenMode(nil, contracts.TokenModeShadow)
	buy := func(code string) (Invoice, Bucket) {
		t.Helper()
		rec := h.do("POST", "/v1/billing/tokens/packs/"+code+"/checkout", h.token(tid), map[string]any{"provider": "bkash"})
		testkit.Status(t, rec, 200)
		co := testkit.JSON[PackCheckoutResult](t, rec)
		h.complete(payment.NameBkash, co.NextAction.URL, payment.OutcomeApprove)
		for _, b := range h.bucketsOf(tid) {
			if b.InvoiceID != nil && *b.InvoiceID == co.Invoice.ID {
				inv, err := h.s.readInvoice(h.ctx, tid, co.Invoice.ID)
				if err != nil {
					t.Fatal(err)
				}
				return inv, b
			}
		}
		t.Fatal("no pack bucket")
		return Invoice{}, Bucket{}
	}
	paidAt := h.env.Clock.Now() // Wednesday 18 November 2026, 10:00 Dhaka
	inv, pack := buy("pack_5k")
	// Thursday 19 (1), Sunday 22 (2), Monday 23 (3): in time until Tuesday 24 00:00 Dhaka
	dhaka := loadLocation("Asia/Dhaka")
	deadline := time.Date(2026, 11, 24, 0, 0, 0, 0, dhaka)
	if paidAt.In(dhaka).Weekday() != time.Wednesday {
		t.Fatalf("the harness clock moved: %s", paidAt)
	}
	view := testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	i := slices.IndexFunc(view.Buckets, func(b Bucket) bool { return b.ID == pack.ID })
	if i < 0 || view.Buckets[i].RefundableUntil == nil || !view.Buckets[i].RefundableUntil.Equal(deadline) || view.PackRefundBusinessDays != 3 {
		t.Fatalf("refundable until %+v", view.Buckets)
	}
	path := "/v1/billing/tokens/buckets/" + pack.ID.String() + "/refund"
	testkit.Status(t, h.do("POST", path, h.token(tid, rbac.Admin), nil), 403)
	// Monday 23, 23:00 Dhaka: still in time
	h.env.Clock.Set(time.Date(2026, 11, 23, 23, 0, 0, 0, dhaka))
	rec := h.do("POST", path, h.token(tid), map[string]any{"reason": "bought by mistake"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[PackRefundResult](t, rec)
	if res.Refund.Reason != RefundPackUnused || res.Refund.AmountMinor != inv.AmountMinor || res.Bucket.State != BucketRefunded ||
		res.Bucket.TokensLeft != 0 || !res.Deadline.Equal(deadline) {
		t.Fatalf("refund %+v", res)
	}
	testkit.Status(t, h.do("POST", path, h.token(tid), nil), 409)
	if n := len(h.notices(tid, "refund_due")); n != 1 {
		t.Fatalf("owner told: %d", n)
	}
	// the money goes back to bKash; the credit note follows
	h.runRefunds()
	refs := h.refunds(tid)
	if len(refs) != 1 || refs[0].Status != RefundDone || refs[0].Provider != payment.NameBkash {
		t.Fatalf("refunds %+v", refs)
	}
	var cn []CreditNote
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		var err error
		cn, err = h.s.st.creditNotes(h.ctx, tx, tid, inv.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(cn) != 1 || cn[0].AmountMinor != inv.AmountMinor {
		t.Fatalf("credit note %+v", cn)
	}
	now := h.env.Clock.Now()
	rep := h.revenueBetween(paidAt.Add(-time.Hour), now.Add(time.Hour))
	if len(rep.Tokens.Rows) != 1 || rep.Tokens.Rows[0].DeferredInMinor != inv.NetMinor || rep.Tokens.Rows[0].RefundedMinor != inv.NetMinor ||
		rep.Tokens.Rows[0].LiabilityMinor != 0 || rep.Tokens.Rows[0].RevenueReversedMinor != 0 {
		t.Fatalf("revenue %+v", rep.Tokens.Rows)
	}
	// a pack with a token spent is not refundable on request
	_, used := buy("pack_1k")
	h.mustCharge(tid, contracts.ActionAIChat, "spend", 140) // the free starts (2,000), then 100 of the new pack
	rec = h.do("POST", "/v1/billing/tokens/buckets/"+used.ID.String()+"/refund", h.token(tid), nil)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "pack_used" {
		t.Fatalf("used pack: %d %s", rec.Code, rec.Body.String())
	}
	// an untouched pack after its third business day: too late
	_, late := buy("pack_10k")
	h.env.Clock.Set(h.env.Clock.Now().AddDate(0, 0, 6))
	rec = h.do("POST", "/v1/billing/tokens/buckets/"+late.ID.String()+"/refund", h.token(tid), nil)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_window_passed" {
		t.Fatalf("late: %d %s", rec.Code, rec.Body.String())
	}
	// BUG-0983: the refusal words the window with the singular/plural helper and carries the day count
	if body := rec.Body.String(); !strings.Contains(body, "refundable within 3 business days of its purchase") || !strings.Contains(body, `"business_days":3`) {
		t.Fatalf("late refusal: %s", body)
	}
	// an operator acts on the owner's written request through the same rule
	if _, err := h.runAs("op-ana", ActionRefundPack, &tid, map[string]any{"bucket_id": late.ID, "reason": "owner's email"}); err == nil {
		t.Fatal("the ops action skipped the window")
	}
	h.checkLedger(tid)
}

// D-1130: product tiers are on sale through the modular envelope. BUG (before): POST /subscription/modules with tiers
// answered 422 tiers_not_on_sale whatever the founders decided.
func TestTiersOnSaleOnTheBangladeshRail(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.tokenMode(nil, contracts.TokenModeShadow)
	// an unapproved price edit stops the sale
	proposal := pricingDefaults()
	proposal["status"], proposal["approved_by"], proposal["approved_on"] = CatalogProposal, nil, nil
	h.setSettings(map[string]any{"pricing": proposal})
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"tiers": []string{"keeper"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "tiers_not_on_sale" {
		t.Fatalf("proposal: %d %s", rec.Code, rec.Body.String())
	}
	h.setSettings(map[string]any{"pricing": pricingDefaults()})
	rec = h.do("POST", "/v1/billing/subscription/modules", h.token(tid), map[string]any{"tiers": []string{"keeper"}, "provider": "stripe"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "tiers_by_card_not_offered" {
		t.Fatalf("card in Bangladesh: %d %s", rec.Code, rec.Body.String())
	}
	testkit.Status(t, h.do("POST", "/v1/billing/subscription/modules", h.token(tid, rbac.Admin), map[string]any{"tiers": []string{"keeper"}}), 403)

	// buy Keeper with Pay as you go for connect: one invoice line per tier; the tiers start when it is paid
	res := h.buyModules(tid, map[string]any{"tiers": []string{"keeper", "connect_payg"}})
	if res.Change.Kind != ChangePurchase || res.Invoice == nil || res.Invoice.AmountMinor != 129_000 || res.Quote.Tiers == nil ||
		res.Quote.Tiers.TokensPerPeriod != 16_500 {
		t.Fatalf("purchase %+v", res)
	}
	codes := []string{}
	for _, l := range res.Invoice.Lines {
		codes = append(codes, l.Code)
	}
	if !slices.Equal(codes, []string{"tier_keeper", "tier_connect_payg"}) {
		t.Fatalf("invoice lines %v", codes)
	}
	sub := h.sub(tid)
	items := h.items(tid)
	if sub.PlanCode != PlanModules || sub.Status != StatusActive || sub.AmountMinor != 129_000 || len(items) != 2 ||
		items["tier_keeper"].Status != ItemActive || items["tier_keeper"].UnitAmountMinor != 129_000 {
		t.Fatalf("after payment %+v items %+v", sub, items)
	}
	v := h.view(tid)
	for _, m := range []string{"closer", "shield", "connect", "books"} {
		if !slices.Contains(v.Entitlements.Modules, m) {
			t.Fatalf("entitlements %v lack %s", v.Entitlements.Modules, m)
		}
	}
	if v.Entitlements.Limits[LimitSeats] != 3 {
		t.Fatalf("seats %v", v.Entitlements.Limits)
	}
	tokens := testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	held := map[string]TierHeld{}
	for _, th := range tokens.Tiers {
		held[th.Product] = th
	}
	if held["keeper"].Tier != "keeper" || held["keeper"].Source != TierSourcePurchase || held["connect"].Tier != "connect_payg" {
		t.Fatalf("tiers %+v", held)
	}
	if _, plan := h.planBuckets(tid); len(plan) != 1 || plan[0].TokensGranted != 16_500 {
		t.Fatalf("the plan's tokens %+v", plan)
	}

	// half way: Keeper Pro and 2 extra seats cost more, so they start at once with the prorated difference
	start, end := sub.CurrentPeriodStart, sub.CurrentPeriodEnd
	h.env.Clock.Set(start.Add(end.Sub(start) / 2))
	res = h.buyModules(tid, map[string]any{"tiers": []string{"keeper_pro", "connect_payg"}, "extra_seats": 2})
	want := prorate(299_000+2*19_000-129_000, end.Sub(h.env.Clock.Now()), end.Sub(start))
	if res.Change.Kind != ChangeUpgrade || res.Invoice == nil || res.Invoice.Kind != KindUpgrade || res.Invoice.AmountMinor != want {
		t.Fatalf("upgrade %+v invoice %+v (want %d)", res.Change, res.Invoice, want)
	}
	items = h.items(tid)
	if _, ok := items["tier_keeper"]; ok || items["tier_keeper_pro"].Status != ItemActive || items["tier_extra_seat"].Quantity != 2 {
		t.Fatalf("after the upgrade %+v", items)
	}
	if sub = h.sub(tid); sub.AmountMinor != 299_000+2*19_000 || !sub.CurrentPeriodEnd.Equal(end) {
		t.Fatalf("renewal price %+v", sub)
	}
	if v = h.view(tid); v.Entitlements.Limits[LimitSeats] != 7 || !slices.Contains(v.Entitlements.Modules, "play") {
		t.Fatalf("Keeper Pro: 5 seats + 2 extra, vouchers and games %+v", v.Entitlements)
	}
	tokens = testkit.JSON[TokensView](t, h.do("GET", "/v1/billing/tokens", h.token(tid), nil))
	if !slices.ContainsFunc(tokens.Tiers, func(th TierHeld) bool { return th.Tier == "keeper_pro" }) {
		t.Fatalf("tiers after the upgrade %+v", tokens.Tiers)
	}

	// back to Keeper: it costs less, so it starts with the next period; Keeper Pro stays until then
	res = h.buyModules(tid, map[string]any{"tiers": []string{"keeper", "connect_payg"}})
	if res.Change.Kind != ChangeScheduled || res.Invoice != nil {
		t.Fatalf("downgrade %+v", res.Change)
	}
	items = h.items(tid)
	if items["tier_keeper_pro"].Status != ItemRemoving || items["tier_keeper"].Status != ItemScheduled || items["tier_extra_seat"].Status != ItemRemoving {
		t.Fatalf("scheduled %+v", items)
	}
	if sub = h.sub(tid); sub.AmountMinor != 129_000 || !slices.Contains(h.view(tid).Entitlements.Modules, "play") {
		t.Fatalf("Keeper Pro until the period ends; renews at Keeper %+v", sub)
	}
	// the renewal: Keeper only, one renewal invoice line
	h.env.Clock.Set(end.Add(time.Minute))
	h.runDunning()
	items = h.items(tid)
	if len(items) != 2 || items["tier_keeper"].Status != ItemActive {
		t.Fatalf("after the renewal %+v", items)
	}
	invs := h.invoices(tid)
	last := invs[0]
	for _, inv := range invs {
		if inv.IssuedAt.After(last.IssuedAt) {
			last = inv
		}
	}
	if last.Kind != KindRenewal || last.AmountMinor != 129_000 || len(last.Lines) != 1 || last.Lines[0].Code != "tier_keeper" {
		t.Fatalf("renewal invoice %+v", last)
	}

	// the alpha is managed by Owletly: it charges nothing and never buys
	alpha := h.tenant("BD", "BDT")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &alpha, `{"plan_code":"alpha"}`)); err != nil {
		t.Fatal(err)
	}
	rec = h.do("POST", "/v1/billing/subscription/modules", h.token(alpha), map[string]any{"tiers": []string{"keeper"}})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "plan_managed_by_owletly" {
		t.Fatalf("alpha: %d %s", rec.Code, rec.Body.String())
	}
}

// Tiers on the card rail (USD, AUD): a Stripe subscription priced at the selection, its codes (with the extra seats'
// quantity) in the metadata; the verified subscription's tiers become the items.
func TestTiersOnTheCardRail(t *testing.T) {
	h := newHarness(t)
	au := h.tenant("AU", "AUD")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au),
		map[string]any{"tiers": []string{"keeper", "erp"}, "extra_seats": 3}))
	if res.Change.Kind != ChangePurchase || res.NextAction.Type != NextRedirect || res.Quote.Tax.Code != "GST10" || res.Quote.TotalMinor != 10_500+5_900+3*600 {
		t.Fatalf("card purchase %+v", res)
	}
	h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	sub := h.sub(au)
	items := h.items(au)
	if sub.PlanCode != PlanModules || sub.AmountMinor != 10_500+5_900+3*600 || items["tier_keeper"].Status != ItemActive ||
		items["tier_extra_seat"].Quantity != 3 || items["tier_erp"].UnitAmountMinor != 5_900 {
		t.Fatalf("after the card checkout %+v %+v", sub, items)
	}
	if v := h.view(au); v.Entitlements.Limits[LimitSeats] != 6 {
		t.Fatalf("seats: the highest tier's 3 plus 3 extra %+v", v.Entitlements.Limits)
	}
}

// D-1131, "deferred revenue follows": tokens rolled over from a PAID plan period take the token share of its net fee
// (net fee × carried ÷ tokens granted, at most the biggest pack's net price per token); that value is deferred revenue
// until they are spent (usage) or expire (breakage).
func TestTokensRolloverOfAPaidPlanCarriesItsValue(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.tokenMode(nil, contracts.TokenModeShadow)
	start := h.env.Clock.Now()
	h.emptyFreeStart(tid)
	res := h.buyModules(tid, map[string]any{"tiers": []string{"keeper"}})
	line := res.Invoice.Lines[0]
	inv, err := h.s.readInvoice(h.ctx, tid, res.Invoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "c1", 100) // 1,500 of the plan's 16,500
	h.env.Clock.Set(start.AddDate(0, 1, 0).Add(time.Minute))
	h.expireJob()
	roll, _ := h.planBuckets(tid)
	if len(roll) != 1 {
		t.Fatalf("rollover %+v", roll)
	}
	r := roll[0]
	want := heldValue(15_000, line.NetMinor, 16_500)
	packCap := heldValue(heldValue(15_000, 800_000, 100_000), inv.NetMinor, inv.AmountMinor)
	if line.NetMinor <= 0 || r.TokensGranted != 15_000 || r.ValueMinor != min(want, packCap) || r.Currency != "BDT" || r.Account != contracts.AccountBkash ||
		r.Holder == "" {
		t.Fatalf("rollover %+v (line net %d, want %d, cap %d)", r, line.NetMinor, want, packCap)
	}
	h.mustCharge(tid, contracts.ActionAIChat, "c2", 10) // 150 of the rolled-over tokens
	now := h.env.Clock.Now()
	rep := h.revenueBetween(start.Add(-time.Hour), now.Add(time.Hour))
	if len(rep.Tokens.Rows) != 1 || rep.Tokens.Rows[0].DeferredInMinor != r.ValueMinor || rep.Tokens.Rows[0].UsageRevenueMinor != r.ValueMinor-heldValue(14_850, r.ValueMinor, 15_000) ||
		rep.Tokens.Rows[0].LiabilityMinor != heldValue(14_850, r.ValueMinor, 15_000) {
		t.Fatalf("revenue %+v", rep.Tokens.Rows)
	}
	// they never roll over again: at the following period's end the rest is breakage
	h.env.Clock.Set(start.AddDate(0, 2, 0).Add(2 * time.Minute))
	h.expireJob()
	rep = h.revenueBetween(start.Add(-time.Hour), h.env.Clock.Now().Add(time.Hour))
	if row := rep.Tokens.Rows[0]; row.BreakageMinor != heldValue(14_850, r.ValueMinor, 15_000) || row.LiabilityMinor != 0 {
		t.Fatalf("breakage %+v", row)
	}
	h.checkLedger(tid)
}

// A paid v1 module selection moves to product tiers at the end of its period (its modules were paid for it); a second
// change while the move waits replaces the scheduled tiers. BUG (found while building the sale): a change during a
// pending move priced the ending modules as tiers and failed with tiers_and_modules.
func TestPaidModulesMoveToTiersAtThePeriodEnd(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	h.bdBusiness(tid)
	h.buyModules(tid, map[string]any{"modules": []string{"closer"}})
	sub := h.sub(tid)
	res := h.buyModules(tid, map[string]any{"tiers": []string{"keeper"}})
	if res.Change.Kind != ChangeScheduled || res.Invoice != nil {
		t.Fatalf("move %+v", res.Change)
	}
	items := h.items(tid)
	if items["closer"].Status != ItemRemoving || items["tier_keeper"].Status != ItemScheduled {
		t.Fatalf("scheduled %+v", items)
	}
	if v := h.view(tid); !slices.Contains(v.Entitlements.Modules, "closer") {
		t.Fatalf("the paid modules stay until the period ends %+v", v.Entitlements)
	}
	res = h.buyModules(tid, map[string]any{"tiers": []string{"keeper_pro"}})
	items = h.items(tid)
	if res.Change.Kind != ChangeScheduled || items["tier_keeper_pro"].Status != ItemScheduled || func() bool { _, ok := items["tier_keeper"]; return ok }() {
		t.Fatalf("second change %+v items %+v", res.Change, items)
	}
	if got := h.sub(tid).AmountMinor; got != 299_000 {
		t.Fatalf("renews at Keeper Pro: %d", got)
	}
	h.env.Clock.Set(sub.CurrentPeriodEnd.Add(time.Minute))
	h.runDunning()
	items = h.items(tid)
	if len(items) != 1 || items["tier_keeper_pro"].Status != ItemActive {
		t.Fatalf("after the renewal %+v", items)
	}
	if v := h.view(tid); !slices.Contains(v.Entitlements.Modules, "play") || v.Entitlements.Limits[LimitSeats] != 5 {
		t.Fatalf("Keeper Pro's entitlements %+v", v.Entitlements)
	}
}

// Migration 0073: a `pricing` override stored before the founders' approval (a proposal edited in Ops → Pricing) is
// superseded by the approved default; its value stays in the audit log; other keys of the layer are kept.
func TestStoredPricingOverridesAreSuperseded(t *testing.T) {
	h := newHarness(t)
	proposal := pricingDefaults()
	proposal["status"], proposal["approved_by"], proposal["approved_on"] = CatalogProposal, nil, nil
	h.setSettings(map[string]any{"pricing": proposal, "tokens": map[string]any{"mode": contracts.TokenModeShadow}})
	if got := h.mustSettings().Pricing.Status; got != CatalogProposal {
		t.Fatalf("stored proposal: %s", got)
	}
	var n int
	if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT billing.supersede_pricing_overrides()`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	h.env.Deps.Settings.Invalidate(ModuleID)
	cfg := h.mustSettings()
	if n != 1 || cfg.Pricing.Status != CatalogApproved || cfg.Tokens.Mode != contracts.TokenModeShadow {
		t.Fatalf("superseded %d: pricing %s, tokens %s", n, cfg.Pricing.Status, cfg.Tokens.Mode)
	}
	var audits int
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action = 'billing.settings.pricing_superseded'
			AND before -> 'pricing' ->> 'status' = 'proposal'`).Scan(&audits)
	}); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("the removed value is in the audit log: %d", audits)
	}
}

// The public quote prices extra seats in USD (D-1134, D-1135); the GET form reads them from the query too. BUG (before):
// GET /public/v1/billing/quote ignored extra_seats and outlets.
func TestPublicQuoteOfApprovedInternationalPrices(t *testing.T) {
	h := newHarness(t)
	rec := h.do("GET", "/public/v1/billing/quote?country=US&tiers=keeper&extra_seats=2", "", nil)
	testkit.Status(t, rec, 200)
	q := testkit.JSON[TaxedQuote](t, rec)
	if q.Currency != "USD" || q.TotalMinor != 6_900+2*400 || q.Tiers == nil || q.Tiers.Seats != 5 || !q.Tiers.Purchasable || q.CatalogStatus != CatalogApproved {
		t.Fatalf("US quote %+v %+v", q, q.Tiers)
	}
	testkit.Status(t, h.do("GET", "/public/v1/billing/quote?country=US&tiers=keeper&extra_seats=two", "", nil), 400)
}

// N-11: the public catalogue states the token rules the pricing page shows (D-1131 plan rollover, D-1133 the refund window
// of an untouched pack) in every currency, so the site reads them from its snapshot instead of hard-coding them. BUG
// (before): the token object carried only the name, what it is and the list price.
func TestPublicCatalogueCarriesTokenRules(t *testing.T) {
	h := newHarness(t)
	for _, cur := range []string{"BDT", "USD", "AUD"} {
		rec := h.do("GET", "/public/v1/billing/catalog?currency="+cur, "", nil)
		testkit.Status(t, rec, 200)
		cv := testkit.JSON[CatalogView](t, rec)
		if cv.Currency != cur || cv.Token == nil {
			t.Fatalf("%s: catalogue %+v", cur, cv)
		}
		if r := cv.Token.PlanRollover; !r.Enabled || r.CapMonths != 1 || cv.Token.PackRefundBusinessDays != 3 {
			t.Fatalf("%s: plan rollover %+v, pack refund %d business days", cur, r, cv.Token.PackRefundBusinessDays)
		}
	}
}
