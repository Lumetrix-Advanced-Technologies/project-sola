package taxpack

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Line is one line to tax.
type Line struct {
	Ref  string `json:"ref,omitempty"` // caller's line reference, echoed back
	Code string `json:"code"`          // the regime's rate code; "" = untaxed (out of scope)
	// AmountMinor is the line amount after discounts in the document currency's minor units: tax-inclusive
	// (gross) when the document is inclusive, net otherwise. Negative amounts (credit lines) are mirrored.
	AmountMinor int64 `json:"amount_minor"`
}

// Document is a set of lines taxed together.
type Document struct {
	Inclusive bool `json:"inclusive"`
	// On is the document date (YYYY-MM-DD) used for effective-dated rates; "" = the newest rate.
	On string `json:"on,omitempty"`
	// Scope ("" = any) requires every coded line to be a sales or a purchase code.
	Scope string `json:"scope,omitempty"`
	// Level overrides the regime's rounding level (LevelPerLine | LevelPerDocument); "" = the regime's.
	// The rounding mode always follows the regime.
	Level string `json:"level,omitempty"`
	Lines []Line `json:"lines"`
}

// LineResult is one taxed line. Net + Tax = Gross exactly.
type LineResult struct {
	Ref        string `json:"ref,omitempty"`
	Code       string `json:"code"`
	RateBps    int    `json:"rate_bps"`
	Treatment  string `json:"treatment,omitempty"`
	NetMinor   int64  `json:"net_minor"`
	TaxMinor   int64  `json:"tax_minor"`
	GrossMinor int64  `json:"gross_minor"`
	// ReverseChargeMinor is the tax the recipient self-assesses (reverse-charge codes); not part of Gross.
	ReverseChargeMinor int64 `json:"reverse_charge_minor,omitempty"`
}

// CodeTotal aggregates lines per rate code (untaxed lines under Code "").
type CodeTotal struct {
	Code               string `json:"code"`
	RateBps            int    `json:"rate_bps"`
	Treatment          string `json:"treatment,omitempty"`
	NetMinor           int64  `json:"net_minor"`
	TaxMinor           int64  `json:"tax_minor"`
	GrossMinor         int64  `json:"gross_minor"`
	ReverseChargeMinor int64  `json:"reverse_charge_minor,omitempty"`
}

// Result is a taxed document.
type Result struct {
	Regime    string       `json:"regime"`
	Country   string       `json:"country"`
	Version   string       `json:"version"`
	Inclusive bool         `json:"inclusive"`
	Mode      string       `json:"rounding_mode"`
	Level     string       `json:"rounding_level"`
	Lines     []LineResult `json:"lines"`
	ByCode    []CodeTotal  `json:"by_code"`
	NetMinor  int64        `json:"net_minor"`
	TaxMinor  int64        `json:"tax_minor"`
	// GrossMinor = NetMinor + TaxMinor (what the customer pays).
	GrossMinor         int64 `json:"gross_minor"`
	ReverseChargeMinor int64 `json:"reverse_charge_minor,omitempty"`
}

// errOverflow is returned when an amount does not fit int64.
var errOverflow = apperr.Unprocessable("tax_amount_overflow", "tax amount does not fit")

// RoundDiv returns n/d rounded with mode (RoundHalfUp: half away from zero; RoundHalfEven: banker's). d > 0.
func RoundDiv(n, d *big.Int, mode string) (int64, error) {
	if d.Sign() <= 0 {
		return 0, errors.New("taxpack: non-positive divisor")
	}
	q, r := new(big.Int).QuoRem(n, d, new(big.Int)) // truncated toward zero
	if r.Sign() != 0 {
		twice := new(big.Int).Lsh(new(big.Int).Abs(r), 1)
		c := twice.Cmp(d)
		step := big.NewInt(int64(n.Sign()))
		switch {
		case c > 0:
			q.Add(q, step)
		case c == 0 && mode == RoundHalfEven:
			if q.Bit(0) == 1 { // odd → move to even
				q.Add(q, step)
			}
		case c == 0:
			q.Add(q, step)
		}
	}
	if !q.IsInt64() {
		return 0, errOverflow
	}
	return q.Int64(), nil
}

