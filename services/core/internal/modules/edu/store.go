package edu

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds the SQL. Content queries work in both transaction kinds: inside InTenantTx RLS limits them to
// published content, inside InPlatformTx (ops authoring, starter installer) they see everything.
type store struct{}

// --- content ---------------------------------------------------------------------------------------------------

const courseCols = `c.id, c.slug, c.product, c.difficulty, c.title_en, c.title_bn, c.summary_en, c.summary_bn, c.position,
	c.status, c.source, c.published_at, c.created_at, c.updated_at, c.updated_by,
	(SELECT count(*) FROM edu.lessons l WHERE l.course_id = c.id),
	(SELECT count(*) FROM edu.lessons l WHERE l.course_id = c.id AND l.status = 'published'),
	(SELECT coalesce(sum(l.minutes), 0) FROM edu.lessons l WHERE l.course_id = c.id AND l.status = 'published')`

func scanCourse(row pgx.Row) (contracts.AcademyCourse, error) {
	var c contracts.AcademyCourse
	err := row.Scan(&c.ID, &c.Slug, &c.Product, &c.Difficulty, &c.TitleEN, &c.TitleBN, &c.SummaryEN, &c.SummaryBN, &c.Position,
		&c.Status, &c.Source, &c.PublishedAt, &c.CreatedAt, &c.UpdatedAt, &c.UpdatedBy, &c.Lessons, &c.PublishedLessons, &c.Minutes)
	return c, err
}

