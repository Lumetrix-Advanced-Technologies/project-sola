import { describe, expect, it } from 'vitest'
import type { Course, LessonSummary, QuizQuestion, QuizResult } from '@owletly/sdk/modules/edu'
import { bnDigits, minutesLabel, pick } from './lang'
import { brandProduct, courseAction, lessonAfter, percentOf, resumeLesson, ring, shelves, streakHint, streakLabel } from './progress'
import { gradedQuestion, initialQuiz, optionMark, quizReducer, readyToSubmit } from './quiz'
import { TIP_PLACES, tipPlaceFor } from './tips'
import { MODULES } from '../../index'

const course = (over: Partial<Course>): Course => ({
  id: over.slug ?? 'c',
  slug: 'c',
  product: 'erp',
  difficulty: 'beginner',
  title_en: 'T',
  title_bn: 'ট',
  summary_en: '',
  summary_bn: '',
  position: 10,
  lessons: 4,
  minutes: 20,
  completed: 0,
  started: 0,
  percent: 0,
  status: 'not_started',
  completed_at: null,
  ...over,
})

const lesson = (id: string, position: number, status: LessonSummary['status'] = 'not_started'): LessonSummary => ({
  id,
  slug: `l-${id}`,
  position,
  product: 'keeper',
  difficulty: 'beginner',
  title_en: `Lesson ${id}`,
  title_bn: '',
  summary_en: '',
  summary_bn: '',
  minutes: 4,
  has_quiz: false,
  status,
})

describe('academy language helpers', () => {
  it('writes Bengali digits and durations in both languages', () => {
    expect(bnDigits(2026)).toBe('২০২৬')
    expect(minutesLabel(4, 'en')).toBe('4 min')
    expect(minutesLabel(4, 'bn')).toBe('৪ মিনিট')
    expect(minutesLabel(75, 'en')).toBe('1 h 15 min')
    expect(minutesLabel(120, 'bn')).toBe('২ ঘণ্টা')
  })

  it('picks the language and falls back to the other one when empty', () => {
    expect(pick({ title_en: 'Hello', title_bn: 'হ্যালো' }, 'title', 'bn')).toBe('হ্যালো')
    expect(pick({ title_en: 'Hello', title_bn: '' }, 'title', 'bn')).toBe('Hello')
    expect(pick({}, 'title', 'en')).toBe('')
  })
})

describe('academy progress', () => {
  it('groups courses by product in family order, each in the authors order', () => {
    const list = [
      course({ slug: 'xr1', product: 'xr' }),
      course({ slug: 'erp2', product: 'erp', position: 30 }),
      course({ slug: 'start', product: 'owletly' }),
      course({ slug: 'erp1', product: 'erp', position: 20 }),
      course({ slug: 'pay', product: 'payments' }),
    ]
    const s = shelves(list)
    expect(s.map((x) => x.product)).toEqual(['owletly', 'erp', 'xr', 'payments'])
    expect(s[1]!.courses.map((c) => c.slug)).toEqual(['erp1', 'erp2'])
  })

  it('maps academy products to brand products (parent and payments wear the owl teal)', () => {
    expect(brandProduct('owletly')).toBe('platform')
    expect(brandProduct('payments')).toBe('platform')
    expect(brandProduct('keeper')).toBe('keeper')
  })

  it('computes ring geometry and clamps percentages', () => {
    expect(percentOf(1, 3)).toBe(33)
    expect(percentOf(5, 0)).toBe(0)
    expect(percentOf(9, 4)).toBe(100)
    const r = ring(25, 10)
    expect(r.circumference).toBeCloseTo(62.83, 1)
    expect(r.offset).toBeCloseTo(r.circumference * 0.75, 5)
    expect(ring(-5, 10).offset).toBeCloseTo(r.circumference, 5)
    expect(ring(Number.NaN, 10).offset).toBeCloseTo(r.circumference, 5)
  })

  it('resumes at the first unfinished lesson and finds the next one', () => {
    const c = { lesson_list: [lesson('b', 20, 'started'), lesson('a', 10, 'completed'), lesson('c', 30)] }
    expect(resumeLesson(c)?.id).toBe('b')
    expect(resumeLesson({ lesson_list: [lesson('a', 10, 'completed')] })?.id).toBe('a')
    expect(lessonAfter(c, 'a')?.id).toBe('b')
    expect(lessonAfter(c, 'c')).toBeUndefined()
    expect(lessonAfter(undefined, 'a')).toBeUndefined()
  })

  it('names the course action and the streak', () => {
    expect(courseAction({ status: 'not_started' }, 'en')).toBe('Start course')
    expect(courseAction({ status: 'in_progress' }, 'en')).toBe('Continue')
    expect(courseAction({ status: 'completed' }, 'bn')).toBe('আবার দেখুন')
    expect(streakLabel({ current: 0, active_today: false }, 'en')).toBe('Start a streak with one lesson today')
    expect(streakLabel({ current: 3, active_today: true }, 'en')).toBe('3-day streak')
    expect(streakLabel({ current: 3, active_today: false }, 'en')).toContain('One lesson today keeps it going')
    expect(streakLabel({ current: 12, active_today: true }, 'bn')).toBe('১২ দিনের ধারা')
    expect(streakHint({ current: 0, active_today: false }, 'en')).toBe('Start a streak with one lesson today.')
    expect(streakHint({ current: 2, active_today: true }, 'en')).toMatch(/^You learned today/)
    expect(streakHint({ current: 2, active_today: false }, 'bn')).toBe('আজ একটি পাঠ পড়লে ধারা চালু থাকবে।')
  })
})

