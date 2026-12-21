package sales

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Pricing is pure: no I/O. The service resolves catalog quotes, vouchers and
// settings first, then calls computePricing. Rules (kb/architecture/modules/sales.md §3):
//
//	gross_i   = unit_price_i × qty_i                      (banker's rounding, money.MulQty)
//	amount_i  = gross_i − line_discount_i                 (what the customer saw for the line)
//	D         = manual order discount + voucher discount  (≤ Σ amount_i)
//	alloc_i   = D allocated across lines ∝ amount_i       (largest remainder, money.Allocate)
//	taxable_i = amount_i − alloc_i
//	tax_i     = inclusive ? taxable_i·r/(10000+r) : taxable_i·r/10000   (per line; the regime's rounding, half up
//	                                                                   for BD and AU; banker's when the regime is unknown)
//	line_total_i = inclusive ? amount_i − tax_i : amount_i              (contract OrderLine.LineTotal, excl. VAT)
//	subtotal  = Σ line_total_i ; tax = Σ tax_i
//	delivery  = override ?? (free? 0 : zone charge)        (merchant shipping, BUG-0490: pickup 0, else the flat rate)
//	total     = subtotal − D + tax + delivery   (= Σ amount_i − D + delivery when VAT-inclusive)

// pricingSettings is the subset of Settings pricing needs.
type pricingSettings struct {
	VATInclusive          bool
	InsideDhakaMinor      int64
	OutsideDhakaMinor     int64
	InsideDhakaDistricts  []string
	FreeDeliveryOverMinor int64
	// RoundingMode is the regime's tax rounding (taxpack.RoundHalfUp); "" = legacy banker's rounding.
	RoundingMode string
	// RateCode labels a line's rate with the regime's code; nil = taxCode.
	RateCode func(bp int64) string
	// MerchantShipping: the workspace charges its own shipping (countrypack.DeliveryMerchantShipping, outside
	// Bangladesh): FlatRateMinor per order (zone ZoneShipping) or nothing for pickup (zone ZonePickup), free over
	// FreeDeliveryOverMinor; the Dhaka zones above are not used. Added 2026-12-18 (BUG-0490).
	MerchantShipping bool
	FlatRateMinor    int64
}

// priceLineInput is one resolved line (catalog price already applied).
type priceLineInput struct {
	ProductID   uuid.UUID
	ParentID    *uuid.UUID // variant template
	SKU         string
	Name        string
	Attributes  map[string]string
	Qty         qty.Qty
	UnitPrice   int64 // minor
	UnitCost    *int64
	Discount    int64 // line discount (total, minor)
	TaxRateBP   int64
	TaxCode     string // the regime's rate code (set by computePricing when empty)
	PriceRule   string
	PreOrder    bool
	Tracked     bool
	WarehouseID *uuid.UUID
	Note        string
	// TaxOverride is a tax amount fixed by someone else (a marketplace channel's own tax on an imported order):
	// used as is instead of the rate's computation (nil = compute from TaxRateBP).
	TaxOverride *int64
}

type pricingInput struct {
	Currency         string
	Lines            []priceLineInput
	ManualDiscount   int64
	VoucherDiscount  int64
	FreeDelivery     bool   // voucher free_delivery
	DeliveryOverride *int64 // staff override
	District         string
	Pickup           bool // the customer collects the order (merchant shipping only; ignored under the Dhaka zones)
	Paid             int64
	Settings         pricingSettings
}

type pricedLine struct {
	priceLineInput
	Gross         int64
	Amount        int64
	OrderDiscount int64
	Tax           int64
	LineTotal     int64
}

type pricing struct {
	Currency        string
	Lines           []pricedLine
	Zone            string
	ItemsTotal      int64
	Subtotal        int64
	Discount        int64
	ManualDiscount  int64
	VoucherDiscount int64
	Delivery        int64
	Tax             int64
	Total           int64
	Paid            int64
	Due             int64
	HasPreOrder     bool
	VATInclusive    bool
}

// normDistrict lower-cases and strips common suffixes ("Dhaka District", "Dhaka City").
func normDistrict(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, suf := range []string{" district", " zila", " zilla", " city", " sadar", " jela", " জেলা"} {
		s = strings.TrimSuffix(s, suf)
	}
	return strings.TrimSpace(s)
}

