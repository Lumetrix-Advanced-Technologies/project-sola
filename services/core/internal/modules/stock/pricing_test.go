package stock

import (
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

func dhaka(y int, m time.Month, d, h int) time.Time {
	return time.Date(y, m, d, h, 0, 0, 0, clock.Dhaka)
}

var (
	pid      = uuid.MustParse("00000000-0000-7000-8000-000000000001")
	parentID = uuid.MustParse("00000000-0000-7000-8000-000000000002")
	catID    = uuid.MustParse("00000000-0000-7000-8000-000000000003")
	catRoot  = uuid.MustParse("00000000-0000-7000-8000-000000000004")
	otherID  = uuid.MustParse("00000000-0000-7000-8000-000000000009")
)

func winter(behavior string) pricingProduct {
	off := int64(115000)
	return pricingProduct{ID: pid, ParentID: &parentID, CategoryPath: []uuid.UUID{catID, catRoot}, ListPriceMinor: 145000,
		OffSeasonPriceMinor: &off, Currency: "BDT", IsSeasonal: true, ActiveMonths: []int{11, 12, 1, 2}, OffSeasonBehavior: behavior}
}

func ev(code string, scope string, target *uuid.UUID, prio int, start, end time.Time, pct int) PriceEvent {
	e := PriceEvent{ID: uuid.NewSHA1(uuid.Nil, []byte(code)), Code: code, Name: code, Kind: EventFestival, Scope: scope,
		Priority: prio, StartsAt: start, EndsAt: end, Currency: "BDT", PercentOffBPS: &pct}
	switch scope {
	case ScopeProduct:
		e.ProductID = target
	case ScopeCategory:
		e.CategoryID = target
	}
	return e
}

func TestSeasonWrapAround(t *testing.T) {
	months := []int{11, 12, 1, 2}
	for m := time.January; m <= time.December; m++ {
		want := m == time.November || m == time.December || m == time.January || m == time.February
		if got := inSeason(months, m); got != want {
			t.Errorf("month %v in season = %v, want %v", m, got, want)
		}
	}
}

func TestSeasonUsesTenantTimezone(t *testing.T) {
	p := winter(contracts.OffSeasonHide)
	// 2026-10-31 19:30 UTC is already 2026-11-01 01:30 in Dhaka → in season
	at := time.Date(2026, 10, 31, 19, 30, 0, 0, time.UTC)
	if q := computeQuote(p, nil, at, clock.Dhaka, 100); q.Rule != contracts.RuleSeason || !q.Available {
		t.Fatalf("Dhaka Nov 1: %+v", q)
	}
	// ... but in UTC it is still October → off season (hidden)
	if q := computeQuote(p, nil, at, time.UTC, 100); q.Available || q.Rule != contracts.RuleOffSeason {
		t.Fatalf("UTC Oct 31: %+v", q)
	}
}

func TestQuotePrecedence(t *testing.T) {
	jan := dhaka(2027, 1, 15, 12)
	jun := dhaka(2027, 6, 15, 12)
	notSeasonal := pricingProduct{ID: pid, ListPriceMinor: 245000, Currency: "BDT", OffSeasonBehavior: contracts.OffSeasonPrice}
	allYear := winter(contracts.OffSeasonHide)
	allYear.ActiveMonths = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	noOffPrice := winter(contracts.OffSeasonPrice)
	noOffPrice.OffSeasonPriceMinor = nil
	archived := winter(contracts.OffSeasonPrice)
	archived.Archived = true

	eidStart, eidEnd := dhaka(2027, 6, 1, 0), dhaka(2027, 6, 20, 0)
	cases := []struct {
		name      string
		p         pricingProduct
		events    []PriceEvent
		at        time.Time
		price     int64
		rule      string
		available bool
		preOrder  bool
	}{
		{"non-seasonal list price", notSeasonal, nil, jun, 245000, contracts.RuleBase, true, false},
		{"all-year seasonal behaves as base", allYear, nil, jun, 145000, contracts.RuleBase, true, false},
		{"in season list price", winter(contracts.OffSeasonPrice), nil, jan, 145000, contracts.RuleSeason, true, false},
		{"off season show price", winter(contracts.OffSeasonPrice), nil, jun, 115000, contracts.RuleOffSeason, true, false},
		{"off season price missing falls back to list", noOffPrice, nil, jun, 145000, contracts.RuleOffSeason, true, false},
		{"off season hide", winter(contracts.OffSeasonHide), nil, jun, 145000, contracts.RuleOffSeason, false, false},
		{"off season pre-order", winter(contracts.OffSeasonPreOrder), nil, jun, 145000, contracts.RulePreOrder, true, true},
		{"archived never available", archived, nil, jan, 145000, contracts.RuleSeason, false, false},
		{"event beats season", winter(contracts.OffSeasonPrice),
			[]PriceEvent{ev("winter_sale", ScopeCategory, &catID, 0, dhaka(2027, 1, 1, 0), dhaka(2027, 2, 1, 0), 1500)},
			jan, 123300, "event:winter_sale", true, false}, // 1450 × 0.85 = 1232.50 → ৳1,233 (half away from zero)
		{"inactive event ignored", winter(contracts.OffSeasonPrice),
			[]PriceEvent{ev("later", ScopeAll, nil, 0, dhaka(2027, 3, 1, 0), dhaka(2027, 3, 5, 0), 5000)},
			jan, 145000, contracts.RuleSeason, true, false},
		{"event over off-season price", winter(contracts.OffSeasonPrice),
			[]PriceEvent{ev("eid", ScopeAll, nil, 0, eidStart, eidEnd, 1000)}, jun, 103500, "event:eid", true, false},
		{"store-wide event does not un-hide", winter(contracts.OffSeasonHide),
			[]PriceEvent{ev("eid", ScopeAll, nil, 0, eidStart, eidEnd, 1000)}, jun, 145000, contracts.RuleOffSeason, false, false},
		{"targeted event un-hides at list base", winter(contracts.OffSeasonHide),
			[]PriceEvent{ev("early_bird", ScopeProduct, &parentID, 0, eidStart, eidEnd, 2000)}, jun, 116000, "event:early_bird", true, false},
		{"pre-order keeps pre-order under event", winter(contracts.OffSeasonPreOrder),
			[]PriceEvent{ev("eid", ScopeAll, nil, 0, eidStart, eidEnd, 1000)}, jun, 130500, "event:eid", true, true},
		{"higher priority wins over specificity", winter(contracts.OffSeasonPrice), []PriceEvent{
			ev("product_deal", ScopeProduct, &pid, 0, eidStart, eidEnd, 500),
			ev("mega", ScopeAll, nil, 10, eidStart, eidEnd, 3000)}, jun, 80500, "event:mega", true, false},
		{"same priority: most specific wins", winter(contracts.OffSeasonPrice), []PriceEvent{
			ev("all", ScopeAll, nil, 0, eidStart, eidEnd, 3000),
			ev("cat", ScopeCategory, &catRoot, 0, eidStart, eidEnd, 2000),
			ev("tpl", ScopeProduct, &parentID, 0, eidStart, eidEnd, 1000)}, jun, 103500, "event:tpl", true, false},
		{"own category beats parent category", winter(contracts.OffSeasonPrice), []PriceEvent{
			ev("root", ScopeCategory, &catRoot, 0, eidStart, eidEnd, 3000),
			ev("leaf", ScopeCategory, &catID, 0, eidStart, eidEnd, 1000)}, jun, 103500, "event:leaf", true, false},
		{"event for another product ignored", winter(contracts.OffSeasonPrice),
			[]PriceEvent{ev("other", ScopeProduct, &otherID, 50, eidStart, eidEnd, 5000)}, jun, 115000, contracts.RuleOffSeason, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := computeQuote(c.p, c.events, c.at, clock.Dhaka, 100)
			if q.Price.Minor != c.price || q.Rule != c.rule || q.Available != c.available || q.PreOrder != c.preOrder {
				t.Fatalf("got price=%d rule=%q available=%v preorder=%v detail=%q; want %d %q %v %v",
					q.Price.Minor, q.Rule, q.Available, q.PreOrder, q.Detail, c.price, c.rule, c.available, c.preOrder)
			}
			if q.Price.Currency != "BDT" || q.ListPrice.Minor != c.p.ListPriceMinor {
				t.Fatalf("currency/list price: %+v", q)
			}
		})
	}
}

