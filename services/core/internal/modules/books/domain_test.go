package books

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func TestManifestIsValid(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	sch, err := jsonschemax.Compile("settings/books", m.Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema: %v", err)
	}
	if err := sch.Validate(m.Settings.Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	props := m.Settings.Schema["properties"].(map[string]any)
	for k := range m.Settings.Defaults {
		if _, ok := props[k]; !ok {
			t.Errorf("default %q is not in the schema", k)
		}
	}
	for k := range props {
		if _, ok := m.Settings.Defaults[k]; !ok {
			t.Errorf("schema property %q has no default", k)
		}
	}
	want := map[string]any{"base_currency": "BDT", "default_sales_tax_bps": 1500, "vat_inclusive_prices": false,
		"revenue_recognition": RecognizeOnDispatch, "auto_invoice_on_delivery": true, "invoice_prefix": "INV",
		"cod_receivable_account_code": "1131", "lock_date": ""}
	for k, v := range want {
		if m.Settings.Defaults[k] != v {
			t.Errorf("default %s = %v, want %v", k, m.Settings.Defaults[k], v)
		}
	}
	// invalid values are rejected
	bad := settingsSpec().Defaults
	bad["revenue_recognition"] = "on_payment"
	if err := sch.Validate(bad); err == nil {
		t.Error("revenue_recognition on_payment should be rejected")
	}
	bad = settingsSpec().Defaults
	bad["lock_date"] = "2026/07/31"
	if err := sch.Validate(bad); err == nil {
		t.Error("malformed lock_date should be rejected")
	}
	for _, a := range m.Actions {
		if _, err := jsonschemax.Compile("actions/"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s schema: %v", a.Key, err)
		}
	}
	perms := map[string]bool{}
	for _, p := range m.Permissions {
		perms[p.Key] = true
	}
	for _, p := range []string{"books.read", "books.journal.post", "books.invoice.manage", "books.payment.manage", "books.reports.read",
		"books.settings.manage", "books.period.lock"} {
		if !perms[p] {
			t.Errorf("permission %s not declared", p)
		}
	}
	var lockDangerous bool
	for _, a := range m.Actions {
		if a.Key == ActionLockPeriod {
			lockDangerous = a.Dangerous
		}
	}
	if !lockDangerous {
		t.Error("books.lock_period must be Dangerous")
	}
	// every subscription type is declared in Consumes, every published type in Publishes
	consumes := map[string]bool{}
	for _, c := range m.Consumes {
		consumes[c] = true
	}
	for _, s := range New().(*Module).subscriptionsForManifestTest() {
		for _, typ := range s {
			if !consumes[typ] {
				t.Errorf("subscription type %s not in Consumes", typ)
			}
		}
	}
}

// subscriptionsForManifestTest lists subscription types without a service (Init not run).
func (m *Module) subscriptionsForManifestTest() [][]string {
	m.svc = &service{}
	var out [][]string
	for _, s := range m.subscriptions() {
		out = append(out, s.Types)
	}
	return out
}

func TestTaxExclusiveAndSplitInclusive(t *testing.T) {
	cases := []struct {
		name               string
		amount             int64
		bps                int
		wantExclTax        int64
		wantInclNet, wantT int64
	}{
		{"15% round number", 10000, 1500, 1500, 8696, 1304},
		{"15% half away from zero", 3, 1500, 0, 3, 0}, // 0.45 → 0; incl: 3/1.15 = 2.6 → 3
		{"15% .5 rounds up", 10, 1500, 2, 9, 1},       // 1.5 → 2; 10/1.15 = 8.69 → 9
		{"5% reduced", 99999, 500, 5000, 95237, 4762}, // 4999.95 → 5000; 99999/1.05 = 95237.14
		{"7.5%", 133300, 750, 9998, 124000, 9300},     // 9997.5 → 9998; 133300/1.075 = 124000
		{"zero rate", 12345, 0, 0, 12345, 0},
		{"one paisa", 1, 1500, 0, 1, 0},
		{"large", 9_000_000_000_00, 1500, 1_350_000_000_00, 7_826_086_956_52, 1_173_913_043_48},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tax, err := TaxExclusive(c.amount, c.bps)
			if err != nil || tax != c.wantExclTax {
				t.Fatalf("TaxExclusive(%d, %d) = %d, %v; want %d", c.amount, c.bps, tax, err, c.wantExclTax)
			}
			net, tx, err := SplitInclusive(c.amount, c.bps)
			if err != nil || net != c.wantInclNet || tx != c.wantT {
				t.Fatalf("SplitInclusive(%d, %d) = %d + %d, %v; want %d + %d", c.amount, c.bps, net, tx, err, c.wantInclNet, c.wantT)
			}
			if net+tx != c.amount {
				t.Fatalf("inclusive split does not add up: %d + %d ≠ %d", net, tx, c.amount)
			}
		})
	}
}

