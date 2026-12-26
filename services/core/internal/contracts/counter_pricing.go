// Owned by module sales. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// CounterPricing is provided by sales: the terms sales prices an order's lines with, so a till that prices a sale
// offline (the POS app, pos B4) shows the totals and the VAT split sales will record when the sale is replayed. The
// algorithm itself is sales.md §3 (pricing.go); only the workspace's terms vary. Added 2026-12-25 by sales (additive).
type CounterPricing interface {
	PricingTerms(ctx context.Context, tenantID uuid.UUID) (PricingTerms, error)
}

// PricingTerms are a workspace's pricing terms.
type PricingTerms struct {
	// VATInclusive: catalogue prices contain the VAT (the regime's default: BD and AU), else VAT is added on top.
	VATInclusive bool `json:"vat_inclusive"`
	// Rounding is the tax rounding: taxpack.RoundHalfUp or RoundHalfEven; "" = money's banker's rounding (the regime
	// is unknown).
	Rounding string `json:"rounding"`
	// DefaultTaxBPS is the rate of a product that names none (basis points).
	DefaultTaxBPS int64 `json:"default_tax_bps"`
	// TaxForbidden: no tax is computed (an unconfigured country, or a declared status that charges none): every line
	// at 0 %.
	TaxForbidden bool `json:"tax_forbidden"`
}

// EffectiveRateBP is the VAT rate sales applies to a product whose catalogue rate is bp.
func (t PricingTerms) EffectiveRateBP(bp int64) int64 {
	if t.TaxForbidden {
		return 0
	}
	if bp <= 0 {
		return t.DefaultTaxBPS
	}
	return bp
}
