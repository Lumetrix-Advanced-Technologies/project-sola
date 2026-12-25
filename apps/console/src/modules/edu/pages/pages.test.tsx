import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { CourseDetail, Lesson, LessonSummary, QuizResult, Summary } from '@owletly/sdk/modules/edu'
import { fakeApi, me, renderAt, type Handler } from '../../payments/test/harness'
import { Component as LessonPage } from './Lesson'
import { Component as AcademyPage } from './Academy'
import { LearnTip } from '../components/LearnTip'
import { teamRows } from '../components/TeamProgress'

const summary = (id: string, position: number, over: Partial<LessonSummary> = {}): LessonSummary => ({
  id,
  slug: id,
  position,
  product: 'owletly',
  difficulty: 'beginner',
  title_en: `Lesson ${id}`,
  title_bn: `পাঠ ${id}`,
  summary_en: '',
  summary_bn: '',
  minutes: 4,
  has_quiz: false,
  status: 'not_started',
  ...over,
})

const settings = { default_language: 'en' as const, show_tips: true, tips_enabled: true, quizzes_enabled: true, quiz_pass_percent: 60 }

const course: CourseDetail = {
  id: 'c1',
  slug: 'getting-started',
  product: 'owletly',
  difficulty: 'beginner',
  title_en: 'Getting started',
  title_bn: 'শুরু করা',
  summary_en: 'Find your way around.',
  summary_bn: '',
  position: 10,
  lessons: 2,
  minutes: 8,
  completed: 0,
  started: 0,
  percent: 0,
  status: 'not_started',
  completed_at: null,
  lesson_list: [summary('roles', 10, { has_quiz: true, title_en: 'Invite your team' }), summary('first-order', 20, { title_en: 'Take your first order', minutes: 6 })],
}

const lesson = (over: Partial<Lesson> = {}): Lesson => ({
  ...summary('roles', 10, { has_quiz: true, title_en: 'Invite your team', title_bn: 'টিমকে যুক্ত করুন' }),
  course_id: 'c1',
  course_slug: 'getting-started',
  contexts: ['team'],
  body_en: '## Roles\n\nOwner can do everything.',
  body_bn: '## ভূমিকা\n\nমালিক সব করতে পারেন।',
  quiz: [
    {
      id: 'q1',
      prompt_en: 'Your packer moves stock. Which role fits?',
      prompt_bn: 'কোন ভূমিকা?',
      options: [
        { id: 'owner', text_en: 'Owner', text_bn: 'মালিক' },
        { id: 'warehouse', text_en: 'Warehouse', text_bn: 'গুদাম' },
      ],
    },
  ],
  progress: null,
  prev_lesson_id: null,
  next_lesson_id: 'first-order',
  ...over,
})

const graded = (passed: boolean): QuizResult => ({
  lesson_id: 'roles',
  correct: passed ? 1 : 0,
  total: 1,
  score: passed ? 100 : 0,
  pass_percent: 60,
  passed,
  questions: [{ id: 'q1', chosen: passed ? 'warehouse' : 'owner', correct: passed, correct_option: 'warehouse', explain_en: 'Warehouse covers stock and dispatch.', explain_bn: '' }],
  lesson_completed: passed,
  course_completed: false,
  progress: { lesson_id: 'roles', course_id: 'c1', status: passed ? 'completed' : 'started', started_at: '', completed_at: null, quiz_attempts: 1, quiz_best_score: 0, quiz_passed: passed },
})

function api(extra: Handler[] = []) {
  let attempt = 0
  const handlers: Handler[] = [
    ...extra,
    ({ method, path }) => (method === 'GET' && path === '/v1/edu/courses' ? { body: { data: [course], settings } } : undefined),
    ({ method, path }) => (method === 'GET' && path === '/v1/edu/courses/getting-started' ? { body: course } : undefined),
    ({ method, path }) => (method === 'GET' && path === '/v1/edu/lessons/roles' ? { body: lesson() } : undefined),
    ({ method, path }) =>
      method === 'POST' && path === '/v1/edu/lessons/roles/start'
        ? { body: { lesson_id: 'roles', course_id: 'c1', status: 'started', started_at: '', completed_at: null, quiz_attempts: 0, quiz_best_score: null, quiz_passed: false } }
        : undefined,
    ({ method, path }) => (method === 'POST' && path === '/v1/edu/lessons/roles/quiz' ? { body: graded(attempt++ > 0) } : undefined),
  ]
  return fakeApi(handlers)
}