func TestFixedPriceEventAndCurrency(t *testing.T) {
	p := pricingProduct{ID: pid, ListPriceMinor: 245000, Currency: "BDT", OffSeasonBehavior: contracts.OffSeasonPrice}
	price := int64(199900)
	start, end := dhaka(2027, 5, 8, 0), dhaka(2027, 5, 19, 0)
	fixed := PriceEvent{ID: uuid.New(), Code: "eid_ul_adha_2027", Name: "Eid ul-Adha 2027", Scope: ScopeProduct, ProductID: &pid,
		StartsAt: start, EndsAt: end, PriceMinor: &price, Currency: "BDT"}
	q := computeQuote(p, []PriceEvent{fixed}, dhaka(2027, 5, 10, 9), clock.Dhaka, 100)
	if q.Price.Minor != 199900 || q.Rule != "event:eid_ul_adha_2027" || q.EventName != "Eid ul-Adha 2027" {
		t.Fatalf("fixed: %+v", q)
	}
	if q.ValidUntil == nil || !q.ValidUntil.Equal(end) {
		t.Fatalf("valid until = %v, want %v", q.ValidUntil, end)
	}
	fixed.Currency = "USD"
	if q := computeQuote(p, []PriceEvent{fixed}, dhaka(2027, 5, 10, 9), clock.Dhaka, 100); q.Rule != contracts.RuleBase {
		t.Fatalf("foreign-currency fixed price applied: %+v", q)
	}
}

