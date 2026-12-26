package billing

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Unit tests of the founders' answers of 2026-12-11 (Q-T1 to Q-T7, D-1130 to D-1136): the approved catalogue with its
// international prices, the 3-business-day pack refund window, plan token rollover, product tiers on sale (item codes,
// entitlements, seats) and the pilot terms. Integration tests: pricing_approved_integration_test.go.

func TestApprovedCatalogueAnswers(t *testing.T) {
	p := defaultPricing(t)
	price := func(code, cur string) int64 {
		tier, _, ok := p.tier(code)
		if !ok {
			t.Fatalf("no tier %s", code)
		}
		return tier.Prices[cur]
	}
	// Q-T1: BDT exactly as proposed (the founder's owlKEEPER table and pricing.md §3)
	for code, bdt := range map[string]int64{"keeper": 129_000, "keeper_pro": 299_000, "erp": 99_000, "erp_pro": 249_000, "connect": 99_000,
		"connect_pro": 199_000, "live": 79_000, "xr": 79_000, "pos_outlet": 69_000} {
		if got := price(code, "BDT"); got != bdt {
			t.Fatalf("%s BDT %d, want %d (BDT unchanged)", code, got, bdt)
		}
	}
	// Q-T6: USD and AUD closer to foreign tools (pricing.md §1.5, researched 2026-12-11)
	for code, want := range map[string][2]int64{"keeper": {6_900, 10_500}, "keeper_pro": {16_900, 25_900}, "erp": {3_900, 5_900},
		"erp_pro": {9_900, 14_900}, "connect": {3_900, 5_900}, "connect_pro": {9_900, 14_900}, "live": {3_900, 5_900}, "xr": {2_900, 4_500},
		"pos_outlet": {3_900, 5_900}} {
		if price(code, "USD") != want[0] || price(code, "AUD") != want[1] {
			t.Fatalf("%s USD %d AUD %d, want %v", code, price(code, "USD"), price(code, "AUD"), want)
		}
	}
	if p.Token.ListPricePer1000["BDT"] != 10_000 || p.Token.ListPricePer1000["USD"] != 600 || p.Token.ListPricePer1000["AUD"] != 900 {
		t.Fatalf("token list prices %v", p.Token.ListPricePer1000)
	}
	// packs: the smallest pack is the list price; bigger packs are cheaper per token in every currency
	for _, cur := range p.currencyList() {
		prev := int64(1 << 62)
		for i, k := range p.Packs {
			per := k.Prices[cur] * 1000 / k.Tokens
			if i == 0 && k.Prices[cur] != p.Token.ListPricePer1000[cur] {
				t.Fatalf("%s: the 1,000-token pack is not the list price", cur)
			}
			if per >= prev {
				t.Fatalf("%s: %s is not cheaper per token than the pack before it", cur, k.Code)
			}
			prev = per
		}
	}
	// Q-T5: extra seat Tk 190 / US$4 / A$6; seats from the highest tier
	if a := p.AddOns[0]; a.Code != "extra_seat" || a.Prices["BDT"] != 19_000 || a.Prices["USD"] != 400 || a.Prices["AUD"] != 600 {
		t.Fatalf("extra seat %+v", a)
	}
	// Q-T2, Q-T3, Q-T4
	if r := p.Buckets.PlanRollover; !r.Enabled || r.CapMonths != 1 {
		t.Fatalf("plan rollover %+v", r)
	}
	if p.Buckets.PackExpiryDays != 365 || p.Refunds.UnusedPackRefundBusinessDays != 3 {
		t.Fatalf("packs %d days, refund %d business days", p.Buckets.PackExpiryDays, p.Refunds.UnusedPackRefundBusinessDays)
	}
	if w := p.Refunds.WeekendDays["BD"]; !slices.Equal(w, []string{"fri", "sat"}) {
		t.Fatalf("Bangladesh works Sunday to Thursday: weekend %v", w)
	}
	// Q-T7: the pilot pays 50 % of the plan fee for 6 months (catalog.pilot); packs never carry a pilot discount
	cat := defaultCatalog(t)
	if cat.Pilot.DiscountBps != 5_000 || cat.Pilot.Months != 6 || cat.Pilot.Charging {
		t.Fatalf("pilot terms %+v (charging stays off until the founders switch it on: CF-24)", cat.Pilot)
	}
	cat.Pilot.Charging = true
	q, _, err := p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"keeper"}, Currency: "USD", Pilot: true})
	if err != nil || q.PriceMinor != 3_450 || q.PilotDiscountMinor != 3_450 {
		t.Fatalf("pilot Keeper in USD once charging: %d (discount %d) %v", q.PriceMinor, q.PilotDiscountMinor, err)
	}
}

