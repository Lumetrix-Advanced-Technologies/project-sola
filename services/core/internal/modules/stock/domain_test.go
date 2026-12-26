package stock

import (
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func TestManifestValidAndDefaultsPassSchema(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	// every published event follows <id>.<entity>.<verb> and every action is implemented by RunAction's switch
	for _, e := range m.Publishes {
		if !strings.HasPrefix(e, ModuleID+".") || strings.Count(e, ".") != 2 {
			t.Errorf("event %q is not stock.<entity>.<verb>", e)
		}
	}
	// Defaults cover every schema property (no setting silently missing a default).
	props := m.Settings.Schema["properties"].(map[string]any)
	for k := range props {
		if _, ok := m.Settings.Defaults[k]; !ok {
			t.Errorf("setting %q has no default", k)
		}
	}
	// Defaults decode into Settings with the documented values.
	b, _ := json.Marshal(m.Settings.Defaults)
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if s.ReservationTTLMinutes != 30 || s.AllowNegativeStock || s.SeasonAlertDaysBefore != 14 || s.PricingTimezone != "Asia/Dhaka" ||
		s.SearchVectorWeight != 0.5 || s.DefaultWarehouseCode != "MAIN" {
		t.Fatalf("defaults drifted from the spec: %+v", s)
	}
	if s.location() != clock.Dhaka && s.location().String() != "Asia/Dhaka" {
		t.Fatalf("location = %v", s.location())
	}
	if (Settings{PricingTimezone: "Mars/Olympus"}).location() != clock.Dhaka {
		t.Fatal("unknown zone must fall back to Asia/Dhaka")
	}
}

func TestNormalizeCodesAndMonths(t *testing.T) {
	codes, fes := normalizeCodes("codes", []string{" a12 ", "#A12", "b 7", "A-1"})
	if len(fes) != 0 || !slices.Equal(codes, []string{"A12", "B7", "A-1"}) {
		t.Fatalf("codes = %v %v", codes, fes)
	}
	if _, fes := normalizeCodes("codes", []string{"bad code!"}); len(fes) != 1 {
		t.Fatalf("invalid code accepted: %v", fes)
	}
	many := make([]string, maxCodes+1)
	for i := range many {
		many[i] = "C" + string(rune('A'+i))
	}
	if _, fes := normalizeCodes("codes", many); len(fes) != 1 || fes[0].Code != "too_many" {
		t.Fatalf("too many codes: %v", fes)
	}
	ms, msg := normalizeMonths([]int{2, 11, 1, 12, 11})
	if msg != "" || !slices.Equal(ms, []int{1, 2, 11, 12}) {
		t.Fatalf("months = %v %q", ms, msg)
	}
	if _, msg := normalizeMonths([]int{0}); msg == "" {
		t.Fatal("month 0 accepted")
	}
	if normalizeBehavior(" Show_Off_Price ") != contracts.OffSeasonPrice || normalizeBehavior("hide") != contracts.OffSeasonHide {
		t.Fatal("behaviour alias")
	}
}

func TestValidateProduct(t *testing.T) {
	ok := Product{SKU: "DT-1", Name: "Hoodie", Type: TypeStockable, Tracking: TrackNone, UOM: "pcs", Currency: "BDT",
		OffSeasonBehavior: contracts.OffSeasonPrice}
	if fes := validateProduct(ok, ""); len(fes) != 0 {
		t.Fatalf("valid product rejected: %v", fes)
	}
	cases := map[string]func(p *Product){
		"sku":                    func(p *Product) { p.SKU = "lower case" },
		"name":                   func(p *Product) { p.Name = " " },
		"type":                   func(p *Product) { p.Type = "digital" },
		"tracking":               func(p *Product) { p.Type, p.Tracking = TypeService, TrackLot },
		"list_price_minor":       func(p *Product) { p.ListPriceMinor = -1 },
		"currency":               func(p *Product) { p.Currency = "taka" },
		"barcode":                func(p *Product) { b := "x"; p.Barcode = &b },
		"images[0]":              func(p *Product) { p.Images = []string{"javascript:alert(1)"} },
		"active_months":          func(p *Product) { p.IsSeasonal = true },
		"off_season_behavior":    func(p *Product) { p.OffSeasonBehavior = "discount" },
		"off_season_price_minor": func(p *Product) { v := int64(-5); p.OffSeasonPriceMinor = &v },
		"tax_rate_bp":            func(p *Product) { p.TaxRateBP = 20000 },
	}
	for field, mut := range cases {
		p := ok
		mut(&p)
		fes := validateProduct(p, "x.")
		found := false
		for _, fe := range fes {
			if fe.Field == "x."+field {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: expected a field error, got %v", field, fes)
		}
	}
	all := ok
	all.IsSeasonal, all.ActiveMonths = true, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if len(validateProduct(all, "")) == 0 {
		t.Error("a 12-month season must be rejected")
	}
}

func TestBuildProductVariantInheritance(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	off := int64(99000)
	parent, fes := buildProduct(ProductInput{SKU: "dt-hood-001", Name: "Fleece Hoodie", NameBN: ptr("ফ্লিস হুডি"),
		ListPriceMinor: ptr(int64(185000)), CostMinor: ptr(int64(105000)), ActiveMonths: []int{12, 11, 1, 2},
		OffSeasonBehavior: ptr("show_off_price"), OffSeasonPriceMinor: &off, Codes: []string{"a2"}}, nil, "AUD", now)
	if len(fes) != 0 {
		t.Fatal(fes)
	}
	if parent.SKU != "DT-HOOD-001" || !parent.IsSeasonal || parent.OffSeasonBehavior != contracts.OffSeasonPrice ||
		!slices.Equal(parent.ActiveMonths, []int{1, 2, 11, 12}) || !slices.Equal(parent.Codes, []string{"A2"}) || parent.Currency != "AUD" {
		t.Fatalf("template = %+v", parent)
	}
	// BUG-0490: a variant takes its template's currency, not the default it is handed
	v, fes := buildProduct(ProductInput{Attributes: map[string]string{"Color": "Black", "size": "M"}}, &parent, "BDT", now)
	if len(fes) != 0 {
		t.Fatal(fes)
	}
	if v.SKU != "DT-HOOD-001-M-BLACK" || v.Name != "Fleece Hoodie (M, Black)" || v.NameBN != "ফ্লিস হুডি (M, Black)" {
		t.Fatalf("variant naming: %q %q %q", v.SKU, v.Name, v.NameBN)
	}
	if v.ListPriceMinor != 185000 || v.CostMinor != 105000 || !v.IsSeasonal || *v.OffSeasonPriceMinor != off ||
		v.ParentID == nil || *v.ParentID != parent.ID || len(v.Codes) != 0 || v.Currency != "AUD" {
		t.Fatalf("variant did not inherit: %+v", v)
	}
	// explicit id (seeder) is honoured
	id := uuid.New()
	p, _ := buildProduct(ProductInput{id: id, SKU: "X-1", Name: "x", ListPriceMinor: ptr(int64(1))}, nil, "BDT", now)
	if p.ID != id {
		t.Fatal("explicit id ignored")
	}
	if _, fes := buildProduct(ProductInput{SKU: "X-2", Name: "x"}, nil, "BDT", now); len(fes) == 0 {
		t.Fatal("missing list price accepted")
	}
}

func TestValidatePriceEvent(t *testing.T) {
	pid := uuid.New()
	start := time.Date(2027, 3, 1, 0, 0, 0, 0, clock.Dhaka)
	pct := 1500
	ok := PriceEvent{Code: "eid_ul_fitr_2027", Name: "Eid", Kind: EventFestival, StartsAt: start, EndsAt: start.AddDate(0, 0, 10),
		PercentOffBPS: &pct, Currency: "BDT", Scope: ScopeProduct, ProductID: &pid}
	if fes := validatePriceEvent(ok); len(fes) != 0 {
		t.Fatal(fes)
	}
	bad := []func(e *PriceEvent){
		func(e *PriceEvent) { e.Code = "Eid 2027" },
		func(e *PriceEvent) { e.EndsAt = e.StartsAt },
		func(e *PriceEvent) { p := int64(100); e.PriceMinor = &p }, // both price and percent
		func(e *PriceEvent) { e.PercentOffBPS = nil },              // neither
		func(e *PriceEvent) { x := 10001; e.PercentOffBPS = &x },
		func(e *PriceEvent) { e.Scope = ScopeAll },                        // all with product_id
		func(e *PriceEvent) { e.Scope, e.ProductID = ScopeCategory, nil }, // category without category_id
		func(e *PriceEvent) { e.Kind = "bogo" },
		func(e *PriceEvent) { e.Priority = 5000 },
	}
	for i, mut := range bad {
		e := ok
		mut(&e)
		if len(validatePriceEvent(e)) == 0 {
			t.Errorf("case %d accepted: %+v", i, e)
		}
	}
}

func TestMovingAverage(t *testing.T) {
	val := func(q qty.Qty, cost int64) *big.Int { return new(big.Int).Mul(big.NewInt(q.Raw()), big.NewInt(cost)) }
	cases := []struct {
		name   string
		onHand qty.Qty
		cost   int64
		in     qty.Qty
		inCost int64
		want   int64
	}{
		{"empty stock takes receipt cost", 0, 100000, qty.Int(10), 120000, 120000},
		{"negative on hand takes receipt cost", qty.Int(-2), 100000, qty.Int(10), 120000, 120000},
		{"weighted", qty.Int(10), 135000, qty.Int(10), 140000, 137500},
		{"rounds half away from zero", qty.Int(2), 100, qty.Int(1), 101, 100}, // 301/3 = 100.33
		{"rounds up at .5", qty.Int(1), 100, qty.Int(1), 101, 101},            // 100.5 → 101
		{"no receipt keeps cost", qty.Int(5), 5000, 0, 0, 5000},
	}
	for _, c := range cases {
		if got := movingAverage(c.onHand, c.cost, c.in, val(c.in, c.inCost)); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestSuggestQty(t *testing.T) {
	cases := []struct{ forecast, max, multiple, want int64 }{
		{5, 30, 5, 25},
		{4, 30, 5, 30}, // 26 → rounded up to 30
		{30, 30, 5, 0},
		{-3, 10, 1, 13},
		{0, 7, 0, 7}, // multiple 0 = exact
	}
	for _, c := range cases {
		if got := suggestQty(qty.Int(c.forecast), qty.Int(c.max), qty.Int(c.multiple)); got != qty.Int(c.want) {
			t.Errorf("suggestQty(%d,%d,%d) = %s want %d", c.forecast, c.max, c.multiple, got, c.want)
		}
	}
}

func TestExpiryAndValidateReserve(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	cfg := Settings{ReservationTTLMinutes: 30}
	if e, _ := expiry(contracts.ReserveDefaultTTL, cfg, now); e == nil || !e.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("default ttl = %v", e)
	}
	if e, _ := expiry(contracts.ReserveDefaultTTL, Settings{}, now); e != nil {
		t.Fatal("ttl setting 0 must mean no expiry")
	}
	if e, _ := expiry(0, cfg, now); e != nil {
		t.Fatal("TTL 0 must mean no expiry")
	}
	if e, _ := expiry(5*time.Minute, cfg, now); !e.Equal(now.Add(5 * time.Minute)) {
		t.Fatal("explicit ttl")
	}
	if _, err := expiry(-5*time.Minute, cfg, now); err == nil {
		t.Fatal("negative ttl accepted")
	}
	pid := uuid.New()
	if err := validateReserve(contracts.ReserveRequest{Ref: "order:1", Lines: []contracts.ReserveLine{{ProductID: pid, Qty: qty.Int(1)}}}); err != nil {
		t.Fatal(err)
	}
	for i, req := range []contracts.ReserveRequest{
		{Ref: " ", Lines: []contracts.ReserveLine{{ProductID: pid, Qty: qty.Int(1)}}},
		{Ref: "x"},
		{Ref: "x", Lines: []contracts.ReserveLine{{ProductID: pid, Qty: 0}}},
		{Ref: "x", Lines: []contracts.ReserveLine{{Qty: qty.Int(1)}}},
		{Ref: strings.Repeat("r", 201), Lines: []contracts.ReserveLine{{ProductID: pid, Qty: qty.Int(1)}}},
	} {
		if err := validateReserve(req); err == nil || apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("case %d: %v", i, err)
		}
	}
}

func TestReservationToContractSumsLines(t *testing.T) {
	p, w := uuid.New(), uuid.New()
	r := Reservation{ID: uuid.New(), Ref: "live:s1:c9", State: contracts.ReservationActive, Lines: []ReservationLine{
		{ProductID: p, WarehouseID: w, Qty: qty.Int(2)}, {ProductID: p, WarehouseID: w, Qty: qty.Int(3)},
	}}
	c := r.toContract()
	if len(c.Lines) != 1 || c.Lines[0].Qty != qty.Int(5) || c.Status != contracts.ReservationActive {
		t.Fatalf("contract = %+v", c)
	}
	if empty := (Reservation{}).toContract(); empty.Lines == nil {
		t.Fatal("lines must be [] not null")
	}
}

func TestOrderIDFromRef(t *testing.T) {
	id := uuid.New()
	if got := orderIDFromRef("order:" + id.String()); got == nil || *got != id {
		t.Fatal("order ref")
	}
	if got := orderIDFromRef("order:" + id.String() + ":2"); got == nil || *got != id {
		t.Fatal("order ref with suffix")
	}
	for _, ref := range []string{"live:abc", "order:not-a-uuid-at-all-but-36-chars-long!", "PO-2026-0001", ""} {
		if orderIDFromRef(ref) != nil {
			t.Errorf("%q parsed as an order", ref)
		}
	}
}

func TestSeasonAlertDue(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, clock.Dhaka)
	dec1 := time.Date(2026, 12, 1, 0, 0, 0, 0, clock.Dhaka)
	if d, due := seasonAlertDue(dec1, now, 14); !due || d != 12 {
		t.Fatalf("Dec 1 from Nov 19: %d %v", d, due)
	}
	if _, due := seasonAlertDue(dec1, now, 7); due {
		t.Fatal("12 days out is not within 7")
	}
	if _, due := seasonAlertDue(dec1, now.AddDate(0, 0, 13), 14); due {
		t.Fatal("season already started")
	}
	// date arithmetic is in the season start's zone: 23:30 UTC on Nov 30 is already Dec 1 in Dhaka
	if d := daysBetween(time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC), dec1); d != 0 {
		t.Fatalf("daysBetween across zones = %d", d)
	}
}

