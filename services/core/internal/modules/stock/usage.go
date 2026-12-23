package stock

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = branchesPort{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14, D-1059): locations = the
// branches and warehouses the workspace runs now — its warehouses that are not archived (every live branch has a live
// default warehouse, so a branch never counts twice and never goes uncounted). The ERP tiers publish the limit
// ("1 location", "up to 3 locations", pricing v2.2); billing compares and tells the owner, nothing is refused.
func (p branchesPort) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, _, _ time.Time) (int64, bool, error) {
	if key != contracts.LimitLocations {
		return 0, false, nil
	}
	var n int64
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM stock.warehouses WHERE tenant_id = $1 AND archived_at IS NULL`, tenantID).Scan(&n)
	})
	return n, err == nil, err
}
