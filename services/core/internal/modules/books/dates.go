package books

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

// --- dates and fiscal calendar ------------------------------------------------------------------------------

// Date is a business date (YYYY-MM-DD, Asia/Dhaka calendar day). The zero value is "unset".
type Date struct{ t time.Time }

// DateOf returns the Dhaka calendar day of t.
func DateOf(t time.Time) Date {
	d := t.In(clock.Dhaka)
	return Date{time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)}
}

// NewDate builds a date.
func NewDate(y int, m time.Month, d int) Date { return Date{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)} }

// ParseDate parses YYYY-MM-DD.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return Date{}, fmt.Errorf("invalid date %q (want YYYY-MM-DD)", s)
	}
	return Date{t}, nil
}

// IsZero reports an unset date.
func (d Date) IsZero() bool { return d.t.IsZero() }

// orNil is the date as an optional SQL argument: nil for the zero date (no bound).
func (d Date) orNil() *Date {
	if d.IsZero() {
		return nil
	}
	return &d
}

// Time returns midnight UTC of the date (for pgx date columns).
func (d Date) Time() time.Time { return d.t }

// String renders YYYY-MM-DD.
func (d Date) String() string {
	if d.IsZero() {
		return ""
	}
	return d.t.Format("2006-01-02")
}

// AddDays returns d + n days.
func (d Date) AddDays(n int) Date { return Date{d.t.AddDate(0, 0, n)} }

// Before / After / Equal compare calendar days.
func (d Date) Before(o Date) bool { return d.t.Before(o.t) }
func (d Date) After(o Date) bool  { return d.t.After(o.t) }
func (d Date) Equal(o Date) bool  { return d.t.Equal(o.t) }

// DaysUntil returns o − d in days.
func (d Date) DaysUntil(o Date) int { return int(o.t.Sub(d.t).Hours() / 24) }

// Year / Month / Day accessors.
func (d Date) Year() int         { return d.t.Year() }
func (d Date) Month() time.Month { return d.t.Month() }
func (d Date) Day() int          { return d.t.Day() }
func (d Date) EndOfMonth() Date {
	return Date{time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC)}
}
func (d Date) StartOfMonth() Date { return NewDate(d.Year(), d.Month(), 1) }

// MarshalJSON renders "YYYY-MM-DD" or null.
func (d Date) MarshalJSON() ([]byte, error) {
	if d.IsZero() {
		return []byte("null"), nil
	}
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON accepts "YYYY-MM-DD", "" and null.
func (d *Date) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*d = Date{}
		return nil
	}
	p, err := ParseDate(s)
	if err != nil {
		return err
	}
	*d = p
	return nil
}

// FiscalYear returns the start year of the fiscal year containing d for a fiscal year starting in
// startMonth (BD: July → FY 2026-27 is labelled 2026).
func FiscalYear(d Date, startMonth int) int {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	if int(d.Month()) >= startMonth {
		return d.Year()
	}
	return d.Year() - 1
}

// FiscalYearRange returns the first and last day of fiscal year fy.
func FiscalYearRange(fy, startMonth int) (Date, Date) {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	start := NewDate(fy, time.Month(startMonth), 1)
	end := Date{start.t.AddDate(1, 0, -1)}
	return start, end
}

// FiscalYearLabel renders "2026-27" (or "2026" for calendar fiscal years).
func FiscalYearLabel(fy, startMonth int) string {
	if startMonth == 1 {
		return fmt.Sprint(fy)
	}
	return fmt.Sprintf("%d-%02d", fy, (fy+1)%100)
}

// Period is one monthly accounting period.
type Period struct {
	FiscalYear int
	Name       string // "2026-11"
	Start, End Date
}

// MonthlyPeriods returns the twelve monthly periods of fiscal year fy.
func MonthlyPeriods(fy, startMonth int) []Period {
	start, _ := FiscalYearRange(fy, startMonth)
	out := make([]Period, 0, 12)
	for i := 0; i < 12; i++ {
		s := Date{start.t.AddDate(0, i, 0)}
		out = append(out, Period{FiscalYear: fy, Name: s.t.Format("2006-01"), Start: s, End: s.EndOfMonth()})
	}
	return out
}