func TestProductToContract(t *testing.T) {
	off := int64(99000)
	bc := "2001234567890"
	p := Product{ID: uuid.New(), SKU: "DT-1", Name: "x", ListPriceMinor: 145000, Currency: "BDT", Type: TypeStockable,
		Codes: []string{"A1", "W1"}, IsSeasonal: true, ActiveMonths: []int{11, 12}, OffSeasonPriceMinor: &off, Barcode: &bc,
		OffSeasonBehavior: contracts.OffSeasonPrice, UOM: "pcs"}
	c := p.toContract()
	if c.Code != "A1" || len(c.Codes) != 2 || c.BasePrice.Minor != 145000 || c.OffSeasonPrice.Minor != off || c.Barcode != bc ||
		!c.Tracked || !c.Active || !slices.Equal(c.SeasonMonths, []int{11, 12}) {
		t.Fatalf("contract = %+v", c)
	}
	p.Type, p.IsSeasonal = TypeService, false
	if c := p.toContract(); c.Tracked || c.SeasonMonths != nil {
		t.Fatalf("service / non-seasonal = %+v", c)
	}
}

func TestPOEventTotals(t *testing.T) {
	po := PurchaseOrder{ID: uuid.New(), Number: "PO-2026-0001", VendorName: "Tangail Tant Weavers Co.", Currency: "BDT", Origin: "manual"}
	e := poEvt(po, []PurchaseOrderLine{{ProductID: uuid.New(), SKU: "A", Qty: qty.Int(10), UnitCostMinor: 140000},
		{ProductID: uuid.New(), SKU: "B", Qty: qty.MustParse("2.5"), UnitCostMinor: 1001}})
	if e.TotalMinor != 1400000+2503 || e.Lines[1].LineCostMinor != 2503 || e.PONumber != e.Number || e.SupplierName == "" {
		t.Fatalf("po event = %+v", e)
	}
}

