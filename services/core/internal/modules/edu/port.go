package edu

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// academyPort implements contracts.Academy: authoring of the GLOBAL content. Every method runs in InPlatformTx
// (the only transactions the content tables accept writes from) and audits its change in the same transaction.
// The caller (ops, /ops/v1/edu) authorises platform administrators; edu never exposes these on /v1.
type academyPort struct{ s *service }

var _ contracts.Academy = academyPort{}

func auditEntry(tenantID *uuid.UUID, action, resource, id string, before, after any) audit.Entry {
	return audit.Entry{TenantID: tenantID, Action: action, Resource: resource, ResourceID: id, Before: before, After: after}
}

// actor names who changed content (updated_by): the operator from ctx, else the system.
func actor(ctx context.Context) string {
	if p, ok := httpx.PrincipalFrom(ctx); ok {
		return p.Actor().String()
	}
	if a := audit.ActorFrom(ctx); a.ID != "unknown" {
		return a.String()
	}
	return audit.System("edu").String()
}

func publishedAt(status string, prev *time.Time, now time.Time) *time.Time {
	if status != contracts.AcademyPublished {
		return nil
	}
	if prev != nil {
		return prev
	}
	return &now
}

func (p academyPort) ListCourses(ctx context.Context) ([]contracts.AcademyCourse, error) {
	var out []contracts.AcademyCourse
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = p.s.st.listCourses(ctx, tx)
		return err
	})
	return out, err
}

func (p academyPort) GetCourse(ctx context.Context, courseID uuid.UUID) (contracts.AcademyCourse, []contracts.AcademyLesson, error) {
	var c contracts.AcademyCourse
	var ls []contracts.AcademyLesson
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if c, err = p.s.st.course(ctx, tx, courseID.String()); err != nil {
			return err
		}
		ls, err = p.s.st.lessonsOfCourse(ctx, tx, courseID)
		return err
	})
	return c, ls, err
}

func (p academyPort) CreateCourse(ctx context.Context, in contracts.AcademyCourseInput) (contracts.AcademyCourse, error) {
	var c contracts.AcademyCourse
	if err := applyCourse(&c, in, true); err != nil {
		return c, err
	}
	now := p.s.now()
	c.ID, c.Source, c.CreatedAt, c.UpdatedAt, c.UpdatedBy = ids.New(), contracts.AcademySourceAuthored, now, now, actor(ctx)
	c.PublishedAt = publishedAt(c.Status, nil, now)
	err := p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		pos, err := p.s.st.nextCoursePosition(ctx, tx)
		if err != nil {
			return err
		}
		c.Position = pos
		if err := p.s.st.insertCourse(ctx, tx, c); err != nil {
			return err
		}
		if c, err = p.s.st.course(ctx, tx, c.ID.String()); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.course.created", "edu.course", c.ID.String(), nil, c))
	})
	return c, err
}

func (p academyPort) UpdateCourse(ctx context.Context, courseID uuid.UUID, in contracts.AcademyCourseInput) (contracts.AcademyCourse, error) {
	var after contracts.AcademyCourse
	err := p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		before, err := p.s.st.course(ctx, tx, courseID.String())
		if err != nil {
			return err
		}
		c := before
		if err := applyCourse(&c, in, false); err != nil {
			return err
		}
		now := p.s.now()
		c.UpdatedAt, c.UpdatedBy, c.PublishedAt = now, actor(ctx), publishedAt(c.Status, before.PublishedAt, now)
		if err := p.s.st.updateCourse(ctx, tx, c); err != nil {
			return err
		}
		if after, err = p.s.st.course(ctx, tx, courseID.String()); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.course.updated", "edu.course", courseID.String(), before, after))
	})
	return after, err
}