// TaxOn returns the net and tax of amountMinor at bps: exclusive → tax = round(amount × bps / 10000), net = amount;
// inclusive → tax = round(amount × bps / (10000 + bps)), net = amount − tax. The tax is the rounded figure
// (ATO: "round the GST to the nearest cent"); net + tax = gross exactly. bps ≤ 0 → no tax.
func TaxOn(amountMinor int64, bps int, inclusive bool, mode string) (net, tax int64, err error) {
	if bps <= 0 || amountMinor == 0 {
		return amountMinor, 0, nil
	}
	if bps > 10000 {
		return 0, 0, apperr.Unprocessable("tax_rate_out_of_range", "tax rate must be 0–10000 basis points")
	}
	n := new(big.Int).Mul(big.NewInt(amountMinor), big.NewInt(int64(bps)))
	den := int64(10000)
	if inclusive {
		den += int64(bps)
	}
	tax, err = RoundDiv(n, big.NewInt(den), mode)
	if err != nil {
		return 0, 0, err
	}
	if inclusive {
		return amountMinor - tax, tax, nil
	}
	return amountMinor, tax, nil
}

// LineTax taxes one amount with a rate code of the regime (On = "" newest rate).
func (r Regime) LineTax(code string, amountMinor int64, inclusive bool, on string) (LineResult, error) {
	res, err := r.Compute(Document{Inclusive: inclusive, On: on, Lines: []Line{{Code: code, AmountMinor: amountMinor}}})
	if err != nil {
		return LineResult{}, err
	}
	return res.Lines[0], nil
}

// At returns the regime with every rate materialised for date (YYYY-MM-DD): an override effective after date
// shows the previous rate.
func (r Regime) At(date string) Regime {
	x := r.clone()
	for i := range x.Rates {
		x.Rates[i].RateBps = x.Rates[i].BpsOn(date)
	}
	return x
}

// Compute taxes a document under the regime: every coded line must use one of the regime's own codes (country
// lock, 422 tax_country_locked); an UNCONFIGURED regime accepts untaxed lines only (422 tax_regime_unconfigured).
// Rounding follows the regime: per line, or per document (Σ unrounded tax per code, rounded once and spread back
// onto the lines by largest remainder ∝ amount, ties to the earlier line) — totals always equal Σ lines.
func (r Regime) Compute(doc Document) (Result, error) {
	mode := orDefault(r.Rounding.Mode, RoundHalfUp)
	level := orDefault(doc.Level, orDefault(r.Rounding.Level, LevelPerLine))
	if level != LevelPerLine && level != LevelPerDocument {
		return Result{}, apperr.Invalid("invalid rounding level", apperr.Field("level", "invalid", "per_line or per_document"))
	}
	out := Result{Regime: r.Code, Country: r.Country, Version: r.Version, Inclusive: doc.Inclusive, Mode: mode, Level: level,
		Lines: make([]LineResult, len(doc.Lines)), ByCode: []CodeTotal{}}
	for i, l := range doc.Lines {
		code := NormCode(l.Code)
		lr := LineResult{Ref: l.Ref, Code: code}
		if code != "" {
			rate, err := r.CheckCode(code, doc.Scope)
			if err != nil {
				return Result{}, apperr.From(err).WithMeta("line", i)
			}
			lr.RateBps, lr.Treatment = rate.BpsOn(doc.On), rate.Treatment
		}
		out.Lines[i] = lr
	}
	// group taxable lines by code for per-document rounding
	type group struct {
		idx []int
	}
	groups := map[string]*group{}
	var order []string
	for i, l := range doc.Lines {
		lr := &out.Lines[i]
		amount := l.AmountMinor
		switch {
		case lr.Code == "" || lr.RateBps == 0 || zeroTreatments[lr.Treatment]:
			lr.NetMinor, lr.TaxMinor = amount, 0
		case lr.Treatment == TreatmentReverseCharge:
			// the price carries no tax: the recipient self-assesses on the net amount
			_, rc, err := TaxOn(amount, lr.RateBps, false, mode)
			if err != nil {
				return Result{}, err
			}
			lr.NetMinor, lr.TaxMinor, lr.ReverseChargeMinor = amount, 0, rc
		case level == LevelPerDocument:
			g := groups[lr.Code]
			if g == nil {
				g = &group{}
				groups[lr.Code] = g
				order = append(order, lr.Code)
			}
			g.idx = append(g.idx, i)
			continue
		default:
			net, tax, err := TaxOn(amount, lr.RateBps, doc.Inclusive, mode)
			if err != nil {
				return Result{}, err
			}
			lr.NetMinor, lr.TaxMinor = net, tax
		}
	}
	for _, code := range order {
		g := groups[code]
		bps := out.Lines[g.idx[0]].RateBps
		var sum int64
		pos, neg := false, false
		for _, i := range g.idx {
			a := doc.Lines[i].AmountMinor
			var err error
			if sum, err = add(sum, a); err != nil {
				return Result{}, err
			}
			pos, neg = pos || a > 0, neg || a < 0
		}
		if pos && neg { // mixed signs: round per line (the spread would not be proportional)
			for _, i := range g.idx {
				net, tax, err := TaxOn(doc.Lines[i].AmountMinor, bps, doc.Inclusive, mode)
				if err != nil {
					return Result{}, err
				}
				out.Lines[i].NetMinor, out.Lines[i].TaxMinor = net, tax
			}
			continue
		}
		_, groupTax, err := TaxOn(sum, bps, doc.Inclusive, mode)
		if err != nil {
			return Result{}, err
		}
		shares := spread(groupTax, doc.Lines, g.idx)
		for j, i := range g.idx {
			a := doc.Lines[i].AmountMinor
			out.Lines[i].TaxMinor = shares[j]
			if doc.Inclusive {
				out.Lines[i].NetMinor = a - shares[j]
			} else {
				out.Lines[i].NetMinor = a
			}
		}
	}
	byCode := map[string]int{}
	var err error
	for i := range out.Lines {
		lr := &out.Lines[i]
		if lr.GrossMinor, err = add(lr.NetMinor, lr.TaxMinor); err != nil {
			return Result{}, err
		}
		if out.NetMinor, err = add(out.NetMinor, lr.NetMinor); err != nil {
			return Result{}, err
		}
		if out.TaxMinor, err = add(out.TaxMinor, lr.TaxMinor); err != nil {
			return Result{}, err
		}
		if _, err = add(out.NetMinor, out.TaxMinor); err != nil {
			return Result{}, err
		}
		out.ReverseChargeMinor += lr.ReverseChargeMinor
		k, ok := byCode[lr.Code]
		if !ok {
			k = len(out.ByCode)
			byCode[lr.Code] = k
			out.ByCode = append(out.ByCode, CodeTotal{Code: lr.Code, RateBps: lr.RateBps, Treatment: lr.Treatment})
		}
		ct := &out.ByCode[k]
		ct.NetMinor += lr.NetMinor
		ct.TaxMinor += lr.TaxMinor
		ct.GrossMinor += lr.GrossMinor
		ct.ReverseChargeMinor += lr.ReverseChargeMinor
	}
	out.GrossMinor = out.NetMinor + out.TaxMinor
	return out, nil
}

