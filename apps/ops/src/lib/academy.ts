import type { AcademyCourse, AcademyLesson, AcademyLessonInput, AcademyQuizQuestion, Difficulty, EduProduct } from '@owletly/sdk/modules/edu'
import type { BrandProductId } from '@owletly/ui'

/**
 * owlEDU authoring helpers (pure): labels, the client-side mirror of the server's validation
 * (services/core/internal/modules/edu/domain.go), the quiz builder's edits and the lesson patch.
 * The server stays the authority; these only catch mistakes before the round trip.
 */

/** Limits enforced by the edu module. */
export const LIMITS = {
  title: 160,
  summary: 600,
  body: 40_000,
  minutes: { min: 1, max: 120 },
  contexts: 12,
  questions: 10,
  options: { min: 2, max: 6 },
  prompt: 400,
  explain: 600,
  option: 200,
} as const

export const SLUG_RE = /^[a-z0-9][a-z0-9-]{1,79}$/
export const CONTEXT_RE = /^[a-z][a-z0-9_]{0,39}$/
export const QUIZ_ID_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/

/** Course / lesson product tags, in family order, with what an author recognises. */
export const EDU_PRODUCTS: { value: EduProduct; label: string; hint: string }[] = [
  { value: 'owletly', label: 'Owletly', hint: 'The dashboard as a whole' },
  { value: 'erp', label: 'owlERP', hint: 'Books, stock, order risk, profit' },
  { value: 'keeper', label: 'owlKEEPER', hint: 'Inbox, AI agent, CRM, checkout links, games' },
  { value: 'live', label: 'owlLIVE', hint: 'Live selling' },
  { value: 'edu', label: 'owlEDU', hint: 'The academy itself' },
  { value: 'xr', label: 'owlXR', hint: 'Try-on and 3D' },
  { value: 'payments', label: 'Payments', hint: 'bKash, Nagad and cards (Owletly payments)' },
]

export const DIFFICULTIES: { value: Difficulty; label: string }[] = [
  { value: 'beginner', label: 'Beginner' },
  { value: 'intermediate', label: 'Intermediate' },
  { value: 'advanced', label: 'Advanced' },
]

/** Screens of the merchant console where a lesson can appear as a tip (contexts the console asks for). */
export const SUGGESTED_CONTEXTS = ['onboarding', 'dashboard', 'inbox', 'orders', 'products', 'checkout', 'live', 'payments', 'books', 'stock', 'delivery', 'profit', 'team', 'settings'] as const

/** The brand mark that represents an academy product tag (payments and the dashboard belong to the owletly parent). */
export function brandOf(p: EduProduct): BrandProductId {
  return p === 'owletly' || p === 'payments' ? 'platform' : p
}

export function productLabel(p: EduProduct): string {
  return EDU_PRODUCTS.find((x) => x.value === p)?.label ?? p
}

/** "Read your profit dashboard" → "read-your-profit-dashboard" (the server's slug rule: 2-80 of a-z, 0-9, -). */
export function slugFrom(text: string): string {
  return text
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 80)
    .replace(/-+$/g, '')
}

/** Contexts typed as "Inbox, orders  checkout" → ["inbox", "orders", "checkout"], de-duplicated, server-normalised. */
export function parseContexts(raw: string): string[] {
  const out: string[] = []
  for (const part of raw.split(/[\s,]+/)) {
    const c = part.trim().toLowerCase()
    if (c && !out.includes(c)) out.push(c)
  }
  return out
}

// ── quiz builder ──────────────────────────────────────────────────────────────────────────────

const OPTION_IDS = 'abcdef'

/** The next free id in a series: q1, q2, … (skips ids already used). */
export function nextId(prefix: string, used: readonly string[]): string {
  let n = used.length + 1
  while (used.includes(`${prefix}${n}`)) n++
  return `${prefix}${n}`
}

