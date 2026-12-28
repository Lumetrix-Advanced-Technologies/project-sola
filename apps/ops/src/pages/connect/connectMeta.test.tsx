import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ConnectPage } from './ConnectPage'
import {
  CATALOG,
  CODE,
  REASON,
  T1,
  T2,
  posts,
  reads,
  renderAt,
} from '../../test/connectFixtures'

beforeEach(() => window.sessionStorage.setItem('owletly.ops.access-reason', REASON))
afterEach(() => window.sessionStorage.clear())

describe('ops → Connect: app credentials', () => {
  const card = async (heading: string, id: string) => (await screen.findAllByRole('heading', { name: heading }))[0]!.closest(`[id="${id}"]`) as HTMLElement

  it('shows each app as the server environment holds it (D-1676): the variable each secret comes from, masked hints, no vault key', async () => {
    const api = renderAt('/connect?tab=apps')
    const daraz = await card('Daraz', 'app-daraz')
    expect(await within(daraz).findByText(/From the server environment \(OWLETLY_DARAZ_\*\)/)).toBeInTheDocument()
    expect(within(daraz).getByText('501234')).toBeInTheDocument()
    expect(within(daraz).getByText('••••a1b2')).toBeInTheDocument()
    expect(within(daraz).getByText('From OWLETLY_DARAZ_APP_SECRET (deploy/prod/.env).')).toBeInTheDocument()
    expect(within(daraz).getByText('open-platform-2025 (override)')).toBeInTheDocument()
    expect(within(daraz).getByText(/by Owletly Ops/)).toBeInTheDocument()
    expect(within(daraz).queryByText(/vault key/)).not.toBeInTheDocument()
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    expect(within(meta).getByText('config_id: ••••g-01')).toBeInTheDocument()
    expect(within(meta).getByText('verify_token: ••••oken')).toBeInTheDocument()
    expect(within(meta).getByText('From OWLETLY_META_VERIFY_TOKEN (deploy/prod/.env).')).toBeInTheDocument()
    expect(within(meta).getByText(/Owletly’s one Meta app/)).toBeInTheDocument()
    const ali = await card('AliExpress', 'app-aliexpress')
    expect(within(ali).getByText(/Half set in the server environment: OWLETLY_ALIEXPRESS_APP_SECRET missing/)).toBeInTheDocument()
    expect(within(ali).getByText('Half set')).toBeInTheDocument()
    const whop = await card('Whop', 'app-whop')
    expect(within(whop).getByText('Not set')).toBeInTheDocument()
    expect(within(whop).getByText(/in the server environment \(OWLETLY_WHOP_\*, deploy\/prod\/.env\)/)).toBeInTheDocument()
    expect(screen.getByText('https://api.owletly.test/public/v1/connect/oauth/callback')).toBeInTheDocument()
    // no credential field anywhere on the page
    expect(screen.queryByLabelText(/secret variable/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Set app credentials/ })).not.toBeInTheDocument()
    expect(reads(api, /^\/ops\/v1\/audit\?(?!.*resource=action)/)).toHaveLength(0)
  })

  it('stores an API version override and public extras only, after typed confirmation', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    const shopify = await card('Shopify', 'app-shopify')
    await user.click(await within(shopify).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Shopify app/ })
    expect(within(dlg).getByText(/come from the server environment \(OWLETLY_SHOPIFY_\* in deploy\/prod\/.env\) and cannot be entered here/)).toBeInTheDocument()
    expect(within(dlg).queryByLabelText(/Client secret/)).not.toBeInTheDocument()
    expect(within(dlg).queryByRole('textbox', { name: /Client id/ })).not.toBeInTheDocument()
    await user.type(within(dlg).getByLabelText('API version override'), '2026-10')
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Shopify app extras/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Pin the API version')
    await user.type(within(review).getByLabelText(/Type shopify to confirm/), 'shopify')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.set_app_extras', body: { input: { platform: 'shopify', api_version: '2026-10' }, confirm: true, reason: 'Pin the API version' } })
    const input = (posts(api)[0]?.body as { input: Record<string, unknown> }).input
    expect(Object.keys(input).sort()).toEqual(['api_version', 'platform'])
  })

  it('never pre-fills a masked extra: empty keeps it, the remove button sends it empty; the environment’s extras are not editable', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    await user.click(await within(meta).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Meta catalog/ })
    const config = within(dlg).getByLabelText('Facebook Login for Business configuration id')
    expect(config).toHaveValue('')
    expect(config).toHaveAttribute('placeholder', '••••g-01: empty keeps it')
    expect(within(dlg).queryByText('verify_token')).not.toBeInTheDocument()
    await user.click(within(dlg).getByRole('button', { name: 'Remove extra config_id' }))
    expect(config).toBeDisabled()
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Meta catalog/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Config replaced')
    await user.type(within(review).getByLabelText(/Type meta_catalog to confirm/), 'meta_catalog')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]?.body).toMatchObject({ input: { platform: 'meta_catalog', extra: { config_id: '' } } })
    expect((posts(api)[0]?.body as { input: Record<string, unknown> }).input).not.toHaveProperty('client_id')
  })

  it('keeps the review open with the server’s refusal', async () => {
    const user = userEvent.setup()
    renderAt('/connect?tab=apps')
    const meta = await card('Meta catalog (Facebook & Instagram Shops)', 'app-meta_catalog')
    await user.click(await within(meta).findByRole('button', { name: 'Set extras…' }))
    const dlg = await screen.findByRole('dialog', { name: /Owletly’s Meta catalog/ })
    await user.type(within(dlg).getByLabelText('API version override'), 'v1.0')
    await user.click(within(dlg).getByRole('button', { name: 'Review…' }))
    const review = await screen.findByRole('dialog', { name: /Store Owletly’s Meta catalog/ })
    await user.type(within(review).getByLabelText(/^Reason/), 'Try an old version')
    await user.type(within(review).getByLabelText(/Type meta_catalog to confirm/), 'meta_catalog')
    await user.click(within(review).getByRole('button', { name: 'Store app extras' }))
    expect(await within(review).findByText(/not a Graph API version Owletly knows \(400 validation_failed\)/)).toBeInTheDocument()
  })

  it('re-seals every secret and reports each module', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=apps')
    await user.click(await screen.findByRole('button', { name: 'Re-seal every secret…' }))
    const dlg = await screen.findByRole('dialog', { name: /Re-seal every secret/ })
    await user.click(within(dlg).getByRole('button', { name: 'Re-seal' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({ path: '/ops/v1/modules/connect/actions/connect.rewrap_secrets', body: { input: {} } })
    expect(await screen.findByText(/Clean run with key ke81a006f: 3 connect values re-sealed/)).toBeInTheDocument()
    expect(screen.getByText('4 re-sealed')).toBeInTheDocument()
  })
})

