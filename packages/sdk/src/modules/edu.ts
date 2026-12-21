/**
 * edu — owlEDU, the Owletly merchant academy: short guided lessons in Bangla and English, contextual tips on
 * product screens, quizzes graded on the server and per-user progress with streaks.
 * Server: services/core/internal/modules/edu · docs: kb/architecture/modules/edu.md.
 *
 * Two surfaces:
 *
 *  1. WORKSPACE (`/v1/edu/…`, `edu` export). Every role reads the PUBLISHED academy and keeps its OWN progress
 *     (`edu.read`; viewers included). Progress calls need a signed-in user: API keys get 403 `user_required`.
 *     Quizzes come without answer keys; `submitQuiz` returns the grading, the correct options and explanations.
 *     A passed quiz (score >= `quiz_pass_percent`, default 60) also completes the lesson.
 *  2. AUTHORING (`/ops/v1/edu/…`, `eduOps` export). The GLOBAL content is written by the Owletly team in the ops
 *     console: platform administrators with `ops.edu.manage` (read-only operators get `ops.edu.read`). Workspace
 *     roles never author, even owners.
 *
 * Every lesson and course has both languages (`*_en`, `*_bn`); show `settings.default_language` first and let
 * the reader switch. Bodies are markdown. `ref` parameters accept an id or a slug.
 *
 * Problem codes worth handling: 404 `not_found` (unpublished or unknown lesson / course); 403 `user_required`,
 * `quizzes_disabled` (flag `edu.quizzes` off); 400 `validation_failed` (per-field `errors[]`, e.g.
 * `answers.q1`); 422 `no_quiz`; ops: 409 `slug_taken`, `has_progress` (unpublish instead of deleting),
 * 503 `edu_unavailable`.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const enc = encodeURIComponent
const API = '/v1/edu'
const OPS = '/ops/v1/edu'

// ── shared ───────────────────────────────────────────────────────────────────────────────────

/** Owletly family a course or lesson belongs to (`payments`: the parent's payment rails). */
export type EduProduct = 'owletly' | 'erp' | 'keeper' | 'live' | 'edu' | 'xr' | 'payments'
export type Difficulty = 'beginner' | 'intermediate' | 'advanced'
export type EduLanguage = 'bn' | 'en'
export type ContentStatus = 'draft' | 'published'
export type ContentSource = 'starter' | 'authored'

/** Brand colour of each product (owlEDU #1D85C4), for course cards and progress rings. */
export const EDU_PRODUCT_COLORS: Record<EduProduct, string> = {
  owletly: '#239588',
  erp: '#228041',
  keeper: '#239588',
  live: '#2450D3',
  edu: '#1D85C4',
  xr: '#5048E0',
  payments: '#0E2E32',
}

export interface QuizOption {
  id: string
  text_en: string
  text_bn: string
}

// ── workspace (learner) ──────────────────────────────────────────────────────────────────────

/** A member's status on a course / lesson. */
export type CourseStatus = 'not_started' | 'in_progress' | 'completed'
export type LessonStatus = 'not_started' | 'started' | 'completed'

export interface Course {
  id: ID
  slug: string
  product: EduProduct
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
  position: number
  /** Published lessons. */
  lessons: number
  /** Sum of the lessons' estimated minutes. */
  minutes: number
  completed: number
  started: number
  /** 0-100, completed / lessons. */
  percent: number
  status: CourseStatus
  /** Set once the member completed every lesson (stays set if lessons are added later). */
  completed_at: Timestamp | null
}

export interface LessonSummary {
  id: ID
  slug: string
  position: number
  product: EduProduct
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
  minutes: number
  has_quiz: boolean
  status: LessonStatus
}

export interface CourseDetail extends Course {
  lesson_list: LessonSummary[]
}

/** A question WITHOUT its answer key. */
export interface QuizQuestion {
  id: string
  prompt_en: string
  prompt_bn: string
  options: QuizOption[]
}

export interface Progress {
  lesson_id: ID
  course_id: ID
  status: 'started' | 'completed'
  started_at: Timestamp
  completed_at: Timestamp | null
  quiz_attempts: number
  quiz_best_score: number | null
  quiz_passed: boolean
}

