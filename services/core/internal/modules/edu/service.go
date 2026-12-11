package edu

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type service struct {
	d  *module.Deps
	st store

	lessonsCompleted *prometheus.CounterVec
	coursesCompleted *prometheus.CounterVec
	quizAttempts     *prometheus.CounterVec
	tipsServed       *prometheus.CounterVec
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	if d.Metrics != nil {
		s.lessonsCompleted = d.Metrics.Counter(ModuleID, "lessons_completed_total", "owlEDU lessons completed")
		s.coursesCompleted = d.Metrics.Counter(ModuleID, "courses_completed_total", "owlEDU courses completed")
		s.quizAttempts = d.Metrics.Counter(ModuleID, "quiz_attempts_total", "owlEDU quiz attempts", "result")
		s.tipsServed = d.Metrics.Counter(ModuleID, "tips_served_total", "owlEDU contextual tips served")
	}
	return s
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) Settings {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		s.d.Log.Warn("edu: settings unavailable, using defaults", "err", err)
		cfg = Settings{DefaultLanguage: "bn", ShowTips: true, QuizPassPercent: 60, AutoInstallStarter: true}
	}
	if cfg.QuizPassPercent < 50 || cfg.QuizPassPercent > 100 {
		cfg.QuizPassPercent = 60
	}
	return cfg
}

func (s *service) flag(ctx context.Context, tenantID uuid.UUID, key string) bool {
	return s.d.Flags == nil || s.d.Flags.Enabled(ctx, tenantID, key)
}

func (s *service) learnerSettings(ctx context.Context, tenantID uuid.UUID) LearnerSettings {
	cfg := s.settings(ctx, tenantID)
	ls := LearnerSettings{DefaultLanguage: cfg.DefaultLanguage, ShowTips: cfg.ShowTips,
		TipsEnabled: cfg.ShowTips && s.flag(ctx, tenantID, FlagTips), QuizzesEnabled: s.flag(ctx, tenantID, FlagQuizzes),
		QuizPassPercent: cfg.QuizPassPercent}
	ls.QuizRequired = cfg.RequireQuizPass && ls.QuizzesEnabled
	return ls
}

// location is the workspace's time zone (streak days); Asia/Dhaka when unknown.
func (s *service) location(ctx context.Context, tenantID uuid.UUID) *time.Location {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil && p.Timezone != "" {
			if loc, err := time.LoadLocation(p.Timezone); err == nil {
				return loc
			}
		}
	}
	if s.d.Platform != nil && s.d.Platform.Tenancy != nil {
		if t, err := s.d.Platform.Tenancy.GetTenant(ctx, tenantID); err == nil && t.Timezone != "" {
			if loc, err := time.LoadLocation(t.Timezone); err == nil {
				return loc
			}
		}
	}
	if loc, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return loc
	}
	return time.FixedZone("BDT", 6*3600)
}

