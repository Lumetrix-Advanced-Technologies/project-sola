package shield

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = (*service)(nil)

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): shield_checks = the COD risk
// assessments made in [from, to) (every trigger, re-assessments included; the demo seed's are not checks).
func (s *service) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	if key != contracts.LimitShieldChecks {
		return 0, false, nil
	}
	var n int64
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM shield.assessments WHERE tenant_id = $1 AND created_at >= $2 AND created_at < $3
			AND trigger <> 'seed'`, tenantID, from, to).Scan(&n)
	})
	return n, err == nil, err
}
