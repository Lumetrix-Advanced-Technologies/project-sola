// Package money implements exact monetary amounts in minor units.
//
// Contract §5: money is int64 minor units (paisa for BDT) + ISO-4217 currency.
// Never use floats. Arithmetic between different currencies is an error,
// overflow is an error, and all rounding is banker's rounding (half-to-even).
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// DefaultCurrency is the Bangladesh Taka.
const DefaultCurrency = "BDT"

var (
	// ErrCurrencyMismatch is returned when combining amounts in different currencies.
	ErrCurrencyMismatch = errors.New("money: currency mismatch")
	// ErrOverflow is returned when a result does not fit in int64 minor units.
	ErrOverflow = errors.New("money: overflow")
	// ErrInvalid is returned by Parse for malformed input.
	ErrInvalid = errors.New("money: invalid amount")
)

// Amount is an exact monetary value.
type Amount struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
}

// New returns an amount of minor units in currency (upper-cased).
func New(minor int64, currency string) Amount {
	return Amount{Minor: minor, Currency: normCur(currency)}
}

// BDT returns an amount in paisa.
func BDT(paisa int64) Amount { return Amount{Minor: paisa, Currency: "BDT"} }

// Zero returns a zero amount in currency.
func Zero(currency string) Amount { return New(0, currency) }

func normCur(c string) string {
	c = strings.ToUpper(strings.TrimSpace(c))
	if c == "" {
		return DefaultCurrency
	}
	return c
}

// Exponent returns the number of minor-unit digits for a currency (ISO 4217).
func Exponent(currency string) int {
	switch normCur(currency) {
	case "JPY", "KRW", "VND", "CLP", "ISK", "UGX", "XAF", "XOF":
		return 0
	case "KWD", "BHD", "OMR", "JOD", "TND", "LYD", "IQD":
		return 3
	default:
		return 2
	}
}

// IsZero reports a.Minor == 0.
func (a Amount) IsZero() bool { return a.Minor == 0 }

// IsNegative reports a.Minor < 0.
func (a Amount) IsNegative() bool { return a.Minor < 0 }

// IsPositive reports a.Minor > 0.
func (a Amount) IsPositive() bool { return a.Minor > 0 }

func (a Amount) sameCurrency(b Amount) error {
	if normCur(a.Currency) != normCur(b.Currency) {
		return fmt.Errorf("%w: %s vs %s", ErrCurrencyMismatch, normCur(a.Currency), normCur(b.Currency))
	}
	return nil
}

// Add returns a+b.
func (a Amount) Add(b Amount) (Amount, error) {
	if err := a.sameCurrency(b); err != nil {
		return Amount{}, err
	}
	s := a.Minor + b.Minor
	if (b.Minor > 0 && s < a.Minor) || (b.Minor < 0 && s > a.Minor) {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: s, Currency: normCur(a.Currency)}, nil
}

// Sub returns a-b.
func (a Amount) Sub(b Amount) (Amount, error) {
	if b.Minor == math.MinInt64 {
		return Amount{}, ErrOverflow
	}
	return a.Add(Amount{Minor: -b.Minor, Currency: b.Currency})
}

// MustAdd is Add that panics; use only where currencies are guaranteed equal.
func (a Amount) MustAdd(b Amount) Amount {
	r, err := a.Add(b)
	if err != nil {
		panic(err)
	}
	return r
}

// Neg returns -a.
func (a Amount) Neg() Amount { return Amount{Minor: -a.Minor, Currency: a.Currency} }

// Abs returns |a|.
func (a Amount) Abs() Amount {
	if a.Minor < 0 {
		return a.Neg()
	}
	return a
}

// Cmp compares a and b: -1, 0, +1.
func (a Amount) Cmp(b Amount) (int, error) {
	if err := a.sameCurrency(b); err != nil {
		return 0, err
	}
	switch {
	case a.Minor < b.Minor:
		return -1, nil
	case a.Minor > b.Minor:
		return 1, nil
	}
	return 0, nil
}

// Equal reports same currency and value.
func (a Amount) Equal(b Amount) bool {
	return normCur(a.Currency) == normCur(b.Currency) && a.Minor == b.Minor
}

// Mul multiplies by an integer factor.
func (a Amount) Mul(n int64) (Amount, error) {
	r := new(big.Int).Mul(big.NewInt(a.Minor), big.NewInt(n))
	if !r.IsInt64() {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: r.Int64(), Currency: normCur(a.Currency)}, nil
}