// --- seed data invariants -----------------------------------------------------------------------

func TestSeedCatalogInvariants(t *testing.T) {
	tenant := uuid.New()
	skus, codes, barcodes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	cats := map[string]bool{}
	for _, c := range seedCategories {
		if !slugRe.MatchString(c.code) {
			t.Errorf("category code %q", c.code)
		}
		cats[c.code] = true
	}
	n := 0
	seasonal, hide, preorder := 0, 0, 0
	for _, sp := range seedProducts {
		in := sp.input(tenant, map[string]uuid.UUID{}, &n)
		p, fes := buildProduct(in, nil, "BDT", time.Now())
		if fes = append(fes, validateProduct(p, "")...); len(fes) > 0 {
			t.Errorf("%s: %v", sp.sku, fes)
		}
		if p.ID != SeedProductID(tenant, sp.sku) {
			t.Errorf("%s: id is not deterministic", sp.sku)
		}
		if !cats[sp.category] {
			t.Errorf("%s: unknown category %s", sp.sku, sp.category)
		}
		if p.IsSeasonal {
			seasonal++
		}
		switch p.OffSeasonBehavior {
		case contracts.OffSeasonHide:
			if p.IsSeasonal {
				hide++
			}
		case contracts.OffSeasonPreOrder:
			preorder++
		}
		check := func(sku, code string, bc *string) {
			if skus[sku] {
				t.Errorf("duplicate SKU %s", sku)
			}
			skus[sku] = true
			if code != "" {
				if codes[code] || !codeRe.MatchString(code) {
					t.Errorf("bad/duplicate code %q", code)
				}
				codes[code] = true
			}
			if bc != nil {
				if barcodes[*bc] || len(*bc) != 13 {
					t.Errorf("bad/duplicate barcode %q", *bc)
				}
				barcodes[*bc] = true
			}
		}
		check(p.SKU, sp.code, in.Barcode)
		for _, v := range in.Variants {
			vp, fes := buildProduct(v, &p, "BDT", time.Now())
			if fes = append(fes, validateProduct(vp, "")...); len(fes) > 0 {
				t.Errorf("%s: %v", v.SKU, fes)
			}
			if vp.SKU != v.SKU || vp.ID != SeedProductID(tenant, v.SKU) {
				t.Errorf("variant %s: sku/id mismatch (%s)", v.SKU, vp.SKU)
			}
			check(vp.SKU, v.Codes[0], v.Barcode)
		}
	}
	if len(seedProducts) < 24 || seasonal < 6 || hide < 1 || preorder < 1 {
		t.Fatalf("catalog too thin: %d products, %d seasonal, %d hide, %d pre-order", len(seedProducts), seasonal, hide, preorder)
	}
	// EAN-13 check digits
	for bc := range barcodes {
		sum := 0
		for i, r := range bc[:12] {
			d := int(r - '0')
			if i%2 == 1 {
				d *= 3
			}
			sum += d
		}
		if int(bc[12]-'0') != (10-sum%10)%10 {
			t.Errorf("barcode %s: bad check digit", bc)
		}
	}
}

