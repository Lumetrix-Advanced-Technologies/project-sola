package pulse

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func defaultCfg(t *testing.T) Settings {
	t.Helper()
	var cfg Settings
	cfg.CODFeeBPS, cfg.GatewayFeeBPS, cfg.PackagingCostMinor = 100, 150, 2000
	cfg.ShippingCostInsideDhakaMinor, cfg.ShippingCostOutsideDhakaMinor, cfg.ReturnShippingRatioBP = 6000, 11000, 5000
	cfg.ReportingCurrency, cfg.AttributionWindowDays, cfg.AttributionModel = "BDT", 7, ModelLastTouch
	cfg.AdsBackfillDays, cfg.AdsLookbackDays = 60, 3
	return cfg
}

func ptr[T any](v T) *T { return &v }

func TestStageOf(t *testing.T) {
	for status, want := range map[string]int{"draft": StageCart, "pending_verification": StagePlaced, "voice_confirming": StagePlaced,
		"advance_required": StagePlaced, "ready_for_dispatch": StageVerified, "dispatched": StageDispatched, "refused": StageDispatched,
		"returned": StageDispatched, "delivered": StageDelivered} {
		if got, ok := StageOf(status); !ok || got != want {
			t.Errorf("StageOf(%q) = %d, %v; want %d", status, got, ok, want)
		}
	}
	for _, s := range []string{"cancelled", "", "weird"} {
		if _, ok := StageOf(s); ok {
			t.Errorf("StageOf(%q) must carry no stage", s)
		}
	}
}