// MulQty multiplies a unit price by a (possibly fractional) quantity,
// rounding half-to-even to the minor unit: 1.5 x ৳10.01 = ৳15.02 (15.015 -> 15.02).
func (a Amount) MulQty(q qty.Qty) (Amount, error) {
	return a.MulFrac(q.Raw(), qty.Scale)
}

// MulFrac returns a*num/den with banker's rounding.
func (a Amount) MulFrac(num, den int64) (Amount, error) {
	if den == 0 {
		return Amount{}, errors.New("money: division by zero")
	}
	n := new(big.Int).Mul(big.NewInt(a.Minor), big.NewInt(num))
	r, ok := DivRoundHalfEven(n, big.NewInt(den))
	if !ok {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: r, Currency: normCur(a.Currency)}, nil
}

// Percent returns rate% of a where rate is in basis points (1500 = 15%,
// 750 = 7.5%), rounded half-to-even. VAT: price.Percent(1500).
func (a Amount) Percent(basisPoints int64) (Amount, error) {
	return a.MulFrac(basisPoints, 10000)
}

// Allocate splits a into len(weights) parts proportional to weights so the
// parts sum exactly to a (largest-remainder method). Used for discounts
// spread over lines, split payments, etc.
func (a Amount) Allocate(weights ...int64) ([]Amount, error) {
	if len(weights) == 0 {
		return nil, errors.New("money: no weights")
	}
	var total int64
	for _, w := range weights {
		if w < 0 {
			return nil, errors.New("money: negative weight")
		}
		total += w
	}
	if total == 0 {
		return nil, errors.New("money: weights sum to zero")
	}
	out := make([]Amount, len(weights))
	type rem struct {
		i int
		r int64
	}
	rems := make([]rem, len(weights))
	var allocated int64
	sign := int64(1)
	abs := a.Minor
	if abs < 0 {
		sign, abs = -1, -abs
	}
	for i, w := range weights {
		p := new(big.Int).Mul(big.NewInt(abs), big.NewInt(w))
		q, r := new(big.Int).QuoRem(p, big.NewInt(total), new(big.Int))
		out[i] = Amount{Minor: q.Int64(), Currency: normCur(a.Currency)}
		rems[i] = rem{i, r.Int64()}
		allocated += q.Int64()
	}
	left := abs - allocated
	// distribute leftovers by largest remainder, ties to lower index
	for left > 0 {
		best := -1
		for j := range rems {
			if rems[j].r >= 0 && (best == -1 || rems[j].r > rems[best].r) {
				best = j
			}
		}
		out[rems[best].i].Minor++
		rems[best].r = -1
		left--
	}
	for i := range out {
		out[i].Minor *= sign
	}
	return out, nil
}

// DivRoundHalfEven computes n/d rounded half to even: false when it does not fit an int64.
func DivRoundHalfEven(n, d *big.Int) (int64, bool) {
	if d.Sign() < 0 {
		n = new(big.Int).Neg(n)
		d = new(big.Int).Neg(d)
	}
	q, r := new(big.Int).QuoRem(n, d, new(big.Int)) // truncated toward zero
	// compare 2|r| with d
	r2 := new(big.Int).Abs(r)
	r2.Lsh(r2, 1)
	c := r2.Cmp(d)
	if c > 0 || (c == 0 && q.Bit(0) == 1) {
		if n.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, false
	}
	return q.Int64(), true
}

// String returns Format().
func (a Amount) String() string { return a.Format() }

// symbols for common currencies; others render as "USD 1,234.00".
var symbols = map[string]string{"BDT": "৳", "INR": "₹", "USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥"}

// Format renders a for humans. BDT and INR use Indian digit grouping
// (৳1,23,456.78); other currencies use groups of three.
func (a Amount) Format() string {
	cur := normCur(a.Currency)
	num := a.FormatNumber()
	neg := strings.HasPrefix(num, "-")
	num = strings.TrimPrefix(num, "-")
	sym, ok := symbols[cur]
	var s string
	if ok {
		s = sym + num
	} else {
		s = cur + " " + num
	}
	if neg {
		s = "-" + s
	}
	return s
}

