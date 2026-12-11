package stock

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// taxRatePort implements contracts.ProductTaxRates (books' scheduled tax-rate switch, P2-11).
type taxRatePort struct{ s *service }

var _ contracts.ProductTaxRates = taxRatePort{}

// ReplaceTaxRate moves every product of the workspace at fromBps to toBps (one statement, audited once).
func (p taxRatePort) ReplaceTaxRate(ctx context.Context, tenantID uuid.UUID, fromBps, toBps int, reason string) (int, error) {
	if fromBps < 0 || fromBps > 10000 || toBps < 0 || toBps > 10000 || fromBps == toBps {
		return 0, apperr.BadRequest("invalid_rate", "rates are 0-10000 basis points and must differ")
	}
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return 0, err
	}
	var n int64
	err := p.s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE stock.products SET tax_rate_bp=$2, version=version+1, updated_at=$3 WHERE tax_rate_bp=$1`,
			fromBps, toBps, p.s.d.Clock.Now())
		if err != nil {
			return err
		}
		if n = tag.RowsAffected(); n == 0 {
			return nil
		}
		return p.s.d.Audit.Record(ctx, tx, audit.Entry{Action: "stock.product.tax_rate_switched", Resource: "stock.product",
			After: map[string]any{"from_bps": fromBps, "to_bps": toBps, "products": n, "reason": reason}})
	})
	return int(n), err
}