export interface Lesson extends LessonSummary {
  course_id: ID
  course_slug: string
  /** Screens where the lesson shows up as a contextual tip (inbox, orders, …). */
  contexts: string[]
  /** Markdown. */
  body_en: string
  /** Markdown. */
  body_bn: string
  /** Empty when the lesson has none or quizzes are switched off. */
  quiz: QuizQuestion[]
  progress: Progress | null
  prev_lesson_id: ID | null
  next_lesson_id: ID | null
}

export interface QuestionResult {
  id: string
  chosen: string
  correct: boolean
  correct_option: string
  explain_en: string
  explain_bn: string
}

export interface QuizResult {
  lesson_id: ID
  correct: number
  total: number
  /** Percent. */
  score: number
  pass_percent: number
  passed: boolean
  questions: QuestionResult[]
  /** This attempt completed the lesson (celebrate!). */
  lesson_completed: boolean
  /** …and with it the course. */
  course_completed: boolean
  progress: Progress
}

export interface CompleteResult {
  progress: Progress
  course_completed: boolean
  already_completed: boolean
}

export interface Streak {
  current: number
  longest: number
  /** YYYY-MM-DD in the workspace's time zone. */
  last_day: string | null
  active_today: boolean
  timezone: string
}

export interface LearnerSettings {
  default_language: EduLanguage
  show_tips: boolean
  /** show_tips AND flag edu.tips. */
  tips_enabled: boolean
  quizzes_enabled: boolean
  quiz_pass_percent: number
  /**
   * A lesson with a quiz completes only by passing it (founders' B-10; setting require_quiz_pass AND flag edu.quizzes).
   * `completeLesson` on such a lesson answers 409 `quiz_required` until the quiz is passed. From 2026-12-07.
   */
  quiz_required?: boolean
}

/** One member's learning in the workspace (GET /v1/edu/team, owners and admins). Names come from the members list. */
export interface MemberProgress {
  user_id: ID
  lessons_started: number
  lessons_completed: number
  quizzes_passed: number
  quiz_attempts: number
  courses_completed: number
  last_activity_day?: Timestamp
  learning_days: number
}

/** GET /v1/edu/team: owners see their staff's progress (B-10). From 2026-12-07. */
export interface TeamProgress {
  members: MemberProgress[]
  published_lessons: number
  published_courses: number
  quiz_required: boolean
}

/** The problem code of completing a lesson whose quiz was not passed (B-10). */
export const EDU_QUIZ_REQUIRED = 'quiz_required'

export interface Summary {
  user_id: ID
  lessons_started: number
  lessons_completed: number
  lessons_total: number
  courses_completed: number
  courses_total: number
  minutes_learned: number
  quizzes_passed: number
  streak: Streak
  courses: Course[]
  /** Last touched lessons, newest first (up to 5). */
  recent: LessonSummary[]
  /** Where to continue. */
  next?: LessonSummary
  settings: LearnerSettings
}

export interface Tips {
  /** False when tips are off (setting show_tips or flag edu.tips): render nothing. */
  enabled: boolean
  product?: EduProduct
  context?: string
  /** 0-3 unread lessons, most relevant first. */
  data: LessonSummary[]
}

export interface TipsQuery {
  product?: EduProduct
  /** Screen id, e.g. `inbox`, `orders`, `products`, `checkout`, `live`, `payments`, `books`. */
  context?: string
  /** 1-3, default 3. */
  limit?: number
}

export const eduKeys = {
  all: ['edu'] as const,
  courses: () => ['edu', 'courses'] as const,
  course: (ref: string) => ['edu', 'course', ref] as const,
  lesson: (ref: string) => ['edu', 'lesson', ref] as const,
  progress: () => ['edu', 'progress'] as const,
  team: () => ['edu', 'team'] as const,
  tips: (q: TipsQuery = {}) => ['edu', 'tips', q.product ?? '', q.context ?? '', q.limit ?? 3] as const,
}