func localDay(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// requireUser rejects credentials without a user (API keys): progress is personal.
func requireUser(userID uuid.UUID) error {
	if userID == uuid.Nil {
		return apperr.Forbidden("user_required", "learning progress belongs to a person: sign in as a user (API keys cannot learn)")
	}
	return nil
}

func lessonStatus(p *Progress) string {
	switch {
	case p == nil:
		return "not_started"
	case p.Status == "completed":
		return "completed"
	default:
		return "started"
	}
}

func summaryOf(l contracts.AcademyLesson, p *Progress) LessonSummary {
	return LessonSummary{ID: l.ID, Slug: l.Slug, Position: l.Position, Product: l.Product, Difficulty: l.Difficulty,
		TitleEN: l.TitleEN, TitleBN: l.TitleBN, SummaryEN: l.SummaryEN, SummaryBN: l.SummaryBN, Minutes: l.Minutes,
		HasQuiz: len(l.Quiz) > 0, Status: lessonStatus(p)}
}

func progPtr(m map[uuid.UUID]Progress, id uuid.UUID) *Progress {
	if p, ok := m[id]; ok {
		return &p
	}
	return nil
}

// courseView builds a member's view of a course from its visible lessons and the member's progress.
func courseView(c contracts.AcademyCourse, lessons []contracts.AcademyLesson, prog map[uuid.UUID]Progress, done map[uuid.UUID]time.Time) Course {
	v := Course{ID: c.ID, Slug: c.Slug, Product: c.Product, Difficulty: c.Difficulty, TitleEN: c.TitleEN, TitleBN: c.TitleBN,
		SummaryEN: c.SummaryEN, SummaryBN: c.SummaryBN, Position: c.Position, Lessons: len(lessons)}
	for _, l := range lessons {
		v.Minutes += l.Minutes
		if p, ok := prog[l.ID]; ok {
			v.Started++
			if p.Status == "completed" {
				v.Completed++
			}
		}
	}
	v.Percent = percent(v.Completed, v.Lessons)
	switch {
	case v.Lessons > 0 && v.Completed == v.Lessons:
		v.Status = "completed"
	case v.Started > 0:
		v.Status = "in_progress"
	default:
		v.Status = "not_started"
	}
	if at, ok := done[c.ID]; ok {
		v.CompletedAt = &at
	}
	return v
}

// catalog loads the visible courses and lessons (published only: workspace transaction).
func (s *service) catalog(ctx context.Context, tx pgx.Tx) ([]contracts.AcademyCourse, map[uuid.UUID][]contracts.AcademyLesson, error) {
	courses, err := s.st.listCourses(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	lessons, err := s.st.allLessons(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	by := map[uuid.UUID][]contracts.AcademyLesson{}
	for _, l := range lessons {
		by[l.CourseID] = append(by[l.CourseID], l)
	}
	return courses, by, nil
}

// --- workspace use-cases ---------------------------------------------------------------------------------------

// Courses lists the published courses with the member's progress.
func (s *service) Courses(ctx context.Context, tenantID, userID uuid.UUID) ([]Course, error) {
	var out []Course
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		courses, by, err := s.catalog(ctx, tx)
		if err != nil {
			return err
		}
		prog, _, err := s.st.userProgress(ctx, tx, userID)
		if err != nil {
			return err
		}
		done, err := s.st.courseCompletions(ctx, tx, userID)
		if err != nil {
			return err
		}
		out = make([]Course, 0, len(courses))
		for _, c := range courses {
			if len(by[c.ID]) == 0 {
				continue // a published course without published lessons is not shown
			}
			out = append(out, courseView(c, by[c.ID], prog, done))
		}
		return nil
	})
	return out, err
}

// Course returns one published course with its lessons.
func (s *service) Course(ctx context.Context, tenantID, userID uuid.UUID, ref string) (CourseDetail, error) {
	var out CourseDetail
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.course(ctx, tx, ref)
		if err != nil {
			return err
		}
		lessons, err := s.st.lessonsOfCourse(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		if len(lessons) == 0 {
			return apperr.NotFound("course", ref)
		}
		prog, _, err := s.st.userProgress(ctx, tx, userID)
		if err != nil {
			return err
		}
		done, err := s.st.courseCompletions(ctx, tx, userID)
		if err != nil {
			return err
		}
		out = CourseDetail{Course: courseView(c, lessons, prog, done), LessonList: make([]LessonSummary, len(lessons))}
		for i, l := range lessons {
			out.LessonList[i] = summaryOf(l, progPtr(prog, l.ID))
		}
		return nil
	})
	return out, err
}

func (s *service) lessonView(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, l contracts.AcademyLesson) (Lesson, error) {
	c, err := s.st.course(ctx, tx, l.CourseID.String())
	if err != nil {
		return Lesson{}, err
	}
	siblings, err := s.st.lessonsOfCourse(ctx, tx, l.CourseID)
	if err != nil {
		return Lesson{}, err
	}
	p, err := s.st.progress(ctx, tx, userID, l.ID)
	if err != nil {
		return Lesson{}, err
	}
	v := Lesson{LessonSummary: summaryOf(l, p), CourseID: c.ID, CourseSlug: c.Slug, Contexts: l.Contexts, BodyEN: l.BodyEN,
		BodyBN: l.BodyBN, Quiz: []QuizQuestion{}, Progress: p}
	if s.flag(ctx, tenantID, FlagQuizzes) {
		v.Quiz = publicQuiz(l.Quiz)
	} else {
		v.HasQuiz = false
	}
	for i, sib := range siblings {
		if sib.ID != l.ID {
			continue
		}
		if i > 0 {
			id := siblings[i-1].ID
			v.PrevLessonID = &id
		}
		if i+1 < len(siblings) {
			id := siblings[i+1].ID
			v.NextLessonID = &id
		}
	}
	return v, nil
}