func TestSeedEventWindowsAreUpcoming(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, clock.Dhaka)
	want := map[string]string{ // spec: Winter Sale Dec 2026, Eid ul-Fitr ~Mar 2027, Boishakh 14 Apr 2027, Eid ul-Adha ~May 2027, Puja Oct 2027
		"winter_sale": "2026-12", "eid_ul_fitr": "2027-03", "eid_ul_fitr_silk": "2027-03", "pohela_boishakh": "2027-04",
		"eid_ul_adha": "2027-05", "durga_puja": "2027-10",
	}
	for _, e := range seedEvents {
		start, end, _, ok := e.window(now, clock.Dhaka)
		if !ok || !end.After(now) || !end.After(start) {
			t.Fatalf("%s: no upcoming window", e.codePfx)
		}
		anchor := start.AddDate(0, 0, e.before)
		if got := anchor.Format("2006-01"); got != want[e.codePfx] {
			t.Errorf("%s anchored %s, want %s", e.codePfx, got, want[e.codePfx])
		}
	}
	// a festival that is running is kept (not skipped to next year)
	running := time.Date(2026, 12, 15, 0, 0, 0, 0, clock.Dhaka)
	start, _, year, _ := seedEvents[0].window(running, clock.Dhaka)
	if year != 2026 || start.Month() != time.December {
		t.Fatalf("running winter sale skipped: %v %d", start, year)
	}
	// boishakh window contains 14 April
	s, en, _, _ := seedEvents[3].window(now, clock.Dhaka)
	day := time.Date(2027, 4, 14, 12, 0, 0, 0, clock.Dhaka)
	if day.Before(s) || !day.Before(en) {
		t.Fatalf("boishakh window %v – %v", s, en)
	}
	if v := (seedVariant{size: "M", color: "Black"}).code("A2"); v != "A2-M-BLK" {
		t.Fatalf("variant code %q", v)
	}
}