// spread allocates total over lines idx proportionally to |amount| (largest remainder; ties to the earlier line).
// Every amount in idx has the same sign, and so has total.
func spread(total int64, lines []Line, idx []int) []int64 {
	out := make([]int64, len(idx))
	if len(idx) == 0 || total == 0 {
		return out
	}
	var wsum int64
	for _, i := range idx {
		wsum += abs(lines[i].AmountMinor)
	}
	if wsum == 0 {
		out[0] = total
		return out
	}
	sign := int64(1)
	t := total
	if t < 0 {
		sign, t = -1, -t
	}
	type rem struct {
		j int
		r *big.Int
	}
	rems := make([]rem, len(idx))
	var given int64
	W := big.NewInt(wsum)
	for j, i := range idx {
		n := new(big.Int).Mul(big.NewInt(t), big.NewInt(abs(lines[i].AmountMinor)))
		q, r := new(big.Int).QuoRem(n, W, new(big.Int))
		out[j] = q.Int64()
		given += out[j]
		rems[j] = rem{j: j, r: r}
	}
	for left := t - given; left > 0; left-- {
		best := -1
		for j := range rems {
			if best < 0 || rems[j].r.Cmp(rems[best].r) > 0 {
				best = j
			}
		}
		out[rems[best].j]++
		rems[best].r = big.NewInt(-1)
	}
	for j := range out {
		out[j] *= sign
	}
	return out
}

// add returns a + b, or tax_amount_overflow.
func add(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errOverflow
	}
	return a + b, nil
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// PercentLabel renders a basis-point rate as a percentage ("15%", "7.5%").
func PercentLabel(bps int) string {
	whole, frac := bps/100, bps%100
	if frac == 0 {
		return fmt.Sprintf("%d%%", whole)
	}
	s := fmt.Sprintf("%d.%02d", whole, frac)
	for s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	return s + "%"
}