func (store) listCourses(ctx context.Context, tx pgx.Tx) ([]contracts.AcademyCourse, error) {
	rows, err := tx.Query(ctx, `SELECT `+courseCols+` FROM edu.courses c ORDER BY c.position, c.created_at, c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.AcademyCourse{}
	for rows.Next() {
		c, err := scanCourse(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// course returns a course by id (ref parses as a uuid) or slug.
func (store) course(ctx context.Context, tx pgx.Tx, ref string) (contracts.AcademyCourse, error) {
	q := `SELECT ` + courseCols + ` FROM edu.courses c WHERE c.slug = $1`
	var arg any = ref
	if id, err := uuid.Parse(ref); err == nil {
		q, arg = `SELECT `+courseCols+` FROM edu.courses c WHERE c.id = $1`, id
	}
	c, err := scanCourse(tx.QueryRow(ctx, q, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("course", ref)
	}
	return c, err
}

const lessonCols = `l.id, l.course_id, l.slug, l.position, l.product, l.contexts, l.difficulty, l.title_en, l.title_bn,
	l.summary_en, l.summary_bn, l.body_en, l.body_bn, l.minutes, l.quiz, l.status, l.source, l.published_at, l.created_at,
	l.updated_at, l.updated_by`

func scanLesson(row pgx.Row) (contracts.AcademyLesson, error) {
	var l contracts.AcademyLesson
	var quiz []byte
	err := row.Scan(&l.ID, &l.CourseID, &l.Slug, &l.Position, &l.Product, &l.Contexts, &l.Difficulty, &l.TitleEN, &l.TitleBN,
		&l.SummaryEN, &l.SummaryBN, &l.BodyEN, &l.BodyBN, &l.Minutes, &quiz, &l.Status, &l.Source, &l.PublishedAt, &l.CreatedAt,
		&l.UpdatedAt, &l.UpdatedBy)
	if err != nil {
		return l, err
	}
	if l.Contexts == nil {
		l.Contexts = []string{}
	}
	l.Quiz = []contracts.AcademyQuizQuestion{}
	if len(quiz) > 0 {
		if err := json.Unmarshal(quiz, &l.Quiz); err != nil {
			return l, err
		}
	}
	return l, nil
}

func (store) lessonsOfCourse(ctx context.Context, tx pgx.Tx, courseID uuid.UUID) ([]contracts.AcademyLesson, error) {
	rows, err := tx.Query(ctx, `SELECT `+lessonCols+` FROM edu.lessons l WHERE l.course_id = $1 ORDER BY l.position, l.created_at, l.id`, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.AcademyLesson{}
	for rows.Next() {
		l, err := scanLesson(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// allLessons returns every visible lesson (published only inside a workspace transaction), in course order.
func (store) allLessons(ctx context.Context, tx pgx.Tx) ([]contracts.AcademyLesson, error) {
	rows, err := tx.Query(ctx, `SELECT `+lessonCols+` FROM edu.lessons l JOIN edu.courses c ON c.id = l.course_id
		ORDER BY c.position, c.created_at, c.id, l.position, l.created_at, l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.AcademyLesson{}
	for rows.Next() {
		l, err := scanLesson(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// lesson returns a lesson by id or slug.
func (store) lesson(ctx context.Context, tx pgx.Tx, ref string) (contracts.AcademyLesson, error) {
	q := `SELECT ` + lessonCols + ` FROM edu.lessons l WHERE l.slug = $1`
	var arg any = ref
	if id, err := uuid.Parse(ref); err == nil {
		q, arg = `SELECT `+lessonCols+` FROM edu.lessons l WHERE l.id = $1`, id
	}
	l, err := scanLesson(tx.QueryRow(ctx, q, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("lesson", ref)
	}
	return l, err
}

func (store) insertCourse(ctx context.Context, tx pgx.Tx, c contracts.AcademyCourse) error {
	_, err := tx.Exec(ctx, `INSERT INTO edu.courses (id, slug, product, difficulty, title_en, title_bn, summary_en, summary_bn,
		position, status, source, published_at, created_at, updated_at, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13,$14)`,
		c.ID, c.Slug, c.Product, c.Difficulty, c.TitleEN, c.TitleBN, c.SummaryEN, c.SummaryBN, c.Position, c.Status, c.Source,
		c.PublishedAt, c.CreatedAt, c.UpdatedBy)
	return slugConflict(err)
}

func (store) updateCourse(ctx context.Context, tx pgx.Tx, c contracts.AcademyCourse) error {
	_, err := tx.Exec(ctx, `UPDATE edu.courses SET slug=$2, product=$3, difficulty=$4, title_en=$5, title_bn=$6, summary_en=$7,
		summary_bn=$8, position=$9, status=$10, source=$11, published_at=$12, updated_at=$13, updated_by=$14 WHERE id=$1`,
		c.ID, c.Slug, c.Product, c.Difficulty, c.TitleEN, c.TitleBN, c.SummaryEN, c.SummaryBN, c.Position, c.Status, c.Source,
		c.PublishedAt, c.UpdatedAt, c.UpdatedBy)
	return slugConflict(err)
}

func (store) insertLesson(ctx context.Context, tx pgx.Tx, l contracts.AcademyLesson) error {
	quiz, err := json.Marshal(l.Quiz)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO edu.lessons (id, course_id, slug, position, product, contexts, difficulty, title_en, title_bn,
		summary_en, summary_bn, body_en, body_bn, minutes, quiz, status, source, published_at, created_at, updated_at, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$19,$20)`,
		l.ID, l.CourseID, l.Slug, l.Position, l.Product, l.Contexts, l.Difficulty, l.TitleEN, l.TitleBN, l.SummaryEN, l.SummaryBN,
		l.BodyEN, l.BodyBN, l.Minutes, quiz, l.Status, l.Source, l.PublishedAt, l.CreatedAt, l.UpdatedBy)
	return slugConflict(err)
}

func (store) updateLesson(ctx context.Context, tx pgx.Tx, l contracts.AcademyLesson) error {
	quiz, err := json.Marshal(l.Quiz)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE edu.lessons SET slug=$2, position=$3, product=$4, contexts=$5, difficulty=$6, title_en=$7,
		title_bn=$8, summary_en=$9, summary_bn=$10, body_en=$11, body_bn=$12, minutes=$13, quiz=$14, status=$15, source=$16,
		published_at=$17, updated_at=$18, updated_by=$19 WHERE id=$1`,
		l.ID, l.Slug, l.Position, l.Product, l.Contexts, l.Difficulty, l.TitleEN, l.TitleBN, l.SummaryEN, l.SummaryBN, l.BodyEN,
		l.BodyBN, l.Minutes, quiz, l.Status, l.Source, l.PublishedAt, l.UpdatedAt, l.UpdatedBy)
	return slugConflict(err)
}

func slugConflict(err error) error {
	if err != nil && apperr.From(err).Status() == 409 {
		return apperr.Conflict("slug_taken", "another course or lesson already uses this slug")
	}
	return err
}

func (store) nextCoursePosition(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(position), 0) + 10 FROM edu.courses`).Scan(&n)
	return n, err
}

func (store) nextLessonPosition(ctx context.Context, tx pgx.Tx, courseID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT coalesce(max(position), 0) + 10 FROM edu.lessons WHERE course_id = $1`, courseID).Scan(&n)
	return n, err
}

// progressCount counts learners' progress rows on a lesson or on every lesson of a course (platform tx: all tenants).
func (store) progressCount(ctx context.Context, tx pgx.Tx, lessonID, courseID *uuid.UUID) (int, error) {
	var n int
	var err error
	if lessonID != nil {
		err = tx.QueryRow(ctx, `SELECT count(*) FROM edu.progress WHERE lesson_id = $1`, *lessonID).Scan(&n)
	} else {
		err = tx.QueryRow(ctx, `SELECT count(*) FROM edu.progress WHERE course_id = $1`, *courseID).Scan(&n)
	}
	return n, err
}

// --- starter state ---------------------------------------------------------------------------------------------

func (store) starterState(ctx context.Context, tx pgx.Tx) (int, *time.Time, error) {
	var v int
	var at *time.Time
	err := tx.QueryRow(ctx, `SELECT starter_version, starter_installed FROM edu.content_state WHERE id = 1`).Scan(&v, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	return v, at, err
}

func (store) setStarterState(ctx context.Context, tx pgx.Tx, version int, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO edu.content_state (id, starter_version, starter_installed, updated_at) VALUES (1, $1, $2, $2)
		ON CONFLICT (id) DO UPDATE SET starter_version = EXCLUDED.starter_version, starter_installed = EXCLUDED.starter_installed,
		updated_at = EXCLUDED.updated_at`, version, at)
	return err
}

// --- progress (workspace transactions) -------------------------------------------------------------------------

const progressCols = `lesson_id, course_id, status, started_at, completed_at, quiz_attempts, quiz_best_score, quiz_passed`

func scanProgress(row pgx.Row) (Progress, error) {
	var p Progress
	err := row.Scan(&p.LessonID, &p.CourseID, &p.Status, &p.StartedAt, &p.CompletedAt, &p.QuizAttempts, &p.QuizBestScore, &p.QuizPassed)
	return p, err
}

func (store) progress(ctx context.Context, tx pgx.Tx, userID, lessonID uuid.UUID) (*Progress, error) {
	p, err := scanProgress(tx.QueryRow(ctx, `SELECT `+progressCols+` FROM edu.progress WHERE user_id = $1 AND lesson_id = $2`, userID, lessonID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// userProgress returns every progress row of a user (RLS: this workspace only), most recently touched first.
func (store) userProgress(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (map[uuid.UUID]Progress, []uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT `+progressCols+` FROM edu.progress WHERE user_id = $1 ORDER BY updated_at DESC, id`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]Progress{}
	var recent []uuid.UUID
	for rows.Next() {
		p, err := scanProgress(rows)
		if err != nil {
			return nil, nil, err
		}
		out[p.LessonID] = p
		recent = append(recent, p.LessonID)
	}
	return out, recent, rows.Err()
}

// start records that a user opened a lesson (idempotent; touches updated_at for "recent").
func (store) start(ctx context.Context, tx pgx.Tx, id, tenantID, userID uuid.UUID, l contracts.AcademyLesson, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO edu.progress (id, tenant_id, user_id, lesson_id, course_id, status, started_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,'started',$6,$6,$6)
		ON CONFLICT (tenant_id, user_id, lesson_id) DO UPDATE SET updated_at = EXCLUDED.updated_at`,
		id, tenantID, userID, l.ID, l.CourseID, now)
	return err
}

// complete marks a lesson completed; it reports whether this call completed it (false: it already was). The
// UPDATE takes the row lock, so of two concurrent calls exactly one reports true (edu.lesson.completed once).
func (store) complete(ctx context.Context, tx pgx.Tx, id, tenantID, userID uuid.UUID, l contracts.AcademyLesson, now time.Time) (bool, error) {
	for range 2 {
		tag, err := tx.Exec(ctx, `UPDATE edu.progress SET status = 'completed', completed_at = $3, updated_at = $3
			WHERE user_id = $1 AND lesson_id = $2 AND status <> 'completed'`, userID, l.ID, now)
		if err != nil || tag.RowsAffected() == 1 {
			return err == nil, err
		}
		tag, err = tx.Exec(ctx, `INSERT INTO edu.progress (id, tenant_id, user_id, lesson_id, course_id, status, started_at, completed_at,
			created_at, updated_at) VALUES ($1,$2,$3,$4,$5,'completed',$6,$6,$6,$6) ON CONFLICT (tenant_id, user_id, lesson_id) DO NOTHING`,
			id, tenantID, userID, l.ID, l.CourseID, now)
		if err != nil || tag.RowsAffected() == 1 {
			return err == nil, err
		}
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM edu.progress WHERE user_id = $1 AND lesson_id = $2`, userID, l.ID).Scan(&status); err != nil {
			return false, err
		}
		if status == "completed" {
			_, err := tx.Exec(ctx, `UPDATE edu.progress SET updated_at = $3 WHERE user_id = $1 AND lesson_id = $2`, userID, l.ID, now)
			return false, err
		}
		// a concurrent start inserted the row between our UPDATE and INSERT: try the UPDATE again
	}
	return false, apperr.Conflict("progress_busy", "the lesson's progress changed concurrently; try again")
}