// FormatNumber renders the numeric part with grouping, no symbol: "1,23,456.78".
func (a Amount) FormatNumber() string {
	cur := normCur(a.Currency)
	exp := Exponent(cur)
	v := a.Minor
	neg := v < 0
	var u uint64
	if neg {
		u = uint64(-(v + 1)) + 1 // safe for MinInt64
	} else {
		u = uint64(v)
	}
	pow := uint64(1)
	for i := 0; i < exp; i++ {
		pow *= 10
	}
	whole := u / pow
	frac := u % pow
	var grouped string
	if cur == "BDT" || cur == "INR" {
		grouped = groupIndian(fmt.Sprintf("%d", whole))
	} else {
		grouped = groupThousands(fmt.Sprintf("%d", whole))
	}
	s := grouped
	if exp > 0 {
		s += "." + fmt.Sprintf("%0*d", exp, frac)
	}
	if neg {
		s = "-" + s
	}
	return s
}

func groupThousands(d string) string {
	if len(d) <= 3 {
		return d
	}
	var b strings.Builder
	pre := len(d) % 3
	if pre > 0 {
		b.WriteString(d[:pre])
	}
	for i := pre; i < len(d); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(d[i : i+3])
	}
	return b.String()
}

// groupIndian groups as 12,34,56,789 (last three, then pairs).
func groupIndian(d string) string {
	if len(d) <= 3 {
		return d
	}
	head, tail := d[:len(d)-3], d[len(d)-3:]
	var parts []string
	for len(head) > 2 {
		parts = append([]string{head[len(head)-2:]}, parts...)
		head = head[:len(head)-2]
	}
	if head != "" {
		parts = append([]string{head}, parts...)
	}
	return strings.Join(parts, ",") + "," + tail
}

// Parse parses human input into an amount of currency. Accepts optional
// sign, currency symbol/code, grouping commas, Bangla digits (০-৯) and up to
// Exponent(currency) fractional digits: "৳1,23,456.78", "1234.5", "-১২.৫০ BDT".
func Parse(s, currency string) (Amount, error) {
	cur := normCur(currency)
	in := strings.TrimSpace(ASCIIDigits(s))
	in = strings.ReplaceAll(in, " ", "")
	in = strings.ReplaceAll(in, " ", "")
	neg := false
	if strings.HasPrefix(in, "-") {
		neg, in = true, in[1:]
	} else if strings.HasPrefix(in, "+") {
		in = in[1:]
	}
	for _, sym := range []string{symbols[cur], cur, "Tk.", "Tk", "tk"} {
		if sym == "" {
			continue
		}
		in = strings.TrimPrefix(in, sym)
		in = strings.TrimSuffix(in, sym)
	}
	if strings.HasPrefix(in, "-") && !neg {
		neg, in = true, in[1:]
	}
	in = strings.ReplaceAll(in, ",", "")
	if in == "" {
		return Amount{}, ErrInvalid
	}
	whole, frac, _ := strings.Cut(in, ".")
	exp := Exponent(cur)
	if len(frac) > exp {
		if strings.TrimRight(frac[exp:], "0") != "" {
			return Amount{}, fmt.Errorf("%w: too many decimal places for %s", ErrInvalid, cur)
		}
		frac = frac[:exp]
	}
	if whole == "" {
		whole = "0"
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return Amount{}, fmt.Errorf("%w: %q", ErrInvalid, s)
		}
	}
	for len(frac) < exp {
		frac += "0"
	}
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || !n.IsInt64() {
		return Amount{}, ErrOverflow
	}
	v := n.Int64()
	if neg {
		v = -v
	}
	return Amount{Minor: v, Currency: cur}, nil
}

// RatMinor is r, an amount in major units of currency, in minor units rounded half to even: false when it does not
// fit an int64.
func RatMinor(r *big.Rat, currency string) (int64, bool) {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(Exponent(currency))), nil)
	x := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale))
	return DivRoundHalfEven(x.Num(), x.Denom())
}

// ASCIIDigits is s with its Bangla digits (০-৯) as ASCII ones.
func ASCIIDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '০' && r <= '৯' {
			b.WriteRune('0' + (r - '০'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// MarshalJSON keeps the {minor, currency} shape with a normalised currency.
func (a Amount) MarshalJSON() ([]byte, error) {
	type wire Amount
	return json.Marshal(wire{Minor: a.Minor, Currency: normCur(a.Currency)})
}