// The net-realised-profit formula, one case per rule of the cost model.
func TestComputeEconomics(t *testing.T) {
	cfg := defaultCfg(t)
	cases := []struct {
		name string
		in   EconInput
		want Econ
	}{
		{"delivered COD, order-line cost, courier fee reported",
			EconInput{Status: "delivered", Dispatched: true, Delivered: true, TotalMinor: 120000, TaxMinor: 10000, LinesCostMinor: 40000, LinesCostComplete: true,
				HasLines: true, ForwardFeeMinor: ptr(int64(7000)), ForwardFeeRank: 2},
			Econ{RevenueExVAT: 110000, COGS: 40000, ForwardFee: 7000, CODFee: 1200, Packaging: 2000, NetProfit: 59800, COGSSource: CogsOrderLines, ShippingSource: ShipDelivered}},
		{"stock cost beats order lines",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, LinesCostMinor: 30000, LinesCostComplete: true, HasLines: true, StockCostMinor: ptr(int64(35000)),
				ForwardFeeMinor: ptr(int64(6000)), ForwardFeeRank: 3},
			Econ{RevenueExVAT: 100000, COGS: 35000, ForwardFee: 6000, CODFee: 1000, Packaging: 2000, NetProfit: 56000, COGSSource: CogsStock, ShippingSource: ShipSettled}},
		{"catalog cost when lines carry none",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, HasLines: true, CatalogCostMinor: ptr(int64(25000)), Zone: "outside_dhaka"},
			Econ{RevenueExVAT: 100000, COGS: 25000, ForwardFee: 11000, CODFee: 1000, Packaging: 2000, NetProfit: 61000, COGSSource: CogsCatalog, ShippingSource: ShipEstimate}},
		{"partial line cost used (flagged by source) when nothing better exists",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, HasLines: true, LinesCostMinor: 12000, LinesCostComplete: false, Zone: "inside_dhaka"},
			Econ{RevenueExVAT: 100000, COGS: 12000, ForwardFee: 6000, CODFee: 1000, Packaging: 2000, NetProfit: 79000, COGSSource: CogsOrderLines, ShippingSource: ShipEstimate}},
		{"refused: pays forward + return courier, packaging, no revenue",
			EconInput{Failed: true, Dispatched: true, TotalMinor: 100000, ForwardFeeMinor: ptr(int64(7000)), ForwardFeeRank: 2, ReturnFeeMinor: ptr(int64(3000))},
			Econ{ForwardFee: 7000, ReturnFee: 3000, Packaging: 2000, NetProfit: -12000, COGSSource: CogsNone, ShippingSource: ShipDelivered}},
		{"refused with no courier report: forward estimated, return = 50 % of forward",
			EconInput{Failed: true, Dispatched: true, TotalMinor: 100000, Zone: "outside_dhaka"},
			Econ{ForwardFee: 11000, ReturnFee: 5500, Packaging: 2000, NetProfit: -18500, COGSSource: CogsNone, ShippingSource: ShipEstimate}},
		{"cancelled before dispatch costs nothing",
			EconInput{Status: "cancelled", TotalMinor: 100000},
			Econ{COGSSource: CogsNone, ShippingSource: ShipNone}},
		{"in flight: dispatched, not yet delivered: costs without revenue",
			EconInput{Dispatched: true, TotalMinor: 100000, Zone: "inside_dhaka"},
			Econ{ForwardFee: 6000, Packaging: 2000, NetProfit: -8000, COGSSource: CogsNone, ShippingSource: ShipEstimate}},
		{"fully prepaid: gateway fee, no COD fee",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, PrepaidMinor: 100000, LinesCostMinor: 30000, LinesCostComplete: true, HasLines: true,
				ForwardFeeMinor: ptr(int64(6000)), ForwardFeeRank: 2},
			Econ{RevenueExVAT: 100000, COGS: 30000, ForwardFee: 6000, GatewayFee: 1500, Packaging: 2000, NetProfit: 60500, COGSSource: CogsOrderLines, ShippingSource: ShipDelivered}},
		{"advance fee: gateway fee on the advance, COD fee only on the rest",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, AdvancePaidMinor: 20000, LinesCostMinor: 30000, LinesCostComplete: true, HasLines: true,
				ForwardFeeMinor: ptr(int64(6000)), ForwardFeeRank: 2},
			Econ{RevenueExVAT: 100000, COGS: 30000, ForwardFee: 6000, CODFee: 800, GatewayFee: 300, Packaging: 2000, NetProfit: 60900, COGSSource: CogsOrderLines, ShippingSource: ShipDelivered}},
		{"courier-reported COD collected and COD fee win over the model",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, CODCollectedMinor: ptr(int64(90000)), CODFeeMinor: ptr(int64(1500)), HasLines: true,
				LinesCostMinor: 30000, LinesCostComplete: true, ForwardFeeMinor: ptr(int64(6000)), ForwardFeeRank: 3},
			Econ{RevenueExVAT: 100000, COGS: 30000, ForwardFee: 6000, CODFee: 1500, Packaging: 2000, NetProfit: 60500, COGSSource: CogsOrderLines, ShippingSource: ShipSettled}},
		{"COD fee follows the collected cash even when it differs from the total",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, CODCollectedMinor: ptr(int64(80000)), HasLines: true, LinesCostMinor: 30000, LinesCostComplete: true, Zone: "inside_dhaka"},
			Econ{RevenueExVAT: 100000, COGS: 30000, ForwardFee: 6000, CODFee: 800, Packaging: 2000, NetProfit: 61200, COGSSource: CogsOrderLines, ShippingSource: ShipEstimate}},
		{"allocated ad cost reduces profit",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, HasLines: true, LinesCostMinor: 30000, LinesCostComplete: true, Zone: "inside_dhaka", AdAllocatedMinor: 15000},
			Econ{RevenueExVAT: 100000, COGS: 30000, ForwardFee: 6000, CODFee: 1000, Packaging: 2000, AdAllocated: 15000, NetProfit: 46000, COGSSource: CogsOrderLines, ShippingSource: ShipEstimate}},
		{"negative stock cost is clamped",
			EconInput{Delivered: true, Dispatched: true, TotalMinor: 50000, StockCostMinor: ptr(int64(-100)), Zone: "inside_dhaka"},
			Econ{RevenueExVAT: 50000, COGS: 0, ForwardFee: 6000, CODFee: 500, Packaging: 2000, NetProfit: 41500, COGSSource: CogsStock, ShippingSource: ShipEstimate}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ComputeEconomics(c.in, cfg); got != c.want {
				t.Errorf("\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// Settings drive the model: a changed cod fee, packaging or estimate changes the result.
func TestComputeEconomicsFollowsSettings(t *testing.T) {
	cfg := defaultCfg(t)
	cfg.CODFeeBPS, cfg.PackagingCostMinor, cfg.ShippingCostInsideDhakaMinor = 250, 3500, 8000
	in := EconInput{Delivered: true, Dispatched: true, TotalMinor: 100000, HasLines: true, LinesCostMinor: 30000, LinesCostComplete: true, Zone: "inside_dhaka"}
	got := ComputeEconomics(in, cfg)
	if got.CODFee != 2500 || got.Packaging != 3500 || got.ForwardFee != 8000 || got.NetProfit != 100000-30000-8000-2500-3500 {
		t.Fatalf("%+v", got)
	}
}

func TestAllocateEven(t *testing.T) {
	cases := []struct {
		total int64
		n     int
		want  []int64
	}{
		{50000, 3, []int64{16667, 16667, 16666}},
		{10, 3, []int64{4, 3, 3}},
		{100, 4, []int64{25, 25, 25, 25}},
		{1, 3, []int64{1, 0, 0}},
		{0, 3, []int64{0, 0, 0}},
		{-5, 2, []int64{0, 0}},
		{99, 1, []int64{99}},
		{99, 0, nil},
	}
	for _, c := range cases {
		got := AllocateEven(c.total, c.n)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("AllocateEven(%d, %d) = %v, want %v", c.total, c.n, got, c.want)
		}
		var sum int64
		for _, v := range got {
			sum += v
		}
		if c.total > 0 && c.n > 0 && sum != c.total {
			t.Errorf("AllocateEven(%d, %d) sums to %d", c.total, c.n, sum)
		}
	}
}

func TestChooseAttribution(t *testing.T) {
	base := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	conv, other, contact := uuid.New(), uuid.New(), uuid.New()
	order := OrderRef{OrderID: uuid.New(), ConversationID: &conv, ContactID: &contact, CreatedAt: base}
	touch := func(c uuid.UUID, ad, camp string, at time.Time) Touch {
		return Touch{ConversationID: c, ContactID: &contact, AdRef: ad, CampaignRef: camp, At: at}
	}
	window := 7 * 24 * time.Hour
	cases := []struct {
		name    string
		order   OrderRef
		touches []Touch
		model   string
		ok      bool
		wantAd  string
		model_  string
	}{
		{"no touches is organic", order, nil, ModelLastTouch, false, "", ""},
		{"single touch", order, []Touch{touch(conv, "a1", "c1", base.Add(-time.Hour))}, ModelLastTouch, true, "a1", ModelLastTouch},
		{"last touch takes the latest", order, []Touch{touch(conv, "a1", "c1", base.Add(-48*time.Hour)), touch(conv, "a2", "c2", base.Add(-time.Hour))}, ModelLastTouch, true, "a2", ModelLastTouch},
		{"first touch takes the earliest", order, []Touch{touch(conv, "a1", "c1", base.Add(-48*time.Hour)), touch(conv, "a2", "c2", base.Add(-time.Hour))}, ModelFirstTouch, true, "a1", ModelFirstTouch},
		{"touch older than the window is ignored", order, []Touch{touch(conv, "a1", "c1", base.Add(-8*24*time.Hour))}, ModelLastTouch, false, "", ""},
		{"touch just inside the window counts", order, []Touch{touch(conv, "a1", "c1", base.Add(-7*24*time.Hour+time.Minute))}, ModelLastTouch, true, "a1", ModelLastTouch},
		{"touch recorded a moment after the order (skew) counts", order, []Touch{touch(conv, "a1", "c1", base.Add(30*time.Minute))}, ModelLastTouch, true, "a1", ModelLastTouch},
		{"touch long after the order does not", order, []Touch{touch(conv, "a1", "c1", base.Add(3*time.Hour))}, ModelLastTouch, false, "", ""},
		{"own conversation beats the contact's other conversations", order,
			[]Touch{touch(other, "a-other", "c-other", base.Add(-time.Minute)), touch(conv, "a-own", "c-own", base.Add(-5*time.Hour))}, ModelLastTouch, true, "a-own", ModelLastTouch},
		{"contact touch used when the order has no conversation", OrderRef{OrderID: order.OrderID, ContactID: &contact, CreatedAt: base},
			[]Touch{touch(other, "a-c", "c-c", base.Add(-time.Hour))}, ModelLastTouch, true, "a-c", ModelLastTouch},
		{"another contact's touch never counts", OrderRef{OrderID: order.OrderID, ConversationID: &conv, CreatedAt: base},
			[]Touch{{ConversationID: other, ContactID: ptr(uuid.New()), AdRef: "x", At: base.Add(-time.Hour)}}, ModelLastTouch, false, "", ""},
		{"the order's own reference wins over touches", OrderRef{OrderID: order.OrderID, ConversationID: &conv, ContactID: &contact, AdRef: "a-ref", CampaignRef: "c-ref", CreatedAt: base},
			[]Touch{touch(conv, "a1", "c1", base.Add(-time.Hour))}, ModelLastTouch, true, "a-ref", ModelRefCode},
		{"ref code without touches", OrderRef{OrderID: order.OrderID, CampaignRef: "c-only", CreatedAt: base}, nil, ModelFirstTouch, true, "", ModelRefCode},
		{"ties break deterministically on ad then campaign", order,
			[]Touch{touch(conv, "a2", "c", base.Add(-time.Hour)), touch(conv, "a1", "c", base.Add(-time.Hour))}, ModelLastTouch, true, "a2", ModelLastTouch},
		{"touches without ad or campaign are ignored", order, []Touch{touch(conv, "", "", base.Add(-time.Hour))}, ModelLastTouch, false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ChooseAttribution(c.order, c.touches, c.model, window)
			if ok != c.ok || (ok && (got.AdRef != c.wantAd || got.Model != c.model_)) {
				t.Fatalf("got %+v ok=%v; want ad %q model %q ok=%v", got, ok, c.wantAd, c.model_, c.ok)
			}
		})
	}
	// a ref-code attribution reports the real touch time when the matching touch was seen
	at := base.Add(-3 * time.Hour)
	got, _ := ChooseAttribution(OrderRef{AdRef: "a1", CreatedAt: base}, []Touch{touch(conv, "a1", "c1", at)}, ModelLastTouch, window)
	if !got.TouchedAt.Equal(at) {
		t.Fatalf("ref code TouchedAt %v, want the touch time %v", got.TouchedAt, at)
	}
}

func TestConvertToBase(t *testing.T) {
	rates := map[string]string{"USD": "122.50", "EUR": "132.1234", "JPY": "0.81"}
	cases := []struct {
		minor    int64
		from, to string
		want     int64
		code     string
	}{
		{2550, "USD", "BDT", 312375, ""}, // $25.50 × 122.50
		{0, "USD", "BDT", 0, ""},         // zero needs no rate
		{12345, "BDT", "BDT", 12345, ""}, // same currency
		{100, "EUR", "BDT", 13212, ""},   // €1.00 × 132.1234 = ৳132.1234 → 13212 paisa (half-even)
		{1000, "JPY", "BDT", 81000, ""},  // ¥1000 (0 decimals) × 0.81 = ৳810.00 = 81000 paisa
		{100, "GBP", "BDT", 0, "fx_rate_missing"},
		{100, "usd", "bdt", 12250, ""}, // case-insensitive
	}
	for _, c := range cases {
		got, err := ConvertToBase(c.minor, c.from, c.to, rates)
		if c.code != "" {
			if !apperr.HasCode(err, c.code) {
				t.Errorf("ConvertToBase(%d %s): err %v, want code %s", c.minor, c.from, err, c.code)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("ConvertToBase(%d %s→%s) = %d, %v; want %d", c.minor, c.from, c.to, got, err, c.want)
		}
	}
	if _, err := ConvertToBase(100, "USD", "BDT", map[string]string{"USD": "abc"}); !apperr.HasCode(err, "fx_rate_invalid") {
		t.Errorf("invalid rate: %v", err)
	}
	if _, err := ConvertToBase(100, "USD", "BDT", map[string]string{"USD": "0"}); !apperr.HasCode(err, "fx_rate_invalid") {
		t.Errorf("zero rate: %v", err)
	}
}

func TestRatioAndBP(t *testing.T) {
	if Ratio(5, 0) != 0 || Ratio(11, 4) != 2.75 || Ratio(1, 3) != 0.3333 {
		t.Error("Ratio")
	}
	if BP(1, 0) != 0 || BP(1, 4) != 2500 || BP(2, 3) != 6667 || BP(-1, 3) != -3333 {
		t.Errorf("BP %d %d %d", BP(1, 4), BP(2, 3), BP(-1, 3))
	}
}

func TestParseRange(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC) // 10:00 Dhaka
	cases := []struct {
		from, to string
		wantFrom string
		wantTo   string
		days     int
		bad      string
	}{
		{"", "", "2026-10-20", "2026-11-18", 30, ""},
		{"2026-11-01", "2026-11-07", "2026-11-01", "2026-11-07", 7, ""},
		{"", "2026-11-10", "2026-10-12", "2026-11-10", 30, ""},
		{"2026-11-10", "", "2026-11-10", "2026-11-18", 9, ""},
		{"2026-11-07", "2026-11-01", "", "", 0, "from"},
		{"nope", "", "", "", 0, "from"},
		{"", "2026-13-40", "", "", 0, "to"},
		{"2025-01-01", "2026-11-18", "", "", 0, "from"}, // over 366 days
	}
	for _, c := range cases {
		r, err := ParseRange(c.from, c.to, now, clock.Dhaka)
		if c.bad != "" {
			e, ok := apperr.As(err)
			if !ok || len(e.Fields) == 0 || e.Fields[0].Field != c.bad {
				t.Errorf("ParseRange(%q, %q): err %v, want a %s field error", c.from, c.to, err, c.bad)
			}
			continue
		}
		if err != nil || r.FromDate() != c.wantFrom || r.ToDate() != c.wantTo || r.Days() != c.days {
			t.Errorf("ParseRange(%q, %q) = %s..%s (%d days), %v; want %s..%s (%d)", c.from, c.to, r.FromDate(), r.ToDate(), r.Days(), err, c.wantFrom, c.wantTo, c.days)
		}
	}
	r, _ := ParseRange("2026-11-01", "2026-11-10", now, clock.Dhaka)
	if p := r.Previous(); p.FromDate() != "2026-10-22" || p.ToDate() != "2026-10-31" || p.Days() != 10 {
		t.Errorf("Previous: %s..%s", p.FromDate(), p.ToDate())
	}
	if d := r.Dates(); len(d) != 10 || d[0] != "2026-11-01" || d[9] != "2026-11-10" {
		t.Errorf("Dates: %v", d)
	}
}

// BUG-1043: "today" and the default range are the workspace's days. At 00:30 on Sunday 13 Dec in Sydney it is still
// Saturday in Dhaka; a range across the end of daylight saving (5 Apr 2026, a 25-hour day) still counts days.
func TestParseRangeWorkspaceZone(t *testing.T) {
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	now := time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC)
	r, err := ParseRange("", "", now, syd)
	if err != nil || r.ToDate() != "2026-12-13" || r.FromDate() != "2026-11-14" || r.Days() != 30 {
		t.Fatalf("Sydney default range %s..%s (%d) %v", r.FromDate(), r.ToDate(), r.Days(), err)
	}
	if d, _ := ParseRange("", "", now, clock.Dhaka); d.ToDate() != "2026-12-12" {
		t.Fatalf("Dhaka today %s", d.ToDate())
	}
	r, err = ParseRange("2026-04-01", "2026-04-10", now, syd)
	if err != nil || r.Days() != 10 || len(r.Dates()) != 10 || r.Dates()[4] != "2026-04-05" || r.Previous().ToDate() != "2026-03-31" {
		t.Fatalf("DST range %v %v", r.Dates(), err)
	}
	if v := rangeView(r); v.Timezone != "Australia/Sydney" || v.Days != 10 {
		t.Fatalf("range view %+v", v)
	}
	if d, _ := ParseRange("", "", now, clock.Dhaka); rangeView(d).Timezone != clock.DhakaZone {
		t.Fatalf("Dhaka range view %+v", rangeView(d))
	}
}

