package contracts

// Owner: edu (the owlEDU merchant academy, ADR-0023 / D-663).
//
// Academy content (courses → lessons, with an optional short quiz) is GLOBAL: the Owletly team authors it once
// for every workspace. Workspaces read only what is published (edu's /v1/edu API, per-user progress under tenant
// RLS). This port is the authoring side, used by the ops control plane (/ops/v1/edu/*). Like Billing.Revenue,
// its methods take no tenantID: they act on platform-wide content and the CALLER (ops) must authorise platform
// administrators.

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ContentStatus is one of the academy content statuses below.
type ContentStatus = string

// Academy content statuses.
const (
	AcademyDraft     ContentStatus = "draft"     // visible to platform administrators only
	AcademyPublished ContentStatus = "published" // visible to every workspace (a lesson also needs its course published)
)

// ContentSource is one of the academy content sources below.
type ContentSource = string

// Academy content sources.
const (
	AcademySourceStarter  ContentSource = "starter"  // installed from the built-in starter academy (edu.reseed_starter_content)
	AcademySourceAuthored ContentSource = "authored" // created in ops
)

// Academy is the owlEDU authoring port (provider: edu). Errors are apperr values (404 not_found, 409
// slug_taken / has_progress, 400 validation_failed with per-field errors).
type Academy interface {
	// ListCourses returns every course, drafts included, in display order with lesson counts.
	ListCourses(ctx context.Context) ([]AcademyCourse, error)
	// GetCourse returns one course and all its lessons (bodies and quiz answer keys included).
	GetCourse(ctx context.Context, courseID uuid.UUID) (AcademyCourse, []AcademyLesson, error)
	// CreateCourse creates a draft (unless Status says published) course.
	CreateCourse(ctx context.Context, in AcademyCourseInput) (AcademyCourse, error)
	// UpdateCourse changes the non-nil fields.
	UpdateCourse(ctx context.Context, courseID uuid.UUID, in AcademyCourseInput) (AcademyCourse, error)
	// DeleteCourse deletes a course and its lessons; 409 has_progress when any learner has started one of them
	// (unpublish it instead).
	DeleteCourse(ctx context.Context, courseID uuid.UUID) error
	// GetLesson returns one lesson (body and quiz answer keys included).
	GetLesson(ctx context.Context, lessonID uuid.UUID) (AcademyLesson, error)
	// CreateLesson adds a lesson at the end of a course.
	CreateLesson(ctx context.Context, courseID uuid.UUID, in AcademyLessonInput) (AcademyLesson, error)
	// UpdateLesson changes the non-nil fields.
	UpdateLesson(ctx context.Context, lessonID uuid.UUID, in AcademyLessonInput) (AcademyLesson, error)
	// DeleteLesson deletes a lesson; 409 has_progress when a learner has started it (unpublish it instead).
	DeleteLesson(ctx context.Context, lessonID uuid.UUID) error
	// ReorderCourses sets the display order of every course (ids must be exactly the existing courses). It changes the
	// position only: updated_at / updated_by stay, so a reordered starter row still counts as untouched for an upgrade
	// (BUG-1038); the audit entry names who reordered.
	ReorderCourses(ctx context.Context, courseIDs []uuid.UUID) error
	// ReorderLessons sets the order of a course's lessons (ids must be exactly its lessons); position only, as above.
	ReorderLessons(ctx context.Context, courseID uuid.UUID, lessonIDs []uuid.UUID) error
	// Stats returns platform-wide learning aggregates (counts only: no tenant or user ids).
	Stats(ctx context.Context) (AcademyStats, error)
	// InstallStarter installs the built-in starter academy by slug. Existing starter content is updated with
	// overwrite, and when the installed starter version is older only where no operator edited it (operator edits
	// otherwise win); authored content is never touched.
	InstallStarter(ctx context.Context, overwrite bool) (AcademyStarterResult, error)
}

// AcademyCourse is a course as authors see it.
type AcademyCourse struct {
	ID               uuid.UUID     `json:"id"`
	Slug             string        `json:"slug"`
	Product          string        `json:"product" ts:"EduProduct"` // owletly | erp | keeper | live | edu | xr | payments
	Difficulty       string        `json:"difficulty" ts:"Difficulty"`
	TitleEN          string        `json:"title_en"`
	TitleBN          string        `json:"title_bn"`
	SummaryEN        string        `json:"summary_en"`
	SummaryBN        string        `json:"summary_bn"`
	Position         int           `json:"position"`
	Status           ContentStatus `json:"status"` // draft | published
	Source           ContentSource `json:"source"` // starter | authored
	PublishedAt      *time.Time    `json:"published_at"`
	Lessons          int           `json:"lessons"`
	PublishedLessons int           `json:"published_lessons"`
	Minutes          int           `json:"minutes"` // sum of the published lessons' estimated minutes
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
	UpdatedBy        string        `json:"updated_by"`
}

// AcademyLesson is a lesson as authors see it (answer keys included).
type AcademyLesson struct {
	ID          uuid.UUID             `json:"id"`
	CourseID    uuid.UUID             `json:"course_id"`
	Slug        string                `json:"slug"`
	Position    int                   `json:"position"`
	Product     string                `json:"product" ts:"EduProduct"`
	Contexts    []string              `json:"contexts"` // screens where the lesson is a contextual tip (inbox, orders, …)
	Difficulty  string                `json:"difficulty" ts:"Difficulty"`
	TitleEN     string                `json:"title_en"`
	TitleBN     string                `json:"title_bn"`
	SummaryEN   string                `json:"summary_en"`
	SummaryBN   string                `json:"summary_bn"`
	BodyEN      string                `json:"body_en"` // markdown
	BodyBN      string                `json:"body_bn"` // markdown
	Minutes     int                   `json:"minutes"`
	Quiz        []AcademyQuizQuestion `json:"quiz"`
	Status      ContentStatus         `json:"status"`
	Source      ContentSource         `json:"source"`
	PublishedAt *time.Time            `json:"published_at"`
	CreatedAt   time.Time             `json:"created_at"`
	UpdatedAt   time.Time             `json:"updated_at"`
	UpdatedBy   string                `json:"updated_by"`
}