afterEach(() => {
  vi.restoreAllMocks()
  try {
    window.localStorage.clear()
  } catch {
    /* ignore */
  }
})

describe('owlEDU lesson player', () => {
  it('opens the lesson once, grades the quiz with instant feedback, then celebrates and offers the next lesson', async () => {
    const user = userEvent.setup()
    const { client, calls } = api()
    renderAt(<LessonPage />, { path: '/edu/lessons/roles', route: '/edu/lessons/:lessonRef', client, roles: ['owner'] })

    expect(await screen.findByRole('heading', { level: 1, name: 'Invite your team' })).toBeInTheDocument()
    expect(screen.getByText('4 min read')).toBeInTheDocument()
    await waitFor(() => expect(calls.filter((c) => c.path === '/v1/edu/lessons/roles/start')).toHaveLength(1))

    const check = screen.getByRole('button', { name: 'Check answers' })
    expect(check).toBeDisabled()

    // a wrong answer: marked at once, the right one shown, an explanation, and a retry
    await user.click(screen.getByRole('radio', { name: 'Owner' }))
    await user.click(check)
    expect(await screen.findByText('Not quite')).toBeInTheDocument()
    expect(screen.getByText('The right answer')).toBeInTheDocument()
    expect(screen.getByText('Warehouse covers stock and dispatch.')).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/v1/edu/lessons/roles/quiz')?.body).toEqual({ answers: { q1: 'owner' } })
    expect(screen.queryByRole('region', { name: 'Lesson done.' })).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Try again' }))
    await user.click(screen.getByRole('radio', { name: 'Warehouse' }))
    await user.click(screen.getByRole('button', { name: 'Check answers' }))

    // passed: the lesson-done moment with the next lesson and its length (brand §8.3)
    const done = await screen.findByRole('region', { name: 'Lesson done.' })
    expect(within(done).getByText('Next: Take your first order (6 min).')).toBeInTheDocument()
    const next = within(done).getByRole('link', { name: /Next lesson/ })
    expect(next).toHaveAttribute('href', '/edu/lessons/first-order')
    await waitFor(() => expect(next).toHaveFocus())
    expect(screen.getAllByText('Lesson done.').length).toBeGreaterThan(0)
  })

  it('switches the lesson to Bangla and remembers the choice', async () => {
    const user = userEvent.setup()
    const { client } = api()
    renderAt(<LessonPage />, { path: '/edu/lessons/roles', route: '/edu/lessons/:lessonRef', client, roles: ['owner'] })
    await screen.findByRole('heading', { level: 1, name: 'Invite your team' })
    await user.click(screen.getByRole('radio', { name: 'বাংলা' }))
    const h1 = screen.getByRole('heading', { level: 1, name: 'টিমকে যুক্ত করুন' })
    expect(h1).toHaveAttribute('lang', 'bn')
    expect(screen.getByText('মালিক সব করতে পারেন।')).toBeInTheDocument()
    expect(window.localStorage.getItem('owletly.console.edu.lang')).toBe('bn')
  })
})

describe('owlEDU lesson without a quiz, under reduced motion', () => {
  it('marks it done, shows a still owl with no particles and brings the moment into view without gliding', async () => {
    const user = userEvent.setup()
    const reduce = vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) =>
        ({
          matches: query.includes('prefers-reduced-motion'),
          media: query,
          onchange: null,
          addListener: () => {},
          removeListener: () => {},
          addEventListener: () => {},
          removeEventListener: () => {},
          dispatchEvent: () => false,
        }) as unknown as MediaQueryList,
    )
    const scroll = vi.spyOn(window.HTMLElement.prototype, 'scrollIntoView')
    const plain = { ...lesson(), ...summary('first-order', 20, { title_en: 'Take your first order', minutes: 6 }), quiz: [], next_lesson_id: null, prev_lesson_id: 'roles' }
    const { client, calls } = api([
      ({ method, path }) => (method === 'GET' && path === '/v1/edu/lessons/first-order' ? { body: plain } : undefined),
      ({ method, path }) => (method === 'POST' && path === '/v1/edu/lessons/first-order/start' ? { body: { ...graded(false).progress, lesson_id: 'first-order' } } : undefined),
      ({ method, path }) =>
        method === 'POST' && path === '/v1/edu/lessons/first-order/complete'
          ? { body: { progress: { ...graded(true).progress, lesson_id: 'first-order' }, course_completed: true, already_completed: false } }
          : undefined,
    ])
    const { container } = renderAt(<LessonPage />, { path: '/edu/lessons/first-order', route: '/edu/lessons/:lessonRef', client, roles: ['owner'] })
    await user.click(await screen.findByRole('button', { name: 'Mark lesson as done' }))
    const done = await screen.findByRole('region', { name: 'Lesson done.' })
    expect(within(done).getAllByText('Course complete. Every lesson in this course is done.').length).toBeGreaterThan(0)
    expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/edu/lessons/first-order/complete')).toBe(true)
    // reduced motion: the owl holds still and no feathers or sparkles are drawn
    expect(done.querySelector('svg[data-owl]')?.getAttribute('data-owl')).toBe('static')
    expect(container.querySelectorAll('.owl-particle')).toHaveLength(0)
    expect(scroll).toHaveBeenCalledWith(expect.objectContaining({ behavior: 'auto' }))
    // the last lesson of the course leads back to the course
    expect(within(done).getByRole('link', { name: 'Back to the course' })).toHaveAttribute('href', '/edu/courses/getting-started')
    reduce.mockRestore()
  })
})

