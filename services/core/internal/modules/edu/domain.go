package edu

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ModuleID is the module id (schema, URL prefix, event and permission namespace).
const ModuleID = "edu"

// Permissions. edu.read ends in ".read", so every workspace role (viewer included) holds it: every member can
// learn and keeps their own progress. edu.manage is the authoring permission of the Owletly team; workspace roles
// that happen to hold it (owner, admin) gain nothing, because authoring exists only on /ops/v1/edu (platform
// administrators, ops permission ops.edu.manage).
const (
	PermRead   = "edu.read"
	PermManage = "edu.manage"
)

// Flags.
const (
	FlagTips    = "edu.tips"    // contextual tips (GET /v1/edu/tips)
	FlagQuizzes = "edu.quizzes" // lesson quizzes (shown and graded)
)

// Actions.
const (
	ActionReseed        = "edu.reseed_starter_content"
	ActionResetProgress = "edu.reset_user_progress"
)

// Events.
const (
	EventLessonCompleted = "edu.lesson.completed"
	EventCourseCompleted = "edu.course.completed"
)

// Products a course or lesson can be tagged with (the Owletly family, plus payments for the parent's payment rails).
var products = []string{"owletly", "erp", "keeper", "live", "edu", "xr", "payments"}

// Difficulties.
var difficulties = []string{"beginner", "intermediate", "advanced"}

