import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TenantDetail } from '@owletly/sdk/modules/ops'
import { ConnectPanel } from '../tenant/ConnectPanel'
import {
  ASSIST1,
  CODE,
  DARAZ,
  OL_WAITING,
  REASON,
  SHOP,
  T1,
  T2,
  WOO_GONE,
  closerModule,
  posts,
  reads,
  renderAt,
} from '../../test/connectFixtures'

beforeEach(() => window.sessionStorage.setItem('owletly.ops.access-reason', REASON))
afterEach(() => window.sessionStorage.clear())

describe('ops → Connect: open platform', () => {
  it('shows a workspace’s API keys from identity (last used, revoked folded) and disables a failing endpoint', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=open-platform&tenant=${T1}`)
    expect(await screen.findByText('Claude on my laptop')).toBeInTheDocument()
    expect(screen.queryByText('Old Zapier')).toBeNull()
    expect(screen.getByText(/Keys do not expire: they stay active until revoked/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Show 1 revoked key' }))
    expect(screen.getByText('Old Zapier')).toBeInTheDocument()
    expect(screen.getByText('Never')).toBeInTheDocument()
    expect(screen.getByText('insufficient_scope')).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/api-keys\?reason=INC-0042/)).toHaveLength(1)
    expect(reads(api, /^\/ops\/v1\/audit\?action=identity/)).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: 'Disable the endpoint at hooks.example.com' }))
    const dlg = await screen.findByRole('dialog', { name: /Disable the endpoint at hooks\.example\.com/ })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Flooding errors, INC-0011')
    await user.click(within(dlg).getByRole('button', { name: 'Disable endpoint' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.disable_webhook_endpoint',
      body: { input: { endpoint_id: '01a240ff-0000-7000-8000-00000000e001', reason: 'Flooding errors, INC-0011' }, tenant_id: T1 },
    })
  })

  it('shows a platform-wide setting read-only on a workspace layer, editable globally (server’s global_only_paths)', async () => {
    renderAt(`/connect?tab=open-platform&tenant=${T1}`)
    const ip = await screen.findByLabelText(/ip rate per minute/i)
    expect(ip).toBeDisabled()
    expect(screen.getByText(/Read-only for a workspace: platform-wide, change it with every workspace selected/)).toBeInTheDocument()
    expect(screen.getByLabelText(/^Mcp rate per minute|MCP rate per minute/i)).toBeEnabled()
    expect(screen.queryByText(/so it is global only/)).toBeNull()
  })

  it('keeps the setting editable on the global layer', async () => {
    renderAt('/connect?tab=open-platform')
    const ip = await screen.findByLabelText(/ip rate per minute/i)
    await waitFor(() => expect(ip).toBeEnabled())
    expect(screen.queryByText(/Read-only for a workspace: platform-wide, change it with every workspace selected/)).toBeNull()
  })
})

describe('ops → Connect: queues (alpha Phase 2)', () => {
  it('works an assist me request: the operator takes it with a note the merchant reads', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=queues')
    const table = await screen.findByRole('table', { name: 'Assist me requests' })
    expect(await within(table).findByText('Dhaka Threads Ltd.')).toBeInTheDocument()
    expect(within(table).getByText('Waiting')).toBeInTheDocument()
    expect(api.calls.find((c) => c.path.endsWith('/actions/connect.list_assist_requests'))?.body).toMatchObject({ input: { status: 'open' } })
    await user.click(within(table).getByRole('button', { name: 'Take it' }))
    const dlg = await screen.findByRole('dialog', { name: 'Take this request?' })
    await user.click(within(dlg).getByRole('button', { name: 'Take it' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'We will call you today at 4 pm')
    await user.click(within(dlg).getByRole('button', { name: 'Take it' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.handle_assist_request',
      body: { input: { request_id: ASSIST1, status: 'in_progress', note: 'We will call you today at 4 pm' }, tenant_id: T1 },
    })
  })

  it('lists only dismissal requests no operator decided yet (NEW-33) and dismisses one with confirmation', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=queues')
    const table = await screen.findByRole('table', { name: 'Dismissal requests' })
    expect(await within(table).findByText('DZ-7781')).toBeInTheDocument()
    expect(within(table).queryByText('DZ-7700')).toBeNull()
    expect(within(table).getByText('Buyer cancelled by phone')).toBeInTheDocument()
    await user.click(within(table).getByRole('button', { name: /Dismiss/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Dismiss order DZ-7781?' })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Checked: no payout includes it')
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.dismiss_import',
      body: { input: { order_link_id: OL_WAITING, reason: 'Checked: no payout includes it' }, tenant_id: T1, confirm: true },
    })
  })

  it('shows account moves and settlement bookings from the audit log', async () => {
    renderAt('/connect?tab=queues')
    const moves = await screen.findByRole('table', { name: 'Account moves' })
    expect(await within(moves).findByText(/Move allowed until/)).toBeInTheDocument()
    expect(within(moves).getByText('Shop sold to a new company')).toBeInTheDocument()
    const settle = await screen.findByRole('table', { name: 'Settlement bookings and reconciliation decisions' })
    expect(await within(settle).findByText('Settlement ST-2026-11 booked: 3 orders')).toBeInTheDocument()
    expect(within(settle).getByText('net 12,345.00 · fees 45.00 · fees kept on refunds 12.00 (expense)')).toBeInTheDocument()
    expect(within(settle).getByText('Reconciliation item accepted as reported (amount mismatch)')).toBeInTheDocument()
  })
})

describe('ops → Connect: AI-assistant sign-in (P2q)', () => {
  it('lists registered applications by host only and blocks one with its name typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=open-platform')
    const table = await screen.findByRole('table', { name: 'Applications registered for AI-assistant sign-in' })
    expect(await within(table).findByText('Claude Desktop')).toBeInTheDocument()
    expect(within(table).getByText('127.0.0.1:33418, claude.ai')).toBeInTheDocument()
    expect(within(table).queryByText(/state=x/)).toBeNull()
    // blocked first
    const rows = within(table).getAllByRole('row').slice(1)
    expect(within(rows[0]!).getByText('Scraper')).toBeInTheDocument()
    expect(within(rows[0]!).getByText('Exfiltrating orders')).toBeInTheDocument()
    await user.click(within(table).getByRole('button', { name: /Block/ }))
    const dlg = await screen.findByRole('dialog', { name: 'Block Claude Desktop?' })
    expect(within(dlg).getByText(/2 workspaces have it connected/)).toBeInTheDocument()
    const confirm = within(dlg).getByRole('button', { name: 'Block' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type Claude Desktop to confirm/), 'Claude Desktop')
    await user.type(within(dlg).getByLabelText(/^Reason/), 'INC-0050 abuse report')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/identity/actions/identity.oauth_block_client',
      body: { input: { client_id: 'oc_claude', blocked: true, reason: 'INC-0050 abuse report' }, tenant_id: null, confirm: true },
    })
  })
})

describe('<ConnectPanel> on the tenant page', () => {
  it('summarises only this workspace’s connections, Meta and open platform', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('Shopify')).toBeInTheDocument()
    const links = screen.getAllByRole('link').filter((a) => a.getAttribute('href')?.includes('conn='))
    expect(links.map((a) => a.getAttribute('href'))).toEqual([`/connect?tab=connections&tenant=${T1}&conn=${DARAZ}`, `/connect?tab=connections&tenant=${T1}&conn=${SHOP}`])
    expect(screen.getByText('1 needs attention')).toBeInTheDocument()
    expect(await screen.findByText('1 invalid token: the owner must reconnect')).toBeInTheDocument()
    expect(screen.getByText(/2 webhook endpoints/)).toBeInTheDocument()
    // failed imports from the cross-workspace list (not a read of the workspace's data)
    expect(await screen.findByText('2 failed imports', { selector: '[aria-label="Connect summary"] *' })).toBeInTheDocument()
    expect(within(links[1]!).getByText('2 failed imports')).toBeInTheDocument()
  })

  it('flags privacy reviews from the global queue and reads disconnected connections only when asked (audited)', async () => {
    const user = userEvent.setup()
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    const api = renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('1 privacy review waiting')).toBeInTheDocument()
    expect(screen.getByText(/1 connection waits for your privacy review/)).toBeInTheDocument()
    expect(screen.getByText(CODE)).toBeInTheDocument()
    // opening the tenant reads none of its connections
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections/)).toHaveLength(0)
    // the count comes from the cross-workspace list (ids and states only); the names need the audited read
    await user.click(await screen.findByRole('button', { name: 'Show disconnected connections (1)' }))
    const gone = await screen.findByRole('list', { name: 'Disconnected connections' })
    expect(within(gone).getByText(/Dhaka Threads Outlet/)).toBeInTheDocument()
    expect(within(gone).getByRole('link')).toHaveAttribute('href', `/connect?tab=connections&tenant=${T1}&conn=${WOO_GONE}`)
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections\?/)[0]?.path).toContain('reason=INC-0042+connect+drill')
    // the decision runs from here too: Keep asks for a reason
    await user.click(screen.getByRole('button', { name: /^Keep the Meta/ }))
    expect(await screen.findByRole('dialog', { name: /Keep the Meta/ })).toBeInTheDocument()
  })

  // N-08: the demo shop's seeded (simulator) channels have no one-click assets; the card said "No Facebook, Instagram or
  // WhatsApp connected" while the console inbox listed all three.
  it('shows channels connected without one-click and says "none" only when there are none', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={shop} />)
    expect(await screen.findByText('Facebook Page, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText(/Simulator channels \(seeded or test IDs\), not one-click: no token or webhook health to show/)).toBeInTheDocument()
    expect(screen.getByText('1 channel needs attention in the inbox settings')).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
  })

  it('lists one-click assets under the connected channels, and "none" for a workspace without any', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('2 Facebook Pages, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText('4 Pages, accounts and numbers connected with one click')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
  })

  it('says no Meta channel is connected when closer reports none for the workspace', async () => {
    const t = { id: '01a24400-0000-7000-8000-0000000000e3', slug: 'empty-shop', name: 'Empty shop', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />)
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
  })

  // N-08 review: "none connected" only when closer's channel list was read. Its query failed ({error}), the health check
  // timed out (ops replaces every detail with {error}) or an owletly-core older than closer migration 0011 (no key).
  it.each([
    ['channel_health() failed', { channels: { error: 'internal' } }, 'The connected channels could not be read: internal.'],
    ['an older owletly-core', {}, 'The connected channels could not be read: this owletly-core does not report it.'],
    ['the health check timed out', { error: 'health check timed out' }, 'The connected channels could not be read: health check timed out.'],
  ])('never says "none connected" when the channels could not be read (%s)', async (_, details, text) => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    const meta = 'error' in details ? {} : { meta_connect: { mode: 'simulator', graph_version: 'v26.0', counts: {}, workspaces: [] } }
    renderAt('/tenants/x', <ConnectPanel t={shop} />, { closerHealth: { status: 'ok', details: { ...meta, ...details } } })
    expect(await screen.findByText(text)).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
  })

  // BUG-1029: "none" rests on the inbox-channel list (every one-click asset attaches an inbox channel), but an unread
  // one-click list was not mentioned under it
  it('says "none connected" from the channel list and notes that the one-click health could not be read', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={shop} />, { closerHealth: { status: 'degraded', details: { meta_connect: { error: 'query_failed' }, channels: { workspaces: [] } } } })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: query_failed.')).toBeInTheDocument()
    cleanup()
    // both lists read and empty: "none" alone
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: { status: 'ok', details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { workspaces: [] } } },
    })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
    expect(screen.queryByText(/could not be read/)).not.toBeInTheDocument()
  })

  // BUG-1028: closer caps both health lists (1,500 channel rows, 500 workspaces) and says truncated; a workspace past the
  // cap is missing from a fully read list, which read as "none connected"
  it('never says "none connected" for a workspace past the cap of a truncated list', async () => {
    const shop = { id: T2, slug: 'chittagong-crafts', name: 'Chittagong Crafts', modules: { connect: true } } as unknown as TenantDetail
    const listed = { tenant_id: T1, messenger: 1, instagram: 0, whatsapp: 0, needs_attention: 0 }
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: {
        status: 'ok',
        details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [], truncated: false }, channels: { workspaces: [listed], truncated: true } },
      },
    })
    expect(await screen.findByText('The connected channels could not be read: closer’s list is capped and stops before this workspace.')).toBeInTheDocument()
    expect(screen.queryByText('No Facebook, Instagram or WhatsApp connected.')).not.toBeInTheDocument()
    cleanup()
    // channels listed, the one-click list capped before it: not "pasted token, no token or webhook health"
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: {
        status: 'ok',
        details: {
          meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [{ tenant_id: T1, assets: 1 }], truncated: true },
          channels: { workspaces: [{ ...listed, tenant_id: T2 }], truncated: false },
        },
      },
    })
    expect(await screen.findByText('Facebook Page connected')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: closer’s list is capped and stops before this workspace.')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
    cleanup()
    // a complete list without this workspace still says "none"
    renderAt('/tenants/x', <ConnectPanel t={shop} />, {
      closerHealth: { status: 'ok', details: { meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { workspaces: [listed], truncated: false } } },
    })
    expect(await screen.findByText('No Facebook, Instagram or WhatsApp connected.')).toBeInTheDocument()
  })

  it('shows one-click assets when the channel list is unread, and channels when the one-click health is', async () => {
    const t = { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', modules: { connect: true } } as unknown as TenantDetail
    renderAt('/tenants/x', <ConnectPanel t={t} />, { closerHealth: { status: 'ok', details: { meta_connect: closerModule.health.details.meta_connect, channels: { error: 'internal' } } } })
    expect(await screen.findByText('4 Pages, accounts and numbers connected with one click')).toBeInTheDocument()
    expect(screen.getByText('The inbox channels could not be read: internal.')).toBeInTheDocument()
    cleanup()
    renderAt('/tenants/x', <ConnectPanel t={t} />, { closerHealth: { status: 'degraded', details: { meta_connect: { error: 'internal' }, channels: closerModule.health.details.channels } } })
    expect(await screen.findByText('2 Facebook Pages, Instagram and WhatsApp number connected')).toBeInTheDocument()
    expect(screen.getByText('The one-click token and webhook health could not be read: internal.')).toBeInTheDocument()
    expect(screen.queryByText(/not one-click/)).not.toBeInTheDocument()
  })
})
