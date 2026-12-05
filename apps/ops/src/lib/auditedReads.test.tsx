import { StrictMode, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { focusManager, onlineManager } from '@tanstack/react-query'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { JobStats, ModuleDetail, OutboxStatus, SettingsView, TenantBilling, TenantDetail } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { AccessReasonProvider, useAccessReason } from './access'
import { useAuditedQuery } from './audited'
import { AuditTrail } from '../components/AuditTrail'
import { EventsPage } from '../pages/EventsPage'
import { JobsPage } from '../pages/JobsPage'
import { TenantDetailPage } from '../pages/TenantDetailPage'
import { OpenPlatformSettings } from '../pages/connect/OpenPlatformTab'
import type { ConnectCtx } from '../pages/connect/shared'
import { SettingsTab } from '../pages/module/SettingsTab'
import { BillingPanel } from '../pages/tenant/BillingPanel'

/**
 * The audited-read rule (lib/audited.ts): a read of one tenant's data (sent with the operator's access reason, written
 * to its audit log as ops.tenant_data.viewed) happens only when the operator acts: opening the view, another filter or
 * access reason, or Refresh. Never on a timer, on window focus or on reconnect, so a tab left open writes no audit rows.
 * The real pages, under StrictMode, with the real query client defaults; the fake API counts every read sent with a
 * reason (an audited read).
 */

const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const REASON = 'INC-0042 billing dispute'
const OTHER = 'TICKET-77 owner call'
const q = (reason: string) => `reason=${encodeURIComponent(reason).replace(/%20/g, '+')}`

const tenant = {
  id: T1,
  slug: 'dhaka-threads',
  name: 'Dhaka Threads Ltd.',
  status: 'active',
  plan: 'growth',
  country: 'BD',
  currency: 'BDT',
  timezone: 'Asia/Dhaka',
  locale: 'bn-BD',
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  metadata: {},
  modules: { billing: true, connect: false },
  module_states: [],
  kill_switches: [],
  usage: {
    orders_today: 3,
    orders_7d: 21,
    order_value_today_minor: { BDT: 450000 },
    events_24h: 40,
    events_by_source_24h: { sales: 40 },
    jobs: { done: 5 },
    dead_letters: 0,
    audit_entries_30d: 2,
    last_activity_at: '2026-12-05T09:00:00Z',
    settings_overrides: [],
    flag_overrides: {},
    open_incidents: 0,
  },
} as unknown as TenantDetail

const billing = {
  tenant_id: T1,
  subscription: { plan: 'growth', status: 'active', rail: 'bkash', collection: 'owletly_managed', currency: 'BDT', amount: { minor: 499000, currency: 'BDT' }, interval: 'month', current_period_end: '2026-12-20T18:00:00Z', cancel_at_period_end: false },
  entitlements: { plan: 'growth', status: 'active', modules: ['books'], limits: {} },
  in_good_standing: true,
} as unknown as TenantBilling

const jobStats: JobStats = { by_status: { pending: 1 }, by_kind: [], oldest_due_seconds: 0, registered_kinds: [] }
const outbox = {
  mode: 'inprocess',
  pending: 0,
  retrying: 0,
  failed: 0,
  oldest_pending_seconds: 0,
  lag_seconds: 0,
  oldest_pending_at: null,
  published_last_hour: 0,
  dead_letters: 0,
  last_errors: [],
  failures: [],
  dead_letter_list: [],
  consumers: [],
} as unknown as OutboxStatus

const SCHEMA = { type: 'object', properties: { open_platform: { type: 'object', properties: { mcp_rpm: { type: 'integer' } } }, note: { type: 'string' } } }
const settingsView = (moduleId: string, tenantId: string | null) =>
  ({
    module_id: moduleId,
    tenant_id: tenantId,
    schema: SCHEMA,
    defaults: {},
    global: null,
    tenant: tenantId ? {} : null,
    effective: { open_platform: { mcp_rpm: 60 }, note: '' },
    global_meta: { exists: false, version: 0 },
    tenant_meta: tenantId ? { exists: false, version: 0 } : undefined,
    secrets: [],
    secret_paths: [],
    tenant_overrides: 0,
    global_only: false,
    global_only_paths: [],
  }) as unknown as SettingsView

const module = (id: string) => ({ manifest: { id, name: id, settings: { schema: SCHEMA }, publishes: [], consumes: [] } }) as unknown as ModuleDetail

function fakeApi() {
  const reads: string[] = []
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    if ((init?.method ?? 'GET') === 'GET') reads.push(url.pathname + url.search)
    const p = url.pathname
    if (p === '/ops/v1/me') return json({ user_id: 'u1', name: 'Ops', email: 'ops@owletly.local', read_only: false, permissions: ['ops.tenant.read', 'ops.tenant.manage', 'ops.billing.read', 'ops.action.run', 'ops.settings.read', 'ops.settings.write', 'ops.audit.read', 'ops.event.read', 'ops.job.read'] })
    if (p === '/ops/v1/tenants') return json({ data: [{ ...tenant, modules: undefined }], next_cursor: null })
    if (p === `/ops/v1/tenants/${T1}`) return json(tenant)
    if (p === `/ops/v1/tenants/${T1}/billing`) return json(billing)
    if (p === '/ops/v1/jobs/stats') return json(jobStats)
    if (p === '/ops/v1/outbox') return json(outbox)
    const settings = p.match(/^\/ops\/v1\/modules\/([^/]+)\/settings$/)
    if (settings) return json(settingsView(settings[1]!, url.searchParams.get('tenant_id')))
    return json({ data: [], next_cursor: null })
  })
  return {
    reads,
    /** The reads sent with an access reason: each one an audit row (ops.tenant_data.viewed). */
    audited: () => reads.filter((r) => /[?&]reason=/.test(r)),
    client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }),
  }
}