func (p academyPort) DeleteCourse(ctx context.Context, courseID uuid.UUID) error {
	return p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		before, err := p.s.st.course(ctx, tx, courseID.String())
		if err != nil {
			return err
		}
		n, err := p.s.st.progressCount(ctx, tx, nil, &courseID)
		if err != nil {
			return err
		}
		if n > 0 {
			return apperr.Conflict("has_progress", "learners have started lessons of this course: unpublish it instead of deleting it")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM edu.courses WHERE id = $1`, courseID); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.course.deleted", "edu.course", courseID.String(), before, nil))
	})
}

func (p academyPort) GetLesson(ctx context.Context, lessonID uuid.UUID) (contracts.AcademyLesson, error) {
	var l contracts.AcademyLesson
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		l, err = p.s.st.lesson(ctx, tx, lessonID.String())
		return err
	})
	return l, err
}

func (p academyPort) CreateLesson(ctx context.Context, courseID uuid.UUID, in contracts.AcademyLessonInput) (contracts.AcademyLesson, error) {
	var l contracts.AcademyLesson
	err := p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		c, err := p.s.st.course(ctx, tx, courseID.String())
		if err != nil {
			return err
		}
		l = contracts.AcademyLesson{CourseID: c.ID, Product: c.Product, Difficulty: c.Difficulty}
		if err := applyLesson(&l, in, true); err != nil {
			return err
		}
		now := p.s.now()
		l.ID, l.Source, l.CreatedAt, l.UpdatedAt, l.UpdatedBy = ids.New(), contracts.AcademySourceAuthored, now, now, actor(ctx)
		l.PublishedAt = publishedAt(l.Status, nil, now)
		if l.Position, err = p.s.st.nextLessonPosition(ctx, tx, c.ID); err != nil {
			return err
		}
		if err := p.s.st.insertLesson(ctx, tx, l); err != nil {
			return err
		}
		if l, err = p.s.st.lesson(ctx, tx, l.ID.String()); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.lesson.created", "edu.lesson", l.ID.String(), nil, l))
	})
	return l, err
}

func (p academyPort) UpdateLesson(ctx context.Context, lessonID uuid.UUID, in contracts.AcademyLessonInput) (contracts.AcademyLesson, error) {
	var after contracts.AcademyLesson
	err := p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		before, err := p.s.st.lesson(ctx, tx, lessonID.String())
		if err != nil {
			return err
		}
		l := before
		l.Contexts, l.Quiz = slices.Clone(before.Contexts), slices.Clone(before.Quiz)
		if err := applyLesson(&l, in, false); err != nil {
			return err
		}
		now := p.s.now()
		l.UpdatedAt, l.UpdatedBy, l.PublishedAt = now, actor(ctx), publishedAt(l.Status, before.PublishedAt, now)
		if err := p.s.st.updateLesson(ctx, tx, l); err != nil {
			return err
		}
		if after, err = p.s.st.lesson(ctx, tx, lessonID.String()); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.lesson.updated", "edu.lesson", lessonID.String(), before, after))
	})
	return after, err
}

func (p academyPort) DeleteLesson(ctx context.Context, lessonID uuid.UUID) error {
	return p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		before, err := p.s.st.lesson(ctx, tx, lessonID.String())
		if err != nil {
			return err
		}
		n, err := p.s.st.progressCount(ctx, tx, &lessonID, nil)
		if err != nil {
			return err
		}
		if n > 0 {
			return apperr.Conflict("has_progress", "learners have started this lesson: unpublish it instead of deleting it")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM edu.lessons WHERE id = $1`, lessonID); err != nil {
			return err
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.lesson.deleted", "edu.lesson", lessonID.String(), before, nil))
	})
}

// sameSet reports whether ids is a permutation of want.
func sameSet(ids, want []uuid.UUID) bool {
	if len(ids) != len(want) {
		return false
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] || !slices.Contains(want, id) {
			return false
		}
		seen[id] = true
	}
	return true
}