describe('owlEDU academy home', () => {
  it('shows where to continue, the streak and courses by product', async () => {
    const progress: Summary = {
      user_id: 'u1',
      lessons_started: 1,
      lessons_completed: 1,
      lessons_total: 2,
      courses_completed: 0,
      courses_total: 1,
      minutes_learned: 4,
      quizzes_passed: 1,
      streak: { current: 3, longest: 5, last_day: '2026-12-03', active_today: true, timezone: 'Asia/Dhaka' },
      courses: [course],
      recent: [],
      next: course.lesson_list[1],
      settings,
    }
    const { client } = api([({ method, path }) => (method === 'GET' && path === '/v1/edu/progress' ? { body: progress } : undefined)])
    renderAt(<AcademyPage />, { path: '/edu', client, roles: ['viewer'] })
    expect(await screen.findByText('Continue where you left off')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Continue lesson/ })).toHaveAttribute('href', '/edu/lessons/first-order')
    expect(screen.getByText('3')).toBeInTheDocument()
    expect(screen.getByText('days in a row')).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: /Getting started/ })).toHaveAttribute('href', '/edu/courses/getting-started')
    expect(screen.getByRole('img', { name: 'Not started, 0%' })).toBeInTheDocument()
  })
})

describe('owlEDU team progress (B-10, P2s)', () => {
  const team = {
    published_lessons: 4,
    published_courses: 1,
    quiz_required: true,
    members: [
      { user_id: 'u2', lessons_started: 3, lessons_completed: 2, quizzes_passed: 1, quiz_attempts: 3, courses_completed: 0, last_activity_day: '2026-12-06', learning_days: 2 },
      { user_id: 'gone', lessons_started: 1, lessons_completed: 1, quizzes_passed: 0, quiz_attempts: 0, courses_completed: 0, learning_days: 1 },
    ],
  }
  const member = (id: string, name: string, disabled = false) => ({
    id,
    user_id: id,
    email: `${id}@shop.test`,
    name,
    roles: ['sales' as const],
    created_at: '',
    last_login_at: null,
    disabled_at: disabled ? '2026-12-01' : null,
    branch_ids: null,
  })

  it('joins progress with names, lists who has not started, and leaves out disabled members', () => {
    const rows = teamRows(team, [member('u2', 'Rina'), member('u3', 'Karim'), member('u4', 'Old', true)])
    expect(rows.map((r) => [r.name, r.lessons_completed, r.percent])).toEqual([
      ['Rina', 2, 50],
      ['Former member gone', 1, 25],
      ['Karim', 0, 0],
    ])
  })

  it('owners see each person’s lessons, quizzes and last day of learning', async () => {
    const { client } = api([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/edu/team' ? { body: team } : undefined),
      ({ path }) => (path === '/v1/identity/users' ? { body: { data: [member('u2', 'Rina'), member('u3', 'Karim')], next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/edu/progress' ? { status: 404, body: { type: 'x', title: 'x', status: 404, code: 'nope' } } : undefined),
    ])
    renderAt(<AcademyPage />, { path: '/edu', client, roles: ['owner'] })
    const list = await screen.findByRole('list', { name: 'Team members’ progress' })
    expect(within(list).getByText('Rina')).toBeInTheDocument()
    expect(within(list).getByText(/2 of 4 lessons · 1 quiz passed \(3 tries\)/)).toBeInTheDocument()
    expect(within(list).getByText('Not started yet')).toBeInTheDocument()
    expect(screen.getByText(/A lesson with a quiz counts as done only when its quiz is passed/)).toBeInTheDocument()
  })

  // Review 2 (S4): a failed members list (a 5xx, or a custom admin role without users.read) left the skeleton forever.
  it('when the members list fails, still shows the progress (without names) and says why, with a retry', async () => {
    const user = userEvent.setup()
    let usersOk = false
    const { client, calls } = api([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/edu/team' ? { body: team } : undefined),
      ({ path }) =>
        path === '/v1/identity/users'
          ? usersOk
            ? { body: { data: [member('u2', 'Rina'), member('u3', 'Karim')], next_cursor: null } }
            : { status: 403, body: { type: 'about:blank', title: 'Forbidden', status: 403, code: 'forbidden', detail: 'missing permission users.read' } }
          : undefined,
      ({ path }) => (path === '/v1/edu/progress' ? { status: 404, body: { type: 'x', title: 'x', status: 404, code: 'nope' } } : undefined),
    ])
    renderAt(<AcademyPage />, { path: '/edu', client, roles: ['owner'] })
    const list = await screen.findByRole('list', { name: 'Team members’ progress' })
    expect(within(list).getByText('Member u2')).toBeInTheDocument()
    expect(within(list).getByText(/2 of 4 lessons/)).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(/Names could not be loaded. Your role cannot read the members list/)
    usersOk = true
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await within(list).findByText('Rina')).toBeInTheDocument()
    expect(calls.filter((c) => c.path.startsWith('/v1/identity/users')).length).toBeGreaterThan(1)
  })

  it('when the team progress fails, says why with a retry instead of loading forever', async () => {
    const user = userEvent.setup()
    let teamOk = false
    const { client } = api([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/edu/team' ? (teamOk ? { body: team } : { status: 502, body: { type: 'x', title: 'Bad gateway', status: 502, code: 'upstream' } }) : undefined),
      ({ path }) => (path === '/v1/identity/users' ? { body: { data: [member('u2', 'Rina')], next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/edu/progress' ? { status: 404, body: { type: 'x', title: 'x', status: 404, code: 'nope' } } : undefined),
    ])
    renderAt(<AcademyPage />, { path: '/edu', client, roles: ['owner'] })
    const section = (await screen.findByRole('heading', { name: /Your team’s learning/ })).closest('section')!
    expect(await within(section).findByRole('alert')).toHaveTextContent(/not answering/)
    teamOk = true
    await user.click(within(section).getByRole('button', { name: 'Try again' }))
    expect(await within(section).findByText('Rina')).toBeInTheDocument()
  })
})

describe('contextual Learn tip', () => {
  const tip = summary('connect-channels', 10, { product: 'keeper', title_en: 'Connect your channels', minutes: 5 })

  it('shows one unread lesson for the screen and hides it on “Not now”', async () => {
    const user = userEvent.setup()
    let dismissed = false
    const { client, calls } = fakeApi([
      ({ method, path }) => (method === 'GET' && path === '/v1/edu/tips' ? { body: { enabled: true, product: 'keeper', context: 'orders', data: dismissed ? [] : [tip] } } : undefined),
      ({ method, path }) => (method === 'POST' && path === '/v1/edu/lessons/connect-channels/dismiss' ? ((dismissed = true), { status: 204, body: null }) : undefined),
    ])
    renderAt(<LearnTip />, { path: '/sales/orders', client, roles: ['sales'] })
    const link = await screen.findByRole('link', { name: 'Connect your channels' })
    expect(link).toHaveAttribute('href', '/edu/lessons/connect-channels')
    expect(calls[0]?.path).toBe('/v1/edu/tips?product=keeper&context=orders&limit=1')
    await user.click(screen.getByRole('button', { name: /Not now/ }))
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Learn' })).not.toBeInTheDocument())
  })

  it('stays out of the way when tips are off or the screen has none', async () => {
    const { client, calls } = fakeApi([({ path }) => (path === '/v1/edu/tips' ? { body: { enabled: false, data: [tip] } } : undefined)])
    renderAt(<LearnTip />, { path: '/sales/orders', client, roles: ['sales'] })
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(screen.queryByRole('complementary', { name: 'Learn' })).not.toBeInTheDocument()

    const other = fakeApi([])
    renderAt(<LearnTip />, { path: '/sales/orders/123', client: other.client, roles: ['sales'] })
    expect(other.calls).toHaveLength(0)
  })
})
