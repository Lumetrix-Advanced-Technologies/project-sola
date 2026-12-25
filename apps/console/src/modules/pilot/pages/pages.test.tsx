import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PilotPolicies, PilotPolicyView } from '@owletly/sdk/modules/pilot'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { Component as Policies } from './Policies'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const MANAGER = { roles: ['branch_manager'], permissions: ['*.read', 'sales.*', 'pilot.policy.manage'] }

const row = (over: Partial<PilotPolicyView> = {}): PilotPolicyView => ({
  id: null,
  action: 'sales.order.confirm',
  branch_id: null,
  mode: 'off',
  currency: 'BDT',
  max_amount_minor: null,
  daily_count: null,
  daily_amount_minor: null,
  quiet_hours: null,
  version: 0,
  default: true,
  title: 'Confirm an order',
  money_out: false,
  caller_allowed: true,
  dry_run_days: 0,
  act_ready: false,
  effective_mode: 'off',
  owner_held: false,
  caller_held: false,
  ...over,
})

const view = (over: Partial<PilotPolicies> = {}, rows: PilotPolicyView[] = [row()]): PilotPolicies => ({
  data: rows,
  currency: 'BDT',
  zone: 'Asia/Dhaka',
  two_step_threshold_minor: 500000,
  act_available: false,
  dry_run_days_required: 7,
  can_override_dry_run: true,
  enabled: false,
  branch_ids: null,
  stopped: null,
  can_stop: false,
  can_release: false,
  ...over,
})

const ACTIONS = {
  data: [{ code: 'sales.order.confirm', title: 'Confirm an order', description: 'Confirms a draft order.', caller_allowed: true }],
  agent: { principal: null, active: false, actions: [], enabled: false },
}
const BRANCHES = { data: [{ id: 'b-main', name: 'Mirpur' }, { id: 'b-ctg', name: 'Chattogram Agrabad' }] }

function api(who: { roles: string[]; permissions: string[] }, policies: PilotPolicies, extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/pilot/policies' && method === 'GET' ? { body: policies } : undefined),
    ({ path }) => (path === '/v1/pilot/actions' ? { body: ACTIONS } : undefined),
    ({ path }) => (path === '/v1/stock/branches' ? { body: BRANCHES } : undefined),
  ])
}

beforeEach(() => window.localStorage.clear())