func TestChunkDays(t *testing.T) {
	from, _ := clock.ParseDhakaDate("2026-01-01")
	to, _ := clock.ParseDhakaDate("2026-03-10") // 69 days
	chunks := chunkDays(from, to, 31)
	if len(chunks) != 3 || chunks[0].Days() != 31 || chunks[1].Days() != 31 || chunks[2].Days() != 7 || chunks[2].ToDate() != "2026-03-10" {
		t.Fatalf("chunks: %+v", chunks)
	}
	if one := chunkDays(from, from, 31); len(one) != 1 || one[0].Days() != 1 {
		t.Fatalf("single day: %+v", one)
	}
}

func TestSyncWindow(t *testing.T) {
	cfg := defaultCfg(t) // backfill 60, lookback 3
	today, _ := clock.ParseDhakaDate("2026-11-18")
	day := func(s string) *time.Time { d, _ := clock.ParseDhakaDate(s); return &d }
	cases := []struct {
		name     string
		through  *time.Time
		force    int
		wantFrom string
	}{
		{"first sync backfills 60 days", nil, 0, "2026-09-20"},
		{"normal sync re-reads the lookback window", day("2026-11-18"), 0, "2026-11-16"},
		{"after an outage it resumes where it stopped", day("2026-11-10"), 0, "2026-11-11"},
		{"a very long outage is capped at the backfill", day("2026-05-01"), 0, "2026-09-20"},
		{"operator override", day("2026-11-18"), 10, "2026-11-09"},
		{"override longer than the backfill is honoured", nil, 120, "2026-07-22"},
	}
	for _, c := range cases {
		from, to := syncWindow(c.through, today, cfg, c.force)
		if from.Format("2006-01-02") != c.wantFrom || to.Format("2006-01-02") != "2026-11-18" {
			t.Errorf("%s: window %s..%s, want from %s", c.name, from.Format("2006-01-02"), to.Format("2006-01-02"), c.wantFrom)
		}
	}
	// BUG-1043: synced_through reads back at UTC midnight; west of UTC that instant is the evening before, and the
	// window must still resume the day after it (a midnight of the workspace's zone, which the adapter reads days in)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	nyToday := time.Date(2026, 11, 18, 0, 0, 0, 0, ny)
	through := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	from, _ := syncWindow(&through, nyToday, cfg, 0)
	if from.Format("2006-01-02") != "2026-11-11" || from.Location() != ny || from.Hour() != 0 {
		t.Fatalf("New York window from %v", from)
	}
}

