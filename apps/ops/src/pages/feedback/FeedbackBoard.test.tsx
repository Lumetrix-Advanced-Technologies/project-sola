import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { actionCalls, fakeCore, opsAction, opsMe, renderOps, stubDialogs, type Handler } from '../../test/alphaHarness'
import { clusterDiff, clusterForm, testersHear, type FeedbackCluster } from '../../lib/feedback'
import { FeedbackPage } from './FeedbackPage'

// ops → Feedback → Board (D-1127: Owletly sorts every report; a person overrides and moves clusters to released).

const ALL = ['ops.action.run', 'ops.incident.read', 'ops.incident.manage']
const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'

const cluster = (over: Partial<FeedbackCluster> = {}): FeedbackCluster => ({
  id: 'c0000000-0000-0000-0000-0000000000a1',
  title: 'bKash charged the shopper twice on the order page',
  area: 'sales',
  area_label: 'Orders and sales',
  kind: 'bug',
  severity: 'high',
  severity_reasons: ['money'],
  team: 'keeper',
  team_label: 'owlKEEPER',
  status: 'triaged',
  reports: 3,
  reporters: 2,
  workspaces: 2,
  duplicates: 1,
  assignee: '',
  bug_ref: '',
  note: '',
  released_in: '',
  escalated_severity: 'high',
  escalated_at: '2026-12-11T04:01:00Z',
  first_seen: '2026-12-11T04:00:00Z',
  last_seen: '2026-12-11T05:00:00Z',
  created_at: '2026-12-11T04:00:00Z',
  updated_at: '2026-12-11T05:00:00Z',
  ...over,
})

const A = cluster()
const B = cluster({ id: 'c0000000-0000-0000-0000-0000000000b2', title: 'Courier label prints blank', area: 'stock', area_label: 'Products and stock', team: 'erp', team_label: 'owlERP', severity: 'normal', severity_reasons: [], reports: 1, workspaces: 1, duplicates: 0, escalated_severity: '', escalated_at: undefined })

const board = {
  data: [A, B],
  open_by_team: { keeper: 1, erp: 1 },
  areas: [
    { id: 'sales', label: 'Orders and sales', team: 'keeper' },
    { id: 'stock', label: 'Products and stock', team: 'erp' },
    { id: 'payments', label: 'Payments', team: 'platform' },
  ],
  teams: [
    { id: 'platform', label: 'Owletly platform' },
    { id: 'keeper', label: 'owlKEEPER' },
    { id: 'erp', label: 'owlERP' },
  ],
}

const detail = {
  cluster: A,
  reports: [
    { id: 'f1', tenant_id: T1, created_at: '2026-12-11T04:00:00Z', kind: 'bug', severity: 'high', reported_kind: 'bug', reported_severity: 'normal', severity_reasons: ['money'], status: 'triaged', app: 'console', app_version: 'v0.7.0', page: '/sales/orders/#', text: 'bKash charged the shopper twice on the order page', has_screenshot: false, similarity: 0, duplicate_of: null, triage_source: 'auto', recent_errors: 2, area: 'sales', team: 'keeper' },
    { id: 'f2', tenant_id: T1, created_at: '2026-12-11T05:00:00Z', kind: 'bug', severity: 'high', reported_kind: 'bug', reported_severity: 'high', severity_reasons: ['money'], status: 'triaged', app: 'console', app_version: 'v0.7.0', page: '/sales/orders/#', text: 'When the shopper pays with bKash the money is taken twice', has_screenshot: true, similarity: 0.62, duplicate_of: null, triage_source: 'auto', recent_errors: 0, area: 'sales', team: 'keeper' },
  ],
}

function boardCore(perms = ALL, extra: Handler[] = []) {
  return fakeCore([opsMe(perms), opsAction('notify.feedback_clusters', board), opsAction('notify.feedback_cluster', detail), ...extra])
}

beforeEach(stubDialogs)
afterEach(() => vi.unstubAllGlobals())

