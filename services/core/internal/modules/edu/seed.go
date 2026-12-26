package edu

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// seed installs the starter academy (missing rows only) unless this version is installed, and, for the demo
// workspace's owners, a little progress: the first two getting-started lessons completed (the first with its quiz
// passed) on two consecutive days. Idempotent: rows that exist are kept, and no events are published for demo
// progress; the installed version is checked first because every install writes an audit row (a second seed added
// one, BUG-1537).
func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	installed, err := s.installedStarter(ctx)
	if err != nil {
		return err
	}
	if installed < StarterVersion {
		if _, err := s.installStarter(ctx, false); err != nil {
			return err
		}
	}
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("edu seed: no workspace port (identity); demo progress skipped")
		return nil
	}
	owners, err := ws.Owners(ctx, tenantID)
	if err != nil || len(owners) == 0 {
		return err
	}
	loc := s.location(ctx, tenantID)
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, o := range owners {
			for i, slug := range []string{"owletly-tour", "shop-profile"} {
				l, err := s.st.lesson(ctx, tx, slug)
				if err != nil {
					return err
				}
				at := now.AddDate(0, 0, i-1) // yesterday, today
				if _, err := tx.Exec(ctx, `INSERT INTO edu.progress (id, tenant_id, user_id, lesson_id, course_id, status, started_at,
						completed_at, quiz_attempts, quiz_best_score, quiz_passed, quiz_passed_at, created_at, updated_at)
					VALUES ($1,$2,$3,$4,$5,'completed',$6,$6,$7,$8,$9,$10,$6,$6) ON CONFLICT (tenant_id, user_id, lesson_id) DO NOTHING`,
					ids.New(), tenantID, o.ID, l.ID, l.CourseID, at, min(len(l.Quiz), 1), quizScore(l), len(l.Quiz) > 0, passedAt(l, at)); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO edu.activity_days (tenant_id, user_id, day, lessons) VALUES ($1,$2,$3,1)
					ON CONFLICT DO NOTHING`, tenantID, o.ID, localDay(at, loc)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func quizScore(l contracts.AcademyLesson) *int {
	if len(l.Quiz) == 0 {
		return nil
	}
	v := 100
	return &v
}

func passedAt[T any](l contracts.AcademyLesson, at T) *T {
	if len(l.Quiz) == 0 {
		return nil
	}
	return &at
}