export const edu = {
  listCourses: (c: OwletlyClient, opts?: Opts) => c.get<{ data: Course[]; settings: LearnerSettings }>(`${API}/courses`, opts),
  getCourse: (c: OwletlyClient, ref: string, opts?: Opts) => c.get<CourseDetail>(`${API}/courses/${enc(ref)}`, opts),
  getLesson: (c: OwletlyClient, ref: string, opts?: Opts) => c.get<Lesson>(`${API}/lessons/${enc(ref)}`, opts),
  /** Record that the member opened the lesson (idempotent; counts today for the streak). */
  startLesson: (c: OwletlyClient, ref: string, opts?: Opts) => c.post<Progress>(`${API}/lessons/${enc(ref)}/start`, undefined, opts),
  /** Idempotent: a second call answers `already_completed: true`. */
  completeLesson: (c: OwletlyClient, ref: string, opts?: Opts) =>
    c.post<CompleteResult>(`${API}/lessons/${enc(ref)}/complete`, undefined, opts),
  /** Answers: `{ [question_id]: option_id }` for every question. */
  submitQuiz: (c: OwletlyClient, ref: string, answers: Record<string, string>, opts?: Opts) =>
    c.post<QuizResult>(`${API}/lessons/${enc(ref)}/quiz`, { answers }, opts),
  /** "Not now": the lesson stops appearing as a tip (it stays in the academy). */
  dismissTip: (c: OwletlyClient, ref: string, opts?: Opts) => c.post<void>(`${API}/lessons/${enc(ref)}/dismiss`, undefined, opts),
  progress: (c: OwletlyClient, opts?: Opts) => c.get<Summary>(`${API}/progress`, opts),
  tips: (c: OwletlyClient, q: TipsQuery = {}, opts?: Opts) => c.get<Tips>(`${API}/tips`, { ...opts, query: { ...q } }),
  /** Every member's learning progress in the workspace: owner and admin only (403 otherwise). From 2026-12-07 (B-10). */
  team: (c: OwletlyClient, opts?: Opts) => c.get<TeamProgress>(`${API}/team`, opts),
}

/**
 * Pick the text of a bilingual field pair (`title_en` / `title_bn`) for a language (falls back to the other language
 * when empty). Takes any object: the SDK's interfaces (Course, LessonSummary, QuizQuestion, …) have no index signature,
 * so a `Record<string, unknown>` constraint refused them (BUG-0617).
 */
export function pick(obj: object, field: string, lang: EduLanguage): string {
  const rec = obj as Record<string, unknown>
  const want = rec[`${field}_${lang}`]
  const other = rec[`${field}_${lang === 'bn' ? 'en' : 'bn'}`]
  return typeof want === 'string' && want !== '' ? want : typeof other === 'string' ? other : ''
}

/** Unanswered question ids (submit only when this is empty: the server refuses partial answers). */
export function unanswered(quiz: QuizQuestion[], answers: Record<string, string>): string[] {
  return quiz.filter((q) => !answers[q.id]).map((q) => q.id)
}

// ── authoring (ops console) ──────────────────────────────────────────────────────────────────

/** A course as authors see it. */
export interface AcademyCourse {
  id: ID
  slug: string
  product: EduProduct
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
  position: number
  status: ContentStatus
  source: ContentSource
  published_at: Timestamp | null
  lessons: number
  published_lessons: number
  minutes: number
  created_at: Timestamp
  updated_at: Timestamp
  updated_by: string
}

/** A question WITH its answer key (authoring only). */
export interface AcademyQuizQuestion extends QuizQuestion {
  /** The correct option id. */
  answer: string
  explain_en: string
  explain_bn: string
}

export interface AcademyLesson {
  id: ID
  course_id: ID
  slug: string
  position: number
  product: EduProduct
  contexts: string[]
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
  body_en: string
  body_bn: string
  minutes: number
  quiz: AcademyQuizQuestion[]
  status: ContentStatus
  source: ContentSource
  published_at: Timestamp | null
  created_at: Timestamp
  updated_at: Timestamp
  updated_by: string
}

/** Create: slug, product, title_en, title_bn required. Patch: only the fields sent change. */
export interface AcademyCourseInput {
  slug?: string
  product?: EduProduct
  difficulty?: Difficulty
  title_en?: string
  title_bn?: string
  summary_en?: string
  summary_bn?: string
  status?: ContentStatus
}

/** Create: slug, title_en, title_bn, body_en, body_bn, minutes required (product defaults to the course's). */
export interface AcademyLessonInput {
  slug?: string
  product?: EduProduct
  contexts?: string[]
  difficulty?: Difficulty
  title_en?: string
  title_bn?: string
  summary_en?: string
  summary_bn?: string
  body_en?: string
  body_bn?: string
  /** 1-120. */
  minutes?: number
  /** Up to 10 questions, 2-6 options each; `answer` must be one of the option ids. */
  quiz?: AcademyQuizQuestion[]
  status?: ContentStatus
}

