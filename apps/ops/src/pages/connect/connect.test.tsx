import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { MemoryRouter } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { OwletlyProvider } from '@owletly/sdk/react'
import { ConnectionDrawer } from './ConnectionDrawer'
import {
  INBOX,
  OL1,
  REASON,
  SHOP,
  T1,
  WOO_GONE,
  connectModule,
  fakeApi,
  posts,
  reads,
  renderAt,
} from './../../test/connectFixtures'

beforeEach(() => window.sessionStorage.setItem('owletly.ops.access-reason', REASON))
afterEach(() => window.sessionStorage.clear())

describe('ops → Connect: platforms', () => {
  it('reads connect’s platform profiles: live gate, pinned API version and override, live adapter, app', async () => {
    const api = renderAt('/connect')
    expect(await screen.findByText('Partner account, app review, App Store billing model (F-1)')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Shopify' })).toBeInTheDocument()
    expect(screen.getByText(/Simulator mode\./)).toBeInTheDocument()
    expect(screen.getAllByText('F-4').length).toBeGreaterThan(0)
    expect(screen.getByText('open-platform-2025')).toBeInTheDocument()
    expect(screen.getByText('Override; pinned open-platform-2024')).toBeInTheDocument()
    expect(screen.getByText('leaky bucket, 2 requests a second')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Shopify API docs/ })).toHaveAttribute('href', 'https://shopify.example/docs')
    // Daraz: two connections in two workspaces, one with failures in a row
    expect(screen.getByText(/2 in 2 workspaces/)).toBeInTheDocument()
    expect(screen.getByText('1 connection degraded')).toBeInTheDocument()
    // the masked hint of the app credentials, never more, and what to do about an older sealing key
    expect(await screen.findByText(/Secret ••••a1b2\. From OWLETLY_DARAZ_APP_SECRET \(deploy\/prod\/.env\)/)).toBeInTheDocument()
    // the privacy review queue is announced
    expect(await screen.findByText('1 connection waits for your privacy review.')).toBeInTheDocument()
    // nothing is rebuilt from the audit log any more
    expect(reads(api, /^\/ops\/v1\/audit/)).toHaveLength(0)
  })

  it('switches a platform off for every workspace only with a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect')
    await user.click(await screen.findByRole('switch', { name: 'Whop: enabled for every workspace' }))
    const dialog = await screen.findByRole('dialog', { name: /Switch off Whop/ })
    expect(within(dialog).getByText(/no workspace has one yet/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Switch off' }))
    expect(await within(dialog).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dialog).getByLabelText(/^Reason/), 'INC-0012 drill')
    await user.click(within(dialog).getByRole('button', { name: 'Switch off' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ method: 'PUT', path: '/ops/v1/flags', body: { key: 'connect.whop.enabled', value: false, tenant_id: null, reason: 'INC-0012 drill' } })
  })
})