func TestEventBoundariesHalfOpen(t *testing.T) {
	p := pricingProduct{ID: pid, ListPriceMinor: 100000, Currency: "BDT", OffSeasonBehavior: contracts.OffSeasonPrice}
	start, end := dhaka(2027, 4, 7, 0), dhaka(2027, 4, 16, 0)
	e := ev("boishakh", ScopeAll, nil, 0, start, end, 1000)
	for _, c := range []struct {
		at   time.Time
		rule string
	}{
		{start.Add(-time.Second), contracts.RuleBase},
		{start, "event:boishakh"},
		{end.Add(-time.Second), "event:boishakh"},
		{end, contracts.RuleBase},
	} {
		if q := computeQuote(p, []PriceEvent{e}, c.at, clock.Dhaka, 100); q.Rule != c.rule {
			t.Errorf("at %v rule %q, want %q", c.at, q.Rule, c.rule)
		}
	}
	// before the event the quote is valid until the event starts
	q := computeQuote(p, []PriceEvent{e}, start.Add(-time.Hour), clock.Dhaka, 100)
	if q.ValidUntil == nil || !q.ValidUntil.Equal(start) {
		t.Fatalf("valid until %v, want %v", q.ValidUntil, start)
	}
	archived := e
	now := start
	archived.ArchivedAt = &now
	if q := computeQuote(p, []PriceEvent{archived}, start.Add(time.Hour), clock.Dhaka, 100); q.Rule != contracts.RuleBase {
		t.Fatalf("archived event applied: %+v", q)
	}
}

func TestValidUntilSeasonFlip(t *testing.T) {
	q := computeQuote(winter(contracts.OffSeasonPrice), nil, dhaka(2027, 1, 20, 10), clock.Dhaka, 100)
	want := dhaka(2027, 3, 1, 0)
	if q.ValidUntil == nil || !q.ValidUntil.Equal(want) {
		t.Fatalf("valid until %v, want %v (season ends with February)", q.ValidUntil, want)
	}
	q = computeQuote(winter(contracts.OffSeasonPrice), nil, dhaka(2026, 7, 20, 10), clock.Dhaka, 100)
	want = dhaka(2026, 11, 1, 0)
	if q.ValidUntil == nil || !q.ValidUntil.Equal(want) {
		t.Fatalf("valid until %v, want %v (season starts in November)", q.ValidUntil, want)
	}
}