func TestPackRefundDeadlineCountsBusinessDays(t *testing.T) {
	p := defaultPricing(t)
	dhaka := loadLocation("Asia/Dhaka")
	syd := loadLocation("Australia/Sydney")
	at := func(loc *time.Location, y int, m time.Month, d, h int) time.Time {
		return time.Date(y, m, d, h, 0, 0, 0, loc)
	}
	cases := []struct {
		name    string
		r       TokenRefundRules
		paid    time.Time
		country string
		loc     *time.Location
		want    time.Time
	}{
		// 2026-12-10 is a Thursday: Sunday 13, Monday 14, Tuesday 15 → in time until Wednesday 16 00:00 Dhaka
		{"BD Thursday", p.Refunds, at(dhaka, 2026, 12, 10, 10), "BD", dhaka, at(dhaka, 2026, 12, 16, 0)},
		// paid on the weekend (Friday): the same three days
		{"BD Friday", p.Refunds, at(dhaka, 2026, 12, 11, 22), "BD", dhaka, at(dhaka, 2026, 12, 16, 0)},
		// 23:30 UTC on Wednesday is already Thursday in Dhaka: the local day counts
		{"BD local day", p.Refunds, time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC), "BD", dhaka, at(dhaka, 2026, 12, 16, 0)},
		// a public holiday from the operators' calendar is skipped (an example holiday on Tuesday 15 December): Sunday 13,
		// Monday 14, Wednesday 16 → until Thursday 17 00:00
		{"BD holiday", withHolidays(p.Refunds, "BD", "2026-12-15"), at(dhaka, 2026, 12, 10, 10), "BD", dhaka, at(dhaka, 2026, 12, 17, 0)},
		// Australia works Monday to Friday: paid Friday 11 → Monday 14, Tuesday 15, Wednesday 16
		{"AU Friday", p.Refunds, at(syd, 2026, 12, 11, 9), "AU", syd, at(syd, 2026, 12, 17, 0)},
		// any other country: Monday to Friday; paid Thursday → Friday, Monday, Tuesday
		{"US Thursday", p.Refunds, at(time.UTC, 2026, 12, 10, 9), "US", time.UTC, at(time.UTC, 2026, 12, 16, 0)},
	}
	for _, c := range cases {
		got := c.r.packRefundDeadline(c.paid, c.country, c.loc, 3)
		if !got.Equal(c.want) {
			t.Errorf("%s: deadline %s, want %s", c.name, got.In(c.loc), c.want)
		}
	}
	// no window: nothing is in time; a catalogue without weekends falls back to the country's
	if d := p.Refunds.packRefundDeadline(at(dhaka, 2026, 12, 10, 10), "BD", dhaka, 0); !d.Equal(at(dhaka, 2026, 12, 10, 10)) {
		t.Fatalf("no window: %s", d)
	}
	if d := (TokenRefundRules{}).packRefundDeadline(at(dhaka, 2026, 12, 10, 10), "BD", dhaka, 3); !d.Equal(at(dhaka, 2026, 12, 16, 0)) {
		t.Fatalf("built-in Bangladeshi weekend: %s", d)
	}
}

func withHolidays(r TokenRefundRules, country string, days ...string) TokenRefundRules {
	r.PublicHolidays = map[string][]string{country: days}
	return r
}

