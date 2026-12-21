package try

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// JobValidateAsset checks one asset URL (per asset, unique while pending). Created by CreateAsset, by a URL
// edit and by the try.validate_assets action.
const JobValidateAsset = "try.validate_asset"

type validatePayload struct {
	AssetID uuid.UUID `json:"asset_id"`
}

// runValidateJob probes one asset. A transient failure (timeout, 5xx, connection error) is retried with the
// queue's exponential backoff; on the last attempt it fails the asset instead, so nothing stays "processing"
// forever. A deleted asset is a no-op.
func (s *service) runValidateJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("try: %s needs a tenant", JobValidateAsset))
	}
	var p validatePayload
	if err := j.Decode(&p); err != nil || p.AssetID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("try: %s: bad payload", JobValidateAsset))
	}
	ctx = audit.WithActor(ctx, audit.System("try.validate_asset"))
	_, _, err := s.validateAsset(ctx, *j.TenantID, p.AssetID, validateOpts{Final: j.IsLastAttempt(), Trust: true})
	var retry errProbeRetry
	switch {
	case err == nil:
		return nil
	case errors.As(err, &retry):
		return err
	case apperr.IsNotFound(err):
		return nil
	}
	return err
}

// runMaintenanceJob is the daily per-tenant clean-up: it deletes links that stopped working long ago and
// old visit rows, then books the next run while the tenant still has any.
func (s *service) runMaintenanceJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("try: %s needs a tenant", JobMaintenance))
	}
	_, err := s.maintain(ctx, *j.TenantID)
	return err
}

// maintain runs one clean-up for a tenant (also callable by tests).
func (s *service) maintain(ctx context.Context, tenantID uuid.UUID) (PurgeResult, error) {
	ctx = audit.WithActor(ctx, audit.System("try.maintenance"))
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return PurgeResult{}, err
	}
	res, err := s.purgeExpiredLinks(ctx, tenantID, time.Duration(cfg.ExpiredLinkRetentionDays)*24*time.Hour, false)
	if err != nil {
		return res, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		n, err := s.st.purgeSessions(ctx, tx, s.now().Add(-time.Duration(cfg.SessionRetentionDays)*24*time.Hour))
		if err != nil {
			return err
		}
		res.SessionsDeleted = n
		pending, err := s.st.maintenancePending(ctx, tx)
		if err != nil || !pending {
			return err
		}
		res.NextRunScheduled = true
		return s.scheduleMaintenance(ctx, tx, tenantID)
	})
	return res, err
}