func TestMergeCosts(t *testing.T) {
	var c costRow
	mergeCosts(&c, costUpdate{Courier: "pathao", ForwardFee: ptr(int64(8000)), ForwardRank: rankBooked})
	mergeCosts(&c, costUpdate{ForwardFee: ptr(int64(7000)), ForwardRank: rankDelivered, ReturnFee: ptr(int64(3000))})
	mergeCosts(&c, costUpdate{ForwardFee: ptr(int64(9999)), ForwardRank: rankBooked}) // a late weaker report
	if *c.ForwardFeeMinor != 7000 || c.ForwardFeeRank != rankDelivered || *c.ReturnFeeMinor != 3000 || c.Courier != "pathao" {
		t.Fatalf("%+v", c)
	}
	mergeCosts(&c, costUpdate{ForwardFee: ptr(int64(0)), ForwardRank: rankSettled, CODFee: ptr(int64(700))}) // settled zero is real
	if *c.ForwardFeeMinor != 0 || c.ForwardFeeRank != rankSettled || *c.CODFeeMinor != 700 {
		t.Fatalf("%+v", c)
	}
	mergeCosts(&c, costUpdate{AdvancePaid: map[string]int64{"a1": 20000}})
	mergeCosts(&c, costUpdate{AdvancePaid: map[string]int64{"a1": 20000, "a2": 5000}, AdvanceRefunded: map[string]int64{"a2": 5000}})
	if got := c.advanceNet(); got != 20000 {
		t.Fatalf("advance net %d, want 20000", got)
	}
	var early costRow // a refund seen before its payment still nets out
	mergeCosts(&early, costUpdate{AdvanceRefunded: map[string]int64{"x": 4000}})
	mergeCosts(&early, costUpdate{AdvancePaid: map[string]int64{"x": 4000, "y": 1000}})
	if got := early.advanceNet(); got != 1000 {
		t.Fatalf("early refund: net %d, want 1000", got)
	}
}

