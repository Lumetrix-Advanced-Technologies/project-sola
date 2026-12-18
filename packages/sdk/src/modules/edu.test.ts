import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { EDU_QUIZ_REQUIRED, edu, eduKeys, eduOps, pick, unanswered } from './edu'
import type { Course, QuizQuestion } from './edu'

type Call = { url: string; init: RequestInit }

function mockFetch(response: () => Response) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return response()
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })

describe('edu workspace API', () => {
  it('calls the learner endpoints with the bearer token', async () => {
    const m = mockFetch(() => json({ data: [] }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await edu.listCourses(c)
    await edu.getLesson(c, 'owletly-tour')
    await edu.submitQuiz(c, 'owletly-tour', { q1: 'keeper' })
    await edu.tips(c, { product: 'keeper', context: 'inbox' })
    await edu.completeLesson(c, 'a/b')
    const [list, lesson, quiz, tips, done] = m.calls
    expect(list!.url).toBe('https://api.test/v1/edu/courses')
    expect((list!.init.headers as Record<string, string>).Authorization).toBe('Bearer jwt')
    expect(lesson!.url).toBe('https://api.test/v1/edu/lessons/owletly-tour')
    expect(quiz!.init.method).toBe('POST')
    expect(JSON.parse(String(quiz!.init.body))).toEqual({ answers: { q1: 'keeper' } })
    expect(tips!.url).toBe('https://api.test/v1/edu/tips?product=keeper&context=inbox')
    expect(done!.url).toBe('https://api.test/v1/edu/lessons/a%2Fb/complete')
  })

  it('surfaces quizzes_disabled as a problem', async () => {
    const m = mockFetch(() => json({ type: 'urn:owletly:problem:quizzes_disabled', title: 'Forbidden', status: 403, code: 'quizzes_disabled' }, 403))
    const c = createClient({ baseUrl: '', fetch: m.fetch })
    await expect(edu.submitQuiz(c, 'x', { q1: 'a' })).rejects.toMatchObject({ status: 403, code: 'quizzes_disabled' })
  })

  it('keys tips by product, context and limit', () => {
    expect(eduKeys.tips({ product: 'keeper', context: 'inbox' })).toEqual(['edu', 'tips', 'keeper', 'inbox', 3])
  })
})

describe('edu authoring API (ops)', () => {
  it('writes through /ops/v1/edu with idempotent creates', async () => {
    const m = mockFetch(() => json({}))
    const c = createClient({ baseUrl: '', getToken: () => 'ops-jwt', fetch: m.fetch })
    await eduOps.createCourse(c, { slug: 'c', product: 'live', title_en: 'C', title_bn: 'সি' })
    await eduOps.updateLesson(c, 'l1', { status: 'published' })
    await eduOps.reorderCourses(c, ['a', 'b'])
    await eduOps.installStarter(c, true)
    const [create, patch, order, starter] = m.calls
    expect(create!.url).toBe('/ops/v1/edu/courses')
    expect((create!.init.headers as Record<string, string>)['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
    expect(patch!.init.method).toBe('PATCH')
    expect(patch!.url).toBe('/ops/v1/edu/lessons/l1')
    expect(order!.init.method).toBe('PUT')
    expect(JSON.parse(String(order!.init.body))).toEqual({ course_ids: ['a', 'b'] })
    expect(JSON.parse(String(starter!.init.body))).toEqual({ overwrite: true })
  })
})

describe('edu helpers', () => {
  it('picks a language with fallback', () => {
    const l = { title_en: 'Hello', title_bn: '' }
    expect(pick(l, 'title', 'bn')).toBe('Hello')
    expect(pick({ title_en: 'Hello', title_bn: 'হ্যালো' }, 'title', 'bn')).toBe('হ্যালো')
  })

  // BUG-0617: pick() required an index signature, so the SDK's own interfaces did not typecheck (tsc covers this file)
  it('picks from the SDK’s own interfaces', () => {
    const q: QuizQuestion = { id: 'q1', prompt_en: 'Why?', prompt_bn: '', options: [] }
    expect(pick(q, 'prompt', 'bn')).toBe('Why?')
    const course: Course = {
      id: 'c1',
      slug: 'orders',
      product: 'keeper',
      difficulty: 'beginner',
      title_en: 'Orders',
      title_bn: 'অর্ডার',
      summary_en: '',
      summary_bn: '',
      position: 1,
      lessons: 0,
      minutes: 0,
      completed: 0,
      started: 0,
      percent: 0,
      status: 'not_started',
      completed_at: null,
    }
    expect(pick(course, 'title', 'bn')).toBe('অর্ডার')
    expect(pick(course, 'missing', 'en')).toBe('')
  })

  it('lists unanswered questions', () => {
    const quiz: QuizQuestion[] = [
      { id: 'q1', prompt_en: '', prompt_bn: '', options: [] },
      { id: 'q2', prompt_en: '', prompt_bn: '', options: [] },
    ]
    expect(unanswered(quiz, { q1: 'a' })).toEqual(['q2'])
  })
})

describe('owlEDU rules (B-10, 2026-12-07)', () => {
  it('reads the team progress and surfaces quiz_required', async () => {
    const m = mockFetch(() => json({ members: [], published_lessons: 3, published_courses: 1, quiz_required: true }))
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const team = await edu.team(c)
    expect(m.calls[0]!.url).toBe('https://api.test/v1/edu/team')
    expect(team.quiz_required).toBe(true)
    expect(eduKeys.team()).toEqual(['edu', 'team'])
    const refused = mockFetch(() => json({ code: EDU_QUIZ_REQUIRED, status: 409, title: 'Conflict' }, 409))
    const c2 = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: refused.fetch })
    await expect(edu.completeLesson(c2, 'owletly-tour')).rejects.toMatchObject({ code: EDU_QUIZ_REQUIRED, status: 409 })
  })
})