describe('ops → Connect: connections', () => {
  it('filters by platform and health, worst first', async () => {
    const user = userEvent.setup()
    renderAt('/connect?tab=connections')
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(rows()[0]).toHaveTextContent('Daraz') // degraded first
    expect(rows()[0]).toHaveTextContent('Degraded')
    // disconnected ones come from the cross-workspace list, on request
    expect(await screen.findByText(/2 disconnected connections are listed with/)).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Health'), 'degraded')
    expect(rows()).toHaveLength(1)
    await user.selectOptions(screen.getByLabelText('Health'), '')
    await user.selectOptions(screen.getByLabelText('Platform'), 'shopify')
    expect(rows()).toHaveLength(1)
    expect(rows()[0]).toHaveTextContent('Last error items_failed')
  })

  it('lists one workspace’s connections from its audited read, disconnected ones last', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&tenant=${T1}`)
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    expect(rows()[2]).toHaveTextContent('Dhaka Threads Outlet')
    expect(rows()[2]).toHaveTextContent('Disconnected')
    expect(screen.getByText(/1 disconnected \(listed last\)\. Reading them was recorded in its audit log/)).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/connect\/connections\?/)[0]?.path).toBe(`/ops/v1/tenants/${T1}/connect/connections?reason=INC-0042+connect+drill`)
    await user.selectOptions(screen.getByLabelText('Status'), 'disconnected')
    expect(rows()).toHaveLength(1)
    // a disconnected connection opens with its levers switched off
    await user.click(rows()[0]!)
    const drawer = await screen.findByRole('dialog', { name: /WooCommerce · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText(/Disconnected .*: disconnected by the owner/)).toBeInTheDocument()
    expect(within(drawer).getByText('Not in use: the connection is disconnected')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Resync…' })).toBeDisabled()
    expect(within(drawer).getByRole('button', { name: 'Disconnect…' })).toBeDisabled()
  })

  it('shows the connection’s facts, counts and sync runs with their error text, paged', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText('2 orders could not be imported')).toBeInTheDocument()
    expect(within(drawer).getByText('••••886f')).toBeInTheDocument()
    expect(within(drawer).getByText(/by Nusrat Jahan/)).toBeInTheDocument()
    expect(within(drawer).getByText(/Reconnected in place/)).toBeInTheDocument()
    expect(within(drawer).getByText('7 imported, 2 failed')).toBeInTheDocument()
    expect(within(drawer).getByText('localhost:5173')).toBeInTheDocument()
    // runs: the error text and the failed items
    expect(await within(drawer).findByText(/listing shopify-V-s4 is not linked/)).toBeInTheDocument()
    expect(within(drawer).getByText('not_found: channel object not found')).toBeInTheDocument()
    expect(within(drawer).getByText('Partly failed', { selector: 'span' })).toBeInTheDocument()
    await user.click(within(drawer).getByRole('button', { name: 'Load more' }))
    expect(await within(drawer).findByText('Read listings', { selector: 'p' })).toBeInTheDocument()
    expect(within(drawer).getByText(/3 entries, the end of the list/)).toBeInTheDocument()
    // every read of the workspace's data carried the access reason
    const tenantReads = reads(api, /^\/ops\/v1\/tenants\//)
    expect(tenantReads.length).toBeGreaterThanOrEqual(3)
    for (const r of tenantReads) expect(r.path).toContain('reason=INC-0042+connect+drill')
    expect(reads(api, /\/runs\?.*cursor=more-runs/)).toHaveLength(1)
    // a server-side filter
    await user.selectOptions(within(drawer).getByLabelText('Outcome'), 'failed')
    await waitFor(() => expect(reads(api, /\/runs\?.*status=failed/)).toHaveLength(1))
  })

  it('resyncs chosen streams of one connection and says what was queued', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Resync…' }))
    const dlg = await screen.findByRole('dialog', { name: /Resync Shopify/ })
    await user.click(within(dlg).getByRole('checkbox', { name: /Listings/ }))
    await user.click(within(dlg).getByRole('checkbox', { name: /Payouts/ }))
    await user.click(within(dlg).getByRole('button', { name: 'Queue resync' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.resync_connection', body: { input: { connection_id: SHOP, streams: ['orders', 'inventory'] }, tenant_id: T1 } })
    expect(await within(drawer).findByText(/Queued now: orders, inventory/)).toBeInTheDocument()
  })

  it('replays a webhook with its real outcome and explains a blocked replay', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('tab', { name: 'Webhook inbox' }))
    const blocked = await within(drawer).findByRole('button', { name: /app\.uninstalled/ })
    await user.click(blocked)
    expect(within(drawer).getAllByText('An uninstall is final: the owner reconnects instead.').length).toBeGreaterThan(0)
    expect(within(drawer).getByRole('button', { name: 'Replay' })).toBeDisabled()
    await user.click(blocked)

    const entry = within(drawer).getByRole('button', { name: /order\.created/ })
    expect(entry).toHaveAttribute('aria-expanded', 'false')
    await user.click(entry)
    expect(entry).toHaveAttribute('aria-expanded', 'true')
    await user.click(within(drawer).getByRole('button', { name: 'Replay' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.replay_webhook', body: { input: { inbox_id: INBOX }, tenant_id: T1 } })
    // processed, but the order did not import: not reported as a clean success
    expect(await within(drawer).findByText(/Replayed and processed, but order not imported: unlinked_listing/)).toBeInTheDocument()
    expect(within(drawer).getByText('This connection')).toBeInTheDocument()
  })

  it('shows dead letters: a dead webhook to replay and a dead job to retry', async () => {
    const user = userEvent.setup()
    renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    // the count covers the dead webhook (detail counts) and the dead job (dead-letters read), before the tab is opened
    expect(await within(drawer).findByRole('tab', { name: /Dead letters\s*2/ })).toBeInTheDocument()
    await user.click(within(drawer).getByRole('tab', { name: /Dead letters/ }))
    expect(await within(drawer).findByText('not_found: channel object not found')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Retry Read listings' })).toBeEnabled()
    await user.click(within(drawer).getByRole('button', { name: /order\.created/ }))
    expect(within(drawer).getByText('gave up after 8 attempts')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Replay' })).toBeEnabled()
  })

  it('disconnects only with the workspace slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Disconnect…' }))
    const dlg = await screen.findByRole('dialog', { name: /Disconnect Shopify from Dhaka Threads Ltd\./ })
    const confirm = within(dlg).getByRole('button', { name: 'Disconnect' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Owner asked, ticket 1234')
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.disconnect_connection',
      body: { input: { connection_id: SHOP, reason: 'Owner asked, ticket 1234' }, tenant_id: T1, confirm: true, reason: 'Owner asked, ticket 1234' },
    })
  })

  it('allows an account move (NEW-35) for a chosen window, with the workspace slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    await user.click(within(drawer).getByRole('button', { name: 'Allow account move…' }))
    const dlg = await screen.findByRole('dialog', { name: /Allow Dhaka Threads Ltd\. to move Shopify to another account\?/ })
    await user.selectOptions(within(dlg).getByLabelText('Window'), '48')
    const confirm = within(dlg).getByRole('button', { name: 'Allow the move' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Store sold, ticket 1301')
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.allow_account_move',
      body: { input: { connection_id: SHOP, reason: 'Store sold, ticket 1301', hours: 48 }, tenant_id: T1, confirm: true, reason: 'Store sold, ticket 1301' },
    })
  })

  it('lists every workspace’s disconnected connections on request, and each connection’s failed imports', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=connections')
    const table = await screen.findByRole('table', { name: 'Connections across workspaces' })
    const rows = () => within(table).getAllByRole('row').slice(1)
    await waitFor(() => expect(rows()).toHaveLength(3))
    // the failed-import count comes from the cross-workspace list (no workspace read)
    await waitFor(() => expect(rows().find((r) => r.textContent?.includes('Shopify'))).toHaveTextContent('2 failed imports'))
    await user.click(await screen.findByRole('button', { name: 'Status: Disconnected' }))
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(rows()[0]).toHaveTextContent('WooCommerce')
    expect(rows()[0]).toHaveTextContent('1 failed import')
    expect(rows()[1]).toHaveTextContent('Whop')
    expect(screen.getByText(/2 of 5 connections/)).toBeInTheDocument()
    expect(reads(api, /^\/ops\/v1\/tenants\//)).toHaveLength(0)
    // a search finds a disconnected one too
    await user.selectOptions(screen.getByLabelText('Status'), '')
    await user.type(screen.getByLabelText('Search'), 'woo')
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(rows()[0]).toHaveTextContent('Disconnected')
  })

  it('opens a link to a disconnected connection without choosing its workspace first', async () => {
    const api = renderAt(`/connect?tab=connections&conn=${WOO_GONE}`)
    const drawer = await screen.findByRole('dialog', { name: /WooCommerce · Dhaka Threads Ltd\./ })
    expect(await within(drawer).findByText('Not in use: the connection is disconnected')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Resync…' })).toBeDisabled()
    // the drawer's reads are the workspace's audited ones
    await waitFor(() => expect(reads(api, new RegExp(`/tenants/${T1}/connect/connections/${WOO_GONE}\\?`))).toHaveLength(1))
  })

  it('lists failed imports with their error and dismisses one only with a reason, the owner seeing who and why', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=connections&conn=${SHOP}`)
    const drawer = await screen.findByRole('dialog', { name: /Shopify · Dhaka Threads Ltd\./ })
    // the tab counts the failed imports (detail counts); the counts line leads there too
    await user.click(await within(drawer).findByRole('button', { name: 'Imports' }))
    expect(within(drawer).getByRole('tab', { name: /Imports\s*2/ })).toHaveAttribute('aria-selected', 'true')
    const list = await within(drawer).findByRole('list', { name: 'Order imports' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    expect(within(list).getByText('#1042')).toBeInTheDocument()
    expect(within(list).getByText('unlinked_listing: listing shopify-V-s4 is not linked')).toBeInTheDocument()
    expect(within(list).getAllByText(/3 attempts/)).toHaveLength(1)
    const firstRead = reads(api, /\/order-links\?/)[0]!.path
    expect(firstRead).toContain('status=failed')
    expect(firstRead).toContain('reason=INC-0042+connect+drill')

    await user.click(within(list).getByRole('button', { name: 'Dismiss order #1042' }))
    const dlg = await screen.findByRole('dialog', { name: /Dismiss Shopify order #1042\?/ })
    expect(within(dlg).getByText(/never imported later, even if Shopify sends it again/)).toBeInTheDocument()
    expect(within(dlg).getByText(/Shown to the owner in Apps & channels/)).toBeInTheDocument()
    expect(within(dlg).getAllByText('unlinked_listing: listing shopify-V-s4 is not linked').length).toBeGreaterThan(0)
    // no reason, no dismissal
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'The owner asked: a test order')
    await user.click(within(dlg).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.dismiss_import',
      body: { input: { order_link_id: OL1, reason: 'The owner asked: a test order' }, tenant_id: T1, confirm: true, reason: 'The owner asked: a test order' },
    })
    expect(await within(drawer).findByText(/Dismissed #1042: it is never imported/)).toBeInTheDocument()
    // the list and the counts are read again, still with the access reason
    await waitFor(() => expect(reads(api, /\/order-links\?/).length).toBeGreaterThanOrEqual(2))
    for (const r of reads(api, /\/order-links\?/)) expect(r.path).toContain('reason=INC-0042+connect+drill')

    // the other states: dismissed (who and why), imported (what is still owed to the channel)
    await user.selectOptions(within(drawer).getByLabelText('State'), 'skipped')
    expect(await within(drawer).findByText(/Dismissed by Owletly Ops \(Owletly operations\): “A test order”/)).toBeInTheDocument()
    expect(within(drawer).getByText(/It had failed: unlinked_listing/)).toBeInTheDocument()
    expect(within(drawer).queryByRole('button', { name: /^Dismiss order/ })).toBeNull()
    await user.selectOptions(within(drawer).getByLabelText('State'), '')
    expect(await within(drawer).findByText(/Still owed to the channel: tracking not sent yet \(not_found\)/)).toBeInTheDocument()
    expect(within(await within(drawer).findByRole('list', { name: 'Order imports' })).getAllByRole('listitem')).toHaveLength(4)
    expect(reads(api, /\/order-links\?.*status=all/)).toHaveLength(1)
  })

  it('says how to find a connection that is not in the health report', async () => {
    renderAt('/connect?tab=connections&conn=01a2ffff-0000-7000-8000-000000000000')
    expect(await screen.findByText('This connection is not in the health report')).toBeInTheDocument()
    expect(screen.getByText(/choose its workspace in the filters/)).toBeInTheDocument()
  })

  it('renders the drawer standalone for a missing entry without crashing', () => {
    const api = fakeApi()
    render(
      <MemoryRouter>
        <OwletlyProvider client={api.client}>
          <ConnectionDrawer ctx={{ module: connectModule as never, health: {} as never, now: 0, lagLimit: 1800, rows: [], settings: null }} entry={null} missingId={null} onClose={() => undefined} />
        </OwletlyProvider>
      </MemoryRouter>,
    )
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