// recordQuiz stores an attempt and folds it into the progress row (best score, passed).
func (store) recordQuiz(ctx context.Context, tx pgx.Tx, attemptID, progressID, tenantID, userID uuid.UUID, l contracts.AcademyLesson,
	answers map[string]string, correct, total, score int, passed bool, now time.Time) error {
	raw, err := json.Marshal(answers)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO edu.quiz_attempts (id, tenant_id, user_id, lesson_id, answers, correct, total, score, passed, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, attemptID, tenantID, userID, l.ID, raw, correct, total, score, passed, now); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO edu.progress (id, tenant_id, user_id, lesson_id, course_id, status, started_at, quiz_attempts,
			quiz_best_score, quiz_passed, quiz_passed_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,'started',$6,1,$7,$8,CASE WHEN $8 THEN $6::timestamptz END,$6,$6)
		ON CONFLICT (tenant_id, user_id, lesson_id) DO UPDATE SET
		   quiz_attempts = edu.progress.quiz_attempts + 1,
		   quiz_best_score = greatest(coalesce(edu.progress.quiz_best_score, 0), EXCLUDED.quiz_best_score),
		   quiz_passed = edu.progress.quiz_passed OR EXCLUDED.quiz_passed,
		   quiz_passed_at = coalesce(edu.progress.quiz_passed_at, EXCLUDED.quiz_passed_at),
		   updated_at = EXCLUDED.updated_at`,
		progressID, tenantID, userID, l.ID, l.CourseID, now, score, passed)
	return err
}

// completedInCourse counts the user's completed lessons among the course's visible (published) lessons.
func (store) completedInCourse(ctx context.Context, tx pgx.Tx, userID, courseID uuid.UUID) (done, total int, err error) {
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM edu.progress p JOIN edu.lessons l ON l.id = p.lesson_id
		  WHERE p.user_id = $1 AND l.course_id = $2 AND p.status = 'completed'),
		(SELECT count(*) FROM edu.lessons l WHERE l.course_id = $2)`, userID, courseID).Scan(&done, &total)
	return done, total, err
}