/** A blank question with two options; the first option is the answer until the author picks one. */
export function newQuestion(quiz: readonly AcademyQuizQuestion[]): AcademyQuizQuestion {
  return {
    id: nextId('q', quiz.map((q) => q.id)),
    prompt_en: '',
    prompt_bn: '',
    options: [
      { id: 'a', text_en: '', text_bn: '' },
      { id: 'b', text_en: '', text_bn: '' },
    ],
    answer: 'a',
    explain_en: '',
    explain_bn: '',
  }
}

/** Add an option with the first free letter (a–f); unchanged at the maximum. */
export function addOption(q: AcademyQuizQuestion): AcademyQuizQuestion {
  if (q.options.length >= LIMITS.options.max) return q
  const used = q.options.map((o) => o.id)
  const id = [...OPTION_IDS].find((c) => !used.includes(c)) ?? nextId('o', used)
  return { ...q, options: [...q.options, { id, text_en: '', text_bn: '' }] }
}

/** Remove an option (never below the minimum); a removed answer moves to the first remaining option. */
export function removeOption(q: AcademyQuizQuestion, optionId: string): AcademyQuizQuestion {
  if (q.options.length <= LIMITS.options.min) return q
  const options = q.options.filter((o) => o.id !== optionId)
  return { ...q, options, answer: q.answer === optionId ? (options[0]?.id ?? '') : q.answer }
}

/** Move an item one place up (-1) or down (+1); out-of-range moves return the same array. */
export function moveItem<T>(list: readonly T[], index: number, delta: -1 | 1): T[] {
  const to = index + delta
  if (index < 0 || index >= list.length || to < 0 || to >= list.length) return list as T[]
  const next = [...list]
  const [item] = next.splice(index, 1)
  next.splice(to, 0, item as T)
  return next
}

export type FieldErrors = Record<string, string>

function text(errs: FieldErrors, field: string, v: string, min: number, max: number, label: string) {
  const n = [...v.trim()].length
  if (min > 0 && n === 0) errs[field] = `${label} is required`
  else if (n > max) errs[field] = `${label} is longer than ${max} characters`
}

/** The quiz rules of the server, keyed by the same field paths (quiz[0].options[1].text_bn). */
export function validateQuiz(quiz: readonly AcademyQuizQuestion[]): FieldErrors {
  const errs: FieldErrors = {}
  if (quiz.length > LIMITS.questions) errs.quiz = `At most ${LIMITS.questions} questions`
  const seen = new Set<string>()
  quiz.forEach((q, i) => {
    const f = `quiz[${i}]`
    if (!QUIZ_ID_RE.test(q.id)) errs[`${f}.id`] = 'Lowercase id (letters, digits, - and _)'
    else if (seen.has(q.id)) errs[`${f}.id`] = 'Question ids must be unique'
    seen.add(q.id)
    text(errs, `${f}.prompt_en`, q.prompt_en, 1, LIMITS.prompt, 'The English question')
    text(errs, `${f}.prompt_bn`, q.prompt_bn, 1, LIMITS.prompt, 'The Bangla question')
    text(errs, `${f}.explain_en`, q.explain_en, 0, LIMITS.explain, 'The English explanation')
    text(errs, `${f}.explain_bn`, q.explain_bn, 0, LIMITS.explain, 'The Bangla explanation')
    if (q.options.length < LIMITS.options.min || q.options.length > LIMITS.options.max) {
      errs[`${f}.options`] = `${LIMITS.options.min} to ${LIMITS.options.max} options`
      return
    }
    const opt = new Set<string>()
    q.options.forEach((o, j) => {
      const of = `${f}.options[${j}]`
      if (!QUIZ_ID_RE.test(o.id)) errs[`${of}.id`] = 'Lowercase id'
      else if (opt.has(o.id)) errs[`${of}.id`] = 'Option ids must be unique'
      opt.add(o.id)
      text(errs, `${of}.text_en`, o.text_en, 1, LIMITS.option, 'English text')
      text(errs, `${of}.text_bn`, o.text_bn, 1, LIMITS.option, 'Bangla text')
    })
    if (!opt.has(q.answer)) errs[`${f}.answer`] = 'Pick the correct option'
  })
  return errs
}