// deliveryZone classifies a district against the inside-Dhaka list.
func deliveryZone(district string, inside []string) string {
	d := normDistrict(district)
	if d == "" {
		return ZoneOutsideDhaka
	}
	for _, x := range inside {
		if normDistrict(x) == d {
			return ZoneInsideDhaka
		}
	}
	return ZoneOutsideDhaka
}

// taxCode renders a VAT rate as a tax rule code: 1500 → "VAT15", 750 → "VAT7.5", 0 → "VAT0".
func taxCode(bp int64) string {
	whole, frac := bp/100, bp%100
	if frac == 0 {
		return "VAT" + strconv.FormatInt(whole, 10)
	}
	return "VAT" + strings.TrimRight(fmt.Sprintf("%d.%02d", whole, frac), "0")
}

// lineTaxCode is a stored line's rate code: the regime code saved at pricing, else the legacy rate label.
func lineTaxCode(l Line) string {
	if l.TaxRuleCode != "" {
		return l.TaxRuleCode
	}
	return taxCode(l.TaxRateBP)
}

// lineTax returns the VAT contained in (inclusive) or due on (exclusive) a taxable amount, rounded with mode
// (taxpack.RoundHalfUp | RoundHalfEven; "" = money's banker's rounding).
func lineTax(taxable int64, bp int64, inclusive bool, cur, mode string) (int64, error) {
	if bp <= 0 || taxable == 0 {
		return 0, nil
	}
	if mode != "" {
		_, tax, err := taxpack.TaxOn(taxable, int(bp), inclusive, mode)
		return tax, err
	}
	a := money.New(taxable, cur)
	var t money.Amount
	var err error
	if inclusive {
		t, err = a.MulFrac(bp, 10000+bp)
	} else {
		t, err = a.Percent(bp)
	}
	if err != nil {
		return 0, err
	}
	return t.Minor, nil
}