// AcademyQuizQuestion is one multiple-choice question. Answer and the explanations never leave the server
// through the workspace API; answers are checked server-side.
type AcademyQuizQuestion struct {
	ID        string              `json:"id"`
	PromptEN  string              `json:"prompt_en"`
	PromptBN  string              `json:"prompt_bn"`
	Options   []AcademyQuizOption `json:"options"`
	Answer    string              `json:"answer"` // the correct option id
	ExplainEN string              `json:"explain_en"`
	ExplainBN string              `json:"explain_bn"`
}

// AcademyQuizOption is one answer choice.
type AcademyQuizOption struct {
	ID     string `json:"id"`
	TextEN string `json:"text_en"`
	TextBN string `json:"text_bn"`
}

// AcademyCourseInput creates (required: slug, product, title_en, title_bn) or patches (nil = unchanged) a course.
type AcademyCourseInput struct {
	Slug       *string `json:"slug,omitempty"`
	Product    *string `json:"product,omitempty" ts:"'edu' | 'erp' | 'keeper' | 'live' | 'owletly' | 'payments' | 'xr'"`
	Difficulty *string `json:"difficulty,omitempty" ts:"'advanced' | 'beginner' | 'intermediate'"`
	TitleEN    *string `json:"title_en,omitempty"`
	TitleBN    *string `json:"title_bn,omitempty"`
	SummaryEN  *string `json:"summary_en,omitempty"`
	SummaryBN  *string `json:"summary_bn,omitempty"`
	Status     *string `json:"status,omitempty" ts:"'draft' | 'published'"`
}

// AcademyLessonInput creates (required: slug, title_en, title_bn, body_en, body_bn, minutes) or patches a lesson.
type AcademyLessonInput struct {
	Slug       *string                `json:"slug,omitempty"`
	Product    *string                `json:"product,omitempty" ts:"'edu' | 'erp' | 'keeper' | 'live' | 'owletly' | 'payments' | 'xr'"` // default: the course's product
	Contexts   *[]string              `json:"contexts,omitempty"`
	Difficulty *string                `json:"difficulty,omitempty" ts:"'advanced' | 'beginner' | 'intermediate'"`
	TitleEN    *string                `json:"title_en,omitempty"`
	TitleBN    *string                `json:"title_bn,omitempty"`
	SummaryEN  *string                `json:"summary_en,omitempty"`
	SummaryBN  *string                `json:"summary_bn,omitempty"`
	BodyEN     *string                `json:"body_en,omitempty"`
	BodyBN     *string                `json:"body_bn,omitempty"`
	Minutes    *int                   `json:"minutes,omitempty"`
	Quiz       *[]AcademyQuizQuestion `json:"quiz,omitempty"`
	Status     *string                `json:"status,omitempty" ts:"'draft' | 'published'"`
}

// AcademyStats are platform-wide learning aggregates.
type AcademyStats struct {
	Courses            int                  `json:"courses"`
	PublishedCourses   int                  `json:"published_courses"`
	Lessons            int                  `json:"lessons"`
	PublishedLessons   int                  `json:"published_lessons"`
	Learners           int                  `json:"learners"`   // distinct users with any progress
	Workspaces         int                  `json:"workspaces"` // distinct workspaces with any progress
	LessonsStarted     int                  `json:"lessons_started"`
	LessonsCompleted   int                  `json:"lessons_completed"`
	CoursesCompleted   int                  `json:"courses_completed"`
	QuizAttempts       int                  `json:"quiz_attempts"`
	QuizPassed         int                  `json:"quiz_passed"`
	PerLesson          []AcademyLessonStats `json:"per_lesson"`
	GeneratedAt        time.Time            `json:"generated_at"`
	StarterVersion     int                  `json:"starter_version"`      // built-in starter academy version
	InstalledStarter   int                  `json:"installed_starter"`    // starter version last installed (0 = never)
	StarterInstalledAt *time.Time           `json:"starter_installed_at"` // when it was installed
}

// AcademyLessonStats are one lesson's aggregates.
type AcademyLessonStats struct {
	LessonID  uuid.UUID `json:"lesson_id"`
	Slug      string    `json:"slug"`
	Started   int       `json:"started"`
	Completed int       `json:"completed"`
	QuizPass  int       `json:"quiz_passed"`
}

// AcademyStarterResult reports an InstallStarter run.
type AcademyStarterResult struct {
	Version          int `json:"version"`
	CoursesCreated   int `json:"courses_created"`
	CoursesUpdated   int `json:"courses_updated"`
	CoursesKept      int `json:"courses_kept"` // existing and not overwritten
	LessonsCreated   int `json:"lessons_created"`
	LessonsUpdated   int `json:"lessons_updated"`
	LessonsKept      int `json:"lessons_kept"`
	TotalCourses     int `json:"total_courses"`
	TotalLessons     int `json:"total_lessons"`
	PublishedCourses int `json:"published_courses"`
}