var (
	slugRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,79}$`)
	contextRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	quizIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// Limits.
const (
	maxContexts      = 12
	maxQuizQuestions = 10
	maxQuizOptions   = 6
	maxBody          = 40000
	maxTips          = 3
)

// --- workspace-facing views ------------------------------------------------------------------------------------

// Course is a published course as a workspace member sees it, with their progress.
type Course struct {
	ID         uuid.UUID `json:"id"`
	Slug       string    `json:"slug"`
	Product    string    `json:"product" ts:"EduProduct"`
	Difficulty string    `json:"difficulty" ts:"Difficulty"`
	TitleEN    string    `json:"title_en"`
	TitleBN    string    `json:"title_bn"`
	SummaryEN  string    `json:"summary_en"`
	SummaryBN  string    `json:"summary_bn"`
	Position   int       `json:"position"`
	Lessons    int       `json:"lessons"`
	Minutes    int       `json:"minutes"`
	Completed  int       `json:"completed"` // lessons this user completed
	Started    int       `json:"started"`   // lessons this user started (completed included)
	Percent    int       `json:"percent"`
	Status     string    `json:"status" ts:"CourseStatus"` // not_started | in_progress | completed (this user's)
	// CompletedAt is set once the user completed every lesson.
	CompletedAt *time.Time `json:"completed_at"`
}

// LessonSummary is a lesson row inside a course (no body).
type LessonSummary struct {
	ID         uuid.UUID `json:"id"`
	Slug       string    `json:"slug"`
	Position   int       `json:"position"`
	Product    string    `json:"product" ts:"EduProduct"`
	Difficulty string    `json:"difficulty" ts:"Difficulty"`
	TitleEN    string    `json:"title_en"`
	TitleBN    string    `json:"title_bn"`
	SummaryEN  string    `json:"summary_en"`
	SummaryBN  string    `json:"summary_bn"`
	Minutes    int       `json:"minutes"`
	HasQuiz    bool      `json:"has_quiz"`
	Status     string    `json:"status" ts:"LessonStatus"` // not_started | started | completed (this user's)
}

// CourseDetail is a course with its published lessons.
type CourseDetail struct {
	Course
	LessonList []LessonSummary `json:"lesson_list"`
}

// QuizQuestion is a question without its answer key.
type QuizQuestion struct {
	ID       string                        `json:"id"`
	PromptEN string                        `json:"prompt_en"`
	PromptBN string                        `json:"prompt_bn"`
	Options  []contracts.AcademyQuizOption `json:"options"`
}

// Lesson is a published lesson with its body (markdown, both languages) and this user's progress.
type Lesson struct {
	LessonSummary
	CourseID     uuid.UUID      `json:"course_id"`
	CourseSlug   string         `json:"course_slug"`
	Contexts     []string       `json:"contexts"`
	BodyEN       string         `json:"body_en"`
	BodyBN       string         `json:"body_bn"`
	Quiz         []QuizQuestion `json:"quiz"` // empty when the lesson has none or quizzes are switched off
	Progress     *Progress      `json:"progress"`
	PrevLessonID *uuid.UUID     `json:"prev_lesson_id"`
	NextLessonID *uuid.UUID     `json:"next_lesson_id"`
}

// Progress is one user's progress on one lesson.
type Progress struct {
	LessonID      uuid.UUID  `json:"lesson_id"`
	CourseID      uuid.UUID  `json:"course_id"`
	Status        string     `json:"status" ts:"'completed' | 'started'"` // started | completed
	StartedAt     time.Time  `json:"started_at"`
	CompletedAt   *time.Time `json:"completed_at"`
	QuizAttempts  int        `json:"quiz_attempts"`
	QuizBestScore *int       `json:"quiz_best_score"`
	QuizPassed    bool       `json:"quiz_passed"`
}

// QuizResult is the server-side grading of one attempt.
type QuizResult struct {
	LessonID        uuid.UUID        `json:"lesson_id"`
	Correct         int              `json:"correct"`
	Total           int              `json:"total"`
	Score           int              `json:"score"` // percent
	PassPercent     int              `json:"pass_percent"`
	Passed          bool             `json:"passed"`
	Questions       []QuestionResult `json:"questions"`
	LessonCompleted bool             `json:"lesson_completed"` // this attempt completed the lesson
	CourseCompleted bool             `json:"course_completed"` // … and with it the course
	Progress        Progress         `json:"progress"`
}

// QuestionResult is one graded question (the correct option and the explanation are revealed after answering).
type QuestionResult struct {
	ID            string `json:"id"`
	Chosen        string `json:"chosen"`
	Correct       bool   `json:"correct"`
	CorrectOption string `json:"correct_option"`
	ExplainEN     string `json:"explain_en"`
	ExplainBN     string `json:"explain_bn"`
}

// CompleteResult is returned when a lesson is marked complete.
type CompleteResult struct {
	Progress        Progress `json:"progress"`
	CourseCompleted bool     `json:"course_completed"`
	AlreadyDone     bool     `json:"already_completed"`
}

// Summary is one user's learning summary in the workspace.
type Summary struct {
	UserID           uuid.UUID       `json:"user_id"`
	LessonsStarted   int             `json:"lessons_started"`
	LessonsCompleted int             `json:"lessons_completed"`
	LessonsTotal     int             `json:"lessons_total"`
	CoursesCompleted int             `json:"courses_completed"`
	CoursesTotal     int             `json:"courses_total"`
	MinutesLearned   int             `json:"minutes_learned"`
	QuizzesPassed    int             `json:"quizzes_passed"`
	Streak           Streak          `json:"streak"`
	Courses          []Course        `json:"courses"`
	Recent           []LessonSummary `json:"recent"`         // last touched lessons
	Next             *LessonSummary  `json:"next,omitempty"` // suggested next lesson
	Settings         LearnerSettings `json:"settings"`
}

// Streak counts consecutive learning days in the workspace's time zone.
type Streak struct {
	Current     int     `json:"current"`
	Longest     int     `json:"longest"`
	LastDay     *string `json:"last_day"` // YYYY-MM-DD
	ActiveToday bool    `json:"active_today"`
	Timezone    string  `json:"timezone"`
}

// LearnerSettings are the workspace settings a learner's UI needs.
type LearnerSettings struct {
	DefaultLanguage string `json:"default_language" ts:"EduLanguage"`
	ShowTips        bool   `json:"show_tips"`
	TipsEnabled     bool   `json:"tips_enabled"`    // show_tips AND flag edu.tips
	QuizzesEnabled  bool   `json:"quizzes_enabled"` // flag edu.quizzes
	QuizPassPercent int    `json:"quiz_pass_percent"`
	// QuizRequired: a lesson with a quiz completes only by passing it (setting require_quiz_pass AND flag edu.quizzes;
	// B-10). Added 2026-12-07.
	QuizRequired bool `json:"quiz_required" ts:"?"`
}

// CodeQuizRequired is the 409 refusing to complete a lesson whose quiz has not been passed (B-10).
const CodeQuizRequired = "quiz_required"

// Tips is the contextual tips answer.
type Tips struct {
	Enabled bool            `json:"enabled"`
	Product string          `json:"product,omitempty" ts:"'edu' | 'erp' | 'keeper' | 'live' | 'owletly' | 'payments' | 'xr'"`
	Context string          `json:"context,omitempty"`
	Data    []LessonSummary `json:"data"`
}

// --- validation ------------------------------------------------------------------------------------------------

func checkText(fes *[]apperr.FieldError, field, v string, minLen, maxLen int) {
	n := utf8.RuneCountInString(v)
	switch {
	case n < minLen && minLen > 0 && n == 0:
		*fes = append(*fes, apperr.Field(field, "required", field+" is required"))
	case n < minLen:
		*fes = append(*fes, apperr.Field(field, "too_short", fmt.Sprintf("%s needs at least %d characters", field, minLen)))
	case n > maxLen:
		*fes = append(*fes, apperr.Field(field, "too_long", fmt.Sprintf("%s is longer than %d characters", field, maxLen)))
	}
}

func checkEnum(fes *[]apperr.FieldError, field, v string, allowed []string) {
	if !slices.Contains(allowed, v) {
		*fes = append(*fes, apperr.Field(field, "invalid", fmt.Sprintf("%s must be one of %s", field, strings.Join(allowed, ", "))))
	}
}

// applyCourse merges in into c (create: c is zero) and validates the result.
func applyCourse(c *contracts.AcademyCourse, in contracts.AcademyCourseInput, create bool) error {
	var fes []apperr.FieldError
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	if create {
		for field, v := range map[string]*string{"slug": in.Slug, "product": in.Product, "title_en": in.TitleEN, "title_bn": in.TitleBN} {
			if v == nil || strings.TrimSpace(*v) == "" {
				fes = append(fes, apperr.Field(field, "required", field+" is required"))
			}
		}
		if len(fes) > 0 {
			sort.Slice(fes, func(i, j int) bool { return fes[i].Field < fes[j].Field })
			return apperr.Invalid("invalid course", fes...)
		}
		c.Difficulty, c.Status = "beginner", contracts.AcademyDraft
	}
	set(&c.Slug, in.Slug)
	set(&c.Product, in.Product)
	set(&c.Difficulty, in.Difficulty)
	set(&c.TitleEN, in.TitleEN)
	set(&c.TitleBN, in.TitleBN)
	set(&c.SummaryEN, in.SummaryEN)
	set(&c.SummaryBN, in.SummaryBN)
	set(&c.Status, in.Status)
	if !slugRe.MatchString(c.Slug) {
		fes = append(fes, apperr.Field("slug", "invalid", "lowercase letters, digits and dashes (2-80 characters)"))
	}
	checkEnum(&fes, "product", c.Product, products)
	checkEnum(&fes, "difficulty", c.Difficulty, difficulties)
	checkEnum(&fes, "status", c.Status, []string{contracts.AcademyDraft, contracts.AcademyPublished})
	checkText(&fes, "title_en", c.TitleEN, 1, 160)
	checkText(&fes, "title_bn", c.TitleBN, 1, 160)
	checkText(&fes, "summary_en", c.SummaryEN, 0, 600)
	checkText(&fes, "summary_bn", c.SummaryBN, 0, 600)
	if len(fes) > 0 {
		return apperr.Invalid("invalid course", fes...)
	}
	return nil
}

// applyLesson merges in into l (create: l carries only the course defaults) and validates the result.
func applyLesson(l *contracts.AcademyLesson, in contracts.AcademyLessonInput, create bool) error {
	var fes []apperr.FieldError
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	if create {
		req := map[string]*string{"slug": in.Slug, "title_en": in.TitleEN, "title_bn": in.TitleBN, "body_en": in.BodyEN, "body_bn": in.BodyBN}
		for field, v := range req {
			if v == nil || strings.TrimSpace(*v) == "" {
				fes = append(fes, apperr.Field(field, "required", field+" is required"))
			}
		}
		if in.Minutes == nil {
			fes = append(fes, apperr.Field("minutes", "required", "minutes is required"))
		}
		if len(fes) > 0 {
			sort.Slice(fes, func(i, j int) bool { return fes[i].Field < fes[j].Field })
			return apperr.Invalid("invalid lesson", fes...)
		}
		if l.Difficulty == "" {
			l.Difficulty = "beginner"
		}
		l.Status = contracts.AcademyDraft
		l.Contexts, l.Quiz = []string{}, []contracts.AcademyQuizQuestion{}
	}
	set(&l.Slug, in.Slug)
	set(&l.Product, in.Product)
	set(&l.Difficulty, in.Difficulty)
	set(&l.TitleEN, in.TitleEN)
	set(&l.TitleBN, in.TitleBN)
	set(&l.SummaryEN, in.SummaryEN)
	set(&l.SummaryBN, in.SummaryBN)
	set(&l.BodyEN, in.BodyEN)
	set(&l.BodyBN, in.BodyBN)
	set(&l.Status, in.Status)
	if in.Minutes != nil {
		l.Minutes = *in.Minutes
	}
	if in.Contexts != nil {
		l.Contexts = normContexts(*in.Contexts)
	}
	if in.Quiz != nil {
		l.Quiz = normQuiz(*in.Quiz)
	}
	if !slugRe.MatchString(l.Slug) {
		fes = append(fes, apperr.Field("slug", "invalid", "lowercase letters, digits and dashes (2-80 characters)"))
	}
	checkEnum(&fes, "product", l.Product, products)
	checkEnum(&fes, "difficulty", l.Difficulty, difficulties)
	checkEnum(&fes, "status", l.Status, []string{contracts.AcademyDraft, contracts.AcademyPublished})
	checkText(&fes, "title_en", l.TitleEN, 1, 160)
	checkText(&fes, "title_bn", l.TitleBN, 1, 160)
	checkText(&fes, "summary_en", l.SummaryEN, 0, 600)
	checkText(&fes, "summary_bn", l.SummaryBN, 0, 600)
	checkText(&fes, "body_en", l.BodyEN, 1, maxBody)
	checkText(&fes, "body_bn", l.BodyBN, 1, maxBody)
	if l.Minutes < 1 || l.Minutes > 120 {
		fes = append(fes, apperr.Field("minutes", "out_of_range", "minutes must be between 1 and 120"))
	}
	if len(l.Contexts) > maxContexts {
		fes = append(fes, apperr.Field("contexts", "too_many", fmt.Sprintf("at most %d contexts", maxContexts)))
	}
	for i, c := range l.Contexts {
		if !contextRe.MatchString(c) {
			fes = append(fes, apperr.Field(fmt.Sprintf("contexts[%d]", i), "invalid", "lowercase letters, digits and underscores"))
		}
	}
	fes = append(fes, validateQuiz(l.Quiz)...)
	if len(fes) > 0 {
		return apperr.Invalid("invalid lesson", fes...)
	}
	return nil
}

func normContexts(in []string) []string {
	out := make([]string, 0, len(in))
	for _, c := range in {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

func normQuiz(in []contracts.AcademyQuizQuestion) []contracts.AcademyQuizQuestion {
	out := make([]contracts.AcademyQuizQuestion, len(in))
	for i, q := range in {
		q.ID, q.Answer = strings.TrimSpace(q.ID), strings.TrimSpace(q.Answer)
		q.PromptEN, q.PromptBN = strings.TrimSpace(q.PromptEN), strings.TrimSpace(q.PromptBN)
		q.ExplainEN, q.ExplainBN = strings.TrimSpace(q.ExplainEN), strings.TrimSpace(q.ExplainBN)
		opts := make([]contracts.AcademyQuizOption, len(q.Options))
		for j, o := range q.Options {
			opts[j] = contracts.AcademyQuizOption{ID: strings.TrimSpace(o.ID), TextEN: strings.TrimSpace(o.TextEN), TextBN: strings.TrimSpace(o.TextBN)}
		}
		q.Options = opts
		out[i] = q
	}
	return out
}

// validateQuiz checks a quiz: unique ids, 2-6 options with unique ids, an answer that is one of them, both languages.
func validateQuiz(quiz []contracts.AcademyQuizQuestion) []apperr.FieldError {
	var fes []apperr.FieldError
	if len(quiz) > maxQuizQuestions {
		return []apperr.FieldError{apperr.Field("quiz", "too_many", fmt.Sprintf("at most %d questions", maxQuizQuestions))}
	}
	seen := map[string]bool{}
	for i, q := range quiz {
		f := fmt.Sprintf("quiz[%d]", i)
		if !quizIDRe.MatchString(q.ID) {
			fes = append(fes, apperr.Field(f+".id", "invalid", "lowercase id (letters, digits, - and _)"))
		} else if seen[q.ID] {
			fes = append(fes, apperr.Field(f+".id", "duplicate", "question ids must be unique"))
		}
		seen[q.ID] = true
		checkText(&fes, f+".prompt_en", q.PromptEN, 1, 400)
		checkText(&fes, f+".prompt_bn", q.PromptBN, 1, 400)
		checkText(&fes, f+".explain_en", q.ExplainEN, 0, 600)
		checkText(&fes, f+".explain_bn", q.ExplainBN, 0, 600)
		if len(q.Options) < 2 || len(q.Options) > maxQuizOptions {
			fes = append(fes, apperr.Field(f+".options", "count", fmt.Sprintf("2 to %d options", maxQuizOptions)))
			continue
		}
		optSeen := map[string]bool{}
		for j, o := range q.Options {
			of := fmt.Sprintf("%s.options[%d]", f, j)
			if !quizIDRe.MatchString(o.ID) {
				fes = append(fes, apperr.Field(of+".id", "invalid", "lowercase id (letters, digits, - and _)"))
			} else if optSeen[o.ID] {
				fes = append(fes, apperr.Field(of+".id", "duplicate", "option ids must be unique within a question"))
			}
			optSeen[o.ID] = true
			checkText(&fes, of+".text_en", o.TextEN, 1, 200)
			checkText(&fes, of+".text_bn", o.TextBN, 1, 200)
		}
		if !optSeen[q.Answer] {
			fes = append(fes, apperr.Field(f+".answer", "invalid", "the answer must be one of the option ids"))
		}
	}
	return fes
}

// --- quiz grading ----------------------------------------------------------------------------------------------

// publicQuiz strips the answer keys and explanations.
func publicQuiz(quiz []contracts.AcademyQuizQuestion) []QuizQuestion {
	out := make([]QuizQuestion, len(quiz))
	for i, q := range quiz {
		out[i] = QuizQuestion{ID: q.ID, PromptEN: q.PromptEN, PromptBN: q.PromptBN, Options: q.Options}
	}
	return out
}

// gradeQuiz grades answers (question id → option id). Every question must be answered with one of its options.
func gradeQuiz(quiz []contracts.AcademyQuizQuestion, answers map[string]string, passPercent int) (correct, score int, passed bool,
	results []QuestionResult, err error) {
	if len(quiz) == 0 {
		return 0, 0, false, nil, apperr.Unprocessable("no_quiz", "this lesson has no quiz")
	}
	var fes []apperr.FieldError
	for k := range answers {
		if !slices.ContainsFunc(quiz, func(q contracts.AcademyQuizQuestion) bool { return q.ID == k }) {
			fes = append(fes, apperr.Field("answers."+k, "unknown_question", "no such question in this lesson"))
		}
	}
	results = make([]QuestionResult, 0, len(quiz))
	for _, q := range quiz {
		chosen, ok := answers[q.ID]
		if !ok || strings.TrimSpace(chosen) == "" {
			fes = append(fes, apperr.Field("answers."+q.ID, "required", "answer every question"))
			continue
		}
		if !slices.ContainsFunc(q.Options, func(o contracts.AcademyQuizOption) bool { return o.ID == chosen }) {
			fes = append(fes, apperr.Field("answers."+q.ID, "invalid_option", "not an option of this question"))
			continue
		}
		ok = chosen == q.Answer
		if ok {
			correct++
		}
		results = append(results, QuestionResult{ID: q.ID, Chosen: chosen, Correct: ok, CorrectOption: q.Answer,
			ExplainEN: q.ExplainEN, ExplainBN: q.ExplainBN})
	}
	if len(fes) > 0 {
		sort.Slice(fes, func(i, j int) bool { return fes[i].Field < fes[j].Field })
		return 0, 0, false, nil, apperr.Invalid("invalid answers", fes...)
	}
	score = correct * 100 / len(quiz)
	return correct, score, score >= passPercent, results, nil
}

// --- streaks ---------------------------------------------------------------------------------------------------

// computeStreak returns the current and longest run of consecutive days. days must be distinct "learning days"
// (any order); today is the workspace-local date. The current streak counts while the last learning day is today
// or yesterday (learning today keeps it going; missing a whole day breaks it).
func computeStreak(days []time.Time, today time.Time) (current, longest int, last *time.Time) {
	if len(days) == 0 {
		return 0, 0, nil
	}
	ds := make([]time.Time, len(days))
	for i, d := range days {
		ds[i] = dateOnly(d)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Before(ds[j]) })
	run := 0
	var prev time.Time
	for i, d := range ds {
		if i > 0 && d.Equal(prev) {
			continue
		}
		if i > 0 && d.Equal(prev.AddDate(0, 0, 1)) {
			run++
		} else {
			run = 1
		}
		longest = max(longest, run)
		prev = d
	}
	lastDay := prev
	t := dateOnly(today)
	if lastDay.Equal(t) || lastDay.Equal(t.AddDate(0, 0, -1)) {
		current = run
	}
	return current, longest, &lastDay
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// --- tips ------------------------------------------------------------------------------------------------------

// tipCandidate is a published lesson with what ranking needs.
type tipCandidate struct {
	Summary        LessonSummary
	Contexts       []string
	CoursePosition int
	Seen           bool // started, completed or dismissed by the user
}

// rankTips picks up to limit unread lessons for (product, context): a lesson tagged with the context ranks first,
// then lessons of the product, then beginner before advanced, then course and lesson order. A context with no
// matching lesson falls back to the product's lessons; an empty product means every product.
func rankTips(cands []tipCandidate, product, context string, limit int) []LessonSummary {
	type scored struct {
		c     tipCandidate
		score int
	}
	diff := map[string]int{"beginner": 0, "intermediate": 1, "advanced": 2}
	var list []scored
	for _, c := range cands {
		if c.Seen {
			continue
		}
		if product != "" && c.Summary.Product != product {
			continue
		}
		s := 0
		if context != "" && slices.Contains(c.Contexts, context) {
			s += 100
		}
		list = append(list, scored{c, s})
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if da, db := diff[a.c.Summary.Difficulty], diff[b.c.Summary.Difficulty]; da != db {
			return da < db
		}
		if a.c.CoursePosition != b.c.CoursePosition {
			return a.c.CoursePosition < b.c.CoursePosition
		}
		return a.c.Summary.Position < b.c.Summary.Position
	})
	out := make([]LessonSummary, 0, limit)
	for _, s := range list {
		if len(out) == limit {
			break
		}
		out = append(out, s.c.Summary)
	}
	return out
}

func percent(n, total int) int {
	if total <= 0 {
		return 0
	}
	return n * 100 / total
}
