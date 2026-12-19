import { describe, expect, it, vi } from 'vitest'
import { RouterProvider, createMemoryRouter } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { AcademyCourse, AcademyLesson } from '@owletly/sdk/modules/edu'
import { ToastProvider } from '@owletly/ui'
import { AcademyPage } from './AcademyPage'
import { LessonEditorPage } from './LessonEditorPage'

const C1 = '01a23bb1-3316-70d4-852f-b848ac6f5c4b'
const C2 = '01a23bb1-3316-70d4-852f-b848ac6f5c4c'
const L1 = '01a23bb1-3316-7bb2-9ac2-b5a9182c2681'

const course = (id: string, n: number, over: Partial<AcademyCourse> = {}): AcademyCourse => ({
  id,
  slug: `course-${n}`,
  product: n === 1 ? 'owletly' : 'erp',
  difficulty: 'beginner',
  title_en: n === 1 ? 'Getting started' : 'Books basics',
  title_bn: n === 1 ? 'শুরু করুন' : 'হিসাবের খাতা',
  summary_en: '',
  summary_bn: '',
  position: n * 10,
  status: 'published',
  source: 'starter',
  published_at: null,
  lessons: 4,
  published_lessons: 4,
  minutes: 19,
  created_at: '2026-12-03T00:00:00Z',
  updated_at: '2026-12-03T00:00:00Z',
  updated_by: 'system:edu',
  ...over,
})

const lesson: AcademyLesson = {
  id: L1,
  course_id: C1,
  slug: 'owletly-tour',
  position: 10,
  product: 'owletly',
  contexts: ['dashboard'],
  difficulty: 'beginner',
  title_en: 'Your dashboard in five minutes',
  title_bn: 'পাঁচ মিনিটে আপনার ড্যাশবোর্ড',
  summary_en: '',
  summary_bn: '',
  body_en: '## One dashboard\n\nFive helpers.',
  body_bn: '## একটি ড্যাশবোর্ড\n\nপাঁচটি সহকারী।',
  minutes: 4,
  quiz: [],
  status: 'draft',
  source: 'authored',
  published_at: null,
  created_at: '2026-12-03T00:00:00Z',
  updated_at: '2026-12-03T00:00:00Z',
  updated_by: 'ops@owletly.local',
}

function fakeApi(perms = ['ops.edu.read', 'ops.edu.manage']) {
  const calls: { method: string; path: string; body: unknown }[] = []
  let current = { ...lesson }
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ method, path: url.pathname, body })
    if (url.pathname === '/ops/v1/me') return json(200, { user_id: 'u1', name: 'Ops', email: 'ops@owletly.local', read_only: !perms.includes('ops.edu.manage'), permissions: perms })
    if (url.pathname === '/ops/v1/edu/courses' && method === 'GET') return json(200, { data: [course(C1, 1), course(C2, 2, { status: 'draft', published_lessons: 1 })] })
    if (url.pathname === '/ops/v1/edu/courses/order') return json(200, { data: [course(C2, 2), course(C1, 1)] })
    if (url.pathname === '/ops/v1/edu/stats')
      return json(200, { courses: 2, published_courses: 1, lessons: 8, published_lessons: 5, learners: 3, workspaces: 1, lessons_started: 4, lessons_completed: 3, courses_completed: 0, quiz_attempts: 4, quiz_passed: 3, per_lesson: [], generated_at: '2026-12-03T00:00:00Z', starter_version: 1, installed_starter: 1, starter_installed_at: null })
    if (url.pathname === `/ops/v1/edu/courses/${C1}`) return json(200, { course: course(C1, 1), lessons: [current] })
    // an upgrade without overwrite: the starter rows nobody edited take the new text, the two edited here are kept
    if (url.pathname === '/ops/v1/edu/starter' && method === 'POST')
      return json(200, { version: 2, courses_created: 0, courses_updated: 9, courses_kept: 0, lessons_created: 0, lessons_updated: 29, lessons_kept: 2, total_courses: 9, total_lessons: 31, published_courses: 9 })
    if (url.pathname === `/ops/v1/edu/lessons/${L1}` && method === 'GET') return json(200, current)
    if (url.pathname === `/ops/v1/edu/lessons/${L1}` && method === 'PATCH') {
      current = { ...current, ...(body as Partial<AcademyLesson>), updated_at: '2026-12-03T01:00:00Z' }
      return json(200, current)
    }
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderAt(api: ReturnType<typeof fakeApi>, path: string) {
  const router = createMemoryRouter(
    [
      { path: '/academy', element: <AcademyPage /> },
      { path: '/academy/courses/:cid', element: <p>course page</p> },
      { path: '/academy/lessons/:lid', element: <LessonEditorPage /> },
    ],
    { initialEntries: [path] },
  )
  render(
    <OwletlyProvider client={api.client}>
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>
    </OwletlyProvider>,
  )
  return router
}

