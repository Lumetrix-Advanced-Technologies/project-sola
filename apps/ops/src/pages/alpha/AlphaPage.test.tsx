import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeCore, renderOps, type Handler } from '../../test/alphaHarness'
import { AlphaPage } from './AlphaPage'

beforeEach(() => {
  const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})

const me = (permissions: string[]): Handler => ({ path }) =>
  path === '/ops/v1/me' ? { body: { user_id: 'u1', name: 'Ops lead', email: 'ops@owletly.com', read_only: false, permissions } } : undefined
const action = (key: string, result: unknown | ((body: { input: Record<string, unknown>; tenant_id: string | null; confirm?: boolean }) => unknown)): Handler => ({ path, method, body }) =>
  method === 'POST' && path.endsWith(`/actions/${key}`)
    ? { body: { action: key, module_id: key.split('.')[0], ok: true, result: typeof result === 'function' ? (result as (b: unknown) => unknown)(body) : result, tenant_id: null, dangerous: false, duration_ms: 3 } }
    : undefined
const allowlist = (entries: { email: string; note: string }[]) => action('identity.access_allowlist_list', { enabled: true, forced_by_alpha: true, entries: entries.map((e) => ({ ...e, added_by: 'ops', created_at: '2026-12-07T10:00:00Z' })) })
const operators = action('identity.list_platform_admins', {
  max: 3,
  two_step_required: true,
  operators: [
    { user_id: 'u1', email: 'ops@owletly.com', name: 'Ops lead', two_step_enabled: true, disabled: false, created_at: '', last_login_at: null },
    { user_id: 'u2', email: 'second@owletly.com', name: 'Second', two_step_enabled: true, disabled: false, created_at: '', last_login_at: null },
  ],
})
const tenants: Handler = ({ path }) => (path === '/ops/v1/tenants' ? { body: { data: [{ id: 't-demo', slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.' }], next_cursor: null } } : undefined)

describe('the Alpha page (A-27, A-14, A-13)', () => {
  it('creates a tester workspace and shows the owner’s one-time password once', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([]),
      operators,
      tenants,
      action('ops.create_tester_workspace', (b: { input: Record<string, unknown> }) => ({
        tenant: { id: 't-new', slug: b.input.slug, name: b.input.name },
        owner: { user_id: 'u9', email: b.input.owner_email, name: b.input.owner_name, created: true, temporary_password: 'Otp-7Kq2-xY9' },
        profile: b.input.profile,
        plan: 'alpha',
        plan_applied: true,
        allowlisted: true,
      })),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    await waitFor(() => expect(screen.getByRole('textbox', { name: /Workspace name/ })).toBeEnabled()) // once /ops/v1/me allows actions
    await userEvent.type(screen.getByRole('textbox', { name: /Workspace name/ }), 'Rangpur Crafts')
    expect(screen.getByRole('textbox', { name: /Address name/ })).toHaveValue('rangpur-crafts')
    await userEvent.type(screen.getByRole('textbox', { name: /Owner’s email/ }), 'mina@rangpur-crafts.example')
    await userEvent.type(screen.getByRole('textbox', { name: /Owner’s name/ }), 'Mina')
    await userEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
    const secret = await screen.findByRole('status')
    expect(secret).toHaveTextContent('One-time password for mina@rangpur-crafts.example')
    expect(secret).toHaveTextContent('Otp-7Kq2-xY9')
    expect(screen.getByText('Alpha plan')).toBeInTheDocument()
    expect(screen.getByText('Owner on the access list')).toBeInTheDocument()
    const call = core.calls.find((c) => c.path === '/ops/v1/modules/ops/actions/ops.create_tester_workspace')!
    expect(call.body).toEqual({ input: { name: 'Rangpur Crafts', slug: 'rangpur-crafts', owner_email: 'mina@rangpur-crafts.example', owner_name: 'Mina', profile: 'shop', country: 'BD' }, tenant_id: null })
    expect(call.headers['idempotency-key']).toBeTruthy()
    await userEvent.click(within(secret).getByRole('button', { name: /I passed it on/ }))
    expect(screen.queryByText('Otp-7Kq2-xY9')).toBeNull()
  })

  it('says the owner’s one-time password was emailed when owletly-core sent it (no password shown)', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([]),
      operators,
      tenants,
      action('ops.create_tester_workspace', (b: { input: Record<string, unknown> }) => ({
        tenant: { id: 't-new', slug: b.input.slug, name: b.input.name },
        owner: { user_id: 'u9', email: b.input.owner_email, name: b.input.owner_name, created: true, invitation_sent: true },
        profile: b.input.profile,
        plan: 'alpha',
        plan_applied: true,
        allowlisted: true,
      })),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    await waitFor(() => expect(screen.getByRole('textbox', { name: /Workspace name/ })).toBeEnabled())
    await userEvent.type(screen.getByRole('textbox', { name: /Workspace name/ }), 'Rangpur Crafts')
    await userEvent.type(screen.getByRole('textbox', { name: /Owner’s email/ }), 'mina@rangpur-crafts.example')
    await userEvent.type(screen.getByRole('textbox', { name: /Owner’s name/ }), 'Mina')
    await userEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
    expect(await screen.findByText('The one-time password was emailed to mina@rangpur-crafts.example; it is not shown here.')).toBeInTheDocument()
    expect(screen.queryByText(/One-time password for/)).toBeNull()
  })

  it('adds a tester to the shared demo shop with a role', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([]),
      operators,
      tenants,
      action('ops.add_workspace_member', { tenant_id: 't-demo', slug: 'dhaka-threads', user_id: 'u7', email: 'rafi@shop.test', role: 'sales', created: false, allowlisted: true }),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    await waitFor(() => expect(screen.getByRole('option', { name: 'Dhaka Threads Ltd. (dhaka-threads)' })).toBeInTheDocument())
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Workspace' }), 't-demo')
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Role' }), 'sales')
    const card = screen.getByRole('button', { name: 'Add to workspace' }).closest('form')!
    await userEvent.type(within(card).getByRole('textbox', { name: 'Email' }), 'rafi@shop.test')
    await userEvent.type(within(card).getByRole('textbox', { name: 'Name' }), 'Rafi')
    await userEvent.click(screen.getByRole('button', { name: 'Add to workspace' }))
    expect(await screen.findByText(/rafi@shop\.test is sales of dhaka-threads \(existing account\)/)).toBeInTheDocument()
    expect(core.calls.find((c) => c.path.endsWith('ops.add_workspace_member'))?.body).toEqual({ input: { email: 'rafi@shop.test', name: 'Rafi', role: 'sales' }, tenant_id: 't-demo' })
  })

  it('keeps the console access list: add several emails, remove one with a typed confirmation', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([{ email: 'mina@rangpur-crafts.example', note: 'owner of rangpur-crafts' }]),
      operators,
      tenants,
      action('identity.access_allowlist_add', { added: 2 }),
      action('identity.access_allowlist_remove', { removed: 1 }),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    expect(await screen.findByText('mina@rangpur-crafts.example')).toBeInTheDocument()
    expect(screen.getByText('On (alpha)')).toBeInTheDocument()
    await userEvent.type(screen.getByRole('textbox', { name: /Emails to add/ }), 'a@shop.test, b@shop.test')
    await userEvent.click(screen.getByRole('button', { name: 'Add 2 emails' }))
    await waitFor(() => expect(core.calls.find((c) => c.path.endsWith('identity.access_allowlist_add'))?.body).toEqual({ input: { emails: ['a@shop.test', 'b@shop.test'], note: '' }, tenant_id: null }))
    await userEvent.click(screen.getByRole('button', { name: 'Remove mina@rangpur-crafts.example' }))
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Remove' })
    expect(confirm).toBeDisabled()
    await userEvent.type(within(dialog).getByRole('textbox'), 'mina@rangpur-crafts.example')
    await userEvent.click(confirm)
    await waitFor(() =>
      expect(core.calls.find((c) => c.path.endsWith('identity.access_allowlist_remove'))?.body).toEqual({
        input: { emails: ['mina@rangpur-crafts.example'] },
        tenant_id: null,
        confirm: true,
        reason: 'removed from the alpha access list in ops',
      }),
    )
  })

  it('lists the operators with their two-step login, and resets another operator’s', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([]),
      operators,
      tenants,
      action('identity.reset_two_step', { email: 'second@owletly.com', two_step_enabled: false, was_enabled: true, notice_sent: true }),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    expect(await screen.findByText(/At most 3 named operators/)).toBeInTheDocument()
    expect(screen.getAllByText('Two-step on')).toHaveLength(2)
    // never one's own: the operator signed in now
    expect(screen.getAllByRole('button', { name: 'Reset two-step' })).toHaveLength(1)
    await userEvent.click(screen.getByRole('button', { name: 'Reset two-step' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/They are emailed a security notice when mail is set up\./)).toBeInTheDocument()
    await userEvent.type(within(dialog).getByRole('textbox'), 'second@owletly.com')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Reset two-step login' }))
    await waitFor(() => expect(core.calls.find((c) => c.path.endsWith('identity.reset_two_step'))?.body).toMatchObject({ input: { email: 'second@owletly.com' }, confirm: true }))
    // BUG-1036: the outcome is shown, here that the security notice left
    expect(await screen.findByText('Two-step login reset for second@owletly.com')).toBeInTheDocument()
    expect(screen.getByText('A security notice was emailed to them.')).toBeInTheDocument()
    expect(screen.queryByText(/tell them yourself/)).toBeNull()
  })

  // BUG-1036: no notice left (no notifications module, or the mail server answered Sent=false): the operator is told to
  // inform the person through another channel, and the toast stays until dismissed
  it('tells the operator to inform the person when no security notice was emailed', async () => {
    const core = fakeCore([
      me(['ops.action.run']),
      allowlist([]),
      operators,
      tenants,
      action('identity.reset_two_step', { email: 'second@owletly.com', two_step_enabled: false, was_enabled: true, notice_sent: false }),
    ])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    await userEvent.click(await screen.findByRole('button', { name: 'Reset two-step' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(within(dialog).getByRole('textbox'), 'second@owletly.com')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Reset two-step login' }))
    expect(await screen.findByText('No notice was emailed: tell them yourself, through a channel you know is theirs.')).toBeInTheDocument()
    expect(screen.getByText('Two-step login reset for second@owletly.com')).toBeInTheDocument()
    expect(screen.queryByText('A security notice was emailed to them.')).toBeNull()
  })

  it('a read-only operator sees the page but cannot run its actions', async () => {
    const core = fakeCore([me(['ops.tenant.read']), tenants])
    renderOps(<AlphaPage />, { core, path: '/alpha' })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create workspace' })).toBeDisabled())
    expect(core.calls.some((c) => c.path.includes('/actions/'))).toBe(false)
  })

  it('explains going live with the server commands and links the runbook', () => {
    renderOps(<AlphaPage />, { core: fakeCore([me([])]), path: '/alpha' })
    expect(screen.getByText('owletly alpha graduate --confirm')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'The alpha runbook' })).toHaveAttribute('href', '/kb/runbooks/alpha.md')
  })
})
