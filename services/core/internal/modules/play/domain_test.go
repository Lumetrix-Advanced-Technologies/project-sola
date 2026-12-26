package play

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	mrand "math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
)

var t0 = time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)

func prize(label, typ string, value int64, weight int) Prize {
	return Prize{ID: ids.New(), Label: label, Type: typ, Value: value, Weight: weight, Active: true}
}

// ---- voucher codes ---------------------------------------------------------------------------------

func TestNormalizeAndShapeOfCodes(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		valid    bool
	}{
		{"k7m2-9qxt", "K7M29QXT", true},
		{"  K7M2 9QXT ", "K7M29QXT", true},
		{"k7m2_9qxt!", "K7M29QXT", true},
		{"K7M2", "K7M2", false},                           // too short
		{"K7M20QXT", "K7M20QXT", false},                   // 0 is not in the alphabet
		{"K7M2OQXT", "K7M2OQXT", false},                   // neither is O
		{"K7M29QXTK7M29QXTK", "K7M29QXTK7M29QXTK", false}, // 17 characters
		{"K7M29QXTK7M29QXT", "K7M29QXTK7M29QXT", true},    // 16 is the maximum
		{"ধন্যবাদ", "", false},
		{"", "", false},
	} {
		got := NormalizeCode(tc.in)
		if got != tc.want || ValidCodeShape(got) != tc.valid {
			t.Errorf("NormalizeCode(%q) = %q valid=%v; want %q valid=%v", tc.in, got, ValidCodeShape(got), tc.want, tc.valid)
		}
	}
	if FormatCode("K7M29QXT") != "K7M2-9QXT" || FormatCode("K7M29Q") != "K7M2-9Q" || FormatCode("AB") != "AB" {
		t.Errorf("FormatCode: %q %q", FormatCode("K7M29QXT"), FormatCode("K7M29Q"))
	}
	if MaskCode("K7M29QXT") != "K7••••••" || MaskCode("A") != "•" {
		t.Errorf("MaskCode: %q", MaskCode("K7M29QXT"))
	}
}

func TestGenerateCodeUsesOnlyUnambiguousSymbolsUniformly(t *testing.T) {
	if strings.ContainsAny(codeAlphabet, "01ILOU") || len(codeAlphabet) != 30 {
		t.Fatalf("alphabet %q has ambiguous symbols or wrong size", codeAlphabet)
	}
	counts := map[byte]int{}
	seen := map[string]bool{}
	const n, length = 4000, 8
	for i := 0; i < n; i++ {
		code, err := GenerateCode(length)
		if err != nil || len(code) != length || !ValidCodeShape(code) {
			t.Fatalf("GenerateCode: %q %v", code, err)
		}
		if seen[code] {
			t.Fatalf("duplicate code after %d draws: %s", i, code)
		}
		seen[code] = true
		for j := 0; j < len(code); j++ {
			counts[code[j]]++
		}
	}
	// chi-square against uniform over 30 symbols (29 dof): 85 is beyond p = 1e-6, so a fair generator fails about once
	// in a million runs (60, p ≈ 0.0005, failed a full-suite run now and then); a byte%30 modulo bias gives chi² ≈ 110
	exp := float64(n*length) / float64(len(codeAlphabet))
	var chi float64
	for i := 0; i < len(codeAlphabet); i++ {
		d := float64(counts[codeAlphabet[i]]) - exp
		chi += d * d / exp
	}
	if chi > 85 {
		t.Fatalf("symbol distribution is not uniform: chi² = %.1f", chi)
	}
	for _, bad := range []int{0, 5, 17, -1} {
		if _, err := GenerateCode(bad); err == nil {
			t.Errorf("GenerateCode(%d) accepted", bad)
		}
	}
}

// ---- randomness ------------------------------------------------------------------------------------

func TestCryptoIntnIsUnbiased(t *testing.T) {
	if _, err := CryptoIntn(0); err == nil {
		t.Fatal("CryptoIntn(0) accepted")
	}
	const n, draws = 7, 70000
	counts := make([]int, n)
	for i := 0; i < draws; i++ {
		v, err := CryptoIntn(n)
		if err != nil || v < 0 || v >= n {
			t.Fatalf("CryptoIntn: %d %v", v, err)
		}
		counts[v]++
	}
	exp := float64(draws) / n
	var chi float64
	for _, c := range counts {
		chi += math.Pow(float64(c)-exp, 2) / exp
	}
	if chi > 30 { // 6 dof; p = 0.00004
		t.Fatalf("biased: counts %v chi² %.1f", counts, chi)
	}
	if v, _ := CryptoIntn(1); v != 0 {
		t.Fatalf("CryptoIntn(1) = %d", v)
	}
}

// ---- candidates ------------------------------------------------------------------------------------