func TestRoundToStep(t *testing.T) {
	cases := []struct {
		num, den, step, want int64
	}{
		{123250, 1, 100, 123300}, // ৳1,232.50 → ৳1,233
		{123249, 1, 100, 123200},
		{123250, 1, 1, 123250},
		{123250, 1, 0, 123250},
		{1232505, 10, 1, 123251}, // 12325.05 paisa → half away from zero
		{-150, 1, 100, -200},
		{-149, 1, 100, -100},
		{123250, 1, 1000, 123000},
		{123500, 1, 1000, 124000},
	}
	for _, c := range cases {
		if got := roundToStep(big.NewInt(c.num), big.NewInt(c.den), c.step); got != c.want {
			t.Errorf("roundToStep(%d/%d, %d) = %d, want %d", c.num, c.den, c.step, got, c.want)
		}
	}
	// 100% off never goes negative
	e := PriceEvent{PercentOffBPS: ptr(10000)}
	if got := applyEvent(e, 99999, 100); got != 0 {
		t.Fatalf("100%% off = %d", got)
	}
}

func TestNextSeasonStartAndEnd(t *testing.T) {
	months := []int{11, 12, 1, 2}
	cases := []struct {
		at    time.Time
		start time.Time
	}{
		{dhaka(2026, 10, 20, 10), dhaka(2026, 11, 1, 0)},
		{dhaka(2026, 11, 1, 0), dhaka(2026, 11, 1, 0)}, // starts today
		{dhaka(2026, 11, 18, 10), dhaka(2027, 11, 1, 0)},
		{dhaka(2027, 2, 28, 10), dhaka(2027, 11, 1, 0)},
	}
	for _, c := range cases {
		got, ok := nextSeasonStart(months, c.at, clock.Dhaka)
		if !ok || !got.Equal(c.start) {
			t.Errorf("nextSeasonStart(%v) = %v, want %v", c.at, got, c.start)
		}
	}
	if end := seasonEndFrom(months, dhaka(2026, 11, 1, 0)); !end.Equal(dhaka(2027, 2, 28, 0)) {
		t.Errorf("season end = %v", end)
	}
	if _, ok := nextSeasonStart(nil, dhaka(2026, 1, 1, 0), clock.Dhaka); ok {
		t.Error("empty season has a start")
	}
	// two blocks: April and October
	got, _ := nextSeasonStart([]int{4, 10}, dhaka(2027, 5, 1, 0), clock.Dhaka)
	if !got.Equal(dhaka(2027, 10, 1, 0)) {
		t.Errorf("two blocks: %v", got)
	}
}

