package pos

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = posDays{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14, D-1059; public beta track B9):
// pos_outlets = the POS outlets the workspace runs now — the branches with at least one register that is not archived.
// An outlet is a shop, not a till: a branch with three registers is one outlet, and a branch whose registers are all
// archived is none. ERP Pro includes one ("One POS outlet included", pricing v2) and the outlet add-on adds one per outlet
// bought; billing compares and tells the owner, nothing is refused.
func (p posDays) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, _, _ time.Time) (int64, bool, error) {
	if key != contracts.LimitPOSOutlets {
		return 0, false, nil
	}
	var n int64
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(DISTINCT branch_id) FROM pos.registers WHERE tenant_id = $1 AND archived_at IS NULL`, tenantID).Scan(&n)
	})
	return n, err == nil, err
}