func TestMergeFactsTimelineAndStaleness(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 11, 10, h, 0, 0, 0, time.UTC) }
	created := at(8)
	r := econRow{CreatedAt: created, Status: "draft", LinesCostComplete: true}
	mergeFacts(&r, orderFacts{Status: "pending_verification", Version: 2, At: at(9), CreatedAt: created, TotalMinor: 1000, ConfirmedAt: ptr(at(9))})
	if r.Stage != StagePlaced || r.PlacedAt == nil || !r.PlacedAt.Equal(at(9)) || r.Status != "pending_verification" || r.TotalMinor != 1000 {
		t.Fatalf("after placed: %+v", r)
	}
	// a stale amendment (older version) changes nothing; a newer one updates amounts but not the status
	mergeFacts(&r, orderFacts{Status: "", Version: 1, TotalMinor: 5})
	if r.TotalMinor != 1000 {
		t.Fatalf("stale version overwrote the amount: %d", r.TotalMinor)
	}
	mergeFacts(&r, orderFacts{Status: "", Version: 3, TotalMinor: 1200})
	if r.TotalMinor != 1200 || r.Status != "pending_verification" || r.OrderVersion != 3 {
		t.Fatalf("amended: %+v", r)
	}
	// delivered before dispatched: stage jumps to 4; the late dispatched event still records its timestamp but cannot lower the stage or status
	mergeFacts(&r, orderFacts{Status: "delivered", Version: 6, At: at(20)})
	mergeFacts(&r, orderFacts{Status: "dispatched", Version: 5, At: at(12)})
	if r.Stage != StageDelivered || r.Status != "delivered" || r.DeliveredAt == nil || r.DispatchedAt == nil || !r.DispatchedAt.Equal(at(12)) {
		t.Fatalf("out of order: %+v", r)
	}
	// ad references and the conversation link are never erased by a later event without them
	conv := uuid.New()
	mergeFacts(&r, orderFacts{Status: "delivered", Version: 6, AdRef: "ad-1", CampaignRef: "c-1", ConversationID: &conv})
	mergeFacts(&r, orderFacts{Status: "delivered", Version: 6})
	if r.AdRef != "ad-1" || r.CampaignRef != "c-1" || r.ConversationID == nil || *r.ConversationID != conv {
		t.Fatalf("refs erased: %+v", r)
	}
}