func TestFormatMonths(t *testing.T) {
	cases := []struct {
		in   []int
		want string
	}{
		{[]int{11, 12, 1, 2}, "Nov–Feb"},
		{[]int{1, 2, 11, 12}, "Nov–Feb"},
		{[]int{6, 7, 8, 9}, "Jun–Sep"},
		{[]int{4}, "Apr"},
		{[]int{10, 4}, "Apr, Oct"},
		{[]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, "all year"},
		{nil, ""},
	}
	for _, c := range cases {
		if got := formatMonths(c.in); got != c.want {
			t.Errorf("formatMonths(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := formatBPS(1250); got != "12.5%" {
		t.Errorf("formatBPS = %q", got)
	}
}

// Regression (UI review 2026-12-01): a hidden off-season product's quote stays put through store-wide events
// (they never un-hide it), so valid_until points at the next boundary that matters: a targeted event or
// the season flip.
func TestValidUntilOfAHiddenProductSkipsStoreWideEvents(t *testing.T) {
	p := winter(contracts.OffSeasonHide) // in season Nov–Feb
	at := dhaka(2027, 4, 1, 9)
	boishakh := ev("boishakh", ScopeAll, nil, 0, dhaka(2027, 4, 8, 0), dhaka(2027, 4, 20, 0), 1000)
	q := computeQuote(p, []PriceEvent{boishakh}, at, clock.Dhaka, 100)
	if q.Available || q.ValidUntil == nil || !q.ValidUntil.Equal(dhaka(2027, 11, 1, 0).UTC()) {
		t.Fatalf("hidden product: available=%v valid_until=%v, want the season start", q.Available, q.ValidUntil)
	}
	targeted := ev("shawl_drop", ScopeProduct, &pid, 0, dhaka(2027, 5, 1, 0), dhaka(2027, 5, 3, 0), 1000)
	q = computeQuote(p, []PriceEvent{boishakh, targeted}, at, clock.Dhaka, 100)
	if q.ValidUntil == nil || !q.ValidUntil.Equal(dhaka(2027, 5, 1, 0).UTC()) {
		t.Fatalf("targeted event ignored: valid_until=%v", q.ValidUntil)
	}
	// a shown (priced) off-season product still changes with the store-wide sale
	q = computeQuote(winter(contracts.OffSeasonPrice), []PriceEvent{boishakh}, at, clock.Dhaka, 100)
	if q.ValidUntil == nil || !q.ValidUntil.Equal(dhaka(2027, 4, 8, 0).UTC()) {
		t.Fatalf("priced off-season product: valid_until=%v", q.ValidUntil)
	}
}

// Branch precedence vectors (public beta B7): at a branch its price is the regular price (season, off-season and
// events apply on top of it), only workspace-wide events and those limited to the branch apply, a quote without a
// branch (the online channels) never sees a branch price or a branch event, and between events of the same priority
// and scope specificity the branch-limited one wins at its branches.
func TestBranchQuotePrecedence(t *testing.T) {
	jan := dhaka(2027, 1, 15, 12)
	jun := dhaka(2027, 6, 15, 12)
	gulshan := uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	ctg := uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	notSeasonal := pricingProduct{ID: pid, ParentID: &parentID, CategoryPath: []uuid.UUID{catID, catRoot}, ListPriceMinor: 245000,
		Currency: "BDT", OffSeasonBehavior: contracts.OffSeasonPrice}
	at := func(ids ...uuid.UUID) func(PriceEvent) PriceEvent {
		return func(e PriceEvent) PriceEvent { e.BranchIDs = ids; return e }
	}
	eidStart, eidEnd := dhaka(2027, 6, 1, 0), dhaka(2027, 6, 20, 0)
	bp := func(v int64) *int64 { return &v }
	cases := []struct {
		name        string
		p           pricingProduct
		branch      *uuid.UUID
		branchPrice *int64
		events      []PriceEvent
		at          time.Time
		price, list int64
		rule        string
		detail      string
	}{
		{"no branch: list price", notSeasonal, nil, bp(199000), nil, jun, 245000, 245000, contracts.RuleBase, "regular price"},
		{"branch price beats the product price", notSeasonal, &gulshan, bp(199000), nil, jun, 199000, 199000, contracts.RuleBase, "branch price"},
		{"branch without a price: the product price", notSeasonal, &ctg, nil, nil, jun, 245000, 245000, contracts.RuleBase, "regular price"},
		{"in season at a branch: the branch price", winter(contracts.OffSeasonPrice), &gulshan, bp(139000), nil, jan, 139000, 139000,
			contracts.RuleSeason, ""},
		{"off season at a branch: the off-season price still applies", winter(contracts.OffSeasonPrice), &gulshan, bp(139000), nil, jun,
			115000, 139000, contracts.RuleOffSeason, ""},
		{"percent event applies on the branch price", notSeasonal, &gulshan, bp(200000),
			[]PriceEvent{ev("eid", ScopeAll, nil, 0, eidStart, eidEnd, 1000)}, jun, 180000, 200000, "event:eid", ""},
		{"branch event applies at its branch", notSeasonal, &gulshan, nil,
			[]PriceEvent{at(gulshan)(ev("gulshan_week", ScopeAll, nil, 0, eidStart, eidEnd, 2000))}, jun, 196000, 245000, "event:gulshan_week", ""},
		{"branch event skipped at another branch", notSeasonal, &ctg, nil,
			[]PriceEvent{at(gulshan)(ev("gulshan_week", ScopeAll, nil, 0, eidStart, eidEnd, 2000))}, jun, 245000, 245000, contracts.RuleBase, ""},
		{"branch event never reaches an online quote", notSeasonal, nil, nil,
			[]PriceEvent{at(gulshan, ctg)(ev("outlets", ScopeAll, nil, 50, eidStart, eidEnd, 2000))}, jun, 245000, 245000, contracts.RuleBase, ""},
		{"same priority and scope: the branch event wins", notSeasonal, &gulshan, nil, []PriceEvent{
			ev("eid", ScopeAll, nil, 0, eidStart, eidEnd, 1000),
			at(gulshan)(ev("gulshan_eid", ScopeAll, nil, 0, eidStart, eidEnd, 1500))}, jun, 208300, 245000, "event:gulshan_eid", ""},
		{"same priority: a more specific workspace event beats a branch store-wide one", notSeasonal, &gulshan, nil, []PriceEvent{
			ev("panjabi", ScopeProduct, &pid, 0, eidStart, eidEnd, 500),
			at(gulshan)(ev("gulshan_all", ScopeAll, nil, 0, eidStart, eidEnd, 3000))}, jun, 232800, 245000, "event:panjabi", ""},
		{"higher priority workspace event beats the branch event", notSeasonal, &gulshan, nil, []PriceEvent{
			ev("mega", ScopeAll, nil, 10, eidStart, eidEnd, 3000),
			at(gulshan)(ev("gulshan_eid", ScopeProduct, &pid, 0, eidStart, eidEnd, 1500))}, jun, 171500, 245000, "event:mega", ""},
		{"fixed-price branch event over a branch price", notSeasonal, &gulshan, bp(199000), []PriceEvent{func() PriceEvent {
			e := at(gulshan)(ev("flash", ScopeProduct, &pid, 0, eidStart, eidEnd, 1))
			e.PercentOffBPS, e.PriceMinor = nil, bp(149000)
			return e
		}()}, jun, 149000, 199000, "event:flash", ""},
		{"store-wide branch event does not un-hide", winter(contracts.OffSeasonHide), &gulshan, bp(139000),
			[]PriceEvent{at(gulshan)(ev("gulshan_all", ScopeAll, nil, 0, eidStart, eidEnd, 1000))}, jun, 139000, 139000, contracts.RuleOffSeason, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := computeBranchQuote(c.p, c.branch, c.branchPrice, c.events, c.at, clock.Dhaka, 100)
			if q.Price.Minor != c.price || q.ListPrice.Minor != c.list || q.Rule != c.rule || (c.detail != "" && q.Detail != c.detail) {
				t.Fatalf("got price=%d list=%d rule=%q detail=%q; want %d %d %q %q", q.Price.Minor, q.ListPrice.Minor, q.Rule, q.Detail,
					c.price, c.list, c.rule, c.detail)
			}
			if (c.branch == nil) != (q.BranchID == nil) || (c.branch != nil && *q.BranchID != *c.branch) {
				t.Fatalf("quote branch = %v, want %v", q.BranchID, c.branch)
			}
		})
	}
}

// A branch event's boundaries bound a branch quote's valid_until; they never bound an online quote.
func TestBranchQuoteValidUntil(t *testing.T) {
	gulshan := uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	p := pricingProduct{ID: pid, ListPriceMinor: 100000, Currency: "BDT", OffSeasonBehavior: contracts.OffSeasonPrice}
	e := ev("gulshan_week", ScopeAll, nil, 0, dhaka(2027, 6, 1, 0), dhaka(2027, 6, 8, 0), 1000)
	e.BranchIDs = []uuid.UUID{gulshan}
	now := dhaka(2027, 5, 20, 12)
	if q := computeBranchQuote(p, &gulshan, nil, []PriceEvent{e}, now, clock.Dhaka, 100); q.ValidUntil == nil || !q.ValidUntil.Equal(e.StartsAt) {
		t.Fatalf("branch quote valid_until = %v, want %v", q.ValidUntil, e.StartsAt)
	}
	if q := computeBranchQuote(p, nil, nil, []PriceEvent{e}, now, clock.Dhaka, 100); q.ValidUntil != nil {
		t.Fatalf("online quote valid_until = %v, want none", q.ValidUntil)
	}
}

func TestNormalizeBranchIDs(t *testing.T) {
	a := uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	b := uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	got := normalizeBranchIDs([]uuid.UUID{a, b, a, uuid.Nil})
	if len(got) != 2 || got[0] != b || got[1] != a {
		t.Fatalf("normalizeBranchIDs = %v", got)
	}
	if got := normalizeBranchIDs(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil = %#v, want an empty list", got)
	}
}