describe('ops → Feedback → Board', () => {
  it('shows the clusters with their severity, why, the team, the counts and the on-call alert', async () => {
    const core = boardCore()
    renderOps(<FeedbackPage />, { core, path: '/feedback' })
    const table = await screen.findByRole('table', { name: 'Feedback clusters' })
    const row = (await within(table).findByText(A.title)).closest('tr')!
    expect(within(row).getByText('High')).toBeInTheDocument()
    expect(within(row).getByText('Money')).toBeInTheDocument()
    expect(within(row).getAllByText('owlKEEPER').length).toBeGreaterThan(0)
    expect(within(row).getByText('3')).toBeInTheDocument()
    expect(within(row).getByText('on-call')).toBeInTheDocument()
    expect(screen.getByRole('group', { name: 'Open clusters by team' })).toHaveTextContent('owlKEEPER1')
    // read once, as an action, with the board's default statuses (not closed yet)
    const reads = actionCalls(core.calls, 'notify.feedback_clusters')
    expect(reads).toHaveLength(1)
    expect((reads[0]!.body as { input: { status: string[] } }).input.status).toEqual(['new', 'triaged', 'in_progress', 'fixed'])
  })

  it('filters by team from the counts, and reads again', async () => {
    const user = userEvent.setup()
    const core = boardCore()
    renderOps(<FeedbackPage />, { core, path: '/feedback' })
    await user.click(within(await screen.findByRole('group', { name: 'Open clusters by team' })).getByRole('button', { name: /owlERP/ }))
    await waitFor(() => expect(actionCalls(core.calls, 'notify.feedback_clusters')).toHaveLength(2))
    expect((actionCalls(core.calls, 'notify.feedback_clusters')[1]!.body as { input: { team: string } }).input.team).toBe('erp')
  })

  it('opens a cluster from the on-call link and saves only what changed; testers are told what they will hear', async () => {
    const user = userEvent.setup()
    const core = boardCore(ALL, [opsAction('notify.feedback_cluster_update', (b: { input: object }) => ({ ...A, ...b.input }))])
    renderOps(<FeedbackPage />, { core, path: `/feedback?cluster=${A.id}` })
    const drawer = await screen.findByRole('dialog', { name: A.title })
    expect(await within(drawer).findByText('When the shopper pays with bKash the money is taken twice')).toBeInTheDocument()
    expect(within(drawer).getByText('62% alike')).toBeInTheDocument()
    expect(within(drawer).getByText('2 recent errors')).toBeInTheDocument()
    expect(within(drawer).getByText('tester said normal')).toBeInTheDocument()
    const save = within(drawer).getByRole('button', { name: 'Save' })
    expect(save).toBeDisabled()
    await user.selectOptions(within(drawer).getByLabelText('Area'), 'payments')
    expect(within(drawer).getByLabelText(/^Team/)).toHaveValue('platform') // a new area goes to its team
    await user.selectOptions(within(drawer).getByLabelText('Status'), 'released')
    await user.type(within(drawer).getByLabelText(/^Released in/), 'v0.7.2')
    await user.type(within(drawer).getByLabelText(/^Bug/), 'bug-0612')
    expect(within(drawer).getByText(/3 testers will see it in the app and get an email/)).toBeInTheDocument()
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    await waitFor(() => expect(actionCalls(core.calls, 'notify.feedback_cluster_update')).toHaveLength(1))
    expect((actionCalls(core.calls, 'notify.feedback_cluster_update')[0]!.body as { input: unknown }).input).toEqual({
      cluster_id: A.id,
      area: 'payments',
      team: 'platform',
      status: 'released',
      released_in: 'v0.7.2',
      bug_ref: 'BUG-0612',
    })
  })

  it('splits a report out and merges a cluster into another', async () => {
    const user = userEvent.setup()
    const core = boardCore(ALL, [opsAction('notify.feedback_move', { ...B }), opsAction('notify.feedback_cluster_merge', { ...B, reports: 4 })])
    renderOps(<FeedbackPage />, { core, path: '/feedback' })
    await user.click(await screen.findByText(A.title))
    const drawer = await screen.findByRole('dialog', { name: A.title })
    const reports = await within(drawer).findAllByRole('button', { name: 'Split out' })
    await user.click(reports[1]!)
    await waitFor(() => expect(actionCalls(core.calls, 'notify.feedback_move')).toHaveLength(1))
    expect((actionCalls(core.calls, 'notify.feedback_move')[0]!.body as { input: unknown }).input).toEqual({ feedback_id: 'f2' })
    await user.selectOptions(within(drawer).getByLabelText('Merge this cluster into'), B.id)
    await user.click(within(drawer).getByRole('button', { name: 'Merge' }))
    await waitFor(() => expect(actionCalls(core.calls, 'notify.feedback_cluster_merge')).toHaveLength(1))
    expect((actionCalls(core.calls, 'notify.feedback_cluster_merge')[0]!.body as { input: unknown }).input).toEqual({ into_cluster_id: B.id, from_cluster_id: A.id })
  })

  it('an operator without ops.action.run sees no board and runs nothing', async () => {
    const core = boardCore(['ops.incident.read'])
    renderOps(<FeedbackPage />, { core, path: '/feedback' })
    expect(await screen.findByText(/read-only for this/)).toBeInTheDocument()
    expect(actionCalls(core.calls, 'notify.feedback_clusters')).toHaveLength(0)
  })
})

describe('the board’s helpers', () => {
  it('sends only what changed and says what testers will hear', () => {
    expect(clusterDiff(A, clusterForm(A))).toBeNull()
    expect(clusterDiff(A, { ...clusterForm(A), status: 'resolved', notify: true })).toEqual({ cluster_id: A.id, status: 'resolved', notify_testers: true })
    expect(clusterDiff(A, { ...clusterForm(A), title: '  ', assignee: ' Nusrat ' })).toEqual({ cluster_id: A.id, assignee: 'Nusrat' })
    expect(testersHear(A, 'fixed', false)).toMatch(/3 testers .* email/)
    expect(testersHear(A, 'wont_fix', false)).toBe('3 testers will see it in the app.')
    expect(testersHear({ reports: 1, status: 'triaged' }, 'in_progress', false)).toBe('1 tester will see that the team is working on it.')
    expect(testersHear(A, 'triaged', true)).toBeNull()
  })
})