func TestRolloverCapAndCandidates(t *testing.T) {
	p := defaultPricing(t)
	held := []WorkspaceTier{{Product: "keeper", Tier: "keeper", Kind: TierPlan, Quantity: 1}, {Product: "erp", Tier: "erp_free", Kind: TierFree}}
	if c, tier := rolloverCap(p, held, "keeper"); c != 16_500 || tier != "keeper" {
		t.Fatalf("cap = one month's allowance of the plan held: %d %s", c, tier)
	}
	if c, _ := rolloverCap(p, held, "erp"); c != 0 {
		t.Fatalf("a product without a plan carries nothing: %d", c)
	}
	off := p
	off.Buckets.PlanRollover.Enabled = false
	if c, _ := rolloverCap(off, held, "keeper"); c != 0 {
		t.Fatal("rollover off")
	}
	start, end := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	bs := []Bucket{
		{ID: uuid.New(), Source: SourcePlan, Product: "keeper", Tier: "keeper", PeriodStart: &start, PeriodEnd: &end, TokensGranted: 16_500, TokensLeft: 9_000, State: BucketOpen},
		{ID: uuid.New(), Source: SourcePlan, Product: "keeper", Tier: "keeper_pro", PeriodStart: &start, PeriodEnd: &end, TokensGranted: 17_250, TokensLeft: 17_250, State: BucketOpen,
			DedupeKey: "upgrade:keeper_pro:x"},
		{ID: uuid.New(), Source: SourcePlan, Product: "keeper", Tier: "keeper", TokensGranted: 3_000, TokensLeft: 3_000, State: BucketOpen,
			DedupeKey: rolloverKey("keeper", start.AddDate(0, -1, 0))}, // a rollover bucket never rolls over again
		{ID: uuid.New(), Source: SourcePack, TokensGranted: 1_000, TokensLeft: 1_000, State: BucketOpen},
	}
	gs := rolloverCandidates(bs)
	if len(gs) != 1 || gs[0].left != 26_250 || gs[0].granted != 33_750 || len(gs[0].buckets) != 2 || !slices.Equal(gs[0].tiers, []string{"keeper", "keeper_pro"}) {
		t.Fatalf("groups %+v", gs)
	}
	if !bs[2].isRollover() || bs[0].isRollover() {
		t.Fatal("rollover marker")
	}
	// rolled-over tokens are spent before the period's own plan tokens
	sp := []Bucket{bs[0], bs[2]}
	sp[0].ExpiresAt, sp[1].ExpiresAt = end, end
	sortSpending(sp, p)
	if !sp[0].isRollover() {
		t.Fatalf("spending order %+v", sp)
	}
}

func TestTierItemsPriceEntitleAndSeat(t *testing.T) {
	cfg := Settings{Pricing: defaultPricing(t), Catalog: defaultCatalog(t)}
	sub := Subscription{Currency: "BDT", Interval: IntervalMonth}
	codes := []string{tierItemCode("keeper_pro"), tierItemCode("erp_pro"), tierItemCode("extra_seat")}
	qty := map[string]int{tierItemCode("extra_seat"): 2}
	q, det, err := cfg.tierQuoteFor(sub, codes, qty, time.Now())
	must.NoErr(t, err)
	if q.PriceMinor != 299_000+249_000+2*19_000 || det.Seats != 12 {
		t.Fatalf("price %d seats %d", q.PriceMinor, det.Seats)
	}
	for _, l := range q.Lines {
		if _, ok := tierOfItem(l.Code); !ok {
			t.Fatalf("item codes are prefixed: %+v", l)
		}
		if l.Code == tierItemCode("extra_seat") && l.Quantity != 2 {
			t.Fatalf("extra seats quantity %+v", l)
		}
	}
	// priceOf dispatches on tier items (renewals and changes)
	items := []Item{{Code: codes[0], Status: ItemActive}, {Code: codes[1], Status: ItemActive}, {Code: codes[2], Status: ItemActive, Quantity: 2}}
	if pq, err := cfg.priceOf(sub, codes, time.Now(), items...); err != nil || pq.PriceMinor != q.PriceMinor {
		t.Fatalf("priceOf %d %v", pq.PriceMinor, err)
	}
	// entitlements: the tiers' modules (with owlEDU), seats from the highest tier plus extra seats (D-1134)
	mods, limits := cfg.Pricing.tierEntitlements(codes, qty)
	for _, m := range []string{"base", "checkout", "closer", "shield", "play", "pulse", "pos", "edu"} {
		if !slices.Contains(mods, m) {
			t.Fatalf("modules %v lack %s", mods, m)
		}
	}
	if limits[LimitSeats] != 12 || limits["locations"] != 3 || limits[LimitPOSOutlets] != 1 {
		t.Fatalf("limits %v", limits)
	}
	if _, ok := limits[limitPOSOutletsIncluded]; ok {
		t.Fatalf("limits %v carry ERP Pro's published pos_outlets_included as a key of their own", limits)
	}
	// a selection never mixes tiers and v1 modules
	if _, _, err := cfg.tierQuoteFor(sub, []string{tierItemCode("keeper"), "closer"}, nil, time.Now()); !apperr.HasCode(err, "tiers_and_modules") {
		t.Fatalf("mixed: %v", err)
	}
	if cfg.tierListMinor(tierItemCode("extra_seat"), "USD", IntervalYear, 3) != 400*10*3 || cfg.itemListMinor("closer", "BDT", IntervalMonth, 1) <= 0 {
		t.Fatal("list prices of items")
	}
}