// FormatNumber renders a document number "SAL/2026/000123".
func FormatNumber(series string, fy int, n int64, pad int) string {
	if pad < 1 || pad > 12 {
		pad = defaultSequencePad
	}
	return fmt.Sprintf("%s/%d/%0*d", series, fy, pad, n)
}

// --- money arithmetic ---------------------------------------------------------------------------------------

// errOverflow is returned when an amount does not fit int64.
var errOverflow = errors.New("books: amount overflow")

// divRoundHalfAway returns round(n/d) with halves rounded away from zero (D-035). d must be > 0.
func divRoundHalfAway(n, d *big.Int) (int64, error) {
	if d.Sign() <= 0 {
		return 0, errors.New("books: non-positive divisor")
	}
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	r2 := new(big.Int).Abs(r)
	r2.Lsh(r2, 1)
	if r2.Cmp(d) >= 0 {
		if n.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, errOverflow
	}
	return q.Int64(), nil
}

// MulDiv returns round(a × num / den), half away from zero.
func MulDiv(a, num, den int64) (int64, error) {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(num))
	return divRoundHalfAway(n, big.NewInt(den))
}

// TaxExclusive returns the tax on a tax-exclusive net amount: round(net × rate / 10000).
func TaxExclusive(net int64, rateBps int) (int64, error) {
	if rateBps <= 0 {
		return 0, nil
	}
	return MulDiv(net, int64(rateBps), 10000)
}

// SplitInclusive splits a tax-inclusive gross amount into net and tax so that net + tax = gross exactly:
// net = round(gross × 10000 / (10000 + rate)), tax = gross − net.
func SplitInclusive(gross int64, rateBps int) (net, tax int64, err error) {
	if rateBps <= 0 {
		return gross, 0, nil
	}
	net, err = MulDiv(gross, 10000, int64(10000+rateBps))
	if err != nil {
		return 0, 0, err
	}
	return net, gross - net, nil
}

// Rate is an exchange rate with 8 decimal places (numeric(18,8)); 1 unit of the foreign currency = Rate
// units of the base currency.
type Rate int64

// RateScale is the fixed-point scale of Rate.
const RateScale = 100000000

// RateOne is a 1:1 rate.
const RateOne Rate = RateScale

// ParseRate parses "110.25" (max 8 decimals, > 0).
func ParseRate(s string) (Rate, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 8 {
		if strings.TrimRight(frac[8:], "0") != "" {
			return 0, fmt.Errorf("rate %q has more than 8 decimals", s)
		}
		frac = frac[:8]
	}
	for len(frac) < 8 {
		frac += "0"
	}
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || n.Sign() <= 0 || !n.IsInt64() {
		return 0, fmt.Errorf("invalid rate %q", s)
	}
	return Rate(n.Int64()), nil
}

// String renders the rate with 8 decimals trimmed ("110.25").
func (r Rate) String() string {
	w, f := int64(r)/RateScale, int64(r)%RateScale
	if f == 0 {
		return fmt.Sprint(w)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%08d", w, f), "0")
}

// MarshalJSON encodes the rate as a decimal string (D-063: rates are decimal strings).
func (r Rate) MarshalJSON() ([]byte, error) { return []byte(`"` + r.String() + `"`), nil }

// UnmarshalJSON accepts "110.25" or 110.25.
func (r *Rate) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*r = 0
		return nil
	}
	p, err := ParseRate(s)
	if err != nil {
		return err
	}
	*r = p
	return nil
}

// ToBase converts an amount in the foreign currency to base minor units (half away from zero). Both
// currencies are assumed to have the same minor-unit exponent (BDT/USD/EUR: 2).
func (r Rate) ToBase(amountMinor int64) (int64, error) {
	if r <= 0 {
		return 0, errors.New("books: rate must be positive")
	}
	return MulDiv(amountMinor, int64(r), RateScale)
}