func (p academyPort) ReorderCourses(ctx context.Context, courseIDs []uuid.UUID) error {
	return p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		cs, err := p.s.st.listCourses(ctx, tx)
		if err != nil {
			return err
		}
		have := make([]uuid.UUID, len(cs))
		for i, c := range cs {
			have[i] = c.ID
		}
		if !sameSet(courseIDs, have) {
			return apperr.Invalid("invalid order", apperr.Field("course_ids", "mismatch", "list every course exactly once"))
		}
		// BUG-1038: an order change is not a text edit. updated_by is the starter's "nobody edited this" marker
		// (BUG-0626), and the starter refresh keeps the position anyway; the audit entry names who reordered.
		for i, id := range courseIDs {
			if _, err := tx.Exec(ctx, `UPDATE edu.courses SET position = $2 WHERE id = $1`, id, (i+1)*10); err != nil {
				return err
			}
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.course.reordered", "edu.course", "", have, courseIDs))
	})
}

func (p academyPort) ReorderLessons(ctx context.Context, courseID uuid.UUID, lessonIDs []uuid.UUID) error {
	return p.s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := p.s.st.course(ctx, tx, courseID.String()); err != nil {
			return err
		}
		ls, err := p.s.st.lessonsOfCourse(ctx, tx, courseID)
		if err != nil {
			return err
		}
		have := make([]uuid.UUID, len(ls))
		for i, l := range ls {
			have[i] = l.ID
		}
		if !sameSet(lessonIDs, have) {
			return apperr.Invalid("invalid order", apperr.Field("lesson_ids", "mismatch", "list every lesson of the course exactly once"))
		}
		// position only, as for courses (BUG-1038)
		for i, id := range lessonIDs {
			if _, err := tx.Exec(ctx, `UPDATE edu.lessons SET position = $2 WHERE id = $1`, id, (i+1)*10); err != nil {
				return err
			}
		}
		return p.s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.lesson.reordered", "edu.course", courseID.String(), have, lessonIDs))
	})
}

func (p academyPort) Stats(ctx context.Context) (contracts.AcademyStats, error) {
	out := contracts.AcademyStats{PerLesson: []contracts.AcademyLessonStats{}, GeneratedAt: p.s.now(), StarterVersion: StarterVersion}
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM edu.courses), (SELECT count(*) FROM edu.courses WHERE status = 'published'),
			(SELECT count(*) FROM edu.lessons), (SELECT count(*) FROM edu.lessons WHERE status = 'published'),
			(SELECT count(DISTINCT (tenant_id, user_id)) FROM edu.progress), (SELECT count(DISTINCT tenant_id) FROM edu.progress),
			(SELECT count(*) FROM edu.progress), (SELECT count(*) FROM edu.progress WHERE status = 'completed'),
			(SELECT count(*) FROM edu.course_completions), (SELECT count(*) FROM edu.quiz_attempts),
			(SELECT count(*) FROM edu.quiz_attempts WHERE passed)`).Scan(
			&out.Courses, &out.PublishedCourses, &out.Lessons, &out.PublishedLessons, &out.Learners, &out.Workspaces,
			&out.LessonsStarted, &out.LessonsCompleted, &out.CoursesCompleted, &out.QuizAttempts, &out.QuizPassed); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT l.id, l.slug, count(p.id), count(p.id) FILTER (WHERE p.status = 'completed'),
				count(p.id) FILTER (WHERE p.quiz_passed)
			FROM edu.lessons l JOIN edu.courses c ON c.id = l.course_id LEFT JOIN edu.progress p ON p.lesson_id = l.id
			GROUP BY l.id, l.slug, c.position, c.created_at, l.position, l.created_at
			ORDER BY c.position, c.created_at, l.position, l.created_at`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r contracts.AcademyLessonStats
			if err := rows.Scan(&r.LessonID, &r.Slug, &r.Started, &r.Completed, &r.QuizPass); err != nil {
				return err
			}
			out.PerLesson = append(out.PerLesson, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out.InstalledStarter, out.StarterInstalledAt, err = p.s.st.starterState(ctx, tx)
		return err
	})
	return out, err
}

func (p academyPort) InstallStarter(ctx context.Context, overwrite bool) (contracts.AcademyStarterResult, error) {
	return p.s.installStarter(ctx, overwrite)
}
