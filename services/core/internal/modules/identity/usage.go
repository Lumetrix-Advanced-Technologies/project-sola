package identity

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = workspace{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): seats = the workspace's
// members now, every membership that is not disabled (owners included; a pending invitation is not a seat yet).
func (w workspace) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, _, _ time.Time) (int64, bool, error) {
	if key != contracts.LimitSeats {
		return 0, false, nil
	}
	var n int64
	err := w.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM identity.memberships WHERE tenant_id = $1 AND disabled_at IS NULL`, tenantID).Scan(&n)
	})
	return n, err == nil, err
}
