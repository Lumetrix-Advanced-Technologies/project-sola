import { describe, expect, it } from 'vitest'
import type { AcademyLesson, AcademyQuizQuestion } from '@owletly/sdk/modules/edu'
import {
  addOption,
  brandOf,
  draftOf,
  lessonPatch,
  moveItem,
  newQuestion,
  nextId,
  parseContexts,
  publishedLabel,
  removeOption,
  reorderIds,
  slugFrom,
  suggestedMinutes,
  validateLesson,
  validateQuiz,
} from './academy'

const question = (over: Partial<AcademyQuizQuestion> = {}): AcademyQuizQuestion => ({
  id: 'q1',
  prompt_en: 'Which product answers your customers in chat?',
  prompt_bn: 'কোন প্রোডাক্ট চ্যাটে কাস্টমারের উত্তর দেয়?',
  options: [
    { id: 'a', text_en: 'owlERP', text_bn: 'owlERP' },
    { id: 'b', text_en: 'owlKEEPER', text_bn: 'owlKEEPER' },
  ],
  answer: 'b',
  explain_en: '',
  explain_bn: '',
  ...over,
})

const lesson: AcademyLesson = {
  id: 'l1',
  course_id: 'c1',
  slug: 'owletly-tour',
  position: 10,
  product: 'owletly',
  contexts: ['onboarding', 'dashboard'],
  difficulty: 'beginner',
  title_en: 'Your dashboard in five minutes',
  title_bn: 'পাঁচ মিনিটে আপনার ড্যাশবোর্ড',
  summary_en: '',
  summary_bn: '',
  body_en: '## One dashboard\n\nFive helpers.',
  body_bn: '## একটি ড্যাশবোর্ড\n\nপাঁচটি সহকারী।',
  minutes: 4,
  quiz: [question()],
  status: 'published',
  source: 'starter',
  published_at: null,
  created_at: '2026-12-03T00:00:00Z',
  updated_at: '2026-12-03T00:00:00Z',
  updated_by: 'system:edu',
}

describe('academy helpers', () => {
  it('makes server-valid slugs from titles', () => {
    expect(slugFrom('Reading your profit dashboard')).toBe('reading-your-profit-dashboard')
    expect(slugFrom('  COD safety: owlERP Shield!  ')).toBe('cod-safety-owlerp-shield')
    expect(slugFrom('Café déjà vu')).toBe('cafe-deja-vu')
    expect(slugFrom('পাঠ')).toBe('')
    expect(slugFrom('x'.repeat(100))).toHaveLength(80)
  })

  it('parses screen contexts like the server normalises them', () => {
    expect(parseContexts('Inbox, orders  checkout,inbox')).toEqual(['inbox', 'orders', 'checkout'])
    expect(parseContexts('  ')).toEqual([])
  })

  it('maps product tags to brand marks (payments and the dashboard are the Owletly parent)', () => {
    expect(brandOf('payments')).toBe('platform')
    expect(brandOf('owletly')).toBe('platform')
    expect(brandOf('keeper')).toBe('keeper')
  })

  it('moves items and builds reorder payloads', () => {
    expect(moveItem(['a', 'b', 'c'], 0, 1)).toEqual(['b', 'a', 'c'])
    expect(moveItem(['a', 'b', 'c'], 2, -1)).toEqual(['a', 'c', 'b'])
    const same = ['a', 'b']
    expect(moveItem(same, 0, -1)).toBe(same)
    expect(reorderIds([{ id: 'x' }, { id: 'y' }, { id: 'z' }], 1, 1)).toEqual(['x', 'z', 'y'])
  })

  it('labels how much of a course is published', () => {
    expect(publishedLabel({ lessons: 0, published_lessons: 0 })).toBe('No lessons yet')
    expect(publishedLabel({ lessons: 4, published_lessons: 4 })).toBe('4 lessons, all published')
    expect(publishedLabel({ lessons: 4, published_lessons: 1 })).toBe('1 of 4 lessons published')
  })

  it('suggests minutes from the reading length', () => {
    expect(suggestedMinutes('')).toBe(1)
    expect(suggestedMinutes('word '.repeat(900))).toBe(5)
    expect(suggestedMinutes('word '.repeat(100_000))).toBe(120)
  })
})

describe('quiz builder', () => {
  it('numbers new questions after the ones in use, with two options and an answer', () => {
    expect(nextId('q', ['q1', 'q3'])).toBe('q4')
    expect(nextId('q', ['q1', 'q2'])).toBe('q3')
    const q = newQuestion([question()])
    expect(q.id).toBe('q2')
    expect(q.options.map((o) => o.id)).toEqual(['a', 'b'])
    expect(q.answer).toBe('a')
  })

  it('adds options up to six and removes down to two, moving a removed answer', () => {
    let q = question()
    for (let i = 0; i < 6; i++) q = addOption(q)
    expect(q.options.map((o) => o.id)).toEqual(['a', 'b', 'c', 'd', 'e', 'f'])
    q = removeOption(q, 'a')
    expect(q.answer).toBe('b')
    q = removeOption(q, 'b')
    expect(q.answer).toBe('c')
    while (q.options.length > 2) q = removeOption(q, q.options[q.options.length - 1]!.id)
    expect(removeOption(q, q.options[0]!.id)).toBe(q)
  })

  it('checks the quiz with the server rules and field paths', () => {
    expect(validateQuiz([question()])).toEqual({})
    const errs = validateQuiz([
      question({ prompt_bn: ' ', answer: 'z' }),
      question({ options: [{ id: 'a', text_en: 'Only one', text_bn: 'একটি' }] }),
    ])
    expect(errs['quiz[0].prompt_bn']).toMatch(/required/)
    expect(errs['quiz[0].answer']).toBe('Pick the correct option')
    expect(errs['quiz[1].id']).toBe('Question ids must be unique')
    expect(errs['quiz[1].options']).toBe('2 to 6 options')
    const tooMany = Array.from({ length: 11 }, (_, i) => question({ id: `q${i + 1}` }))
    expect(validateQuiz(tooMany).quiz).toBe('At most 10 questions')
  })
})

describe('lesson drafts', () => {
  it('is valid as loaded and patches only what changed', () => {
    const base = draftOf(lesson)
    expect(validateLesson(base)).toEqual({})
    expect(lessonPatch(base, draftOf(lesson))).toEqual({})
    const edited = { ...draftOf(lesson), title_bn: 'নতুন শিরোনাম', contexts: ['inbox'] }
    expect(lessonPatch(base, edited)).toEqual({ title_bn: 'নতুন শিরোনাম', contexts: ['inbox'] })
  })

  it('copies the quiz deeply, so editing the draft never touches the loaded lesson', () => {
    const d = draftOf(lesson)
    d.quiz[0]!.options[0]!.text_en = 'changed'
    expect(lesson.quiz[0]!.options[0]!.text_en).toBe('owlERP')
    expect(Object.keys(lessonPatch(draftOf(lesson), d))).toEqual(['quiz'])
  })

  it('flags what the server would refuse', () => {
    const errs = validateLesson({ ...draftOf(lesson), slug: 'Bad Slug', minutes: 0, body_bn: '', contexts: ['Inbox!'] })
    expect(Object.keys(errs).sort()).toEqual(['body_bn', 'contexts', 'minutes', 'slug'])
    expect(validateLesson({ ...draftOf(lesson), minutes: Number.NaN }).minutes).toBe('Between 1 and 120 minutes')
  })
})