describe('ops → Connect: Meta', () => {
  it('reads one workspace’s Meta from its audited read, never the person behind a login', async () => {
    const api = renderAt(`/connect?tab=meta&tenant=${T1}`)
    expect(await screen.findByText('Dhaka Threads (TEST page)')).toBeInTheDocument()
    expect(screen.getAllByText('1 invalid token: the owner must reconnect').length).toBeGreaterThan(0)
    expect(screen.getAllByText('••••IWDs').length).toBeGreaterThan(0)
    expect(screen.getByText('Facebook Login for Business')).toBeInTheDocument()
    expect(screen.getByText('••••8733')).toBeInTheDocument()
    expect(screen.getByText('Dhaka Threads Outlet (TEST)')).toBeInTheDocument()
    expect(screen.queryByText('A Person')).toBeNull()
    expect(screen.getByText('Webhooks failed')).toBeInTheDocument()
    expect(screen.getByText('Owletly’s Meta app (server environment, OWLETLY_META_*)')).toBeInTheDocument()
    expect(screen.getByText(/From the server environment, OWLETLY_META_\* \(app/)).toBeInTheDocument()
    expect(screen.getByText('login config, webhook verify token')).toBeInTheDocument()
    expect(reads(api, /\/tenants\/[^/]+\/connect\/meta\?reason=INC-0042/)).toHaveLength(1)
    expect(reads(api, /^\/ops\/v1\/audit/)).toHaveLength(0)
  })

  it('lists data deletion requests with what they erased and the catalogs they flagged', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=meta')
    const table = await screen.findByRole('table', { name: 'Meta data deletion requests' })
    expect(await within(table).findByRole('link', { name: new RegExp(CODE) })).toHaveAttribute('href', `http://ops.test/public/v1/closer/meta/data-deletion/${CODE}`) // the client's base: the runtime apiUrl
    expect(within(table).getByText('1 login, 2 assets disconnected')).toBeInTheDocument()
    expect(within(table).getByText('Needs attention')).toBeInTheDocument()
    expect(within(table).getByText('graph timeout')).toBeInTheDocument()
    expect(within(table).getByText('Removed the app')).toBeInTheDocument()
    expect(within(table).getByRole('button', { name: /Disconnect the Meta catalog connection/ })).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('Status'), 'failed')
    await waitFor(() => expect(reads(api, /data-deletions\?status=failed/)).toHaveLength(1))
  })

  it('disconnects a flagged catalog in one action, with the slug typed and a reason', async () => {
    const user = userEvent.setup()
    const api = renderAt('/connect?tab=meta')
    const queue = await screen.findByRole('table', { name: 'Connections waiting for a privacy review' })
    await user.click(await within(queue).findByRole('button', { name: /Disconnect the Meta catalog connection/ }))
    const dlg = await screen.findByRole('dialog', { name: /Disconnect the Meta catalog connection of Dhaka Threads Ltd\./ })
    expect(within(dlg).getByText(new RegExp(`request ${CODE}`))).toBeInTheDocument()
    const confirm = within(dlg).getByRole('button', { name: 'Disconnect' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(posts(api)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), `Meta data deletion ${CODE}`)
    await user.click(confirm)
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]).toMatchObject({
      path: '/ops/v1/modules/connect/actions/connect.resolve_privacy_review',
      body: { input: { connection_id: CATALOG, decision: 'disconnect', reason: `Meta data deletion ${CODE}` }, tenant_id: T1, confirm: true, reason: `Meta data deletion ${CODE}` },
    })
  })

  it('keeps a flagged catalog with a reason, from the workspace’s Meta view', async () => {
    const user = userEvent.setup()
    const api = renderAt(`/connect?tab=meta&tenant=${T1}`)
    const section = (await screen.findByRole('heading', { name: 'Meta catalog connections (connect)' })).parentElement as HTMLElement
    // review 2 gap: the operator's deadline shows with the flag (P2i), overdue in red
    expect(within(section).getByText('Review overdue')).toBeInTheDocument()
    expect(within(section).getByText(/decide by/)).toBeInTheDocument()
    await user.click(within(section).getByRole('button', { name: /Keep the Meta catalog connection/ }))
    const dlg = await screen.findByRole('dialog', { name: /Keep the Meta catalog connection of Dhaka Threads Ltd\./ })
    expect(within(dlg).queryByLabelText(/to confirm/)).toBeNull()
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Shop reconnected with another admin')
    await user.click(within(dlg).getByRole('button', { name: 'Keep connected' }))
    await waitFor(() => expect(posts(api)).toHaveLength(1))
    expect(posts(api)[0]?.body).toMatchObject({ input: { connection_id: CATALOG, decision: 'keep' }, tenant_id: T1, confirm: true })
  })

  // N-08 review: the Workspaces table read only the one-click assets (meta_connect) and said "No workspace has connected
  // Facebook, Instagram or WhatsApp" while every channel of the dev / simulator alpha was seeded or simulated.
  it('lists every workspace with inbox channels, one-click or not', async () => {
    renderAt('/connect?tab=meta')
    const table = await screen.findByRole('table', { name: 'Meta per workspace' })
    expect(await within(table).findByText('2 Facebook Pages, Instagram and WhatsApp number')).toBeInTheDocument()
    // the second workspace has seeded / simulated channels only: listed, 0 with one click, its channel needing attention
    expect(within(table).getByText('Facebook Page, Instagram and WhatsApp number')).toBeInTheDocument()
    expect(within(table).getByText('1 channel needs attention in the inbox settings')).toBeInTheDocument()
    expect(within(table).getAllByRole('row')).toHaveLength(3)
    expect(screen.getByText('1 with one click')).toBeInTheDocument()
    expect(screen.queryByText(/could not be read/)).toBeNull()
  })

  it('says the inbox channels could not be read instead of "no workspace connected"', async () => {
    const health = { status: 'ok', details: { meta_connect: { mode: 'simulator', graph_version: 'v26.0', counts: {}, workspaces: [] }, channels: { error: 'internal' } } }
    renderAt('/connect?tab=meta', <ConnectPage />, { closerHealth: health })
    expect(await screen.findByText('The inbox channels could not be read: internal. Only workspaces with one-click assets are listed.')).toBeInTheDocument()
    expect(screen.getByText('No workspace has connected Facebook, Instagram or WhatsApp with one click.')).toBeInTheDocument()
    expect(screen.queryByText('No workspace has connected Facebook, Instagram or WhatsApp.')).toBeNull()
  })

  // BUG-1028: a capped list says so, and a workspace past the cap is not "no Meta channel"
  it('says when closer’s lists are capped and reads a workspace past the cap from its own audited read', async () => {
    const other = { tenant_id: T2, messenger: 1, instagram: 0, whatsapp: 0, needs_attention: 0 }
    const health = {
      status: 'ok',
      details: {
        meta_connect: { mode: 'live', graph_version: 'v26.0', counts: {}, workspaces: [{ tenant_id: T2, assets: 1 }], truncated: true },
        channels: { workspaces: [other], truncated: true },
      },
    }
    renderAt(`/connect?tab=meta&tenant=${T1}`, <ConnectPage />, { closerHealth: health })
    expect(await screen.findByText(/closer’s lists are capped: workspaces past the cap are not listed and not counted/)).toBeInTheDocument()
    expect(await screen.findByText(/closer’s one-click health does not cover this workspace/)).toBeInTheDocument()
    expect(screen.queryByText('closer reports no Meta channel for this workspace.')).toBeNull()
  })

  it('says why when closer’s whole health check could not be read', async () => {
    renderAt('/connect?tab=meta', <ConnectPage />, { closerHealth: { status: 'degraded', details: { error: 'health check timed out' } } })
    expect(await screen.findByText('Its health check could not be read: health check timed out.')).toBeInTheDocument()
    expect(screen.queryByText(/^No workspace has connected/)).toBeNull()
  })
})