/** The editable part of a lesson. */
export type LessonDraft = Pick<
  AcademyLesson,
  'slug' | 'product' | 'contexts' | 'difficulty' | 'title_en' | 'title_bn' | 'summary_en' | 'summary_bn' | 'body_en' | 'body_bn' | 'minutes' | 'quiz'
>

export function draftOf(l: AcademyLesson): LessonDraft {
  return {
    slug: l.slug,
    product: l.product,
    contexts: [...l.contexts],
    difficulty: l.difficulty,
    title_en: l.title_en,
    title_bn: l.title_bn,
    summary_en: l.summary_en,
    summary_bn: l.summary_bn,
    body_en: l.body_en,
    body_bn: l.body_bn,
    minutes: l.minutes,
    quiz: l.quiz.map((q) => ({ ...q, options: q.options.map((o) => ({ ...o })) })),
  }
}

/** Client-side check of a whole lesson draft (server field names), before saving. */
export function validateLesson(d: LessonDraft): FieldErrors {
  const errs: FieldErrors = {}
  if (!SLUG_RE.test(d.slug)) errs.slug = 'Lowercase letters, digits and dashes (2-80 characters)'
  text(errs, 'title_en', d.title_en, 1, LIMITS.title, 'The English title')
  text(errs, 'title_bn', d.title_bn, 1, LIMITS.title, 'The Bangla title')
  text(errs, 'summary_en', d.summary_en, 0, LIMITS.summary, 'The English summary')
  text(errs, 'summary_bn', d.summary_bn, 0, LIMITS.summary, 'The Bangla summary')
  text(errs, 'body_en', d.body_en, 1, LIMITS.body, 'The English lesson')
  text(errs, 'body_bn', d.body_bn, 1, LIMITS.body, 'The Bangla lesson')
  if (!Number.isInteger(d.minutes) || d.minutes < LIMITS.minutes.min || d.minutes > LIMITS.minutes.max) errs.minutes = 'Between 1 and 120 minutes'
  if (d.contexts.length > LIMITS.contexts) errs.contexts = `At most ${LIMITS.contexts} screens`
  else {
    const bad = d.contexts.find((c) => !CONTEXT_RE.test(c))
    if (bad) errs.contexts = `“${bad}” is not a screen id (lowercase letters, digits and underscores)`
  }
  return { ...errs, ...validateQuiz(d.quiz) }
}

const SAME = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)

/** Only the fields that changed, for PATCH /ops/v1/edu/lessons/{id}. Empty when nothing changed. */
export function lessonPatch(original: LessonDraft, draft: LessonDraft): AcademyLessonInput {
  const out: Record<string, unknown> = {}
  for (const k of Object.keys(draft) as (keyof LessonDraft)[]) {
    if (!SAME(original[k], draft[k])) out[k] = draft[k]
  }
  return out as AcademyLessonInput
}

/** Reading time for a body, to suggest `minutes` (≈180 words a minute, at least 1). */
export function suggestedMinutes(body: string): number {
  const words = body.trim().split(/\s+/).filter(Boolean).length
  return Math.max(1, Math.min(LIMITS.minutes.max, Math.round(words / 180)))
}

/** Course order for PUT /courses/order after moving one course. */
export function reorderIds<T extends { id: string }>(items: readonly T[], index: number, delta: -1 | 1): string[] {
  return moveItem(items, index, delta).map((x) => x.id)
}

/** Published share of a course's lessons, "3 of 4 published". */
export function publishedLabel(c: Pick<AcademyCourse, 'lessons' | 'published_lessons'>): string {
  if (c.lessons === 0) return 'No lessons yet'
  if (c.published_lessons === c.lessons) return c.lessons === 1 ? '1 lesson, published' : `${c.lessons} lessons, all published`
  return `${c.published_lessons} of ${c.lessons} lessons published`
}