func computePricing(in pricingInput) (pricing, error) {
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if cur == "" { // not reached from the service, which always resolves one (resolveLines, ImportOrder: BUG-0490)
		cur = money.DefaultCurrency
	}
	p := pricing{Currency: cur, VATInclusive: in.Settings.VATInclusive, Zone: deliveryZone(in.District, in.Settings.InsideDhakaDistricts)}
	if in.Settings.MerchantShipping {
		p.Zone = ZoneShipping
		if in.Pickup {
			p.Zone = ZonePickup
		}
	}
	var fes []apperr.FieldError
	for i, l := range in.Lines {
		f := fmt.Sprintf("lines[%d]", i)
		if l.Qty.Raw() <= 0 {
			fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
			continue
		}
		if l.UnitPrice < 0 {
			fes = append(fes, apperr.Field(f+".unit_price", "invalid", "price must not be negative"))
			continue
		}
		if l.TaxRateBP < 0 || l.TaxRateBP > 10000 {
			fes = append(fes, apperr.Field(f+".tax_rate_bp", "out_of_range", "tax rate must be 0–10000 bp"))
			continue
		}
		gross, err := money.New(l.UnitPrice, cur).MulQty(l.Qty)
		if err != nil {
			return pricing{}, apperr.Unprocessable("amount_overflow", "line amount is too large").Wrap(err)
		}
		if l.Discount < 0 || l.Discount > gross.Minor {
			fes = append(fes, apperr.Field(f+".discount", "out_of_range", "line discount must be between 0 and the line amount"))
			continue
		}
		pl := pricedLine{priceLineInput: l, Gross: gross.Minor, Amount: gross.Minor - l.Discount}
		if pl.PriceRule == "" {
			pl.PriceRule = contracts.RuleBase
		}
		p.ItemsTotal += pl.Amount
		if pl.PreOrder {
			p.HasPreOrder = true
		}
		p.Lines = append(p.Lines, pl)
	}
	if len(fes) > 0 {
		return pricing{}, apperr.Invalid("invalid order lines", fes...)
	}
	if in.ManualDiscount < 0 {
		return pricing{}, fieldErr("discount_minor", "out_of_range", "discount must not be negative")
	}
	if in.VoucherDiscount < 0 {
		in.VoucherDiscount = 0
	}
	if in.VoucherDiscount > p.ItemsTotal {
		in.VoucherDiscount = p.ItemsTotal // play caps at the subtotal; defend anyway
	}
	if in.ManualDiscount+in.VoucherDiscount > p.ItemsTotal {
		return pricing{}, fieldErr("discount_minor", "exceeds_items_total", "order discount exceeds the items total")
	}
	p.ManualDiscount, p.VoucherDiscount = in.ManualDiscount, in.VoucherDiscount
	p.Discount = in.ManualDiscount + in.VoucherDiscount

	// allocate the order discount across lines proportionally to their amounts
	if p.Discount > 0 {
		weights := make([]int64, len(p.Lines))
		for i, l := range p.Lines {
			weights[i] = l.Amount
		}
		parts, err := money.New(p.Discount, cur).Allocate(weights...)
		if err != nil {
			return pricing{}, apperr.Unprocessable("discount_allocation", "cannot allocate the discount").Wrap(err)
		}
		for i := range p.Lines {
			p.Lines[i].OrderDiscount = parts[i].Minor
		}
	}
	for i := range p.Lines {
		l := &p.Lines[i]
		taxable := l.Amount - l.OrderDiscount
		tax, err := lineTax(taxable, l.TaxRateBP, in.Settings.VATInclusive, cur, in.Settings.RoundingMode)
		if err != nil {
			return pricing{}, apperr.Unprocessable("amount_overflow", "tax amount is too large").Wrap(err)
		}
		if l.TaxOverride != nil {
			tax = *l.TaxOverride
			if tax < 0 || (in.Settings.VATInclusive && tax > taxable) {
				return pricing{}, apperr.Unprocessable("invalid_tax", "the channel's tax does not fit the line amount")
			}
		}
		l.Tax = tax
		if l.TaxCode == "" {
			if in.Settings.RateCode != nil {
				l.TaxCode = in.Settings.RateCode(l.TaxRateBP)
			} else {
				l.TaxCode = taxCode(l.TaxRateBP)
			}
		}
		if in.Settings.VATInclusive {
			l.LineTotal = l.Amount - tax
		} else {
			l.LineTotal = l.Amount
		}
		p.Tax += tax
		p.Subtotal += l.LineTotal
	}

	// delivery
	switch {
	case in.DeliveryOverride != nil:
		if *in.DeliveryOverride < 0 {
			return pricing{}, fieldErr("delivery_charge_minor", "out_of_range", "delivery charge must not be negative")
		}
		p.Delivery = *in.DeliveryOverride
	case len(p.Lines) == 0, in.FreeDelivery:
		p.Delivery = 0
	case p.Zone == ZonePickup:
		p.Delivery = 0
	case in.Settings.FreeDeliveryOverMinor > 0 && p.ItemsTotal-p.Discount >= in.Settings.FreeDeliveryOverMinor:
		p.Delivery = 0
	case p.Zone == ZoneShipping:
		p.Delivery = in.Settings.FlatRateMinor
	case p.Zone == ZoneInsideDhaka:
		p.Delivery = in.Settings.InsideDhakaMinor
	default:
		p.Delivery = in.Settings.OutsideDhakaMinor
	}
	p.Total = p.Subtotal - p.Discount + p.Tax + p.Delivery
	if p.Total < 0 {
		return pricing{}, apperr.Unprocessable("negative_total", "order total would be negative")
	}
	if in.Paid < 0 {
		in.Paid = 0
	}
	p.Paid = in.Paid
	p.Due = max(p.Total-p.Paid, 0)
	return p, nil
}

// taxSummary aggregates line VAT by rate (contracts.TaxLine semantics: Base excl. VAT after all discounts), labelled
// with the lines' regime code.
func taxSummary(lines []Line, inclusive bool) []TaxSummary {
	by := map[int64]*TaxSummary{}
	for _, l := range lines {
		t := by[l.TaxRateBP]
		if t == nil {
			t = &TaxSummary{Code: lineTaxCode(l), RateBP: l.TaxRateBP}
			by[l.TaxRateBP] = t
		}
		taxable := l.AmountMinor - l.OrderDiscountMinor
		if inclusive {
			t.BaseMinor += taxable - l.TaxMinor
		} else {
			t.BaseMinor += taxable
		}
		t.TaxMinor += l.TaxMinor
	}
	out := make([]TaxSummary, 0, len(by))
	for _, t := range by {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RateBP > out[j].RateBP })
	return out
}