func TestDeriveTimelineFallbacks(t *testing.T) {
	d := func(s string) time.Time { v, _ := clock.ParseDhakaDate(s); return v.Add(15 * time.Hour) }
	dayStr := func(p *time.Time) string {
		if p == nil {
			return "-"
		}
		return p.Format("2006-01-02")
	}
	// delivered order whose earlier events never arrived: placed → created day, dispatched → delivered day
	r := econRow{CreatedAt: d("2026-11-01"), Stage: StageDelivered, Status: "delivered", DeliveredAt: ptr(d("2026-11-03"))}
	deriveTimeline(&r, clock.Dhaka)
	if dayStr(r.PlacedOn) != "2026-11-01" || dayStr(r.DispatchedOn) != "2026-11-03" || dayStr(r.DeliveredOn) != "2026-11-03" || r.FailedOn != nil || r.CancelledOn != nil {
		t.Fatalf("delivered: placed %s dispatched %s delivered %s", dayStr(r.PlacedOn), dayStr(r.DispatchedOn), dayStr(r.DeliveredOn))
	}
	// a draft contributes to no KPI day
	draft := econRow{CreatedAt: d("2026-11-01"), Status: "draft"}
	deriveTimeline(&draft, clock.Dhaka)
	if len(timelineDays(draft)) != 0 || dayStr(&draft.CreatedOn) != "2026-11-01" {
		t.Fatalf("draft: %v", timelineDays(draft))
	}
	// the Dhaka day, not the UTC day: 20:00 UTC on 10 Nov is 02:00 on 11 Nov in Dhaka
	late := econRow{CreatedAt: time.Date(2026, 11, 10, 20, 0, 0, 0, time.UTC), Stage: StagePlaced, Status: "pending_verification",
		PlacedAt: ptr(time.Date(2026, 11, 10, 20, 0, 0, 0, time.UTC))}
	deriveTimeline(&late, clock.Dhaka)
	if dayStr(late.PlacedOn) != "2026-11-11" || late.CreatedOn.Format("2006-01-02") != "2026-11-11" {
		t.Fatalf("Dhaka day: placed %s created %s", dayStr(late.PlacedOn), late.CreatedOn.Format("2006-01-02"))
	}
	// BUG-1043: the workspace's day. 13:30 UTC on 12 Dec is 00:30 on Sunday 13 Dec in Sydney (19:30 Saturday in Dhaka)
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	at := time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC)
	au := econRow{CreatedAt: at, Stage: StageDelivered, Status: "delivered", PlacedAt: &at, DeliveredAt: ptr(at.Add(30 * time.Hour))}
	deriveTimeline(&au, syd)
	if au.CreatedOn.Format("2006-01-02") != "2026-12-13" || dayStr(au.PlacedOn) != "2026-12-13" || dayStr(au.DeliveredOn) != "2026-12-14" {
		t.Fatalf("Sydney days: created %s placed %s delivered %s", au.CreatedOn.Format("2006-01-02"), dayStr(au.PlacedOn), dayStr(au.DeliveredOn))
	}
}

