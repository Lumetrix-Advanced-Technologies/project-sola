package sales

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = ordersPort{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): orders_per_month = the orders
// that left draft in [from, to) (confirmed_at; imported channel orders included, a draft never confirmed is not an
// order yet).
func (p ordersPort) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	if key != contracts.LimitOrdersPerMonth {
		return 0, false, nil
	}
	var n int64
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM sales.orders WHERE tenant_id = $1 AND confirmed_at >= $2 AND confirmed_at < $3`,
			tenantID, from, to).Scan(&n)
	})
	return n, err == nil, err
}