func TestBuildCandidates(t *testing.T) {
	cm := CostModel{AssumedOrderMinor: 250000, AssumedDeliveryMinor: 12000}
	pct := prize("10%", PrizePercentOff, 1000, 30) // 25 000 expected
	amt := prize("৳100", PrizeAmountOff, 10000, 25)
	free := prize("free delivery", PrizeFreeDelivery, 0, 20) // 12 000
	none := prize("again", PrizeNothing, 0, 25)
	inactive := prize("hidden", PrizeAmountOff, 500, 10)
	inactive.Active = false
	zero := prize("zero", PrizeAmountOff, 500, 0)
	capped := prize("capped", PrizeAmountOff, 700, 10)
	capped.MaxAwards, capped.AwardedCount = ptr(3), 3
	left := prize("stock left", PrizeAmountOff, 700, 10)
	left.MaxAwards, left.AwardedCount = ptr(3), 2
	big := func(v int64) *int64 { return &v }

	ids := func(cs []Candidate) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Prize.Label)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		prizes []Prize
		lim    Limits
		want   []string
		excl   map[string]string
	}{
		{"everything fits", []Prize{pct, amt, free, none}, Limits{}, []string{"10%", "৳100", "free delivery", "again"}, nil},
		{"inactive prizes are not drawn and not reported", []Prize{inactive, none}, Limits{}, []string{"again"}, nil},
		{"zero weight is reported", []Prize{zero, none}, Limits{}, []string{"again"}, map[string]string{"zero": ExclZeroWeight}},
		{"stock", []Prize{capped, left}, Limits{}, []string{"stock left"}, map[string]string{"capped": ExclStock}},
		{"campaign budget excludes what does not fit", []Prize{pct, amt, free, none}, Limits{Budget: big(11000)},
			[]string{"৳100", "again"}, map[string]string{"10%": ExclBudget, "free delivery": ExclBudget}},
		{"exact fit is allowed", []Prize{amt, none}, Limits{Budget: big(10000)}, []string{"৳100", "again"}, nil},
		{"empty budget keeps only free prizes", []Prize{pct, amt, none}, Limits{Budget: big(0)}, []string{"again"}, map[string]string{"10%": ExclBudget, "৳100": ExclBudget}},
		{"daily budget", []Prize{pct, none}, Limits{Daily: big(100)}, []string{"again"}, map[string]string{"10%": ExclDailyBudget}},
		{"both limits: the campaign budget is reported first", []Prize{pct}, Limits{Budget: big(1), Daily: big(1)}, nil, map[string]string{"10%": ExclBudget}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cands, excl := BuildCandidates(tc.prizes, cm, tc.lim)
			got := ids(cands)
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("candidates %v, want %v", got, tc.want)
			}
			byLabel := map[string]string{}
			for _, e := range excl {
				for _, p := range tc.prizes {
					if p.ID == e.PrizeID {
						byLabel[p.Label] = e.Reason
					}
				}
			}
			for label, reason := range tc.excl {
				if byLabel[label] != reason {
					t.Errorf("%s excluded as %q, want %q", label, byLabel[label], reason)
				}
			}
			if len(byLabel) != len(tc.excl) {
				t.Errorf("exclusions %v, want %v", byLabel, tc.excl)
			}
		})
	}
}