func TestFactsFromOrderEvent(t *testing.T) {
	id := uuid.New()
	occurred := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	delivered := occurred.Add(-time.Hour)
	ev := orderEvent{OrderID: id, Number: "SO-1", ToStatus: "delivered", Channel: "messenger", Currency: "bdt", TotalMinor: 5000, TaxMinor: 500, DeliveredAt: &delivered,
		CODCollectedMinor: ptr(int64(5000)), OrderVersion: 4}
	ev.Attribution.Source = "ad"
	ev.Attribution.AdRef = ptr(" ad-9 ")
	ev.Attribution.CampaignRef = ptr("camp-9")
	ev.Snapshot.Source.ConversationID = "not-a-uuid"
	ev.Snapshot.Source.PostID = "post-1"
	f, err := factsFromOrderEvent(EvOrderDelivered, occurred, ev)
	must.NoErr(t, err)
	if f.Status != "delivered" || !f.At.Equal(delivered) || f.Currency != "BDT" || f.AdRef != "ad-9" || f.CampaignRef != "camp-9" || f.ConversationID != nil ||
		f.PostID != "post-1" || f.Version != 4 || f.CreatedAt != occurred {
		t.Fatalf("%+v", f)
	}
	// amended re-states amounts only
	if f, _ := factsFromOrderEvent(EvOrderAmended, occurred, orderEvent{OrderID: id, ToStatus: "pending_verification", TotalMinor: 9}); f.Status != "" {
		t.Fatalf("amended carries status %q", f.Status)
	}
	// the status falls back to the event type; the snapshot's ad id backs up the attribution field
	ev2 := orderEvent{OrderID: id}
	ev2.Snapshot.Source.AdID = "snap-ad"
	if f, _ := factsFromOrderEvent(EvOrderRefused, occurred, ev2); f.Status != "refused" || f.AdRef != "snap-ad" {
		t.Fatalf("%+v", f)
	}
	if _, err := factsFromOrderEvent(EvOrderCreated, occurred, orderEvent{}); err == nil {
		t.Fatal("an order event without order_id must be rejected")
	}
}

func TestLinesCost(t *testing.T) {
	c := func(v int64) *int64 { return &v }
	lines := []factLine{{Qty: "2", UnitCostMinor: c(15000)}, {Qty: "1.5", UnitCostMinor: c(1000)}}
	if cost, ok := linesCost(lines, false); cost != 31500 || !ok {
		t.Fatalf("cost %d complete %v", cost, ok)
	}
	if cost, ok := linesCost(append(lines, factLine{Qty: "1"}), false); cost != 31500 || ok {
		t.Fatalf("a line without a cost makes the total incomplete: %d %v", cost, ok)
	}
	if _, ok := linesCost(lines, true); ok {
		t.Fatal("truncated lines are never complete")
	}
	if _, ok := linesCost([]factLine{{Qty: "abc", UnitCostMinor: c(1)}}, false); ok {
		t.Fatal("unparsable qty is never complete")
	}
}

func TestEconInputOfStatuses(t *testing.T) {
	cases := map[string]struct{ dispatched, delivered, failed bool }{
		"draft": {}, "pending_verification": {}, "ready_for_dispatch": {}, "cancelled": {},
		"delivered": {true, true, false}, "refused": {true, false, true}, "returned": {true, false, true}, "dispatched": {true, false, false},
	}
	for status, want := range cases {
		stage, _ := StageOf(status)
		in := econInputOf(econRow{Status: status, Stage: stage}, costRow{}, nil)
		if in.Dispatched != want.dispatched || in.Delivered != want.delivered || in.Failed != want.failed {
			t.Errorf("%s: %+v", status, in)
		}
	}
}

