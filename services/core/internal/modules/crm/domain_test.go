package crm

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func TestManifestIsValidAndDefaultsSatisfySchema(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschemax.Compile("settings/crm", m.Settings.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(m.Settings.Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	// every Settings field has a default and a schema property
	var cfg map[string]any
	b, _ := json.Marshal(defaultSettings)
	_ = json.Unmarshal(b, &cfg)
	props := m.Settings.Schema["properties"].(map[string]any)
	for k := range cfg {
		if _, ok := props[k]; !ok {
			t.Errorf("setting %s missing from schema", k)
		}
		if _, ok := m.Settings.Defaults[k]; !ok {
			t.Errorf("setting %s missing from defaults", k)
		}
	}
	// invalid values are rejected
	for _, bad := range []map[string]any{{"stale_deal_days": 0}, {"default_currency": "taka"}, {"unknown": true}, {"risk_tag_min_score": 101}} {
		if sch.Validate(bad) == nil {
			t.Errorf("schema accepted %v", bad)
		}
	}
	for _, a := range m.Actions {
		s, err := jsonschemax.Compile("action/"+a.Key, a.InputSchema)
		if err != nil {
			t.Fatalf("%s: %v", a.Key, err)
		}
		_ = s
	}
	// the spec's permissions, flags and actions are declared
	for _, p := range []string{PermRead, PermContactManage, PermDealManage, PermSegmentManage} {
		if !slices.ContainsFunc(m.Permissions, func(x module.Permission) bool { return x.Key == p }) {
			t.Errorf("permission %s missing", p)
		}
	}
	for _, e := range []string{EventContactCreated, EventContactUpdated, EventContactMerged, EventDealStageChanged, EventDealWon, EventDealLost} {
		if !slices.Contains(m.Publishes, e) || !events.ValidType(e) {
			t.Errorf("event %s not published/valid", e)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
		err  bool
	}{
		{[]string{"VIP", " winter  buyer ", "vip"}, []string{"vip", "winter-buyer"}, false},
		{[]string{"risk:high"}, []string{"risk:high"}, false},
		{[]string{"ঈদ ২০২৬"}, []string{"ঈদ-২০২৬"}, false},
		{[]string{""}, nil, true},
		{[]string{"a,b"}, nil, true},
		{[]string{"it's"}, nil, true},
		{[]string{strings.Repeat("x", 51)}, nil, true},
		{nil, []string{}, false},
	}
	for _, c := range cases {
		got, err := normalizeTags("tags", c.in)
		if (err != nil) != c.err {
			t.Fatalf("%v: err = %v", c.in, err)
		}
		if !c.err && !slices.Equal(got, c.want) {
			t.Errorf("%v → %v, want %v", c.in, got, c.want)
		}
	}
	many := make([]string, maxTags+1)
	for i := range many {
		many[i] = "t" + strings.Repeat("x", i%40) + string(rune('a'+i%26))
	}
	if _, err := normalizeTags("tags", many); err == nil {
		t.Error("too many tags accepted")
	}
}

func TestNormalizeEmailAndLocale(t *testing.T) {
	for in, ok := range map[string]bool{"a@b.example": true, " rahim@example.com ": true, "nope": false, "a@b": false, "a b@c.d": false,
		"@x.example": false, "x@": false, "a@@b.example": false} {
		if _, got := normalizeEmail(in); got != ok {
			t.Errorf("email %q ok=%v", in, got)
		}
	}
	for in, want := range map[string]string{"bn": LocaleBN, "bn-BD": LocaleBN, "BN_bd": LocaleBN, "en_GB": LocaleEN, "Banglish": LocaleBanglish,
		"fr": "", "": ""} {
		got, _ := normalizeLocale(in)
		if got != want {
			t.Errorf("locale %q → %q, want %q", in, got, want)
		}
	}
}

func TestAddressesKeepExactlyOneDefault(t *testing.T) {
	addr := func(line, district string, def bool) ContactAddress {
		return ContactAddress{Address: contracts.Address{Line1: line, District: district}, IsDefault: def}
	}
	cases := []struct {
		name    string
		in      []ContactAddress
		n       int
		def     int
		wantErr bool
	}{
		{"first becomes default", []ContactAddress{addr("A", "Dhaka", false), addr("B", "Sylhet", false)}, 2, 0, false},
		{"flagged wins", []ContactAddress{addr("A", "Dhaka", false), addr("B", "Sylhet", true), addr("C", "Feni", true)}, 3, 1, false},
		{"duplicate collapses and keeps flag", []ContactAddress{addr("A", "Dhaka", false), addr(" a ", "dhaka", true)}, 1, 0, false},
		{"empty address rejected", []ContactAddress{addr("", "", false)}, 0, 0, true},
	}
	for _, c := range cases {
		got, err := normalizeAddresses("addresses", c.in)
		if (err != nil) != c.wantErr {
			t.Fatalf("%s: err %v", c.name, err)
		}
		if c.wantErr {
			continue
		}
		if len(got) != c.n {
			t.Fatalf("%s: %d addresses", c.name, len(got))
		}
		defs := 0
		for i, a := range got {
			if a.IsDefault {
				defs++
				if i != c.def {
					t.Errorf("%s: default at %d, want %d", c.name, i, c.def)
				}
			}
			if a.Country != "BD" {
				t.Errorf("%s: country %q", c.name, a.Country)
			}
		}
		if defs != 1 {
			t.Errorf("%s: %d defaults", c.name, defs)
		}
	}
	list, ok := addAddress(nil, contracts.Address{Line1: "Road 1", District: "Dhaka"}, false)
	if !ok || len(list) != 1 || !list[0].IsDefault {
		t.Fatalf("first address must become default: %+v", list)
	}
	list, ok = addAddress(list, contracts.Address{Line1: "Road 2", District: "Khulna"}, true)
	if !ok || list[0].IsDefault || !list[1].IsDefault {
		t.Fatalf("makeDefault: %+v", list)
	}
	if _, ok := addAddress(list, contracts.Address{Line1: "road 2", District: "KHULNA"}, true); ok {
		t.Fatal("same address added twice")
	}
	merged := mergeAddresses(list[:1], list)
	if len(merged) != 2 || !merged[0].IsDefault || merged[1].IsDefault {
		t.Fatalf("merge keeps the winner's default: %+v", merged)
	}
}

func ts(min int) time.Time { return time.Date(2026, 11, 1, 10, min, 0, 0, time.UTC) }

func TestMergeOrderFactIsCommutativeAndIdempotent(t *testing.T) {
	oid, cid := uuid.New(), uuid.New()
	tp := func(m int) *time.Time { x := ts(m); return &x }
	obs := []orderFact{
		{OrderID: oid, ContactID: cid, Status: contracts.StatusDraft, StatusAt: ts(0), HasTotal: true, TotalMinor: 100000, TotalAt: ts(0), Number: "SO-1", Currency: "BDT"},
		{OrderID: oid, ContactID: cid, Status: contracts.StatusPendingVerification, StatusAt: ts(1), HasTotal: true, TotalMinor: 100000, TotalAt: ts(1), PlacedAt: tp(1)},
		{OrderID: oid, ContactID: cid, HasTotal: true, TotalMinor: 120000, TotalAt: ts(2)}, // amended
		{OrderID: oid, ContactID: cid, Status: contracts.StatusDispatched, StatusAt: ts(3), HasTotal: true, TotalMinor: 120000, TotalAt: ts(3), PlacedAt: tp(1)},
		{OrderID: oid, ContactID: cid, Status: contracts.StatusDelivered, StatusAt: ts(4), HasTotal: true, TotalMinor: 120000, TotalAt: ts(4), PlacedAt: tp(1), DeliveredAt: tp(4)},
	}
	fold := func(order []int) orderFact {
		var cur *orderFact
		for _, i := range order {
			next, _ := mergeOrderFact(cur, obs[i])
			cur = &next
		}
		return *cur
	}
	want := fold([]int{0, 1, 2, 3, 4})
	if want.Status != contracts.StatusDelivered || want.TotalMinor != 120000 || want.DeliveredAt == nil || !want.PlacedAt.Equal(ts(1)) || want.Number != "SO-1" {
		t.Fatalf("in-order fold = %+v", want)
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		perm := r.Perm(len(obs))
		// duplicates must not matter either
		perm = append(perm, perm[r.IntN(len(perm))])
		got := fold(perm)
		if !factEqual(got, want) {
			t.Fatalf("order %v: %+v != %+v", perm, got, want)
		}
	}
	if _, changed := mergeOrderFact(&want, obs[4]); changed {
		t.Fatal("re-applying an observation reported a change")
	}
	// a late "dispatched" never moves a delivered order back
	late := obs[3]
	late.StatusAt = ts(9)
	if got, _ := mergeOrderFact(&want, late); got.Status != contracts.StatusDelivered {
		t.Fatalf("late dispatched regressed status to %s", got.Status)
	}
}

func TestStatsFromFactsAndLifecycle(t *testing.T) {
	tp := func(m int) *time.Time { x := ts(m); return &x }
	facts := []orderFact{
		{Status: contracts.StatusDraft, TotalMinor: 999, Currency: "BDT"},
		{Status: contracts.StatusDelivered, TotalMinor: 245000, Currency: "BDT", PlacedAt: tp(1)},
		{Status: contracts.StatusDelivered, TotalMinor: 100, Currency: "USD", PlacedAt: tp(2)},
		{Status: contracts.StatusRefused, TotalMinor: 180000, Currency: "BDT", PlacedAt: tp(3)},
		{Status: contracts.StatusReturned, TotalMinor: 50000, Currency: "BDT", PlacedAt: tp(4)},
		{Status: contracts.StatusCancelled, TotalMinor: 70000, Currency: "BDT", PlacedAt: tp(9)},
		{Status: contracts.StatusDispatched, TotalMinor: 70000, Currency: "BDT", PlacedAt: tp(5)},
	}
	st := statsFromFacts(facts, "BDT")
	if st.OrdersCount != 6 || st.DeliveredCount != 2 || st.RefusedCount != 1 || st.ReturnedCount != 1 || st.CancelledCount != 1 {
		t.Fatalf("counts %+v", st)
	}
	if st.LTVMinor != 245000 {
		t.Fatalf("ltv %d (only delivered orders in the contact currency count)", st.LTVMinor)
	}
	if !st.LastOrderAt.Equal(ts(9)) || st.DeliveryRateBP == nil || *st.DeliveryRateBP != 5000 {
		t.Fatalf("last order %v rate %v", st.LastOrderAt, st.DeliveryRateBP)
	}
	if s := statsFromFacts(nil, "BDT"); s.DeliveryRateBP != nil || s.LastOrderAt != nil {
		t.Fatalf("empty stats %+v", s)
	}
	for _, c := range []struct {
		from Lifecycle
		del  int
		want Lifecycle
	}{
		{LifecycleLead, 0, LifecycleLead}, {LifecycleLead, 1, LifecycleCustomer}, {LifecycleVendor, 3, LifecycleVendor},
		{LifecycleBlocked, 2, LifecycleBlocked}, {LifecycleCustomer, 0, LifecycleCustomer},
	} {
		if got := promoteLifecycle(c.from, c.del); got != c.want {
			t.Errorf("promote(%s,%d)=%s", c.from, c.del, got)
		}
	}
	if strongerLifecycle(LifecycleCustomer, LifecycleBlocked) != LifecycleBlocked || strongerLifecycle(LifecycleVendor, LifecycleLead) != LifecycleVendor {
		t.Error("lifecycle precedence")
	}
}

func TestOrderObservation(t *testing.T) {
	oid, cid := uuid.New(), uuid.New()
	confirmed := ts(5)
	mk := func(typ string, d orderEventData) events.Event {
		b, _ := json.Marshal(d)
		return events.Event{Type: typ, OccurredAt: ts(30), Data: b}
	}
	total := int64(240000)
	after := int64(260000)
	cases := []struct {
		typ      string
		d        orderEventData
		status   contracts.OrderStatus
		total    int64
		ok       bool
		placed   bool
		delivAt  bool
		hasTotal bool
	}{
		{"sales.order.created", orderEventData{OrderID: oid, ContactID: &cid, TotalMinor: &total, Currency: "BDT"}, contracts.StatusDraft, total, true, false, false, true},
		{"sales.order.pending_verification", orderEventData{OrderID: oid, TotalMinor: &total, ConfirmedAt: &confirmed}, contracts.StatusPendingVerification, total, true, true, false, true},
		{"sales.order.delivered", orderEventData{OrderID: oid, TotalMinor: &total}, contracts.StatusDelivered, total, true, true, true, true},
		{"sales.order.amended", orderEventData{OrderID: oid, TotalMinor: &total, TotalAfterMinor: &after}, "", after, true, false, false, true},
		{"sales.order.tracking_attached", orderEventData{OrderID: oid, Status: "dispatched"}, contracts.StatusDispatched, 0, true, true, false, false},
		{"sales.order.tracking_attached", orderEventData{OrderID: oid}, "", 0, false, false, false, false},
		{"sales.order.delivered", orderEventData{}, contracts.StatusDelivered, 0, false, true, true, false},
	}
	for i, c := range cases {
		f, ok := orderObservation(mk(c.typ, c.d), c.d)
		if ok != c.ok || f.Status != c.status || f.HasTotal != c.hasTotal || (c.hasTotal && f.TotalMinor != c.total) {
			t.Fatalf("#%d %s: ok=%v %+v", i, c.typ, ok, f)
		}
		if (f.PlacedAt != nil) != c.placed || (f.DeliveredAt != nil) != c.delivAt {
			t.Fatalf("#%d %s: placed %v delivered %v", i, c.typ, f.PlacedAt, f.DeliveredAt)
		}
	}
	f, _ := orderObservation(mk("sales.order.pending_verification", cases[1].d), cases[1].d)
	if !f.PlacedAt.Equal(confirmed) {
		t.Fatalf("placed_at must be confirmed_at, got %v", f.PlacedAt)
	}
}

func TestSegmentRulesNormalize(t *testing.T) {
	ninety, zero := 90, 0
	neg := int64(-1)
	good := SegmentRules{TagsAny: []string{" Winter ", "winter"}, Districts: []string{"Dhaka", "dhaka"}, Lifecycle: []Lifecycle{"customer", "customer"},
		SourceChannels: []string{"Messenger"}, LastOrderBeforeDays: &ninety}
	n, err := good.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(n.TagsAny, []string{"winter"}) || !slices.Equal(n.Districts, []string{"dhaka"}) || len(n.Lifecycle) != 1 ||
		!slices.Equal(n.SourceChannels, []string{"messenger"}) {
		t.Fatalf("normalised %+v", n)
	}
	bad := []SegmentRules{
		{Lifecycle: []Lifecycle{"vip"}},
		{Kinds: []Kind{"robot"}},
		{SourceChannels: []string{"telegram"}},
		{LastOrderBefore: "2026-13-01"},
		{LastOrderBefore: "2026-01-01", LastOrderAfter: "2026-02-01"},
		{LastOrderBeforeDays: &zero},
		{LastOrderBeforeDays: &ninety, LastOrderAfterDays: &ninety},
		{MinLTVMinor: &neg},
		{TagsAny: []string{"a,b"}},
	}
	for i, r := range bad {
		_, err := r.Normalize()
		if err == nil || apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("#%d %+v accepted (%v)", i, r, err)
		}
	}
}

func TestCompileRulesIsParameterisedAndMatchesGoSemantics(t *testing.T) {
	ninety, one := 90, 1
	ltv := int64(2000000)
	evil := "x'); DROP TABLE crm.contacts; --"
	r, err := SegmentRules{TagsAny: []string{"winter"}, TagsAll: []string{"vip"}, TagsNone: []string{"prank"},
		Districts: []string{evil}, Lifecycle: []Lifecycle{LifecycleCustomer}, Kinds: []Kind{KindPerson},
		SourceChannels: []string{"messenger"}, LastOrderBefore: "2026-11-01", LastOrderAfter: "2025-01-01",
		LastOrderBeforeDays: &ninety, LastOrderAfterDays: &ninety, MinLTVMinor: &ltv, MinOrders: &one, OptInOnly: true}.Normalize()
	if err == nil {
		t.Fatal("before_days == after_days must be rejected")
	}
	after := 400
	r, err = SegmentRules{TagsAny: []string{"winter"}, TagsAll: []string{"vip"}, TagsNone: []string{"prank"},
		Districts: []string{evil}, Lifecycle: []Lifecycle{LifecycleCustomer}, Kinds: []Kind{KindPerson},
		SourceChannels: []string{"messenger"}, LastOrderBefore: "2026-11-01", LastOrderAfter: "2025-01-01",
		LastOrderBeforeDays: &ninety, LastOrderAfterDays: &after, MinLTVMinor: &ltv, MinOrders: &one, OptInOnly: true}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	a := &sqlArgs{args: []any{"prefix"}}
	sql := compileRules(r, ts(0), clock.Dhaka, a)
	if strings.Contains(sql, "DROP") || strings.Contains(sql, "winter") || strings.Contains(sql, "vip") || strings.Contains(sql, "messenger") {
		t.Fatalf("user input leaked into SQL: %s", sql)
	}
	if !strings.Contains(sql, "$2") || strings.Contains(sql, "$1 ") {
		t.Fatalf("placeholders must continue after existing args: %s", sql)
	}
	if len(a.args) != 1+13 {
		t.Fatalf("args = %d: %v", len(a.args), a.args)
	}
	// Go evaluator agrees with the documented semantics
	now := ts(0)
	lo := now.Add(-100 * 24 * time.Hour)
	c := Contact{Kind: KindPerson, Lifecycle: LifecycleCustomer, Tags: []string{"vip", "winter"}, District: "Dhaka", SourceChannel: "messenger",
		MarketingOptIn: true, Stats: Stats{LastOrderAt: &lo, LTVMinor: 2500000, OrdersCount: 3}}
	rules, _ := SegmentRules{TagsAny: []string{"winter"}, Districts: []string{"DHAKA"}, LastOrderBeforeDays: &ninety, MinLTVMinor: &ltv, OptInOnly: true}.Normalize()
	if !matchRules(rules, c, now, clock.Dhaka) {
		t.Fatal("contact should match")
	}
	blocked := c
	blocked.Lifecycle = LifecycleBlocked
	if matchRules(rules, blocked, now, clock.Dhaka) {
		t.Fatal("blocked contacts match only when lifecycle lists blocked")
	}
	merged := c
	id := uuid.New()
	merged.MergedIntoID = &id
	if matchRules(rules, merged, now, clock.Dhaka) {
		t.Fatal("tombstones never match")
	}
	recent := c
	rl := now.Add(-10 * 24 * time.Hour)
	recent.Stats.LastOrderAt = &rl
	if matchRules(rules, recent, now, clock.Dhaka) {
		t.Fatal("last order within 90 days must not match before_days=90")
	}
}

// BUG-1043: segment dates are the workspace's days. An order at 00:30 on 1 Nov in Sydney (13:30 UTC on 31 Oct,
// still 31 Oct in Dhaka) is "on or after 1 Nov" for an Australian workspace and not for a Bangladeshi one.
func TestSegmentDatesAreWorkspaceDays(t *testing.T) {
	syd, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	lo := time.Date(2026, 10, 31, 13, 30, 0, 0, time.UTC)
	c := Contact{Kind: KindPerson, Lifecycle: LifecycleCustomer, Stats: Stats{LastOrderAt: &lo}}
	after, _ := SegmentRules{LastOrderAfter: "2026-11-01"}.Normalize()
	before, _ := SegmentRules{LastOrderBefore: "2026-11-01"}.Normalize()
	if !matchRules(after, c, lo, syd) || matchRules(before, c, lo, syd) {
		t.Fatal("Sydney: the order is on 1 Nov")
	}
	if matchRules(after, c, lo, clock.Dhaka) || !matchRules(before, c, lo, clock.Dhaka) {
		t.Fatal("Dhaka: the order is on 31 Oct")
	}
	a := &sqlArgs{}
	compileRules(after, lo, syd, a)
	if got := a.args[len(a.args)-1]; got != time.Date(2026, 10, 31, 13, 0, 0, 0, time.UTC) { // Sydney midnight (AEDT)
		t.Fatalf("compiled bound %v", got)
	}
}

func TestRiskTags(t *testing.T) {
	cfg := defaultSettings
	if got := riskTags([]string{"vip"}, 85, cfg); !slices.Equal(got, []string{"risk:high", "vip"}) {
		t.Fatalf("high score: %v", got)
	}
	if got := riskTags([]string{"risk:high", "vip"}, 20, cfg); !slices.Equal(got, []string{"vip"}) {
		t.Fatalf("low score keeps only vip: %v", got)
	}
	if got := riskTags([]string{"vip"}, cfg.RiskTagMinScore, cfg); !slices.Contains(got, TagRiskHigh) {
		t.Fatal("threshold is inclusive")
	}
	cfg.RiskTagging = false
	if got := riskTags([]string{"vip"}, 99, cfg); slices.Contains(got, TagRiskHigh) {
		t.Fatal("risk tagging disabled")
	}
}

func TestStagesAndDefaultPipeline(t *testing.T) {
	st, err := validateStages(nil)
	if err != nil || len(st) != 6 || st[0].Name != "New" || !st[4].IsWon || !st[5].IsLost {
		t.Fatalf("default stages %+v %v", st, err)
	}
	for _, bad := range [][]StageInput{
		{{Name: "Won", IsWon: true}},                          // no open stage
		{{Name: "A"}, {Name: "a"}},                            // duplicate
		{{Name: "A", Probability: 101}},                       // range
		{{Name: "A"}, {Name: "B", IsWon: true, IsLost: true}}, // both
		{{Name: ""}}, // empty
		append(make([]StageInput, 0), make([]StageInput, 21)...), // too many
	} {
		if _, err := validateStages(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	a, b := Pipeline{ID: uuid.New(), Name: "Wholesale"}, Pipeline{ID: uuid.New(), Name: "Sales Pipeline"}
	now := time.Now()
	arch := Pipeline{ID: uuid.New(), Name: "Old", ArchivedAt: &now}
	ps := []Pipeline{arch, a, b}
	if p := resolveDefaultPipeline(ps, "sales pipeline"); p == nil || p.ID != b.ID {
		t.Fatal("by name")
	}
	if p := resolveDefaultPipeline(ps, a.ID.String()); p == nil || p.ID != a.ID {
		t.Fatal("by id")
	}
	if p := resolveDefaultPipeline(ps, "missing"); p == nil || p.ID != a.ID {
		t.Fatal("fallback to the first active pipeline")
	}
	if p := resolveDefaultPipeline(ps, "Old"); p == nil || p.ID != a.ID {
		t.Fatal("archived pipelines are never the default")
	}
	if resolveDefaultPipeline([]Pipeline{arch}, "Old") != nil {
		t.Fatal("no active pipeline")
	}
}

func TestDealStatusAndStaleness(t *testing.T) {
	if statusForStage(Stage{IsWon: true}) != DealWon || statusForStage(Stage{IsLost: true}) != DealLost || statusForStage(Stage{}) != DealOpen {
		t.Fatal("status for stage")
	}
	entered := ts(0)
	act := entered.Add(5 * 24 * time.Hour)
	d := Deal{StageEnteredAt: entered, LastActivityAt: &act}
	if !d.staleAt(14).Equal(act.Add(14 * 24 * time.Hour)) {
		t.Fatalf("stale clock starts at the latest touch: %v", d.staleAt(14))
	}
}

func TestTaskFilterScopes(t *testing.T) {
	uid := uuid.New()
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC) // 10:00 Dhaka
	f, _ := taskFilter(TasksOverdue, uid, false, now, clock.Dhaka)
	if f.Open == nil || !*f.Open || f.DueBefore == nil || !f.DueBefore.Equal(now) || f.Type != ActivityTask {
		t.Fatalf("overdue %+v", f)
	}
	f, _ = taskFilter(TasksToday, uid, true, now, clock.Dhaka)
	if !f.OrUnassigned || !f.DueBefore.Equal(time.Date(2026, 11, 18, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("today ends at Dhaka midnight: %v", f.DueBefore)
	}
	// BUG-1043: an Australian workspace's "today" ends at Sydney midnight (13:00 UTC in AEDT); at 00:30 on 19 Nov there
	// (13:30 UTC on the 18th) today is the 19th, not Dhaka's 18th
	if syd, err := time.LoadLocation("Australia/Sydney"); err == nil {
		late := time.Date(2026, 11, 18, 13, 30, 0, 0, time.UTC)
		if f, _ := taskFilter(TasksToday, uid, false, late, syd); !f.DueBefore.Equal(time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)) {
			t.Fatalf("Sydney today ends %v", f.DueBefore)
		}
		if _, keep := taskFilter(TasksUpcoming, uid, false, late, syd); keep(Activity{DueAt: &late}) {
			t.Fatal("a task due at 00:30 today in Sydney is not upcoming")
		}
	}
	_, keep := taskFilter(TasksUpcoming, uid, false, now, clock.Dhaka)
	tomorrow := now.Add(24 * time.Hour)
	if !keep(Activity{DueAt: &tomorrow}) || keep(Activity{DueAt: &now}) || !keep(Activity{}) {
		t.Fatal("upcoming keeps future and undated tasks only")
	}
	f, _ = taskFilter(TasksDone, uid, false, now, clock.Dhaka)
	if f.Open == nil || *f.Open {
		t.Fatal("done")
	}
	if TaskScope("later").Valid() || !TasksAll.Valid() {
		t.Fatal("scope validity")
	}
}

func TestDiffContactAndOptional(t *testing.T) {
	a := Contact{Name: "A", Tags: []string{"x"}, Addresses: []ContactAddress{}}
	b := a
	b.Name, b.Tags = "B", []string{"x", "y"}
	if got := diffContact(a, b); !slices.Equal(got, []string{"name", "tags"}) {
		t.Fatalf("diff %v", got)
	}
	var p ContactPatch
	if err := json.Unmarshal([]byte(`{"email": null, "phone": "01711000000"}`), &p); err != nil {
		t.Fatal(err)
	}
	if !p.Email.Set || p.Email.Value != nil || !p.Phone.Set || *p.Phone.Value != "01711000000" || p.Locale.Set {
		t.Fatalf("optional %+v", p)
	}
}

func TestSeedDataIsConsistent(t *testing.T) {
	phones := map[string]bool{}
	for i, sc := range seedContacts {
		if sc.n != i+1 {
			t.Fatalf("seed contact %d out of order", sc.n)
		}
		p := SeedPhone(sc.n)
		if n, err := contracts.NormalizePhone(p); err != nil || n != p {
			t.Fatalf("seed phone %s invalid", p)
		}
		if phones[p] {
			t.Fatalf("duplicate seed phone %s", p)
		}
		phones[p] = true
		if _, err := parseHistory(sc.history); err != nil {
			t.Fatalf("contact %d: %v", sc.n, err)
		}
		if _, err := normalizeTags("tags", sc.tags); err != nil {
			t.Fatalf("contact %d tags: %v", sc.n, err)
		}
		if !sc.lifecycle.Valid() {
			t.Fatalf("contact %d lifecycle %q", sc.n, sc.lifecycle)
		}
	}
	if len(seedContacts) != 40 || SeedPhone(1) != "+8801711500001" || SeedPhone(2) != "+8801811500002" {
		t.Fatalf("seed phones changed: %s %s", SeedPhone(1), SeedPhone(2))
	}
	keys := map[string]bool{}
	for _, d := range seedDeals {
		keys[d.key] = true
		if d.contact < 1 || d.contact > 40 {
			t.Fatalf("deal %s contact", d.key)
		}
	}
	for _, a := range seedActivities {
		if a.deal != "" && !keys[a.deal] {
			t.Fatalf("activity %s references unknown deal %s", a.key, a.deal)
		}
		if !a.typ.Valid() {
			t.Fatalf("activity %s type", a.key)
		}
	}
	for _, s := range seedSegments {
		if _, err := validateSegment(s); err != nil {
			t.Fatalf("segment %s: %v", s.Name, err)
		}
	}
	h, _ := parseHistory("d10:2450,r3:100,s1:5")
	if len(h) != 3 || h[0].total != 245000 || h[1].status != contracts.StatusRefused || h[2].status != contracts.StatusDispatched {
		t.Fatalf("history %+v", h)
	}
	if _, err := parseHistory("x1:2"); err == nil {
		t.Fatal("bad status accepted")
	}
}

func TestActivityInputDistinguishesAbsentAndNullUser(t *testing.T) {
	u := uuid.New()
	cases := []struct {
		body    string
		wantSet bool
		wantID  *uuid.UUID
		wantErr bool
	}{
		{`{"subject":"x"}`, false, nil, false},
		{`{"subject":"x","user_id":null}`, true, nil, false},
		{`{"subject":"x","user_id":"` + u.String() + `"}`, true, &u, false},
		{`{"subject":"x","assignee":"me"}`, false, nil, true}, // unknown field stays an error
		{`{"subject":"x","user_id":"nope"}`, false, nil, true},
	}
	for i, c := range cases {
		var in ActivityInput
		err := json.Unmarshal([]byte(c.body), &in)
		if (err != nil) != c.wantErr {
			t.Fatalf("#%d err=%v", i, err)
		}
		if err != nil {
			continue
		}
		if in.userSet != c.wantSet || (in.UserID == nil) != (c.wantID == nil) || (c.wantID != nil && *in.UserID != *c.wantID) {
			t.Fatalf("#%d set=%v id=%v", i, in.userSet, in.UserID)
		}
		if in.Subject != "x" {
			t.Fatalf("#%d other fields lost: %+v", i, in)
		}
	}
}

func TestMyTasksNeedsAUser(t *testing.T) {
	key := uuid.New()
	p := httpx.Principal{TenantID: uuid.New(), Roles: []string{"sales"}, APIKeyID: &key} // API key: no user
	r := httptest.NewRequest("GET", "/v1/crm/tasks/mine", nil).WithContext(httpx.WithPrincipal(context.Background(), p))
	if callerUser(r) != nil {
		t.Fatal("an API key has no user")
	}
	err := (&Module{}).myTasks(httptest.NewRecorder(), r)
	if ae := apperr.From(err); ae == nil || ae.Code != "user_required" || ae.Status() != 403 {
		t.Fatalf("my tasks with an API key: %v", err)
	}
	p.UserID, p.APIKeyID = uuid.New(), nil
	r = r.WithContext(httpx.WithPrincipal(context.Background(), p))
	if u := callerUser(r); u == nil || *u != p.UserID {
		t.Fatal("signed-in user not returned")
	}
}