function renderOps(ui: ReactNode, path = '/') {
  const api = fakeApi()
  let setReason: (r: string) => void = () => undefined
  function ReasonHandle() {
    setReason = useAccessReason().setReason
    return null
  }
  render(
    <StrictMode>
      <MemoryRouter initialEntries={[path]}>
        <OwletlyProvider client={api.client}>
          <AccessReasonProvider>
            <ReasonHandle />
            <ToastProvider>{ui}</ToastProvider>
          </AccessReasonProvider>
        </OwletlyProvider>
      </MemoryRouter>
    </StrictMode>,
  )
  return { ...api, setReason: (r: string) => act(() => setReason(r)) }
}

const user = () => userEvent.setup({ advanceTimers: (ms) => vi.advanceTimersByTime(ms) })
/** Lets reads in flight (and a StrictMode remount's duplicate, if any) reach the fake API. */
const settle = () => act(() => vi.advanceTimersByTimeAsync(200))
/** The operator does nothing for five minutes; the window loses and regains focus; the network drops and comes back. */
async function leaveOpen() {
  await act(() => vi.advanceTimersByTimeAsync(5 * 60_000))
  act(() => {
    focusManager.setFocused(false)
    focusManager.setFocused(true)
    onlineManager.setOnline(false)
    onlineManager.setOnline(true)
  })
  await settle()
}
const after = (all: string[], before: string[]) => all.slice(before.length)

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  window.sessionStorage.setItem('owletly.ops.access-reason', REASON)
})
afterEach(() => {
  vi.useRealTimers()
  window.sessionStorage.clear()
  focusManager.setFocused(undefined)
  onlineManager.setOnline(true)
})