// markCourseCompleted records a course completion once; it reports whether this call recorded it.
func (store) markCourseCompleted(ctx context.Context, tx pgx.Tx, tenantID, userID, courseID uuid.UUID, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO edu.course_completions (tenant_id, user_id, course_id, completed_at) VALUES ($1,$2,$3,$4)
		ON CONFLICT DO NOTHING`, tenantID, userID, courseID, now)
	return tag.RowsAffected() == 1, err
}

func (store) courseCompletions(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (map[uuid.UUID]time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT course_id, completed_at FROM edu.course_completions WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

func (store) touchDay(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, day time.Time, lessons int) error {
	_, err := tx.Exec(ctx, `INSERT INTO edu.activity_days (tenant_id, user_id, day, lessons) VALUES ($1,$2,$3,$4)
		ON CONFLICT (tenant_id, user_id, day) DO UPDATE SET lessons = edu.activity_days.lessons + EXCLUDED.lessons`,
		tenantID, userID, day, lessons)
	return err
}

func (store) activityDays(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT day FROM edu.activity_days WHERE user_id = $1 ORDER BY day`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var d time.Time
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (store) dismiss(ctx context.Context, tx pgx.Tx, tenantID, userID, lessonID uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO edu.tip_dismissals (tenant_id, user_id, lesson_id, dismissed_at) VALUES ($1,$2,$3,$4)
		ON CONFLICT DO NOTHING`, tenantID, userID, lessonID, now)
	return err
}

func (store) dismissed(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT lesson_id FROM edu.tip_dismissals WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ResetCounts reports what edu.reset_user_progress deleted.
type ResetCounts struct {
	UserID            uuid.UUID `json:"user_id"`
	Progress          int64     `json:"progress"`
	QuizAttempts      int64     `json:"quiz_attempts"`
	CourseCompletions int64     `json:"course_completions"`
	ActivityDays      int64     `json:"activity_days"`
	TipDismissals     int64     `json:"tip_dismissals"`
}

func (store) resetUser(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (ResetCounts, error) {
	out := ResetCounts{UserID: userID}
	for _, t := range []struct {
		table string
		n     *int64
	}{{"edu.quiz_attempts", &out.QuizAttempts}, {"edu.progress", &out.Progress}, {"edu.course_completions", &out.CourseCompletions},
		{"edu.activity_days", &out.ActivityDays}, {"edu.tip_dismissals", &out.TipDismissals}} {
		tag, err := tx.Exec(ctx, `DELETE FROM `+t.table+` WHERE user_id = $1`, userID)
		if err != nil {
			return out, err
		}
		*t.n = tag.RowsAffected()
	}
	return out, nil
}
