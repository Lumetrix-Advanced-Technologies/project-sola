// Owned by module stock. Added 2026-12-07 (founders' P2-11 "automatic tax-rate updates with advance notice", D-1096,
// alpha-plan P2t); additive.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// ProductTaxRates is provided by stock: products carry a numeric tax rate (stock.products.tax_rate_bp), so when a
// statutory rate changes on its effective date, books' scheduled switch moves the products of every workspace of that
// country from the old rate to the new one (otherwise they would stop being orderable until the merchant edited each
// one). Prices are unchanged. Audited by stock; returns the number of products moved.
type ProductTaxRates interface {
	ReplaceTaxRate(ctx context.Context, tenantID uuid.UUID, fromBps, toBps int, reason string) (int, error)
}