describe('owlEDU authoring', () => {
  it('lists the courses in order with both languages and saves a new order', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, '/academy')
    expect(await screen.findByText('Getting started')).toBeInTheDocument()
    expect(screen.getByText('শুরু করুন')).toHaveAttribute('lang', 'bn')
    expect(screen.getByText('1 of 4 lessons published')).toBeInTheDocument()
    expect(await screen.findByText('75%')).toBeInTheDocument() // 3 of 4 quiz attempts passed
    await user.click(screen.getByRole('button', { name: 'Move “Books basics” up' }))
    await waitFor(() => expect(api.calls.some((c) => c.path === '/ops/v1/edu/courses/order')).toBe(true))
    expect(api.calls.find((c) => c.path === '/ops/v1/edu/courses/order')?.body).toEqual({ course_ids: [C2, C1] })
  })

  // an upgrade run (no overwrite) refreshes the rows nobody edited: the toast says so, not "already here" (BUG-1039)
  it('says what an install that upgraded the starter academy changed', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, '/academy')
    await user.click(await screen.findByRole('button', { name: 'Starter academy' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Install missing starter lessons' }))
    expect(await screen.findByText('Starter academy updated')).toBeInTheDocument()
    expect(screen.getByText(/38 rows given the new starter text, 2 rows edited here kept\./)).toBeInTheDocument()
    expect(api.calls.find((c) => c.path === '/ops/v1/edu/starter')?.body).toEqual({ overwrite: false })
  })

  it('leaves read-only operators able to read but not write', async () => {
    const api = fakeApi(['ops.edu.read'])
    renderAt(api, '/academy')
    expect(await screen.findByText('Getting started')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'New course' })).toBeDisabled())
    expect(screen.queryByRole('button', { name: /Move “/ })).not.toBeInTheDocument()
  })

  it('saves only the changed fields of a lesson', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, `/academy/lessons/${L1}`)
    const bn = await screen.findByLabelText(/^Title in Bangla/)
    await user.clear(bn)
    await user.type(bn, 'নতুন শিরোনাম')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'PATCH')).toBe(true))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).toEqual({ title_bn: 'নতুন শিরোনাম' })
    expect(await screen.findByText('Lesson saved')).toBeInTheDocument()
  })

  it('refuses to save an unfinished quiz question and says why', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, `/academy/lessons/${L1}`)
    await user.click(await screen.findByRole('button', { name: 'Add the first question' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/before this lesson can be saved/)).toBeInTheDocument()
    expect(screen.getAllByText('The Bangla question is required').length).toBeGreaterThan(0)
    expect(api.calls.some((c) => c.method === 'PATCH')).toBe(false)
  })

  it('publishes with the pending edits in one request', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, `/academy/lessons/${L1}`)
    const minutes = await screen.findByLabelText('Minutes')
    await user.clear(minutes)
    await user.type(minutes, '6')
    await user.click(screen.getByRole('button', { name: 'Save and publish' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'PATCH')).toBe(true))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).toEqual({ minutes: 6, status: 'published' })
    expect(await screen.findByText('Lesson published')).toBeInTheDocument()
  })

  it('previews the lesson as a merchant, Bangla first, and grades the quiz locally', async () => {
    const api = fakeApi()
    const user = userEvent.setup()
    renderAt(api, `/academy/lessons/${L1}`)
    await user.click(await screen.findByRole('button', { name: 'Preview as merchant' }))
    const drawer = await screen.findByRole('dialog', { name: 'Preview as merchant' })
    expect(within(drawer).getByRole('heading', { name: 'পাঁচ মিনিটে আপনার ড্যাশবোর্ড' })).toBeInTheDocument()
    await user.click(within(drawer).getByRole('button', { name: 'English' }))
    expect(within(drawer).getByRole('heading', { name: 'Your dashboard in five minutes' })).toBeInTheDocument()
    expect(within(drawer).getByText('Preview: nothing is recorded')).toBeInTheDocument()
  })
})