describe('an audited read happens only on an operator action', () => {
  it('the tenant page: read on opening, never on a timer, focus or reconnect; Refresh reads it once more', async () => {
    const api = renderOps(
      <Routes>
        <Route path="/tenants/:tid" element={<TenantDetailPage />} />
      </Routes>,
      `/tenants/${T1}`,
    )
    await screen.findByRole('heading', { level: 1, name: 'Dhaka Threads Ltd.' })
    await settle()
    const opened = api.audited()
    expect(opened.filter((r) => r === `/ops/v1/tenants/${T1}?${q(REASON)}`)).toHaveLength(1)

    await leaveOpen()
    expect(api.audited()).toEqual(opened)

    await user().click(screen.getByRole('button', { name: 'Refresh' }))
    await settle()
    expect(after(api.audited(), opened)).toEqual([`/ops/v1/tenants/${T1}?${q(REASON)}`])
  })

  it('billing: the subscription and its invoice events are read on opening and on Refresh only', async () => {
    const api = renderOps(<BillingPanel t={tenant} />)
    await vi.waitFor(() => expect(api.audited()).toHaveLength(2))
    await settle()
    const opened = api.audited()
    expect(opened.map((r) => r.split('?')[0])).toEqual([`/ops/v1/tenants/${T1}/billing`, '/ops/v1/modules/billing/events'])

    await leaveOpen()
    expect(api.audited()).toEqual(opened)

    await user().click(screen.getByRole('button', { name: 'Refresh billing' }))
    await settle()
    expect(after(api.audited(), opened).map((r) => r.split('?')[0]).sort()).toEqual(['/ops/v1/modules/billing/events', `/ops/v1/tenants/${T1}/billing`])
    expect(after(api.audited(), opened).every((r) => r.includes(q(REASON)))).toBe(true)
  })

  it('events: every module’s events still poll (not audited); one tenant’s are read on choosing it and on Refresh only', async () => {
    const api = renderOps(<EventsPage />)
    const events = (rs: string[]) => rs.filter((r) => r.startsWith('/ops/v1/events/recent?'))
    await vi.waitFor(() => expect(events(api.reads)).toHaveLength(1))
    await settle()
    const platformReads = events(api.reads).length
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(events(api.reads).length).toBeGreaterThan(platformReads) // a platform-wide read is not audited: it may poll
    expect(api.audited()).toEqual([])

    const tenantPicker = await screen.findByRole('combobox', { name: 'Tenant' })
    await screen.findByRole('option', { name: /Dhaka Threads Ltd\./ })
    await user().selectOptions(tenantPicker, T1)
    await settle()
    const opened = api.audited()
    expect(events(opened)).toHaveLength(1)
    expect(opened[0]).toContain(`tenant_id=${T1}`)

    await leaveOpen()
    expect(api.audited()).toEqual(opened)

    await user().click(screen.getByRole('button', { name: 'Refresh events' }))
    await settle()
    expect(after(api.audited(), opened)).toEqual([opened[0]])
  })

  it('jobs: one tenant’s jobs are read on opening and on Refresh only; the job stats (not audited) keep polling', async () => {
    const api = renderOps(<JobsPage />, `/jobs?tenant=${T1}`)
    const stats = (rs: string[]) => rs.filter((r) => r.startsWith('/ops/v1/jobs/stats')).length
    await vi.waitFor(() => expect(api.audited()).toHaveLength(1))
    await settle()
    const opened = api.audited()
    expect(opened).toHaveLength(1)
    expect(opened[0]).toMatch(new RegExp(`^/ops/v1/jobs\\?.*tenant_id=${T1}`))
    const statsReads = stats(api.reads)

    await leaveOpen()
    expect(api.audited()).toEqual(opened)
    expect(stats(api.reads)).toBeGreaterThan(statsReads)

    await user().click(screen.getByRole('button', { name: 'Refresh jobs' }))
    await settle()
    expect(after(api.audited(), opened)).toEqual([opened[0]])
  })

  it('the hooks themselves: no automatic refetch reaches an audited read, whatever its options say', async () => {
    function Probe({ audited }: { audited?: boolean }) {
      const { reason } = useAccessReason()
      // the option types leave the automatic refetches out; a cast must not bring them back
      const forced = { audited, refetchInterval: 1_000, refetchOnWindowFocus: 'always', refetchOnReconnect: 'always', refetchIntervalInBackground: true } as object
      const r = useAuditedQuery(['probe', audited ?? 'default', reason], (c) => c.get(`/ops/v1/probe?${audited === false ? '' : q(reason)}`), forced)
      return <p>{r.isSuccess ? `read ${String(audited)}` : 'loading'}</p>
    }
    const api = renderOps(
      <>
        <Probe />
        <Probe audited={false} />
      </>,
    )
    await screen.findByText('read undefined')
    await screen.findByText('read false')
    await settle()
    const probes = () => api.reads.filter((r) => r.startsWith('/ops/v1/probe'))
    const opened = probes()
    expect(api.audited()).toHaveLength(1)
    await leaveOpen()
    expect(api.audited()).toHaveLength(1) // audited (the default): never on its own
    expect(probes().length).toBeGreaterThan(opened.length + 100) // audited: false polls every second as asked
  })
})