// Lesson returns one published lesson with its body, its quiz (no answers) and the member's progress.
func (s *service) Lesson(ctx context.Context, tenantID, userID uuid.UUID, ref string) (Lesson, error) {
	var out Lesson
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.lesson(ctx, tx, ref)
		if err != nil {
			return err
		}
		out, err = s.lessonView(ctx, tx, tenantID, userID, l)
		return err
	})
	return out, err
}

// Start records that the member opened a lesson (idempotent) and counts today as a learning day.
func (s *service) Start(ctx context.Context, tenantID, userID uuid.UUID, ref string) (Progress, error) {
	if err := requireUser(userID); err != nil {
		return Progress{}, err
	}
	loc := s.location(ctx, tenantID)
	var out Progress
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.lesson(ctx, tx, ref)
		if err != nil {
			return err
		}
		now := s.now()
		if err := s.st.start(ctx, tx, ids.New(), tenantID, userID, l, now); err != nil {
			return err
		}
		if err := s.st.touchDay(ctx, tx, tenantID, userID, localDay(now, loc), 0); err != nil {
			return err
		}
		p, err := s.st.progress(ctx, tx, userID, l.ID)
		if err != nil || p == nil {
			return err
		}
		out = *p
		return nil
	})
	return out, err
}

// completeTx completes a lesson inside tx and publishes edu.lesson.completed / edu.course.completed exactly once.
func (s *service) completeTx(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, l contracts.AcademyLesson, quizPassed bool,
	loc *time.Location) (completedNow, courseNow bool, err error) {
	now := s.now()
	completedNow, err = s.st.complete(ctx, tx, ids.New(), tenantID, userID, l, now)
	if err != nil || !completedNow {
		return completedNow, false, err
	}
	if err := s.st.touchDay(ctx, tx, tenantID, userID, localDay(now, loc), 1); err != nil {
		return false, false, err
	}
	c, err := s.st.course(ctx, tx, l.CourseID.String())
	if err != nil {
		return false, false, err
	}
	if err := s.publish(ctx, tx, tenantID, EventLessonCompleted, l.ID.String(), LessonCompletedEvent{
		UserID: userID, LessonID: l.ID, LessonSlug: l.Slug, CourseID: c.ID, CourseSlug: c.Slug, Product: l.Product,
		Minutes: l.Minutes, QuizPassed: quizPassed, CompletedAt: now}); err != nil {
		return false, false, err
	}
	done, total, err := s.st.completedInCourse(ctx, tx, userID, c.ID)
	if err != nil {
		return false, false, err
	}
	if total > 0 && done >= total {
		courseNow, err = s.st.markCourseCompleted(ctx, tx, tenantID, userID, c.ID, now)
		if err != nil {
			return false, false, err
		}
		if courseNow {
			if err := s.publish(ctx, tx, tenantID, EventCourseCompleted, c.ID.String(), CourseCompletedEvent{
				UserID: userID, CourseID: c.ID, CourseSlug: c.Slug, Product: c.Product, Lessons: total, CompletedAt: now}); err != nil {
				return false, false, err
			}
		}
	}
	return completedNow, courseNow, nil
}

// Complete marks a lesson completed (idempotent: a second call reports already_completed and publishes nothing).
func (s *service) Complete(ctx context.Context, tenantID, userID uuid.UUID, ref string) (CompleteResult, error) {
	if err := requireUser(userID); err != nil {
		return CompleteResult{}, err
	}
	loc := s.location(ctx, tenantID)
	requireQuiz := s.settings(ctx, tenantID).RequireQuizPass && s.flag(ctx, tenantID, FlagQuizzes)
	var out CompleteResult
	var lessonNow, courseNow bool
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.lesson(ctx, tx, ref)
		if err != nil {
			return err
		}
		prev, err := s.st.progress(ctx, tx, userID, l.ID)
		if err != nil {
			return err
		}
		passed := prev != nil && prev.QuizPassed
		// B-10: a lesson with a quiz is completed by passing the quiz (a completion already recorded stays)
		if len(l.Quiz) > 0 && !passed && (prev == nil || prev.CompletedAt == nil) && requireQuiz {
			return apperr.Conflict(CodeQuizRequired, "pass this lesson's quiz to complete it").WithMeta("lesson", l.Slug)
		}
		lessonNow, courseNow, err = s.completeTx(ctx, tx, tenantID, userID, l, passed, loc)
		if err != nil {
			return err
		}
		p, err := s.st.progress(ctx, tx, userID, l.ID)
		if err != nil || p == nil {
			return err
		}
		out = CompleteResult{Progress: *p, CourseCompleted: courseNow, AlreadyDone: !lessonNow}
		return nil
	})
	if err == nil {
		if lessonNow {
			inc(s.lessonsCompleted)
		}
		if courseNow {
			inc(s.coursesCompleted)
		}
	}
	return out, err
}