func TestTiersFromItemsAndDroppedProducts(t *testing.T) {
	p := defaultPricing(t)
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	sub := Subscription{Status: StatusActive, PlanCode: PlanModules}
	items := []Item{{Code: tierItemCode("live"), Status: ItemActive}, {Code: tierItemCode("erp"), Status: ItemRemoving},
		{Code: tierItemCode("connect_pro"), Status: ItemScheduled}, {Code: tierItemCode("extra_seat"), Status: ItemActive, Quantity: 4}}
	got := map[string]WorkspaceTier{}
	for _, wt := range tiersFromItems(p, sub, items, now) {
		got[wt.Product] = wt
	}
	if got["live"].Tier != "live" || got["live"].Source != TierSourcePurchase || got["erp"].Tier != "erp" || got["keeper"].Tier != "keeper_free" ||
		got["edu"].Tier != "edu_free" || got["connect"].Tier != "" || len(got) != 4 {
		t.Fatalf("tiers %+v (owlLIVE needs owlKEEPER; a scheduled tier starts with the next period)", got)
	}
	sub.Status = StatusCancelled
	for _, wt := range tiersFromItems(p, sub, items, now) {
		if wt.Kind != TierFree {
			t.Fatalf("a cancelled subscription holds only Free start tiers: %+v", wt)
		}
	}
	existing := []WorkspaceTier{{Product: "keeper", Tier: "keeper", Kind: TierPlan, Source: TierSourcePurchase},
		{Product: "xr", Tier: "xr", Kind: TierPlan, Source: TierSourceOperator}}
	want := withDroppedProducts(p, existing, nil, now)
	if len(want) != 1 || want[0].Product != "keeper" || want[0].Tier != "keeper_free" {
		t.Fatalf("a dropped product falls back to its Free start; an operator's tier stays: %+v", want)
	}
}

func TestMetaCodesCarryQuantities(t *testing.T) {
	q := Quote{Lines: []QuoteLine{{Code: tierItemCode("keeper"), Kind: TierPlan}, {Code: tierItemCode("extra_seat"), Kind: TierAddOn, Quantity: 3},
		{Code: tierItemCode("edu_free"), Kind: TierFree}}}
	meta := metaCodes(q)
	if meta != "tier_keeper,tier_extra_seat*3" {
		t.Fatalf("meta %q", meta)
	}
	codes, qty := splitQuantities(meta + ",closer,bad*x")
	if !slices.Equal(codes, []string{"tier_keeper", "tier_extra_seat", "closer", "bad"}) || qty["tier_extra_seat"] != 3 || qty["closer"] != 1 || qty["bad"] != 1 {
		t.Fatalf("codes %v qty %v", codes, qty)
	}
}

// N-11: the catalogue views carry the token rules the pricing page states (plan rollover, the refund window of an untouched
// pack), so owletly.com/pricing reads them from the catalogue snapshot instead of hard-coding them; the console's and the
// reminder's rollover sentences follow the catalogue's cap.
func TestCatalogueViewsCarryTokenRules(t *testing.T) {
	p := defaultPricing(t)
	for _, cur := range []string{"BDT", "USD", "AUD"} {
		tc := p.tokenCatalog(cur, "", nil)
		if tc == nil || !tc.PlanRollover.Enabled || tc.PlanRollover.CapMonths != 1 || tc.PackRefundBusinessDays != 3 || tc.PlanRollover.Rule != "" {
			t.Fatalf("%s: token rules %+v", cur, tc)
		}
		var v CatalogView
		v.withTokens(tc)
		raw, err := json.Marshal(v.Token)
		must.NoErr(t, err)
		if s := string(raw); !strings.Contains(s, `"plan_rollover":{"enabled":true,"cap_months":1}`) || !strings.Contains(s, `"pack_refund_business_days":3`) {
			t.Fatalf("%s: the public token object %s", cur, s)
		}
	}
	other := p
	other.Buckets.PlanRollover = PlanRollover{Enabled: true, CapMonths: 2}
	other.Refunds.UnusedPackRefundBusinessDays = 0
	if tc := other.tokenCatalog("BDT", "BD", nil); tc.PlanRollover.CapMonths != 2 || tc.PackRefundBusinessDays != 0 {
		t.Fatalf("the rules follow the settings: %+v %d", tc.PlanRollover, tc.PackRefundBusinessDays)
	}
	if got := rolloverAllowance(1); got != "one month's allowance" {
		t.Fatal(got)
	}
	if got := rolloverAllowance(2); got != "2 months' allowance" {
		t.Fatal(got)
	}
	ends := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	b := Bucket{TokensLeft: 9_000, TokensGranted: 16_500, ExpiresAt: ends}
	if got := planUnusedBody(b, PlanRollover{Enabled: true, CapMonths: 2}); !strings.Contains(got, "carry over once into the next period, up to 2 months' allowance, and then end; otherwise they end on 31 December 2026.") {
		t.Fatalf("rollover on: %q", got)
	}
	if got := planUnusedBody(b, PlanRollover{}); strings.Contains(got, "carry over") || !strings.Contains(got, "9,000 of this period's 16,500 plan tokens are unused. They end on 31 December 2026. A smaller plan") {
		t.Fatalf("rollover off promises no carry-over: %q", got)
	}
}