describe('a new access reason is a new audited read, sent with that reason', () => {
  it('a tenant’s audit trail', async () => {
    const api = renderOps(<AuditTrail filter={{ tenant_id: T1 }} />)
    await screen.findByText('No changes recorded yet.')
    await settle()
    expect(api.audited()).toHaveLength(1)
    expect(api.audited()[0]).toContain(q(REASON))

    await api.setReason(OTHER)
    await settle()
    expect(api.audited()).toHaveLength(2)
    expect(api.audited()[1]).toBe(`/ops/v1/audit?tenant_id=${T1}&limit=5&${q(OTHER)}`)
  })

  it('a module’s settings on a tenant layer (Modules → Settings)', async () => {
    const api = renderOps(<SettingsTab module={module('sales')} tenantId={T1} setTenantId={() => undefined} />)
    const settingsReads = () => api.audited().filter((r) => r.startsWith('/ops/v1/modules/sales/settings?'))
    await settle()
    await settle()
    expect(settingsReads()).toEqual([`/ops/v1/modules/sales/settings?tenant_id=${T1}&${q(REASON)}`])

    await api.setReason(OTHER)
    await settle()
    await settle()
    expect(settingsReads()).toEqual([`/ops/v1/modules/sales/settings?tenant_id=${T1}&${q(REASON)}`, `/ops/v1/modules/sales/settings?tenant_id=${T1}&${q(OTHER)}`])
  })

  it('connect’s open platform settings on a workspace layer (Connect → Open platform)', async () => {
    const ctx = { module: module('connect') } as unknown as ConnectCtx
    const api = renderOps(<OpenPlatformSettings ctx={ctx} tenantId={T1} setTenantId={() => undefined} />)
    const settingsReads = () => api.audited().filter((r) => r.startsWith('/ops/v1/modules/connect/settings?'))
    await settle()
    await settle()
    expect(settingsReads()).toEqual([`/ops/v1/modules/connect/settings?tenant_id=${T1}&${q(REASON)}`])

    await api.setReason(OTHER)
    await settle()
    await settle()
    expect(settingsReads()).toEqual([`/ops/v1/modules/connect/settings?tenant_id=${T1}&${q(REASON)}`, `/ops/v1/modules/connect/settings?tenant_id=${T1}&${q(OTHER)}`])
  })

  it('the platform-wide layer sends no reason: it keeps its plain key and is not read again', async () => {
    const api = renderOps(<SettingsTab module={module('sales')} tenantId={null} setTenantId={() => undefined} />)
    await settle()
    await settle()
    const reads = api.reads.filter((r) => r.startsWith('/ops/v1/modules/sales/settings'))
    expect(reads).toEqual(['/ops/v1/modules/sales/settings'])
    await api.setReason(OTHER)
    await settle()
    expect(api.reads.filter((r) => r.startsWith('/ops/v1/modules/sales/settings'))).toEqual(reads)
  })
})