func TestMulDivRoundsHalfAwayFromZero(t *testing.T) {
	for _, c := range []struct{ a, n, d, want int64 }{
		{5, 1, 2, 3}, {-5, 1, 2, -3}, {4, 1, 2, 2}, {7, 1, 3, 2}, {8, 1, 3, 3}, {-8, 1, 3, -3}, {1, 0, 7, 0},
	} {
		got, err := MulDiv(c.a, c.n, c.d)
		if err != nil || got != c.want {
			t.Errorf("MulDiv(%d,%d,%d) = %d, %v; want %d", c.a, c.n, c.d, got, err, c.want)
		}
	}
	if _, err := MulDiv(1<<62, 4, 1); err == nil {
		t.Error("overflow not detected")
	}
}

func TestComputeLines(t *testing.T) {
	q := func(n int64) qty.Qty { return qty.Int(n) }
	t.Run("exclusive per line", func(t *testing.T) {
		tot, err := ComputeLines([]LineCalcInput{
			{Qty: q(3), UnitPriceMinor: 33333, RateBps: 1500, TaxKey: "VAT15"}, // 99999 → tax 15000 (14999.85)
			{Qty: q(1), UnitPriceMinor: 10, RateBps: 1500, TaxKey: "VAT15"},    // 10 → 2 (1.5)
			{Qty: q(2), UnitPriceMinor: 5000, DiscountMinor: 1000, RateBps: 500, TaxKey: "VAT5"},
		}, false, RoundPerLine)
		if err != nil {
			t.Fatal(err)
		}
		if tot.Lines[0].TaxMinor != 15000 || tot.Lines[1].TaxMinor != 2 || tot.Lines[2].NetMinor != 9000 || tot.Lines[2].TaxMinor != 450 {
			t.Fatalf("lines: %+v", tot.Lines)
		}
		if tot.SubtotalMinor != 99999+10+9000 || tot.TaxMinor != 15452 || tot.TotalMinor != tot.SubtotalMinor+tot.TaxMinor {
			t.Fatalf("totals: %+v", tot)
		}
		if tot.DiscountMinor != 1000 || tot.TaxByKey["VAT15"].BaseMinor != 100009 || tot.TaxByKey["VAT5"].TaxMinor != 450 {
			t.Fatalf("aggregates: %+v", tot.TaxByKey)
		}
	})
	t.Run("exclusive global rounding differs from per line and still adds up", func(t *testing.T) {
		in := []LineCalcInput{
			{Qty: q(1), UnitPriceMinor: 10, RateBps: 1500, TaxKey: "VAT15"}, // 1.5
			{Qty: q(1), UnitPriceMinor: 10, RateBps: 1500, TaxKey: "VAT15"}, // 1.5
			{Qty: q(1), UnitPriceMinor: 10, RateBps: 1500, TaxKey: "VAT15"}, // 1.5 → global 4.5 → 5, per line 2+2+2 = 6
		}
		per, _ := ComputeLines(in, false, RoundPerLine)
		glob, err := ComputeLines(in, false, RoundGlobal)
		if err != nil {
			t.Fatal(err)
		}
		if per.TaxMinor != 6 || glob.TaxMinor != 5 {
			t.Fatalf("per-line tax %d (want 6), global %d (want 5)", per.TaxMinor, glob.TaxMinor)
		}
		var sum int64
		for _, l := range glob.Lines {
			sum += l.TotalMinor
		}
		if sum != glob.TotalMinor || glob.TotalMinor != 35 {
			t.Fatalf("global lines sum %d ≠ total %d", sum, glob.TotalMinor)
		}
	})
	t.Run("inclusive per line: net + tax = gross exactly", func(t *testing.T) {
		tot, err := ComputeLines([]LineCalcInput{
			{Qty: q(12), UnitPriceMinor: 185000, RateBps: 1500, TaxKey: "VAT15"}, // 2,220,000 gross
			{Qty: q(8), UnitPriceMinor: 65000, RateBps: 1500, TaxKey: "VAT15"},   // 520,000
			{Qty: q(5), UnitPriceMinor: 99000, RateBps: 1500, TaxKey: "VAT15"},   // 495,000
		}, true, RoundPerLine)
		if err != nil {
			t.Fatal(err)
		}
		if tot.TotalMinor != 2220000+520000+495000 {
			t.Fatalf("inclusive total %d ≠ gross", tot.TotalMinor)
		}
		for i, l := range tot.Lines {
			if l.NetMinor+l.TaxMinor != l.TotalMinor {
				t.Fatalf("line %d does not add up: %+v", i, l)
			}
		}
		if tot.Lines[0].NetMinor != 1930435 || tot.Lines[0].TaxMinor != 289565 {
			t.Fatalf("line 0 split: %+v", tot.Lines[0])
		}
	})
	t.Run("inclusive global", func(t *testing.T) {
		tot, err := ComputeLines([]LineCalcInput{
			{Qty: q(1), UnitPriceMinor: 115, RateBps: 1500, TaxKey: "A"},
			{Qty: q(1), UnitPriceMinor: 116, RateBps: 1500, TaxKey: "A"},
		}, true, RoundGlobal)
		if err != nil {
			t.Fatal(err)
		}
		if tot.TotalMinor != 231 || tot.TaxMinor != 30 { // 231/1.15 = 200.87 → net 201, tax 30
			t.Fatalf("totals %+v", tot)
		}
	})
	t.Run("fractional quantity", func(t *testing.T) {
		tot, err := ComputeLines([]LineCalcInput{{Qty: mustQty("2.5"), UnitPriceMinor: 333, RateBps: 0}}, false, RoundPerLine)
		if err != nil || tot.TotalMinor != 833 { // 832.5 → 833
			t.Fatalf("got %+v, %v", tot, err)
		}
	})
	for name, in := range map[string]LineCalcInput{
		"zero qty":          {Qty: 0, UnitPriceMinor: 1},
		"negative price":    {Qty: q(1), UnitPriceMinor: -1},
		"discount > amount": {Qty: q(1), UnitPriceMinor: 100, DiscountMinor: 101},
		"rate > 100%":       {Qty: q(1), UnitPriceMinor: 100, RateBps: 10001},
	} {
		if _, err := ComputeLines([]LineCalcInput{in}, false, RoundPerLine); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAllocateMinor(t *testing.T) {
	for _, c := range []struct {
		total   int64
		weights []int64
		want    []int64
	}{
		{100, []int64{1, 1, 1}, []int64{34, 33, 33}},
		{5, []int64{10, 20, 30}, []int64{1, 2, 2}},
		{0, []int64{1, 2}, []int64{0, 0}},
		{7, []int64{0, 0}, []int64{7, 0}},
		{10, []int64{0, 5}, []int64{0, 10}},
		{101, []int64{50, 50}, []int64{51, 50}},
	} {
		got := AllocateMinor(c.total, c.weights)
		var sum int64
		for i := range got {
			sum += got[i]
			if got[i] != c.want[i] {
				t.Errorf("AllocateMinor(%d, %v) = %v, want %v", c.total, c.weights, got, c.want)
				break
			}
		}
		if sum != c.total {
			t.Errorf("AllocateMinor(%d, %v) sums to %d", c.total, c.weights, sum)
		}
	}
}

func TestFiscalCalendar(t *testing.T) {
	for _, c := range []struct {
		d     string
		start int
		fy    int
		label string
	}{
		{"2026-07-01", 7, 2026, "2026-27"}, {"2026-06-30", 7, 2025, "2025-26"}, {"2027-01-15", 7, 2026, "2026-27"},
		{"2026-11-18", 7, 2026, "2026-27"}, {"2026-03-01", 1, 2026, "2026"}, {"2026-03-01", 0, 2026, "2026"},
	} {
		d := MustDate(c.d)
		fy := FiscalYear(d, c.start)
		if fy != c.fy {
			t.Errorf("FiscalYear(%s, %d) = %d, want %d", c.d, c.start, fy, c.fy)
		}
		if l := FiscalYearLabel(fy, max(c.start, 1)); l != c.label {
			t.Errorf("label = %s, want %s", l, c.label)
		}
	}
	s, e := FiscalYearRange(2026, 7)
	if s.String() != "2026-07-01" || e.String() != "2027-06-30" {
		t.Fatalf("range %s..%s", s, e)
	}
	ps := MonthlyPeriods(2026, 7)
	if len(ps) != 12 || ps[0].Name != "2026-07" || ps[11].Name != "2027-06" || ps[7].End.String() != "2027-02-28" {
		t.Fatalf("periods: %+v", ps)
	}
	for i := 1; i < len(ps); i++ {
		if !ps[i].Start.Equal(ps[i-1].End.AddDays(1)) {
			t.Fatalf("periods not contiguous at %d", i)
		}
	}
	if got := FormatNumber("SAL", 2026, 123, 6); got != "SAL/2026/000123" {
		t.Fatalf("FormatNumber = %s", got)
	}
	if got := FormatNumber("INV", 2026, 45, 0); got != "INV/2026/000045" {
		t.Fatalf("FormatNumber default pad = %s", got)
	}
	// Dhaka calendar day of an instant late in the UTC day
	if d := DateOf(time.Date(2026, 6, 30, 19, 0, 0, 0, time.UTC)); d.String() != "2026-07-01" {
		t.Fatalf("DateOf = %s (Asia/Dhaka is UTC+6)", d)
	}
	var d Date
	if err := json.Unmarshal([]byte(`"2026-02-30"`), &d); err == nil {
		t.Fatal("invalid date accepted")
	}
	if err := json.Unmarshal([]byte(`null`), &d); err != nil || !d.IsZero() {
		t.Fatal("null date")
	}
}

func TestRate(t *testing.T) {
	r, err := ParseRate("122.45")
	if err != nil || r.String() != "122.45" {
		t.Fatalf("ParseRate = %v %v", r, err)
	}
	if b, _ := r.ToBase(10000); b != 1224500 { // $100.00 → ৳12,245.00
		t.Fatalf("ToBase = %d", b)
	}
	if b, _ := MustRate("0.00000001").ToBase(49999999); b != 0 {
		t.Fatalf("tiny rate rounding = %d", b)
	}
	for _, bad := range []string{"", "0", "-1", "abc", "1.123456789"} {
		if _, err := ParseRate(bad); err == nil {
			t.Errorf("ParseRate(%q) accepted", bad)
		}
	}
	if r, err := ParseRate("1.1234567800"); err != nil || r.String() != "1.12345678" {
		t.Errorf("trailing zeros: %v %v", r, err)
	}
	var j Rate
	if err := json.Unmarshal([]byte(`110.5`), &j); err != nil || j.String() != "110.5" {
		t.Fatalf("unmarshal number: %v %v", j, err)
	}
	b, _ := json.Marshal(j)
	if string(b) != `"110.5"` {
		t.Fatalf("marshal = %s", b)
	}
}

func MustRate(s string) Rate {
	r, err := ParseRate(s)
	if err != nil {
		panic(err)
	}
	return r
}

func TestValidateLines(t *testing.T) {
	ok := []PostLine{{AccountCode: "1101", Debit: 100}, {AccountCode: "4100", Credit: 100}}
	if err := ValidateLines(ok); err != nil {
		t.Fatalf("balanced entry rejected: %v", err)
	}
	cases := map[string]struct {
		lines []PostLine
		code  string
	}{
		"unbalanced": {[]PostLine{{AccountCode: "1101", Debit: 100}, {AccountCode: "4100", Credit: 99}}, "unbalanced_entry"},
		"one line":   {[]PostLine{{AccountCode: "1101", Debit: 0, Credit: 0}}, "validation_failed"},
		"both sides": {[]PostLine{{AccountCode: "1101", Debit: 1, Credit: 1}, {AccountCode: "4100", Credit: 0}}, "validation_failed"},
		"negative":   {[]PostLine{{AccountCode: "1101", Debit: -5}, {AccountCode: "4100", Credit: -5}}, "validation_failed"},
		"no account": {[]PostLine{{Debit: 5}, {AccountCode: "4100", Credit: 5}}, "validation_failed"},
		"bad role":   {[]PostLine{{AccountCode: "1101", Debit: 5, TaxRole: "x"}, {AccountCode: "4100", Credit: 5}}, "validation_failed"},
	}
	for name, c := range cases {
		err := ValidateLines(c.lines)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !apperr.HasCode(err, c.code) {
			t.Errorf("%s: error %v, want code %s", name, err, c.code)
		}
	}
}

func TestBaseAmountsKeepsEntriesBalanced(t *testing.T) {
	rate := MustRate("122.33333333")
	lines := []PostLine{{AccountCode: "a", Debit: 333}, {AccountCode: "b", Debit: 333}, {AccountCode: "c", Debit: 334}, {AccountCode: "d", Credit: 1000}}
	dr, cr, err := BaseAmounts(lines, rate)
	if err != nil {
		t.Fatal(err)
	}
	var sd, sc int64
	for i := range lines {
		sd += dr[i]
		sc += cr[i]
	}
	if sd != sc {
		t.Fatalf("base amounts unbalanced: %d vs %d (%v / %v)", sd, sc, dr, cr)
	}
	if _, _, err := BaseAmounts([]PostLine{{Debit: 1}, {Credit: 1}}, MustRate("0.001")); err == nil {
		t.Fatal("line rounding to zero not detected")
	}
	d, c, _ := BaseAmounts(lines, RateOne)
	if d[0] != 333 || c[3] != 1000 {
		t.Fatal("base currency amounts changed")
	}
}

func TestAgeBucket(t *testing.T) {
	for days, want := range map[int]string{-3: "current", 0: "current", 1: "1_30", 30: "1_30", 31: "31_60", 60: "31_60", 61: "61_90",
		90: "61_90", 91: "90_plus", 400: "90_plus"} {
		if got := AgeBucket(days); got != want {
			t.Errorf("AgeBucket(%d) = %s, want %s", days, got, want)
		}
	}
}

func TestScoreMatch(t *testing.T) {
	d := MustDate("2026-11-10")
	c := MatchCandidate{AmountMinor: -6500000, Date: d, Ref: "RENT-2026-11", PartnerName: "Landlord"}
	if !ScoreMatch(-6500000, d, "RENT-2026-11", "Rent transfer", "", &c, 5, 0) || c.Score < 90 {
		t.Fatalf("exact ref + amount + same day should score ≥ 90, got %d %v", c.Score, c.Reasons)
	}
	c2 := MatchCandidate{AmountMinor: -6500000, Date: d.AddDays(4)}
	if !ScoreMatch(-6500000, d, "", "", "", &c2, 5, 0) || c2.Score >= 80 {
		t.Fatalf("amount-only match should stay below auto-match threshold, got %d", c2.Score)
	}
	c3 := MatchCandidate{AmountMinor: 6500000, Date: d}
	if ScoreMatch(-6500000, d, "", "", "", &c3, 5, 0) {
		t.Fatal("opposite sign must not match")
	}
	c4 := MatchCandidate{AmountMinor: -6500000, Date: d.AddDays(9)}
	if ScoreMatch(-6500000, d, "", "", "", &c4, 5, 0) {
		t.Fatal("outside date window must not match")
	}
	c5 := MatchCandidate{AmountMinor: -6500050, Date: d}
	if !ScoreMatch(-6500000, d, "", "", "", &c5, 5, 100) {
		t.Fatal("within tolerance must match")
	}
}

// B5: a counter payment's statement reference (the bKash TrxID, the card approval code the cashier recorded) named as a
// whole word of a statement line's reference or description lifts the match over the auto-match threshold and tells
// two equal receipts of a day apart; a part of a longer id, or a reference shorter than four characters, does not.
func TestScoreMatchStatementRef(t *testing.T) {
	d := MustDate("2026-12-25")
	pay := func(ref string) MatchCandidate {
		return MatchCandidate{AmountMinor: 145_000, Date: d, Ref: "pos:0193f0c2-0000-7000-8000-000000000001:1",
			Memo: "owlERP POS sale MAIN-1-000002 at Counter 1", StatementRef: ref}
	}
	for _, tc := range []struct {
		name, lineRef, lineText, sref string
		hit                           bool
	}{
		{"TrxID in the description", "", "Payment received from 01711000000 TrxID:9KJ2M4X7Q1", "9KJ2M4X7Q1", true},
		{"TrxID as the line's ref, other case", "9kj2m4x7q1", "", "9KJ2M4X7Q1", true},
		{"approval code with a dash", "", "POS purchase APPR-77 terminal 0042", "APPR-77", true},
		{"approval code written without its dash", "", "Auth appr77 batch 12", "APPR-77", true},
		{"TrxID after a dash", "", "Cash In TrxID-9KJ2M4X7Q1 01711XXXXXX", "9KJ2M4X7Q1", true},
		{"TrxID after a dot", "", "Cash In TrxID.9KJ2M4X7Q1", "9KJ2M4X7Q1", true},
		{"TrxID before a dot ending the line", "", "Received TrxID 9KJ2M4X7Q1.", "9KJ2M4X7Q1", true},
		{"TrxID after an underscore", "", "CASHIN_9KJ2M4X7Q1_MERCHANT", "9KJ2M4X7Q1", true},
		{"approval code after a dash", "", "AUTH-482913 batch 12", "482913", true},
		{"inside a longer id", "", "TrxID TRX9KJ2M4X7Q1", "9KJ2M4X7Q1", false},
		{"inside a longer id after a dash", "", "TrxID-TRX9KJ2M4X7Q1", "9KJ2M4X7Q1", false},
		{"inside an amount", "", "Settled 4821.00 BDT", "4821", false},
		{"inside a date", "", "Batch 2026-12-25", "2026", false},
		{"inside a phone number", "", "From 01711-482913", "482913", false},
		{"inside a longer number", "", "Batch 1048213 settled", "4821", false},
		{"shorter than four characters", "", "Code 77 approved", "77", false},
		{"another TrxID", "", "TrxID:7HH1Q2W3E4", "9KJ2M4X7Q1", false},
		{"no statement ref", "", "TrxID:9KJ2M4X7Q1", "", false},
	} {
		c := pay(tc.sref)
		if !ScoreMatch(145_000, d, tc.lineRef, tc.lineText, "", &c, 5, 0) {
			t.Fatalf("%s: the amount matches, the candidate must stay", tc.name)
		}
		hit := slices.Contains(c.Reasons, "statement_ref")
		if hit != tc.hit {
			t.Fatalf("%s: statement_ref hit %v, want %v (score %d %v)", tc.name, hit, tc.hit, c.Score, c.Reasons)
		}
		if tc.hit && c.Score < 80 {
			t.Fatalf("%s: a statement-reference hit scores %d, below the auto-match default 80", tc.name, c.Score)
		}
		if !tc.hit && c.Score >= 80 {
			t.Fatalf("%s: without the reference the match scores %d, which would auto-match one of two equal receipts", tc.name, c.Score)
		}
	}
	// two equal receipts of the day: only the one whose TrxID the line names wins
	a, b := pay("9KJ2M4X7Q1"), pay("7HH1Q2W3E4")
	ScoreMatch(145_000, d, "", "Cash in TrxID 7HH1Q2W3E4", "", &a, 5, 0)
	ScoreMatch(145_000, d, "", "Cash in TrxID 7HH1Q2W3E4", "", &b, 5, 0)
	if b.Score <= a.Score {
		t.Fatalf("the named receipt scores %d, the other %d", b.Score, a.Score)
	}
}

func TestSplitSettlementBalances(t *testing.T) {
	for _, c := range []struct{ cod, del, codFee, booked int64 }{
		{150000, 6000, 1500, 0}, {0, 6000, 0, 6000}, {0, 6000, 0, 3000}, {80000, 13000, 800, 13000}, {100, 6000, 1500, 0},
	} {
		sp := SplitSettlement(c.cod, c.del, c.codFee, c.booked)
		if sp.DeliveryExpense+sp.CODCharge+sp.ReturnFeeUsed+sp.NetDr != sp.ReceivableCr+sp.NetCr {
			t.Errorf("split %+v of %+v does not balance", sp, c)
		}
		if sp.ReturnFeeUsed > c.booked || sp.DeliveryExpense < 0 || sp.CODCharge < 0 {
			t.Errorf("split %+v of %+v out of range", sp, c)
		}
	}
	sp := SplitSettlement(0, 6000, 0, 6000)
	if sp.DeliveryExpense != 0 || sp.ReturnFeeUsed != 6000 || sp.NetCr != 6000 {
		t.Fatalf("return fee already expensed must not be expensed twice: %+v", sp)
	}
}

func TestParseJSONLines(t *testing.T) {
	ls, err := ParseJSONLines("# bank export\n" +
		`{"date":"2026-11-10","amount_minor":-6500000,"ref":"RENT-2026-11","description":"Rent"}` + "\n\n" +
		`{"date":"2026-11-11","amount_minor":125000,"external_id":"x1"}`)
	if err != nil || len(ls) != 2 || ls[0].AmountMinor != -6500000 || ls[1].ExternalID != "x1" {
		t.Fatalf("parsed %+v, %v", ls, err)
	}
	if _, err := ParseJSONLines(`{"date":"2026-11-10","amount":5}`); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := ParseJSONLines(`{"date":"2026-13-10","amount_minor":5}`); err == nil {
		t.Fatal("invalid date accepted")
	}
}

func TestParseTaxCodeAndLabels(t *testing.T) {
	for code, want := range map[string]int{"VAT15": 1500, "vat7.5": 750, "VAT7_5": 750, "VAT0": 0, "VAT": -1, "VAT101": -1,
		// country-locked tax: regime codes and the sales labels of other regimes (GST, TAX, NO_TAX)
		"VATEX": 0, "GST10": 1000, "GST_FREE": 0, "GST15": 1500, "TAX5": 500, "NO_TAX": 0, "FOO": -1} {
		if got := parseTaxCode(code); got != want {
			t.Errorf("parseTaxCode(%q) = %d, want %d", code, got, want)
		}
	}
	if bpsLabel(1500) != "15%" || bpsLabel(750) != "7.5%" {
		t.Fatal("bpsLabel")
	}
}

func TestOrderPayloadToInvoiceLines(t *testing.T) {
	st := Settings{DeliveryTaxBps: 0, DefaultSalesTaxBps: 1500, Accounts: AccountCodes{Revenue: "4100", DeliveryIncome: "4150"}}
	raw := `{"order_id":"` + uuid.NewString() + `","number":"SO-2026-000123","currency":"BDT","vat_inclusive":true,"payment_method":"cod",
	  "tax_minor":32609,"delivery_charge_minor":7000,"total_minor":257000,"courier":"steadfast","tracking_id":"SF123",
	  "dispatched_at":"2026-11-17T20:00:00Z",
	  "lines":[{"product_id":"` + uuid.NewString() + `","sku":"DT-HOOD-001-M","name":"Hoodie","qty":"2","unit_price_minor":125000,
	    "unit_cost_minor":52000,"discount_minor":0,"order_discount_minor":0,"tax_rule_code":"VAT15","tax_rate_bp":1500,"tax_minor":32609,
	    "line_total_minor":217391}]}`
	var p salesOrderPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	f := p.facts(time.Now())
	if f.Date.String() != "2026-11-18" { // 20:00 UTC = 02:00 next day in Dhaka
		t.Fatalf("date = %s", f.Date)
	}
	lines, err := f.invoiceLines(st)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, l := range lines {
		total += l.fixed.NetMinor + l.fixed.TaxMinor
	}
	if total != f.TotalMinor || len(lines) != 2 || lines[1].Kind != "delivery" {
		t.Fatalf("lines %+v total %d ≠ %d", lines, total, f.TotalMinor)
	}
	cogs, complete, err := f.cogsMinor()
	if err != nil || cogs != 104000 || !complete {
		t.Fatalf("cogs = %d %v %v", cogs, complete, err)
	}
	// mismatching lines fall back to one aggregate line that still equals the order total
	f.Lines[0].NetMinor = 1
	lines, err = f.invoiceLines(st)
	if err != nil {
		t.Fatal(err)
	}
	total = 0
	for _, l := range lines {
		total += l.fixed.NetMinor + l.fixed.TaxMinor
	}
	if total != f.TotalMinor || lines[0].fixedBp != 1500 {
		t.Fatalf("fallback lines %+v total %d", lines, total)
	}
	// snapshot path (Invoicing.InvoiceFromOrder) spreads the order discount
	snap := contracts.OrderSnapshot{ID: uuid.New(), Number: "SO-1", Currency: "BDT",
		Lines: []contracts.OrderLine{
			{Line: contracts.Line{SKU: "A", Qty: qty.Int(1), UnitPrice: money.New(10000, "BDT")}, LineTotal: money.New(10000, "BDT")},
			{Line: contracts.Line{SKU: "B", Qty: qty.Int(1), UnitPrice: money.New(5000, "BDT")}, LineTotal: money.New(5000, "BDT")}},
		Totals: contracts.OrderTotals{Discount: money.New(1500, "BDT"), Total: money.New(13500, "BDT")}}
	sf := factsFromSnapshot(snap, time.Now())
	if sf.Lines[0].NetMinor+sf.Lines[1].NetMinor != 13500 || sf.Lines[0].DiscountMinor != 1000 {
		t.Fatalf("snapshot facts %+v", sf.Lines)
	}
}

func TestContractValidate(t *testing.T) {
	bdt := func(m int64) money.Amount { return money.New(m, "BDT") }
	in := contracts.JournalEntryInput{SourceModule: "pulse", SourceRef: "x", Currency: "BDT",
		Lines: []contracts.JournalLine{{AccountCode: "6210", Debit: bdt(100)}, {AccountCode: "1110", Credit: bdt(100)}}}
	if err := in.Validate(); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}
	in.Lines[1].Credit = bdt(99)
	if err := in.Validate(); !apperr.HasCode(err, contracts.ErrUnbalanced.Code) {
		t.Fatalf("unbalanced: %v", err)
	}
	in.SourceRef = ""
	if err := in.Validate(); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("missing source_ref: %v", err)
	}
}

func mustQty(s string) qty.Qty {
	q, err := qty.Parse(s)
	if err != nil {
		panic(err)
	}
	return q
}

// Regression (UI review 2026-12-01): journal memos read "inbound bkash payment".
func TestPaymentMemoUsesMerchantWords(t *testing.T) {
	for _, c := range []struct {
		dir, method, doc string
		refund           bool
		want             string
	}{
		{DirInbound, MethodBkash, "INV/2026/000011", false, "bKash payment received for INV/2026/000011"},
		{DirOutbound, MethodCash, "", false, "Cash payment made"},
		{DirOutbound, MethodBkash, "RINV/2026/000011", true, "bKash refund paid for RINV/2026/000011"},
		{DirInbound, MethodCODCourier, "", false, "Cash on delivery payment received"},
	} {
		if got := paymentMemo(c.dir, c.method, c.doc, c.refund); got != c.want {
			t.Errorf("paymentMemo(%q,%q,%q,%v) = %q, want %q", c.dir, c.method, c.doc, c.refund, got, c.want)
		}
	}
}
