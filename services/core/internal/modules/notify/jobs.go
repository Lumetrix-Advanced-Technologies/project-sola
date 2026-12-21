package notify

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// MaintenanceResult counts what one clean-up removed.
type MaintenanceResult struct {
	Messages     int64 `json:"messages"`
	Screenshots  int64 `json:"screenshots"`
	Feedback     int64 `json:"feedback"`
	Clusters     int64 `json:"feedback_clusters"`
	Suppressions int64 `json:"suppressions"`
	PhoneCodes   int64 `json:"phone_codes"`
	DryRun       bool  `json:"dry_run,omitempty"`
}

func (s *service) runMaintenance(ctx context.Context, _ jobs.Job) error {
	_, err := s.maintain(audit.WithActor(ctx, audit.System(JobMaintenance)), 0, false)
	return err
}

// maintain applies the retention settings across every workspace (platform transaction: retention is a platform
// duty). messagesDays > 0 overrides retention.messages_days (the purge action).
func (s *service) maintain(ctx context.Context, messagesDays int, dryRun bool) (MaintenanceResult, error) {
	cfg := s.settings(ctx, uuid.Nil)
	if messagesDays <= 0 {
		messagesDays = cfg.Retention.MessagesDays
	}
	now := s.now()
	day := 24 * time.Hour
	res := MaintenanceResult{DryRun: dryRun}
	run := func(tx pgx.Tx, dst *int64, del, count string, args ...any) error {
		if dryRun {
			return tx.QueryRow(ctx, count, args...).Scan(dst)
		}
		tag, err := tx.Exec(ctx, del, args...)
		*dst = tag.RowsAffected()
		return err
	}
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		msgCut := now.Add(-time.Duration(messagesDays) * day)
		if err := run(tx, &res.Messages, `DELETE FROM notify.messages WHERE created_at < $1 AND status NOT IN ('queued','sending')`,
			`SELECT count(*) FROM notify.messages WHERE created_at < $1 AND status NOT IN ('queued','sending')`, msgCut); err != nil {
			return err
		}
		shotCut := now.Add(-time.Duration(cfg.Retention.ScreenshotsDays) * day)
		if err := run(tx, &res.Screenshots, `DELETE FROM notify.feedback_screenshots WHERE created_at < $1`,
			`SELECT count(*) FROM notify.feedback_screenshots WHERE created_at < $1`, shotCut); err != nil {
			return err
		}
		fbCut := now.Add(-time.Duration(cfg.Retention.FeedbackDays) * day)
		if err := run(tx, &res.Feedback, `DELETE FROM notify.feedback WHERE created_at < $1 AND status IN ('released','resolved','wont_fix','duplicate')`,
			`SELECT count(*) FROM notify.feedback WHERE created_at < $1 AND status IN ('released','resolved','wont_fix','duplicate')`, fbCut); err != nil {
			return err
		}
		// clusters whose reports are all gone (retention, a deleted workspace)
		if err := run(tx, &res.Clusters, `DELETE FROM notify.feedback_clusters c WHERE c.updated_at < $1
			AND NOT EXISTS (SELECT 1 FROM notify.feedback f WHERE f.cluster_id = c.id)`, `SELECT count(*) FROM notify.feedback_clusters c
			WHERE c.updated_at < $1 AND NOT EXISTS (SELECT 1 FROM notify.feedback f WHERE f.cluster_id = c.id)`, now.Add(-day)); err != nil {
			return err
		}
		if err := run(tx, &res.Suppressions, `DELETE FROM notify.suppressions WHERE expires_at IS NOT NULL AND expires_at < $1`,
			`SELECT count(*) FROM notify.suppressions WHERE expires_at IS NOT NULL AND expires_at < $1`, now); err != nil {
			return err
		}
		return run(tx, &res.PhoneCodes, `UPDATE notify.preferences SET pending_phone='', pending_code_hash='', pending_expires_at=NULL,
			pending_attempts=0 WHERE pending_expires_at IS NOT NULL AND pending_expires_at < $1`,
			`SELECT count(*) FROM notify.preferences WHERE pending_expires_at IS NOT NULL AND pending_expires_at < $1`, now)
	})
	return res, err
}