func TestExpectedCost(t *testing.T) {
	cm := CostModel{AssumedOrderMinor: 250000, AssumedDeliveryMinor: 12000}
	for _, tc := range []struct {
		name string
		p    Prize
		want int64
	}{
		{"10% of the assumed order", Prize{Type: PrizePercentOff, Value: 1000}, 25000},
		{"percent uses the larger of assumed order and min order", Prize{Type: PrizePercentOff, Value: 1000, MinOrderMinor: 500000}, 50000},
		{"percent respects the cap", Prize{Type: PrizePercentOff, Value: 1000, MaxDiscountMinor: ptr(int64(20000))}, 20000},
		{"rounding half up", Prize{Type: PrizePercentOff, Value: 333}, 8325},
		{"amount off", Prize{Type: PrizeAmountOff, Value: 10000}, 10000},
		{"free delivery", Prize{Type: PrizeFreeDelivery}, 12000},
		{"gift costs its value", Prize{Type: PrizeGiftProduct, Value: 45000}, 45000},
		{"nothing is free", Prize{Type: PrizeNothing}, 0},
		{"explicit cost wins", Prize{Type: PrizeAmountOff, Value: 10000, CostMinor: ptr(int64(1))}, 1},
		{"explicit zero wins", Prize{Type: PrizeFreeDelivery, CostMinor: ptr(int64(0))}, 0},
	} {
		if got := tc.p.ExpectedCost(cm); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	if mulDivHalfUp(math.MaxInt64/2, 9999, 10000) <= 0 {
		t.Error("overflow guard returned a non-positive cost")
	}
}

// ---- the draw --------------------------------------------------------------------------------------

func fixedRoll(v int64) IntnFunc { return func(int64) (int64, error) { return v, nil } }

func TestDrawPrizeBoundaries(t *testing.T) {
	a, b, c := prize("a", PrizeNothing, 0, 3), prize("b", PrizeNothing, 0, 1), prize("c", PrizeNothing, 0, 6)
	cands := []Candidate{{Prize: a}, {Prize: b}, {Prize: c}}
	for roll, want := range []int{0, 0, 0, 1, 2, 2, 2, 2, 2, 2} { // weights 3, 1, 6 over [0,10)
		d, err := DrawPrize(cands, fixedRoll(int64(roll)))
		if err != nil || d.Index != want || d.Total != 10 || d.Roll != int64(roll) {
			t.Errorf("roll %d → %+v %v, want index %d", roll, d, err, want)
		}
	}
	if _, err := DrawPrize(nil, fixedRoll(0)); !errors.Is(err, errExhausted) {
		t.Errorf("empty candidates: %v", err)
	}
	if _, err := DrawPrize([]Candidate{{Prize: prize("z", PrizeNothing, 0, 0)}}, fixedRoll(0)); !errors.Is(err, errExhausted) {
		t.Errorf("zero total weight: %v", err)
	}
	sentinel := errors.New("rng down")
	if _, err := DrawPrize(cands, func(int64) (int64, error) { return 0, sentinel }); !errors.Is(err, sentinel) {
		t.Errorf("rng error swallowed: %v", err)
	}
}

func TestAuditReplayReproducesEveryOutcome(t *testing.T) {
	cands := []Candidate{{Prize: prize("a", PrizeNothing, 0, 3), Cost: 1}, {Prize: prize("b", PrizeNothing, 0, 1), Cost: 2}, {Prize: prize("c", PrizeNothing, 0, 6), Cost: 3}}
	for roll := int64(0); roll < 10; roll++ {
		d, _ := DrawPrize(cands, fixedRoll(roll))
		a := newAudit(cands, nil, d, Limits{})
		if got := a.Replay(); got != cands[d.Index].Prize.ID {
			t.Fatalf("roll %d: replay %s, drawn %s", roll, got, cands[d.Index].Prize.ID)
		}
		b, _ := json.Marshal(a)
		var back PlayAudit
		if err := json.Unmarshal(b, &back); err != nil || back.Replay() != a.Replay() || back.Algo != AuditAlgo || back.TotalWeight != 10 {
			t.Fatalf("audit does not survive JSON: %s %v", b, err)
		}
	}
	if (PlayAudit{Roll: 99, Candidates: []AuditCandidate{{PrizeID: ids.New(), Weight: 1}}}).Replay() != uuid.Nil {
		t.Error("an inconsistent audit must not replay to a prize")
	}
}

// With the production RNG the empirical distribution must match the weights (6σ band per prize).
func TestDrawPrizeMatchesWeightsStatistically(t *testing.T) {
	weights := []int{30, 25, 20, 25}
	var cands []Candidate
	for i, w := range weights {
		cands = append(cands, Candidate{Prize: prize(string(rune('a'+i)), PrizeNothing, 0, w)})
	}
	const n = 60000
	counts := make([]int, len(weights))
	for i := 0; i < n; i++ {
		d, err := DrawPrize(cands, CryptoIntn)
		if err != nil {
			t.Fatal(err)
		}
		counts[d.Index]++
	}
	for i, w := range weights {
		p := float64(w) / 100
		sigma := math.Sqrt(n * p * (1 - p))
		if math.Abs(float64(counts[i])-p*n) > 6*sigma {
			t.Errorf("prize %d: %d draws, expected %.0f ± %.0f", i, counts[i], p*n, 6*sigma)
		}
	}
}

// ---- vouchers --------------------------------------------------------------------------------------

func TestVoucherQuote(t *testing.T) {
	bdt := func(m int64) money.Amount { return money.BDT(m) }
	cap20k := int64(20000)
	for _, tc := range []struct {
		name     string
		v        Voucher
		subtotal int64
		want     int64
		free     bool
	}{
		{"10% of 3 000", Voucher{Type: PrizePercentOff, Value: 1000, Currency: "BDT"}, 300000, 30000, false},
		{"percent rounds half-even", Voucher{Type: PrizePercentOff, Value: 1000, Currency: "BDT"}, 12345, 1234, false},
		{"percent is capped", Voucher{Type: PrizePercentOff, Value: 1000, MaxDiscountMinor: &cap20k, Currency: "BDT"}, 300000, 20000, false},
		{"100% never exceeds the subtotal", Voucher{Type: PrizePercentOff, Value: 10000, Currency: "BDT"}, 5000, 5000, false},
		{"amount off", Voucher{Type: PrizeAmountOff, Value: 10000, Currency: "BDT"}, 300000, 10000, false},
		{"amount off is capped at the subtotal", Voucher{Type: PrizeAmountOff, Value: 10000, Currency: "BDT"}, 4000, 4000, false},
		{"free delivery has no order discount", Voucher{Type: PrizeFreeDelivery, Currency: "BDT"}, 300000, 0, true},
		{"gift has no order discount", Voucher{Type: PrizeGiftProduct, Currency: "BDT"}, 300000, 0, false},
		{"empty cart", Voucher{Type: PrizeAmountOff, Value: 10000, Currency: "BDT"}, 0, 0, false},
		{"negative subtotal", Voucher{Type: PrizePercentOff, Value: 1000, Currency: "BDT"}, -500, 0, false},
	} {
		d, free := tc.v.Quote(bdt(tc.subtotal))
		if d.Minor != tc.want || free != tc.free || d.Currency != "BDT" {
			t.Errorf("%s: %v free=%v, want %d free=%v", tc.name, d, free, tc.want, tc.free)
		}
	}
	// a quote is always in the voucher's currency, so a caller pricing in another currency can reject it
	if d, _ := (Voucher{Type: PrizeAmountOff, Value: 100, Currency: "BDT"}).Quote(money.New(5000, "USD")); d.Currency != "BDT" {
		t.Errorf("quote currency %s", d.Currency)
	}
}

func TestVoucherCheckUsable(t *testing.T) {
	alice, bob := ids.New(), ids.New()
	base := Voucher{ID: ids.New(), ContactID: &alice, Type: PrizeAmountOff, Value: 10000, MinOrderMinor: 80000, Currency: "BDT",
		IssuedAt: t0, ExpiresAt: t0.Add(14 * 24 * time.Hour)}
	mod := func(f func(*Voucher)) Voucher { v := base; f(&v); return v }
	for _, tc := range []struct {
		name    string
		v       Voucher
		now     time.Time
		contact *uuid.UUID
		sub     int64
		want    error
	}{
		{"usable", base, t0.Add(time.Hour), &alice, 100000, nil},
		{"exactly the minimum", base, t0, &alice, 80000, nil},
		{"below the minimum", base, t0, &alice, 79999, contracts.ErrVoucherMinOrder},
		{"another customer", base, t0, &bob, 100000, contracts.ErrVoucherWrongContact},
		{"no customer on a personal voucher", base, t0, nil, 100000, contracts.ErrVoucherWrongContact},
		{"expired at the instant", base, base.ExpiresAt, &alice, 100000, contracts.ErrVoucherExpired},
		{"expired", base, base.ExpiresAt.Add(time.Hour), &alice, 100000, contracts.ErrVoucherExpired},
		{"redeemed", mod(func(v *Voucher) { v.RedeemedAt = &t0; v.OrderID = ptr(ids.New()) }), t0, &alice, 100000, contracts.ErrVoucherUsed},
		{"redeemed beats expired", mod(func(v *Voucher) { v.RedeemedAt = &t0; v.OrderID = ptr(ids.New()) }), base.ExpiresAt.Add(time.Hour), &alice, 100000, contracts.ErrVoucherUsed},
		{"voided reads as not found", mod(func(v *Voucher) { v.VoidedAt = &t0 }), t0, &alice, 100000, contracts.ErrVoucherNotFound},
		{"voided beats redeemed", mod(func(v *Voucher) { v.VoidedAt = &t0; v.RedeemedAt = &t0; v.OrderID = ptr(ids.New()) }), t0, &alice, 100000, contracts.ErrVoucherNotFound},
		{"bearer voucher: anyone", mod(func(v *Voucher) { v.ContactID = nil }), t0, &bob, 100000, nil},
		{"bearer voucher: nobody", mod(func(v *Voucher) { v.ContactID = nil }), t0, nil, 100000, nil},
	} {
		got := tc.v.CheckUsable(tc.now, tc.contact, money.BDT(tc.sub))
		if !errors.Is(got, tc.want) && got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if s := base.StatusAt(t0); s != VoucherActive {
		t.Errorf("status %s", s)
	}
}

// ---- campaigns -------------------------------------------------------------------------------------

func TestCampaignPhase(t *testing.T) {
	starts, ends := t0.Add(time.Hour), t0.Add(48*time.Hour)
	for _, tc := range []struct {
		name string
		c    Campaign
		now  time.Time
		want string
		err  error
	}{
		{"draft", Campaign{Status: StatusDraft}, t0, PhaseDraft, errCampaignInactive},
		{"paused", Campaign{Status: StatusPaused}, t0, PhasePaused, errCampaignInactive},
		{"ended", Campaign{Status: StatusEnded}, t0, PhaseEnded, errCampaignEnded},
		{"live without window", Campaign{Status: StatusActive}, t0, PhaseLive, nil},
		{"scheduled", Campaign{Status: StatusActive, StartsAt: &starts}, t0, PhaseScheduled, errCampaignNotStarted},
		{"live inside window", Campaign{Status: StatusActive, StartsAt: &starts, EndsAt: &ends}, t0.Add(2 * time.Hour), PhaseLive, nil},
		{"lapsed counts as ended before the tick runs", Campaign{Status: StatusActive, StartsAt: &starts, EndsAt: &ends}, ends, PhaseEnded, errCampaignEnded},
	} {
		if got := tc.c.PhaseAt(tc.now); got != tc.want {
			t.Errorf("%s: phase %s, want %s", tc.name, got, tc.want)
		}
		if got := tc.c.ErrorIfNotPlayable(tc.now); !errors.Is(got, tc.err) {
			t.Errorf("%s: playable err %v, want %v", tc.name, got, tc.err)
		}
	}
	c := Campaign{BudgetMinor: ptr(int64(1000)), SpentMinor: 400}
	if r := c.BudgetRemaining(); r == nil || *r != 600 {
		t.Errorf("remaining %v", r)
	}
	c.SpentMinor = 5000
	if r := c.BudgetRemaining(); r == nil || *r != 0 {
		t.Errorf("overspent remaining %v", r)
	}
	if (Campaign{}).BudgetRemaining() != nil {
		t.Error("unlimited budget must stay nil")
	}
	if kindEvent(KindScratchCard) != "scratch" || kindEvent(KindSpinWheel) != "spin" || flagForKind(KindScratchCard) != FlagScratchCard {
		t.Error("kind mappings")
	}
}

// ---- validation ------------------------------------------------------------------------------------

func fieldsOf(err error) map[string]string {
	out := map[string]string{}
	if e, ok := apperr.As(err); ok {
		for _, f := range e.Fields {
			out[f.Field] = f.Code
		}
	}
	return out
}

func TestPrizeValidation(t *testing.T) {
	gift := ids.New()
	ok := func(in PrizeInput) PrizeInput { return in }
	for _, tc := range []struct {
		name string
		in   PrizeInput
		want map[string]string // field → code; nil = valid
	}{
		{"percent", ok(PrizeInput{Label: "10%", Type: "percent_off", Value: 1000, Weight: 30}), nil},
		{"percent over 100%", PrizeInput{Label: "x", Type: "percent_off", Value: 10001, Weight: 1}, map[string]string{"value": "out_of_range"}},
		{"percent zero", PrizeInput{Label: "x", Type: "percent_off", Value: 0, Weight: 1}, map[string]string{"value": "out_of_range"}},
		{"amount", PrizeInput{Label: "x", Type: "amount_off", Value: 1, Weight: 1}, nil},
		{"amount zero", PrizeInput{Label: "x", Type: "amount_off", Weight: 1}, map[string]string{"value": "out_of_range"}},
		{"free delivery with a value", PrizeInput{Label: "x", Type: "free_delivery", Value: 5, Weight: 1}, map[string]string{"value": "not_allowed"}},
		{"nothing", PrizeInput{Label: "x", Type: "nothing", Weight: 25}, nil},
		{"nothing with voucher terms", PrizeInput{Label: "x", Type: "nothing", Weight: 1, MinOrderMinor: 5}, map[string]string{"type": "inconsistent"}},
		{"gift needs a product", PrizeInput{Label: "x", Type: "gift_product", Weight: 1}, map[string]string{"gift_product_id": "required"}},
		{"gift", PrizeInput{Label: "x", Type: "gift_product", Value: 4500, Weight: 1, GiftProductID: &gift}, nil},
		{"product on a non-gift", PrizeInput{Label: "x", Type: "amount_off", Value: 5, Weight: 1, GiftProductID: &gift}, map[string]string{"gift_product_id": "not_allowed"}},
		{"unknown type", PrizeInput{Label: "x", Type: "cashback", Weight: 1}, map[string]string{"type": "invalid"}},
		{"missing label", PrizeInput{Type: "nothing", Weight: 1}, map[string]string{"label": "required"}},
		{"label too long", PrizeInput{Label: strings.Repeat("ক", 61), Type: "nothing", Weight: 1}, map[string]string{"label": "too_long"}},
		{"bangla label of 60 runes", PrizeInput{Label: strings.Repeat("ক", 60), Type: "nothing", Weight: 1}, nil},
		{"negative weight", PrizeInput{Label: "x", Type: "nothing", Weight: -1}, map[string]string{"weight": "out_of_range"}},
		{"weight too big", PrizeInput{Label: "x", Type: "nothing", Weight: 1_000_001}, map[string]string{"weight": "out_of_range"}},
		{"negative stock", PrizeInput{Label: "x", Type: "nothing", Weight: 1, MaxAwards: ptr(-1)}, map[string]string{"max_awards": "out_of_range"}},
		{"zero stock is allowed", PrizeInput{Label: "x", Type: "nothing", Weight: 1, MaxAwards: ptr(0)}, nil},
		{"validity 0", PrizeInput{Label: "x", Type: "amount_off", Value: 5, Weight: 1, ValidityDays: ptr(0)}, map[string]string{"validity_days": "out_of_range"}},
		{"validity 366", PrizeInput{Label: "x", Type: "amount_off", Value: 5, Weight: 1, ValidityDays: ptr(366)}, map[string]string{"validity_days": "out_of_range"}},
		{"cap on a non-percent", PrizeInput{Label: "x", Type: "amount_off", Value: 5, Weight: 1, MaxDiscountMinor: ptr(int64(10))}, map[string]string{"max_discount_minor": "not_allowed"}},
		{"bad colour", PrizeInput{Label: "x", Type: "nothing", Weight: 1, Color: "gold"}, map[string]string{"color": "invalid_color"}},
		{"alpha colour", PrizeInput{Label: "x", Type: "nothing", Weight: 1, Color: "#CA8A04CC"}, nil},
		{"negative min order", PrizeInput{Label: "x", Type: "amount_off", Value: 5, Weight: 1, MinOrderMinor: -1}, map[string]string{"min_order_minor": "out_of_range"}},
	} {
		in := tc.in
		got := fieldsOf(in.Normalise(""))
		if len(got) != len(tc.want) {
			t.Errorf("%s: fields %v, want %v", tc.name, got, tc.want)
			continue
		}
		for f, code := range tc.want {
			if got[f] != code {
				t.Errorf("%s: field %s code %q, want %q", tc.name, f, got[f], code)
			}
		}
	}
}

func TestCampaignInputValidation(t *testing.T) {
	now := t0
	good := func() CampaignInput {
		return CampaignInput{Kind: KindSpinWheel, Name: "  Winter Spin ", Prizes: []PrizeInput{{Label: "x", Type: "nothing", Weight: 1}}}
	}
	in := good()
	if err := in.Normalise(now); err != nil {
		t.Fatal(err)
	}
	if in.Name != "Winter Spin" || in.Currency != "BDT" || *in.MaxPlaysPerContact != 1 || in.Eligibility == nil || in.Theme == nil {
		t.Fatalf("defaults not applied: %+v", in)
	}
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	for _, tc := range []struct {
		name  string
		edit  func(*CampaignInput)
		field string
	}{
		{"kind", func(c *CampaignInput) { c.Kind = "lottery" }, "kind"},
		{"name", func(c *CampaignInput) { c.Name = " " }, "name"},
		{"currency", func(c *CampaignInput) { c.Currency = "TAKA" }, "currency"},
		{"budget", func(c *CampaignInput) { c.BudgetMinor = ptr(int64(-1)) }, "budget_minor"},
		{"plays", func(c *CampaignInput) { c.MaxPlaysPerContact = ptr(0) }, "max_plays_per_contact"},
		{"ends before start", func(c *CampaignInput) { c.StartsAt, c.EndsAt = &future, &now }, "ends_at"},
		{"ends in the past", func(c *CampaignInput) { c.EndsAt = &past }, "ends_at"},
		{"tag", func(c *CampaignInput) { c.Eligibility = &Eligibility{TagsAny: []string{"bad tag!"}} }, "eligibility.tags_any"},
		{"colour", func(c *CampaignInput) { c.Theme = &Theme{Primary: "red"} }, "theme.primary"},
		{"logo", func(c *CampaignInput) { c.Theme = &Theme{LogoURL: "http://insecure.example/logo.png"} }, "theme.logo_url"},
		{"nested prize", func(c *CampaignInput) {
			c.Prizes = []PrizeInput{{Label: "x", Type: "percent_off", Value: 0, Weight: 1}}
		}, "prizes[0].value"},
		{"too many prizes", func(c *CampaignInput) { c.Prizes = make([]PrizeInput, maxPrizesPerCampaign+1) }, "prizes"},
	} {
		c := good()
		tc.edit(&c)
		if _, bad := fieldsOf(c.Normalise(now))[tc.field]; !bad {
			t.Errorf("%s: no error on %s", tc.name, tc.field)
		}
	}
	e := Eligibility{TagsAny: []string{" VIP ", "vip", "Eid 2026"}}
	if err := e.Validate(""); err != nil || len(e.TagsAny) != 2 || e.TagsAny[0] != "vip" || e.TagsAny[1] != "eid-2026" {
		t.Errorf("tag normalisation: %v %v", e.TagsAny, err)
	}
}

func TestOptDistinguishesAbsentNullAndValue(t *testing.T) {
	var p CampaignPatch
	if err := json.Unmarshal([]byte(`{"budget_minor": null, "ends_at": "2026-12-01T00:00:00Z", "name": "x"}`), &p); err != nil {
		t.Fatal(err)
	}
	if !p.BudgetMinor.Set || !p.BudgetMinor.Null || p.BudgetMinor.Ptr() != nil {
		t.Errorf("null budget: %+v", p.BudgetMinor)
	}
	if !p.EndsAt.Set || p.EndsAt.Null || p.EndsAt.Ptr() == nil || p.EndsAt.Ptr().Year() != 2026 {
		t.Errorf("ends_at: %+v", p.EndsAt)
	}
	if p.StartsAt.Set || p.StartsAt.Ptr() != nil {
		t.Errorf("absent starts_at: %+v", p.StartsAt)
	}
	if err := json.Unmarshal([]byte(`{"budget_minor": "lots"}`), &p); err == nil {
		t.Error("non-numeric budget accepted")
	}
}

// ---- tokens ----------------------------------------------------------------------------------------

// BUG-1001: a game link issued before OWLETLY_LINK_SECRET was rotated verifies while the old secret is listed in
// OWLETLY_LINK_SECRET_PREVIOUS (and only then); new links are signed with the new secret; Derives recognises the
// link re-derived under any listed secret for the same id, tenant and expiry.
func TestLinkTokensVerifyWithPreviousSecret(t *testing.T) {
	const oldSecret, newSecret = "a-secret-of-sufficient-length-0000000", "a-new-secret-after-the-rotation-00000"
	link, tenant := ids.New(), ids.New()
	exp := t0.Add(72 * time.Hour).Truncate(time.Second)
	old := newSigner(oldSecret).Token(link, tenant, exp)
	rotated := newSigner(newSecret, oldSecret)
	if p, err := rotated.Verify(old, t0); err != nil || p.LinkID != link || p.TenantID != tenant {
		t.Fatalf("an old link after the rotation: %+v %v", p, err)
	}
	cur := rotated.Token(link, tenant, exp)
	if cur != newSigner(newSecret).Token(link, tenant, exp) {
		t.Fatal("new links must be signed with the current secret")
	}
	if _, err := newSigner(newSecret).Verify(old, t0); !errors.Is(err, linktoken.ErrBad) {
		t.Fatalf("the old secret dropped: %v", err)
	}
	if !rotated.Derives(old, link, tenant, exp) || !rotated.Derives(cur, link, tenant, exp) || rotated.Derives(cur, link, ids.New(), exp) {
		t.Fatal("Derives must accept the link under each listed secret, for its own tenant only")
	}
}

func TestLinkTokens(t *testing.T) {
	s := newSigner("a-secret-of-sufficient-length-0000000")
	link, tenant := ids.New(), ids.New()
	exp := t0.Add(72 * time.Hour).Truncate(time.Second)
	tok := s.Token(link, tenant, exp)
	if len(tok) != linktoken.EncodedLen || strings.ContainsAny(tok, "+/=") {
		t.Fatalf("token shape: %q", tok)
	}
	if strings.Contains(tok, tenant.String()) || strings.Contains(tok, link.String()) {
		t.Fatal("ids readable in the token")
	}
	p, err := s.Verify(tok, t0)
	if err != nil || p.LinkID != link || p.TenantID != tenant || !p.ExpiresAt.Equal(exp) {
		t.Fatalf("verify: %+v %v", p, err)
	}
	if p, err := s.Verify(tok, exp.Add(2*time.Second)); !errors.Is(err, linktoken.ErrExpired) || p.TenantID != tenant {
		t.Fatalf("expired: %+v %v", p, err)
	}
	// forgery: flip each position; wrong secret; a checkout-domain token must not verify
	for i := 0; i < len(tok); i++ {
		b := []byte(tok)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		if _, err := s.Verify(string(b), t0); err == nil {
			t.Fatalf("tampered token accepted (position %d)", i)
		}
	}
	if _, err := newSigner("another-secret-of-sufficient-length-1").Verify(tok, t0); !errors.Is(err, linktoken.ErrBad) {
		t.Fatalf("wrong secret: %v", err)
	}
	for _, bad := range []string{"", "abc", strings.Repeat("A", linktoken.EncodedLen), strings.Repeat("!", linktoken.EncodedLen)} {
		if _, err := s.Verify(bad, t0); !errors.Is(err, linktoken.ErrBad) {
			t.Errorf("garbage %q: %v", bad, err)
		}
	}
	if !linktoken.Matches(tok, linktoken.Hash(tok)) || linktoken.Matches(tok+"x", linktoken.Hash(tok)) {
		t.Error("token hash comparison")
	}
}

// ---- manifest --------------------------------------------------------------------------------------

func TestManifestIsValidAndSettingsDefaultsPassTheirSchema(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschemax.Compile("play/settings", m.Settings.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(m.Settings.Defaults); err != nil {
		t.Fatalf("defaults violate the schema: %v", err)
	}
	var cfg Settings
	raw, _ := json.Marshal(m.Settings.Defaults)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultVoucherValidityDays != 14 || cfg.VoucherCodeLength != 8 || cfg.AllowAnonymousPlay || cfg.MaxDailyBudgetMinor != 0 {
		t.Errorf("spec defaults: %+v", cfg)
	}
	for _, bad := range []map[string]any{
		{"voucher_code_length": 5}, {"voucher_code_length": 17}, {"default_voucher_validity_days": 0}, {"max_daily_budget_minor": -1},
		{"link_ttl_hours": 0}, {"public_base_url": "ftp://x"}, {"unknown": 1}, {"allow_anonymous_play": "yes"},
	} {
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepted %v", bad)
		}
	}
	if err := sch.Validate(map[string]any{"public_base_url": "https://play.dhakathreads.example", "max_daily_budget_minor": 500000}); err != nil {
		t.Errorf("schema rejected valid overrides: %v", err)
	}
	// every declared action key, flag and permission is prefixed with the module id; every event is listed once
	seen := map[string]bool{}
	for _, e := range m.Publishes {
		if seen[e] {
			t.Errorf("event %s listed twice", e)
		}
		seen[e] = true
	}
	for _, a := range m.Actions {
		if a.InputSchema == nil {
			t.Errorf("action %s has no input schema", a.Key)
			continue
		}
		if _, err := jsonschemax.Compile("action/"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s schema: %v", a.Key, err)
		}
	}
}

// ---- simulation ------------------------------------------------------------------------------------

func seeded(seed uint64) IntnFunc {
	r := mrand.New(mrand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	return func(n int64) (int64, error) { return r.Int64N(n), nil }
}

func simPrizes() []Prize {
	return []Prize{prize("10% off", PrizePercentOff, 1000, 30), prize("৳100 off", PrizeAmountOff, 10000, 25), prize("free delivery", PrizeFreeDelivery, 0, 20), prize("try again", PrizeNothing, 0, 25)}
}

func TestSimulationMatchesConfiguredWeights(t *testing.T) {
	c := Campaign{ID: ids.New(), Currency: "BDT"}
	ps := simPrizes()
	res, err := runSimulation(context.Background(), c, ps, CostModel{250000, 12000}, 0, 0, 100000, false, CryptoIntn)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Fair || res.NoPrize != 0 || len(res.Rows) != 4 || res.DegreesFree != 3 {
		t.Fatalf("simulation: %+v", res)
	}
	sum := 0
	for _, r := range res.Rows {
		sum += r.Wins
		if !r.WithinTolerance || r.ConfiguredBP == 0 {
			t.Errorf("row %s outside tolerance: %+v", r.Label, r)
		}
	}
	if sum != 100000 {
		t.Fatalf("wins add up to %d", sum)
	}
	if res.ChiSquare > 25 { // 3 dof; p ≈ 0.00002
		t.Errorf("chi² %.1f", res.ChiSquare)
	}
	for i := range ps { // live counters untouched
		if ps[i].AwardedCount != 0 {
			t.Fatal("simulation mutated its input")
		}
	}
}

func TestSimulationDetectsABiasedGenerator(t *testing.T) {
	c := Campaign{ID: ids.New(), Currency: "BDT"}
	// a generator that never rolls the top 10% of the range makes the last prize too rare
	biased := func(n int64) (int64, error) {
		v, _ := CryptoIntn(n * 9 / 10)
		return v, nil
	}
	res, err := runSimulation(context.Background(), c, simPrizes(), CostModel{}, 0, 0, 50000, false, biased)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fair {
		t.Fatalf("a biased generator passed the fairness check: %+v", res)
	}
}

func TestSimulationRespectsLimits(t *testing.T) {
	ps := simPrizes()
	ps[1].MaxAwards = ptr(10)  // ৳100 off: only 10 in stock
	budget := int64(1_000_000) // ৳10 000
	c := Campaign{ID: ids.New(), Currency: "BDT", BudgetMinor: &budget}
	res, err := runSimulation(context.Background(), c, ps, CostModel{250000, 12000}, 0, 0, 5000, true, seeded(7))
	if err != nil {
		t.Fatal(err)
	}
	wins := map[string]int{}
	for _, r := range res.Rows {
		wins[r.Label] = r.Wins
	}
	if wins["৳100 off"] != 10 {
		t.Errorf("stock of 10 gave %d awards", wins["৳100 off"])
	}
	cost := int64(wins["10% off"])*25000 + int64(wins["৳100 off"])*10000 + int64(wins["free delivery"])*12000
	if cost > budget {
		t.Errorf("simulated spend %d exceeds the budget %d", cost, budget)
	}
	if wins["try again"] < 4000 { // ~৳10 000 buys a few hundred awards; after that only the free prize is left
		t.Errorf("free prize only won %d of 5000", wins["try again"])
	}
	// a daily cap that is already spent leaves only free prizes
	res, _ = runSimulation(context.Background(), Campaign{ID: ids.New(), Currency: "BDT"}, simPrizes(), CostModel{250000, 12000}, 1000, 1000, 500, true, seeded(1))
	for _, r := range res.Rows {
		if r.Type != PrizeNothing && r.Wins != 0 {
			t.Errorf("daily cap spent but %s was awarded %d times", r.Label, r.Wins)
		}
	}
	// nothing drawable at all
	only := []Prize{prize("gift", PrizeAmountOff, 10000, 1)}
	zero := int64(0)
	res, _ = runSimulation(context.Background(), Campaign{ID: ids.New(), BudgetMinor: &zero}, only, CostModel{}, 0, 0, 10, true, seeded(1))
	if res.NoPrize != 10 {
		t.Errorf("exhausted campaign: %+v", res)
	}
	// cancellation
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runSimulation(ctx, c, ps, CostModel{}, 0, 0, 10000, false, seeded(1)); err == nil {
		t.Error("cancelled simulation ran to completion")
	}
}

func TestHelpers(t *testing.T) {
	if bp(1, 3) != 3333 || bp(2, 3) != 6667 || bp(0, 0) != 0 || bp(5, 5) != 10000 {
		t.Errorf("bp: %d %d", bp(1, 3), bp(2, 3))
	}
	if sortPrizeIDs := func() bool {
		ps := []Prize{{ID: ids.New(), SortOrder: 20, CreatedAt: t0}, {ID: ids.New(), SortOrder: 10, CreatedAt: t0}}
		sortPrizes(ps)
		return ps[0].SortOrder == 10
	}; !sortPrizeIDs() {
		t.Error("sortPrizes")
	}
}