// POS outlets (track B9): the pos_outlets limit pos counts is the outlets the plans include (ERP Pro's
// pos_outlets_included) plus the outlets bought (the pos_outlet add-on's pos_outlets × its quantity); a selection with
// neither has no outlet limit (unlimited, like every absent limit).
func TestTierEntitlementsCountPOSOutlets(t *testing.T) {
	p := defaultPricing(t)
	outlet := tierItemCode("pos_outlet")
	for _, c := range []struct {
		name  string
		codes []string
		qty   map[string]int
		want  int64 // -1 = no limit
	}{
		{"ERP Pro includes one", []string{tierItemCode("erp_pro")}, nil, 1},
		{"ERP Pro and three bought", []string{tierItemCode("erp_pro"), outlet}, map[string]int{outlet: 3}, 4},
		{"ERP and two bought", []string{tierItemCode("erp"), outlet}, map[string]int{outlet: 2}, 2},
		{"one bought, no quantity", []string{tierItemCode("erp"), outlet}, nil, 1},
		{"ERP alone", []string{tierItemCode("erp")}, nil, -1},
	} {
		mods, limits := p.tierEntitlements(c.codes, c.qty)
		got, ok := limits[LimitPOSOutlets]
		if (c.want < 0 && ok) || (c.want >= 0 && (!ok || got != c.want)) {
			t.Errorf("%s: pos_outlets %d (set %v), want %d; limits %v", c.name, got, ok, c.want, limits)
		}
		if _, ok := limits[limitPOSOutletsIncluded]; ok {
			t.Errorf("%s: pos_outlets_included is a limit of its own: %v", c.name, limits)
		}
		if c.want > 0 && !slices.Contains(mods, "pos") {
			t.Errorf("%s: modules %v lack pos", c.name, mods)
		}
	}
}

// The tier quote shows the limits a purchase of it grants (B9 review): the same merge as tierEntitlements (tierLimits),
// so POS outlets are the outlets included plus the outlets quoted, never a pos_outlets_included key of its own. The
// outlet add-on is coming soon in the published catalogue: the test puts it on sale in its own copy.
func TestTierQuoteLimitsMatchEntitlements(t *testing.T) {
	p, cat := defaultPricing(t), defaultCatalog(t)
	q, _, err := p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"erp_pro"}, Currency: "BDT"})
	must.NoErr(t, err)
	if _, has := q.Limits[limitPOSOutletsIncluded]; has || q.Limits[LimitPOSOutlets] != 1 || q.Limits[LimitLocations] != 3 {
		t.Fatalf("ERP Pro's quote limits %v, want pos_outlets 1 and locations 3", q.Limits)
	}
	for i := range p.Products {
		if p.Products[i].Code == "pos" {
			p.Products[i].Availability = ModuleAvailable
		}
	}
	for _, c := range []struct {
		tiers   []string
		outlets int
		want    int64
	}{{[]string{"erp_pro", "pos_outlet"}, 3, 4}, {[]string{"erp", "pos_outlet"}, 2, 2}, {[]string{"erp", "pos_outlet"}, 0, 1}} {
		q, _, err := p.quoteTiers(cat, TierQuoteInput{Tiers: c.tiers, Currency: "BDT", Outlets: c.outlets})
		must.NoErr(t, err)
		codes := []string{}
		for _, l := range q.Lines {
			codes = append(codes, tierItemCode(l.Code))
		}
		qty := map[string]int{tierItemCode("pos_outlet"): max(c.outlets, 1)}
		_, ent := p.tierEntitlements(codes, qty)
		if q.Limits[LimitPOSOutlets] != c.want || ent[LimitPOSOutlets] != c.want {
			t.Errorf("%v × %d outlets: quote pos_outlets %d, entitlements %d, want %d (%v)", c.tiers, c.outlets, q.Limits[LimitPOSOutlets],
				ent[LimitPOSOutlets], c.want, q.Limits)
		}
	}
}