// Quiz grades a quiz attempt server-side; a pass completes the lesson.
func (s *service) Quiz(ctx context.Context, tenantID, userID uuid.UUID, ref string, answers map[string]string) (QuizResult, error) {
	if err := requireUser(userID); err != nil {
		return QuizResult{}, err
	}
	if !s.flag(ctx, tenantID, FlagQuizzes) {
		return QuizResult{}, apperr.Forbidden("quizzes_disabled", "lesson quizzes are switched off for this workspace (flag edu.quizzes)")
	}
	cfg := s.settings(ctx, tenantID)
	loc := s.location(ctx, tenantID)
	var out QuizResult
	var lessonNow, courseNow bool
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.lesson(ctx, tx, ref)
		if err != nil {
			return err
		}
		correct, score, passed, results, err := gradeQuiz(l.Quiz, answers, cfg.QuizPassPercent)
		if err != nil {
			return err
		}
		now := s.now()
		if err := s.st.recordQuiz(ctx, tx, ids.New(), ids.New(), tenantID, userID, l, answers, correct, len(l.Quiz), score, passed, now); err != nil {
			return err
		}
		if err := s.st.touchDay(ctx, tx, tenantID, userID, localDay(now, loc), 0); err != nil {
			return err
		}
		if passed {
			if lessonNow, courseNow, err = s.completeTx(ctx, tx, tenantID, userID, l, true, loc); err != nil {
				return err
			}
		}
		p, err := s.st.progress(ctx, tx, userID, l.ID)
		if err != nil {
			return err
		}
		out = QuizResult{LessonID: l.ID, Correct: correct, Total: len(l.Quiz), Score: score, PassPercent: cfg.QuizPassPercent,
			Passed: passed, Questions: results, LessonCompleted: lessonNow, CourseCompleted: courseNow}
		if p != nil {
			out.Progress = *p
		}
		return nil
	})
	if err == nil {
		inc(s.quizAttempts, map[bool]string{true: "passed", false: "failed"}[out.Passed])
		if lessonNow {
			inc(s.lessonsCompleted)
		}
		if courseNow {
			inc(s.coursesCompleted)
		}
	}
	return out, err
}

// Summary is the member's learning summary: totals, streak, per-course progress, recent and next lessons.
func (s *service) Summary(ctx context.Context, tenantID, userID uuid.UUID) (Summary, error) {
	loc := s.location(ctx, tenantID)
	out := Summary{UserID: userID, Courses: []Course{}, Recent: []LessonSummary{}, Settings: s.learnerSettings(ctx, tenantID)}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		courses, by, err := s.catalog(ctx, tx)
		if err != nil {
			return err
		}
		prog, recent, err := s.st.userProgress(ctx, tx, userID)
		if err != nil {
			return err
		}
		done, err := s.st.courseCompletions(ctx, tx, userID)
		if err != nil {
			return err
		}
		days, err := s.st.activityDays(ctx, tx, userID)
		if err != nil {
			return err
		}
		lessonByID := map[uuid.UUID]contracts.AcademyLesson{}
		for _, c := range courses {
			ls := by[c.ID]
			if len(ls) == 0 {
				continue
			}
			v := courseView(c, ls, prog, done)
			out.Courses = append(out.Courses, v)
			out.CoursesTotal++
			if v.Status == "completed" {
				out.CoursesCompleted++
			}
			for _, l := range ls {
				lessonByID[l.ID] = l
				out.LessonsTotal++
				if p, ok := prog[l.ID]; ok {
					out.LessonsStarted++
					if p.Status == "completed" {
						out.LessonsCompleted++
						out.MinutesLearned += l.Minutes
					}
					if p.QuizPassed {
						out.QuizzesPassed++
					}
				}
			}
		}
		for _, id := range recent {
			if l, ok := lessonByID[id]; ok && len(out.Recent) < 5 {
				out.Recent = append(out.Recent, summaryOf(l, progPtr(prog, id)))
			}
		}
		out.Next = nextLesson(courses, by, prog)
		cur, longest, last := computeStreak(days, localDay(s.now(), loc))
		out.Streak = Streak{Current: cur, Longest: longest, Timezone: loc.String()}
		if last != nil {
			d := last.Format(time.DateOnly)
			out.Streak.LastDay = &d
			out.Streak.ActiveToday = last.Equal(localDay(s.now(), loc))
		}
		return nil
	})
	return out, err
}