describe('Autopilot policies', () => {
  it('shows every action off in Bangla for a Bangladeshi workspace, with the plan and the two-step rule', async () => {
    const { client } = api(OWNER, view())
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'অটোপাইলট নীতি' })).toBeInTheDocument()
    expect(screen.getByText('অর্ডার নিশ্চিত করা')).toBeInTheDocument()
    expect(screen.getByText('বন্ধ')).toBeInTheDocument()
    expect(screen.getByText(/ERP প্ল্যান ও তার উপরে/)).toBeInTheDocument()
    expect(screen.getByText(/৳৫,০০০-এর বেশি টাকা/)).toBeInTheDocument()
    await userEvent.setup().click(screen.getByRole('radio', { name: 'English' }))
    expect(await screen.findByRole('heading', { name: 'Autopilot policies' })).toBeInTheDocument()
    expect(screen.getByText(/Money going out above ৳5,000/)).toBeInTheDocument()
  })

  it('explains how the autopilot works and what it costs, in Bangla and English (no token of its own, D-1681)', async () => {
    const { client } = api(OWNER, view())
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    const summary = await screen.findByText('অটোপাইলট কীভাবে কাজ করে')
    const help = summary.closest('details')!
    expect(help).not.toHaveAttribute('open')
    await userEvent.setup().click(summary)
    expect(help).toHaveAttribute('open')
    expect(within(help).getByText(/নিজের জন্য কোনো অ্যাকশন টোকেন নেয় না/)).toBeInTheDocument()
    expect(within(help).getByText(/ERP ও ERP Pro প্ল্যানে/)).toBeInTheDocument()
    await userEvent.setup().click(screen.getByRole('radio', { name: 'English' }))
    const en = (await screen.findByText('How the autopilot works')).closest('details')!
    expect(within(en).getByText(/uses no action tokens of its own/)).toBeInTheDocument()
    expect(within(en).getByText(/approvals inbox and the digest are on every plan; acting on its own comes with the ERP and ERP Pro plans/)).toBeInTheDocument()
    expect(within(en).getByText(/closed list of actions/)).toBeInTheDocument()
    expect(within(en).getByText(/seven days of dry run/)).toBeInTheDocument()
  })

  it('sets a dry run with limits and quiet hours; "act" is locked below the ERP plan', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, view(), [
      ({ path, method }) => (path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT' ? { body: row({ id: 'p1', mode: 'dry_run', version: 1 }) } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Change: Confirm an order' }))
    const dialog = await screen.findByRole('dialog')
    const mode = within(dialog).getByLabelText('What the autopilot does')
    expect(within(mode).getByRole('option', { name: /Act on its own \(Not on your plan\)/ })).toBeDisabled()
    await user.selectOptions(mode, 'dry_run')
    await user.type(within(dialog).getByLabelText('Most per action (BDT)'), '3000')
    await user.type(within(dialog).getByLabelText('Most actions a day'), '20')
    await user.type(within(dialog).getByLabelText('Quiet from'), '22:00')
    await user.type(within(dialog).getByLabelText('Quiet until'), '08:00')
    await user.click(within(dialog).getByRole('button', { name: 'Save policy' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    const put = calls.find((c) => c.method === 'PUT')!
    expect(put.path).toBe('/v1/pilot/policies/sales.order.confirm')
    expect(put.body).toEqual({ branch_id: null, mode: 'dry_run', max_amount_minor: 300000, daily_count: 20, daily_amount_minor: null,
      quiet_hours: { start: '22:00', end: '08:00' }, version: 0 })
  })

  it('lets an owner act before the seven dry-run days only with a reason', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const current = row({ id: 'p1', mode: 'dry_run', version: 3, default: false, dry_run_days: 2, dry_run_started_at: '2026-12-23T00:00:00Z' })
    const { client, calls } = api(OWNER, view({ act_available: true }, [current]), [
      ({ path, method }) => (path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT' ? { body: row({ id: 'p1', mode: 'act', version: 4 }) } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    expect(await screen.findByText('2 of 7 dry-run days')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Change: Confirm an order' }))
    const dialog = await screen.findByRole('dialog')
    await user.selectOptions(within(dialog).getByLabelText('What the autopilot does'), 'act')
    expect(within(dialog).getByText('Needs seven days of dry run first (2 so far).')).toBeInTheDocument()
    const save = within(dialog).getByRole('button', { name: 'Save policy' })
    expect(save).toBeDisabled()
    await user.click(within(dialog).getByLabelText('Let it act now, without the seven dry-run days'))
    await user.type(within(dialog).getByLabelText(/Why \(kept in the audit log\)/), 'our own test shop')
    expect(save).toBeEnabled()
    await user.click(save)
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({ mode: 'act', override_dry_run: true, override_reason: 'our own test shop', version: 3 })
  })

  it("a branch manager changes only their branch's policy and sees the server's refusal in plain words", async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const ws = row({ caller_allowed: false })
    const { client, calls } = api(MANAGER, view({ branch_ids: ['b-ctg'], can_override_dry_run: false }, [ws]), [
      ({ path, method }) =>
        path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'branch_archived', detail: 'x' } }
          : undefined,
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: MANAGER.roles })
    expect(await screen.findByText('Confirm an order')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Change: Confirm an order' })).toBeNull()
    await user.click(await screen.findByRole('button', { name: 'Policy for a branch' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(within(dialog).getByLabelText('Branch')).getAllByRole('option').map((o) => o.textContent)).toEqual(['Chattogram Agrabad'])
    expect(within(dialog).getByText(/this policy can only make it stricter/)).toBeInTheDocument()
    await user.selectOptions(within(dialog).getByLabelText('What the autopilot does'), 'approve')
    await user.click(within(dialog).getByRole('button', { name: 'Save policy' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('This branch is archived: its policy can only be switched off or removed.')
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({ branch_id: 'b-ctg', mode: 'approve' })
  })

  it("shows a branch's policy held to the workspace's", async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const ws = row({ id: 'w1', mode: 'approve', default: false, effective_mode: 'approve', version: 2 })
    const ctg = row({ id: 'b1', branch_id: 'b-ctg', mode: 'act', default: false, effective_mode: 'approve', version: 1 })
    const { client } = api(OWNER, view({ act_available: true }, [ws, ctg]))
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    expect(await screen.findByText('Chattogram Agrabad')).toBeInTheDocument()
    expect(screen.getByText("Held to the workspace's policy: Ask me first")).toBeInTheDocument()
    expect(screen.getAllByText(/Held to the workspace's policy/)).toHaveLength(1)
    expect(screen.getByText(/can only be stricter than the whole workspace's/)).toBeInTheDocument()
  })

  it('asks an acting policy that lifts a limit for a new dry run or the owner\'s override; a stricter limit saves as it is', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const current = row({ id: 'p1', mode: 'act', version: 5, default: false, effective_mode: 'act', act_ready: true, daily_count: 5 })
    const { client, calls } = api(OWNER, view({ act_available: true }, [current]), [
      ({ path, method }) => (path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT' ? { body: row({ id: 'p1', mode: 'act', version: 6 }) } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Change: Confirm an order' }))
    const dialog = await screen.findByRole('dialog')
    const count = within(dialog).getByLabelText('Most actions a day')
    const save = within(dialog).getByRole('button', { name: 'Save policy' })
    await user.clear(count)
    await user.type(count, '3')
    expect(within(dialog).queryByText(/seven new days of dry run/)).not.toBeInTheDocument()
    expect(save).toBeEnabled()
    await user.clear(count)
    await user.type(count, '6')
    expect(within(dialog).getByText(/Lifting a limit means seven new days of dry run/)).toBeInTheDocument()
    expect(save).toBeDisabled()
    await user.clear(count)
    expect(save).toBeDisabled()
    await user.click(within(dialog).getByLabelText('Let it act now, without the seven dry-run days'))
    await user.type(within(dialog).getByLabelText(/Why \(kept in the audit log\)/), 'busy season')
    expect(save).toBeEnabled()
    await user.click(save)
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({ mode: 'act', daily_count: null, override_dry_run: true, override_reason: 'busy season', version: 5 })
  })

  it('keeps an acting policy editable after a downgrade, saying it asks first until the plan has act', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const current = row({ id: 'p1', mode: 'act', version: 5, default: false, effective_mode: 'act', act_ready: true })
    const { client, calls } = api(OWNER, view({ act_available: false }, [current]), [
      ({ path, method }) => (path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT' ? { body: row({ id: 'p1', mode: 'act', version: 6 }) } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Change: Confirm an order' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(within(dialog).getByLabelText('What the autopilot does')).getByRole('option', { name: 'Act on its own' })).toBeEnabled()
    expect(within(dialog).getByText(/this action asks for approval first/)).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText('Most actions a day'), '3')
    await user.click(within(dialog).getByRole('button', { name: 'Save policy' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({ mode: 'act', daily_count: 3, version: 5 })
  })

  it("shows a branch manager an owner's branch policy as stricter-only: no remove, the server's refusal in plain words", async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const ws = row({ id: 'w1', mode: 'act', default: false, effective_mode: 'act', caller_allowed: false, owner_held: true })
    const ctg = row({ id: 'b1', branch_id: 'b-ctg', mode: 'off', default: false, effective_mode: 'off', version: 1, owner_held: true, caller_held: true })
    const { client, calls } = api(MANAGER, view({ branch_ids: ['b-ctg'], can_override_dry_run: false, act_available: true }, [ws, ctg]), [
      ({ path, method }) =>
        path === '/v1/pilot/policies/sales.order.confirm' && method === 'PUT'
          ? { status: 403, body: { type: 'about:blank', title: 'Forbidden', status: 403, code: 'owner_held', detail: 'x' } }
          : undefined,
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: MANAGER.roles })
    expect(await screen.findByText('Chattogram Agrabad')).toBeInTheDocument()
    expect(screen.getByText(/Set by an owner or admin: you can make it stricter/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Remove branch policy' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Change: Confirm an order' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Set by an owner or admin/)).toBeInTheDocument()
    await user.selectOptions(within(dialog).getByLabelText('What the autopilot does'), 'suggest')
    await user.click(within(dialog).getByRole('button', { name: 'Save policy' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent("An owner or admin set this branch's policy: you can only make it stricter")
    expect(calls.find((c) => c.method === 'PUT')!.body).toMatchObject({ branch_id: 'b-ctg', mode: 'suggest', version: 1 })
  })
})

describe('Autopilot safety stops (C7)', () => {
  it('stops the autopilot in one tap, says who stopped it, and an owner releases it', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    let stopped: PilotPolicies['stopped'] = null
    const user = userEvent.setup()
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path, method }) => {
        if (path === '/v1/pilot/stop' && method === 'POST') {
          stopped = { id: 's1', stopped_by: 'u1', stopped_by_name: 'Rahim', via: 'console', flag_before: 'on', policies_off: 2,
            created_at: '2026-12-25T04:00:00Z' }
          return { body: { stop: stopped, enabled: false } }
        }
        if (path === '/v1/pilot/release' && method === 'POST') {
          stopped = null
          return { body: { stop: null, enabled: true } }
        }
        return undefined
      },
      ({ path, method }) => (path === '/v1/pilot/policies' && method === 'GET' ? { body: view({ can_stop: true, can_release: true, stopped }) } : undefined),
      ({ path }) => (path === '/v1/pilot/actions' ? { body: ACTIONS } : undefined),
      ({ path }) => (path === '/v1/stock/branches' ? { body: BRANCHES } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Stop the autopilot' }))
    expect(await screen.findByText(/Stopped by Rahim/)).toBeInTheDocument()
    expect(calls.filter((c) => c.path === '/v1/pilot/stop' && c.method === 'POST')).toHaveLength(1)
    // the stop cleared every dry run: acting on its own needs seven new days (core TestStopClearsTheDryRun)
    expect(screen.getByText(/needs seven new dry-run days, or an owner's override/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Release the stop' }))
    expect(await screen.findByRole('button', { name: 'Stop the autopilot' })).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/v1/pilot/release' && c.method === 'POST')).toBe(true)
  })

  it('shows why the anomaly stop paused an action, with its incident, and resumes it', async () => {
    window.localStorage.setItem('owletly.console.pilot.lang', 'en')
    const user = userEvent.setup()
    const paused = row({ id: 'p1', mode: 'act', effective_mode: 'off', default: false, version: 4, paused_at: '2026-12-25T05:00:00Z',
      paused_reason: 'anomaly_day_count', paused_detail: { day_count: 31, baseline_per_day: 4.29, baseline_days: 7 }, paused_incident: 'INC-0042' })
    const { client, calls } = api(OWNER, view({}, [paused]), [
      ({ path, method }) => (path === '/v1/pilot/policies/sales.order.confirm/resume' && method === 'POST' ? { body: { ...paused, paused_at: undefined } } : undefined),
    ])
    renderAt(<Policies />, { path: '/pilot/policies', client, roles: OWNER.roles })
    expect(await screen.findByText('Paused after an unusual day')).toBeInTheDocument()
    expect(screen.getByText(/31 times today, against about 4.29 a day/)).toBeInTheDocument()
    expect(screen.getByText(/INC-0042/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Stop the autopilot' })).not.toBeInTheDocument() // no pilot.stop in this view
    await user.click(screen.getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/pilot/policies/sales.order.confirm/resume' && c.method === 'POST')).toBe(true))
  })
})