describe('lesson quiz', () => {
  const quiz: QuizQuestion[] = [
    { id: 'q1', prompt_en: 'One?', prompt_bn: '', options: [{ id: 'a', text_en: 'A', text_bn: '' }, { id: 'b', text_en: 'B', text_bn: '' }] },
    { id: 'q2', prompt_en: 'Two?', prompt_bn: '', options: [{ id: 'x', text_en: 'X', text_bn: '' }, { id: 'y', text_en: 'Y', text_bn: '' }] },
  ]
  const result = (passed: boolean): QuizResult => ({
    lesson_id: 'l',
    correct: passed ? 2 : 1,
    total: 2,
    score: passed ? 100 : 50,
    pass_percent: 60,
    passed,
    questions: [
      { id: 'q1', chosen: 'a', correct: true, correct_option: 'a', explain_en: 'Yes', explain_bn: '' },
      { id: 'q2', chosen: 'x', correct: passed, correct_option: passed ? 'x' : 'y', explain_en: 'Because', explain_bn: '' },
    ],
    lesson_completed: passed,
    course_completed: false,
    progress: { lesson_id: 'l', course_id: 'c', status: passed ? 'completed' : 'started', started_at: '', completed_at: null, quiz_attempts: 1, quiz_best_score: 50, quiz_passed: passed },
  })

  it('submits only when every question has one of its own options', () => {
    let s = quizReducer(initialQuiz, { type: 'choose', question: 'q1', option: 'a' })
    expect(readyToSubmit(quiz, s.answers)).toBe(false)
    s = quizReducer(s, { type: 'choose', question: 'q2', option: 'nope' })
    expect(readyToSubmit(quiz, s.answers)).toBe(false)
    s = quizReducer(s, { type: 'choose', question: 'q2', option: 'x' })
    expect(readyToSubmit(quiz, s.answers)).toBe(true)
    expect(readyToSubmit([], {})).toBe(false)
  })

  it('locks answers once graded, retries only a failed attempt', () => {
    let s = quizReducer(initialQuiz, { type: 'choose', question: 'q1', option: 'a' })
    s = quizReducer(s, { type: 'graded', result: result(false) })
    expect(s.attempts).toBe(1)
    expect(quizReducer(s, { type: 'choose', question: 'q1', option: 'b' })).toBe(s)
    const retried = quizReducer(s, { type: 'retry' })
    expect(retried.result).toBeNull()
    expect(retried.answers).toEqual({})
    expect(retried.attempts).toBe(1)
    const passed = quizReducer(retried, { type: 'graded', result: result(true) })
    expect(quizReducer(passed, { type: 'retry' })).toBe(passed)
  })

  it('marks options: the chosen right one, the chosen wrong one, and the right answer missed', () => {
    const r = result(false)
    const q2 = gradedQuestion(r, 'q2')
    expect(optionMark(q2, 'x')).toBe('wrong')
    expect(optionMark(q2, 'y')).toBe('missed')
    expect(optionMark(gradedQuestion(r, 'q1'), 'a')).toBe('correct')
    expect(optionMark(gradedQuestion(r, 'q1'), 'b')).toBe('none')
    expect(optionMark(undefined, 'a')).toBe('none')
  })
})

describe('contextual tips', () => {
  it('shows tips on area landing screens only, trailing slash ignored', () => {
    expect(tipPlaceFor('/sales/orders')).toEqual({ product: 'keeper', context: 'orders' })
    expect(tipPlaceFor('/stock/products/')).toEqual({ product: 'erp', context: 'products' })
    expect(tipPlaceFor('/sales/orders/123')).toBeNull()
    expect(tipPlaceFor('/edu')).toBeNull()
    expect(tipPlaceFor('/')).toBeNull()
  })

  it('only names screens the console actually routes', () => {
    const paths = new Set(MODULES.flatMap((m) => m.routes.map((r) => `/${r.path}`)).concat('/settings'))
    for (const p of Object.keys(TIP_PLACES)) expect(paths.has(p), p).toBe(true)
  })
})
