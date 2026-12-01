// Package qty implements exact decimal quantities with 4 fractional digits,
// matching the database type numeric(18,4) (contract §5).
//
// A Qty is stored as an int64 count of 1/10000 units. JSON encodes it as a
// decimal string ("1.5"); decoding accepts a string or a JSON number.
// In SQL, pass q.String() to a numeric column and scan numerics into a
// string (or use qty.Scan helper types) — never float64.
package qty

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Scale is the number of sub-units per whole unit.
const Scale = 10000

// Qty is a fixed-point quantity (4 decimals).
type Qty int64

// ErrInvalid is returned for unparsable quantities.
var ErrInvalid = errors.New("invalid quantity")

// Int returns n whole units.
func Int(n int64) Qty { return Qty(n * Scale) }

// FromRaw builds a Qty from its scaled representation.
func FromRaw(raw int64) Qty { return Qty(raw) }

// Raw returns the scaled int64 (1/10000 units).
func (q Qty) Raw() int64 { return int64(q) }

// IsZero reports q == 0.
func (q Qty) IsZero() bool { return q == 0 }

// IsWhole reports whether q has no fractional part.
func (q Qty) IsWhole() bool { return int64(q)%Scale == 0 }

// Whole returns the integer part (truncated toward zero).
func (q Qty) Whole() int64 { return int64(q) / Scale }

// Add returns q+o.
func (q Qty) Add(o Qty) Qty { return q + o }

// Sub returns q-o.
func (q Qty) Sub(o Qty) Qty { return q - o }

// Neg returns -q.
func (q Qty) Neg() Qty { return -q }

// String renders q as a minimal decimal string: "2", "1.5", "-0.0025".
func (q Qty) String() string {
	v := int64(q)
	neg := v < 0
	var u uint64
	if neg {
		u = uint64(-v)
	} else {
		u = uint64(v)
	}
	whole := u / Scale
	frac := u % Scale
	s := strconv.FormatUint(whole, 10)
	if frac != 0 {
		f := fmt.Sprintf("%04d", frac)
		f = strings.TrimRight(f, "0")
		s += "." + f
	}
	if neg {
		s = "-" + s
	}
	return s
}

// Parse parses a decimal string with at most 4 fractional digits.
func Parse(s string) (Qty, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, ErrInvalid
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if whole == "" && (!hasDot || frac == "") {
		return 0, ErrInvalid
	}
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 4 {
		// allow trailing zeros beyond 4 digits (e.g. "1.50000")
		if strings.TrimRight(frac[4:], "0") != "" {
			return 0, fmt.Errorf("%w: more than 4 decimal places", ErrInvalid)
		}
		frac = frac[:4]
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, ErrInvalid
		}
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w > math.MaxInt64/Scale {
		return 0, fmt.Errorf("%w: out of range", ErrInvalid)
	}
	for len(frac) < 4 {
		frac += "0"
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	v := w*Scale + f
	if neg {
		v = -v
	}
	return Qty(v), nil
}

// MustParse is Parse that panics (tests/constants).
func MustParse(s string) Qty {
	q, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return q
}

// MarshalJSON encodes as a decimal string.
func (q Qty) MarshalJSON() ([]byte, error) { return json.Marshal(q.String()) }

// UnmarshalJSON accepts "1.5" or 1.5.
func (q *Qty) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		s = str
	}
	v, err := Parse(s)
	if err != nil {
		return err
	}
	*q = v
	return nil
}

// Value implements driver.Valuer (sends a decimal string for numeric columns).
func (q Qty) Value() (driver.Value, error) { return q.String(), nil }

// Scan implements sql.Scanner for numeric/text/integer columns.
func (q *Qty) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*q = 0
		return nil
	case string:
		p, err := Parse(v)
		if err != nil {
			return err
		}
		*q = p
		return nil
	case []byte:
		p, err := Parse(string(v))
		if err != nil {
			return err
		}
		*q = p
		return nil
	case int64:
		*q = Int(v)
		return nil
	case float64:
		return fmt.Errorf("qty: refusing to scan float64 %v; cast the column to numeric/text", v)
	default:
		return fmt.Errorf("qty: cannot scan %T", src)
	}
}