func TestSettingsValidateAndMask(t *testing.T) {
	cfg := defaultCfg(t)
	cfg.AdAccountIDs = []string{"act_123456"}
	must.NoErr(t, cfg.Validate(), "defaults invalid")
	bad := cfg
	bad.AttributionModel, bad.ReportingCurrency, bad.AdsLookbackDays, bad.MetaGraphAPIBase, bad.AdAccountIDs = "linear", "taka", 90, "http://evil.example", []string{"bad id"}
	e, ok := apperr.As(bad.Validate())
	if !ok || len(e.Fields) != 5 {
		t.Fatalf("expected 5 field errors, got %+v", e)
	}
	if maskSecret("") != "" || maskSecret("abcd") != "••••" || maskSecret("EAABsecret1234") != "••••••••1234" {
		t.Fatalf("mask: %q %q %q", maskSecret(""), maskSecret("abcd"), maskSecret("EAABsecret1234"))
	}
	eff := map[string]any{"meta_ads_access_token": "EAABsecret1234", "cod_fee_bps": 100}
	m := maskSettings(eff)
	if m["meta_ads_access_token"] == "EAABsecret1234" || m["cod_fee_bps"] != 100 || eff["meta_ads_access_token"] != "EAABsecret1234" {
		t.Fatalf("maskSettings must copy and mask: %v", m)
	}
}

func TestFinishCampaign(t *testing.T) {
	c := CampaignRow{SpendMinor: 60000, Orders: 4, Delivered: 2, Refused: 1, RevenueBookedMinor: 400000, RevenueDeliveredMinor: 200000}
	finishCampaign(&c, -5000, 50000, true)
	if c.InFlight != 1 || c.ROAS != 6.6667 || c.TrueROAS != 3.3333 || c.CPAMinor != 15000 || c.TrueCPAMinor != 30000 || c.DeliveryRateBP != 6667 ||
		c.UnallocatedSpendMinor != 10000 || c.NetProfitMinor == nil || *c.NetProfitMinor != -15000 {
		t.Fatalf("%+v net %v", c, c.NetProfitMinor)
	}
	var zero CampaignRow
	finishCampaign(&zero, 0, 0, false)
	if zero.ROAS != 0 || zero.CPAMinor != 0 || zero.NetProfitMinor != nil {
		t.Fatalf("zero campaign: %+v", zero)
	}
}

func TestWaterfallAddsUp(t *testing.T) {
	r := econRow{RevenueExVATMinor: 110000, COGSMinor: 40000, ForwardShippingMinor: 7000, CODFeeMinor: 1200, PackagingMinor: 2000, AdCostAllocatedMinor: 5000, NetProfitMinor: 54800}
	w := waterfallOf(r)
	var sum int64
	for _, s := range w[:len(w)-1] {
		sum += s.AmountMinor
	}
	if last := w[len(w)-1]; last.Key != "net_profit" || last.AmountMinor != sum {
		t.Fatalf("waterfall %+v does not add up to %d", w, sum)
	}
	if len(w) != 7 { // revenue, cogs, courier, cod fee, packaging, ad cost, net (zero lines are omitted)
		t.Fatalf("waterfall steps: %+v", w)
	}
}

// Regression (UI review 2026-12-01): a zero-cost stock move must not hide the line cost.
func TestZeroStockCostFallsBackToLineCost(t *testing.T) {
	cfg := Settings{}
	zero := int64(0)
	e := ComputeEconomics(EconInput{Status: "delivered", Delivered: true, Dispatched: true, TotalMinor: 198000,
		StockCostMinor: &zero, HasLines: true, LinesCostComplete: true, LinesCostMinor: 105000}, cfg)
	if e.COGS != 105000 || e.COGSSource != CogsOrderLines {
		t.Fatalf("cogs = %d (%s), want the line cost", e.COGS, e.COGSSource)
	}
	// a genuinely free item (no cost anywhere) keeps the stock answer
	e = ComputeEconomics(EconInput{Status: "delivered", Delivered: true, TotalMinor: 1000, StockCostMinor: &zero, HasLines: true, LinesCostComplete: true}, cfg)
	if e.COGS != 0 || e.COGSSource != CogsStock {
		t.Fatalf("free item cogs = %d (%s)", e.COGS, e.COGSSource)
	}
	pos := int64(99000)
	e = ComputeEconomics(EconInput{Status: "delivered", Delivered: true, TotalMinor: 198000, StockCostMinor: &pos, HasLines: true, LinesCostComplete: true, LinesCostMinor: 105000}, cfg)
	if e.COGS != 99000 || e.COGSSource != CogsStock {
		t.Fatalf("stock cost wins when known: %d (%s)", e.COGS, e.COGSSource)
	}
}