// nextLesson suggests where to continue: the first unfinished lesson of a course in progress, else the first
// lesson of the first course not started.
func nextLesson(courses []contracts.AcademyCourse, by map[uuid.UUID][]contracts.AcademyLesson, prog map[uuid.UUID]Progress) *LessonSummary {
	var fresh *LessonSummary
	for _, c := range courses {
		ls := by[c.ID]
		started := slices.ContainsFunc(ls, func(l contracts.AcademyLesson) bool { _, ok := prog[l.ID]; return ok })
		for _, l := range ls {
			p, ok := prog[l.ID]
			if ok && p.Status == "completed" {
				continue
			}
			sum := summaryOf(l, progPtr(prog, l.ID))
			if started {
				return &sum
			}
			if fresh == nil && !ok {
				fresh = &sum
			}
			break
		}
	}
	return fresh
}

// Tips returns 1-3 unread lessons for a product screen (contextual tips). Empty when tips are off.
func (s *service) Tips(ctx context.Context, tenantID, userID uuid.UUID, product, context string, limit int) (Tips, error) {
	product, context = strings.ToLower(strings.TrimSpace(product)), strings.ToLower(strings.TrimSpace(context))
	var fes []apperr.FieldError
	if product != "" && !slices.Contains(products, product) {
		fes = append(fes, apperr.Field("product", "invalid", "one of "+strings.Join(products, ", ")))
	}
	if context != "" && !contextRe.MatchString(context) {
		fes = append(fes, apperr.Field("context", "invalid", "lowercase letters, digits and underscores"))
	}
	if limit == 0 {
		limit = maxTips
	}
	if limit < 1 || limit > maxTips {
		fes = append(fes, apperr.Field("limit", "out_of_range", "1 to 3"))
	}
	if len(fes) > 0 {
		return Tips{}, apperr.Invalid("invalid tips query", fes...)
	}
	out := Tips{Product: product, Context: context, Data: []LessonSummary{}}
	ls := s.learnerSettings(ctx, tenantID)
	if !ls.TipsEnabled {
		return out, nil
	}
	out.Enabled = true
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		courses, by, err := s.catalog(ctx, tx)
		if err != nil {
			return err
		}
		prog, _, err := s.st.userProgress(ctx, tx, userID)
		if err != nil {
			return err
		}
		gone, err := s.st.dismissed(ctx, tx, userID)
		if err != nil {
			return err
		}
		var cands []tipCandidate
		for ci, c := range courses {
			for _, l := range by[c.ID] {
				_, seen := prog[l.ID]
				cands = append(cands, tipCandidate{Summary: summaryOf(l, progPtr(prog, l.ID)), Contexts: l.Contexts, CoursePosition: ci,
					Seen: seen || gone[l.ID]})
			}
		}
		out.Data = rankTips(cands, product, context, limit)
		return nil
	})
	if err == nil && len(out.Data) > 0 {
		inc(s.tipsServed)
	}
	return out, err
}

// DismissTip hides a lesson from the member's contextual tips (it stays in the academy).
func (s *service) DismissTip(ctx context.Context, tenantID, userID uuid.UUID, ref string) error {
	if err := requireUser(userID); err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.lesson(ctx, tx, ref)
		if err != nil {
			return err
		}
		return s.st.dismiss(ctx, tx, tenantID, userID, l.ID, s.now())
	})
}

// ResetUser deletes one member's learning history in a workspace (ops action, audited by the platform and here).
func (s *service) ResetUser(ctx context.Context, tenantID, userID uuid.UUID) (ResetCounts, error) {
	var out ResetCounts
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.resetUser(ctx, tx, userID); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(&tenantID, "edu.progress.reset", "edu.progress", userID.String(), nil, out))
	})
	return out, err
}

// publish writes an outbox event inside tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}