export interface AcademyLessonStats {
  lesson_id: ID
  slug: string
  started: number
  completed: number
  quiz_passed: number
}

export interface AcademyStats {
  courses: number
  published_courses: number
  lessons: number
  published_lessons: number
  learners: number
  workspaces: number
  lessons_started: number
  lessons_completed: number
  courses_completed: number
  quiz_attempts: number
  quiz_passed: number
  per_lesson: AcademyLessonStats[]
  generated_at: Timestamp
  starter_version: number
  installed_starter: number
  starter_installed_at: Timestamp | null
}

export interface AcademyStarterResult {
  version: number
  courses_created: number
  courses_updated: number
  courses_kept: number
  lessons_created: number
  lessons_updated: number
  lessons_kept: number
  total_courses: number
  total_lessons: number
  published_courses: number
}

export const eduOpsKeys = {
  all: ['ops', 'edu'] as const,
  courses: () => ['ops', 'edu', 'courses'] as const,
  course: (id: ID) => ['ops', 'edu', 'course', id] as const,
  lesson: (id: ID) => ['ops', 'edu', 'lesson', id] as const,
  stats: () => ['ops', 'edu', 'stats'] as const,
}

export const eduOps = {
  listCourses: (c: OwletlyClient, opts?: Opts) => c.get<{ data: AcademyCourse[] }>(`${OPS}/courses`, opts),
  getCourse: (c: OwletlyClient, id: ID, opts?: Opts) =>
    c.get<{ course: AcademyCourse; lessons: AcademyLesson[] }>(`${OPS}/courses/${enc(id)}`, opts),
  createCourse: (c: OwletlyClient, input: AcademyCourseInput, opts?: Opts) =>
    c.post<AcademyCourse>(`${OPS}/courses`, input, { idempotencyKey: true, ...opts }),
  updateCourse: (c: OwletlyClient, id: ID, input: AcademyCourseInput, opts?: Opts) => c.patch<AcademyCourse>(`${OPS}/courses/${enc(id)}`, input, opts),
  /** 409 `has_progress` once learners started one of its lessons: unpublish instead. */
  deleteCourse: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${OPS}/courses/${enc(id)}`, opts),
  /** Every course id exactly once, in the new order. */
  reorderCourses: (c: OwletlyClient, courseIds: ID[], opts?: Opts) =>
    c.put<{ data: AcademyCourse[] }>(`${OPS}/courses/order`, { course_ids: courseIds }, opts),
  createLesson: (c: OwletlyClient, courseId: ID, input: AcademyLessonInput, opts?: Opts) =>
    c.post<AcademyLesson>(`${OPS}/courses/${enc(courseId)}/lessons`, input, { idempotencyKey: true, ...opts }),
  /** Every lesson id of the course exactly once, in the new order. */
  reorderLessons: (c: OwletlyClient, courseId: ID, lessonIds: ID[], opts?: Opts) =>
    c.put<{ course: AcademyCourse; lessons: AcademyLesson[] }>(`${OPS}/courses/${enc(courseId)}/lessons/order`, { lesson_ids: lessonIds }, opts),
  getLesson: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<AcademyLesson>(`${OPS}/lessons/${enc(id)}`, opts),
  updateLesson: (c: OwletlyClient, id: ID, input: AcademyLessonInput, opts?: Opts) => c.patch<AcademyLesson>(`${OPS}/lessons/${enc(id)}`, input, opts),
  /** 409 `has_progress` once learners started it: unpublish instead. */
  deleteLesson: (c: OwletlyClient, id: ID, opts?: Opts) => c.delete<void>(`${OPS}/lessons/${enc(id)}`, opts),
  stats: (c: OwletlyClient, opts?: Opts) => c.get<AcademyStats>(`${OPS}/stats`, opts),
  /** Install the built-in starter academy (missing rows); `overwrite` restores the text of starter rows. */
  installStarter: (c: OwletlyClient, overwrite = false, opts?: Opts) => c.post<AcademyStarterResult>(`${OPS}/starter`, { overwrite }, opts),
}
