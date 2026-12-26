package money

import (
	"errors"
	"math/big"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestFormatIndianGrouping(t *testing.T) {
	cases := map[Amount]string{
		BDT(12345678):         "৳1,23,456.78",
		BDT(0):                "৳0.00",
		BDT(5):                "৳0.05",
		BDT(100000):           "৳1,000.00",
		BDT(10000000):         "৳1,00,000.00",
		BDT(123456789012):     "৳1,23,45,67,890.12",
		BDT(-12345678):        "-৳1,23,456.78",
		New(123456789, "USD"): "$1,234,567.89",
		New(1234, "XYZ"):      "XYZ 12.34",
	}
	for a, want := range cases {
		if got := a.Format(); got != want {
			t.Errorf("%+v.Format() = %q, want %q", a, got, want)
		}
	}
}

func TestArithmeticAndCurrencyMismatch(t *testing.T) {
	s, err := BDT(150).Add(BDT(250))
	if err != nil || s.Minor != 400 || s.Currency != "BDT" {
		t.Fatalf("add: %+v %v", s, err)
	}
	if _, err := BDT(1).Add(New(1, "USD")); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("mismatch err = %v", err)
	}
	if _, err := BDT(1).Sub(New(1, "USD")); err == nil {
		t.Fatal("sub mismatch accepted")
	}
	d, _ := BDT(100).Sub(BDT(250))
	if d.Minor != -150 {
		t.Fatal(d)
	}
	if _, err := BDT(1 << 62).Mul(4); !errors.Is(err, ErrOverflow) {
		t.Fatalf("overflow err = %v", err)
	}
}

func TestBankersRounding(t *testing.T) {
	cases := []struct {
		a    int64
		bp   int64
		want int64
	}{
		{1005, 5000, 502},     // 502.5 -> 502 (even)
		{1015, 5000, 508},     // 507.5 -> 508 (even)
		{100000, 1500, 15000}, // 15% VAT
		{333, 1500, 50},       // 49.95 -> 50
		{-1005, 5000, -502},
	}
	for _, c := range cases {
		got, err := BDT(c.a).Percent(c.bp)
		if err != nil || got.Minor != c.want {
			t.Errorf("%d x %dbp = %d (%v), want %d", c.a, c.bp, got.Minor, err, c.want)
		}
	}
	// 1.5 x 10.01 = 15.015 -> 15.02 (half-even: 1501.5 -> 1502)
	q := qty.FromRaw(qty.Scale + qty.Scale/2)
	got, err := BDT(1001).MulQty(q)
	if err != nil || got.Minor != 1502 {
		t.Fatalf("MulQty = %v %v", got, err)
	}
}

func TestAllocateSumsExactly(t *testing.T) {
	parts, err := BDT(1000).Allocate(1, 1, 1)
	must.NoErr(t, err)
	var sum int64
	for _, p := range parts {
		sum += p.Minor
	}
	if sum != 1000 || len(parts) != 3 {
		t.Fatalf("parts %v", parts)
	}
}

func TestParse(t *testing.T) {
	cases := map[string]int64{"৳1,23,456.78": 12345678, "1234.5": 123450, "-১২.৫০": -1250, "0": 0, "৳ 99": 9900}
	for in, want := range cases {
		a, err := Parse(in, "BDT")
		if err != nil || a.Minor != want {
			t.Errorf("Parse(%q) = %v %v, want %d", in, a, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "1.234", "1..2"} {
		if _, err := Parse(bad, "BDT"); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
}

func TestRatMinorRoundsHalfToEven(t *testing.T) {
	for _, tc := range []struct {
		in, cur string
		want    int64
	}{
		{"1234.56", "BDT", 123456}, {"0.005", "BDT", 0}, {"0.015", "BDT", 2}, {"-0.015", "BDT", -2}, {"0.0151", "BDT", 2},
		{"12.5", "JPY", 12}, {"13.5", "JPY", 14}, {"1.2345", "KWD", 1234}, {"1e2", "USD", 10000},
	} {
		r, _ := new(big.Rat).SetString(tc.in)
		if got, ok := RatMinor(r, tc.cur); !ok || got != tc.want {
			t.Errorf("RatMinor(%s %s) = %d %v, want %d", tc.in, tc.cur, got, ok, tc.want)
		}
	}
	huge, _ := new(big.Rat).SetString("1e30")
	if _, ok := RatMinor(huge, "BDT"); ok {
		t.Error("an amount past int64 fitted")
	}
}

func TestASCIIDigits(t *testing.T) {
	if got := ASCIIDigits("৳১,৪৫০.৫০ Tk 12"); got != "৳1,450.50 Tk 12" {
		t.Fatalf("got %q", got)
	}
}
