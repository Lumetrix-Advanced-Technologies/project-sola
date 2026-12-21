import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ClearingView, Connection, Link, OrderLink, PlatformView, PrivacyRequest } from '@owletly/sdk/modules/connect'
import type { MetaConnectStatus } from '@owletly/sdk/modules/connectMeta'
import { fakeApi, me, renderAt, type Handler } from '../test/harness'
import { conn } from '../test/fixtures'
import { browser } from '../lib/returns'
import { resetRtsQueueForTests } from '../lib/rtsQueue'
import { Component as Home } from './Home'
import { Component as Detail } from './ConnectionDetail'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const VIEWER = { roles: ['sales'], permissions: ['connect.read', 'connect.webhook.read', 'sales.read'] }

const pv = (over: Partial<PlatformView>): PlatformView => ({
  platform: 'woocommerce',
  name: 'WooCommerce',
  kind: 'store',
  auth: 'key_grant',
  capabilities: ['catalog.read', 'catalog.write', 'inventory.write', 'orders.read', 'fulfillment.write'],
  api_version: 'wc/v3',
  needs_shop_domain: true,
  collects_payment: false,
  channel_fulfils: false,
  docs: '',
  live_gate: 'none (the shop must be served over HTTPS)',
  rate_limit: '',
  enabled: true,
  mode: 'simulator',
  live_available: false,
  available: true,
  connections: 0,
  ...over,
})

const PLATFORMS = [
  pv({}),
  pv({ platform: 'shopify', name: 'Shopify store', auth: 'oauth2', live_gate: 'Partner account, app review (F-1)', connections: 1 }),
  pv({ platform: 'whop', name: 'Whop', kind: 'digital', auth: 'oauth2_pkce', needs_shop_domain: false, api_key_paste: true, collects_payment: true, live_gate: 'Whop app approval if listed (F-6)' }),
]

const META: MetaConnectStatus = {
  mode: 'simulator',
  enabled: true,
  app_ready: true,
  graph_version: 'v26.0',
  logins: [],
  assets: [],
  capi: { enabled: false, mode: 'meta_sources', sent_24h: 0, failed_24h: 0, pending: 0 },
}

function api(who: { roles: string[]; permissions: string[] }, extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/connect/platforms' && method === 'GET' ? { body: { data: PLATFORMS, mode: 'simulator' } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections' && method === 'GET' ? { body: { data: [conn()] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ credentials: { token_hint: '••••9733', key_id: 'k1', scopes: ['read_orders'], refreshable: true } }) } : undefined),
    ({ path }) => (path === '/v1/connect/alerts' ? { body: { data: [] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/meta' && method === 'GET' ? { body: META } : undefined),
    ({ path }) => (path.endsWith('/runs') ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/stock/products' ? { body: { data: [{ id: 'p1', sku: 'DT-1', name: 'Lawn Three-Piece (Mint)', parent_id: 't1', variant_count: 0, archived_at: null, type: 'stockable' }], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/stock/warehouses' ? { body: { data: [] } } : undefined),
  ])
}

afterEach(() => vi.restoreAllMocks())
beforeEach(() => resetRtsQueueForTests())

describe('Apps & channels home', () => {
  it('lists connected channels with health and the gallery with TEST mode and each gate', async () => {
    const { client } = api(OWNER)
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify')).toBeInTheDocument()
    expect(screen.getAllByText('Healthy').length).toBeGreaterThan(0)
    const woo = await screen.findByRole('article', { name: 'WooCommerce' })
    expect(within(woo).getByText('TEST')).toBeInTheDocument()
    expect(within(woo).getByText(/Live needs no approval; the shop must be served over HTTPS/)).toBeInTheDocument()
    expect(within(woo).getByText('Imports orders')).toBeInTheDocument()
    const fb = await screen.findByRole('article', { name: 'Facebook & Instagram' })
    expect(within(fb).getByRole('button', { name: 'Connect Facebook & Instagram' })).toBeEnabled()
  })

  it('is view only for roles without connect.manage', async () => {
    const { client } = api(VIEWER)
    renderAt(<Home />, { path: '/apps', client, roles: VIEWER.roles })
    expect(await screen.findByText('View only')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Connect WooCommerce' })).toBeDisabled())
    expect(screen.getByRole('button', { name: 'Connect Facebook & Instagram' })).toBeDisabled()
  })

  it('WooCommerce: refuses http in the field, then sends the owner to the TEST consent page', async () => {
    const user = userEvent.setup()
    const go = vi.spyOn(browser, 'go').mockImplementation(() => {})
    const { client, calls } = api(OWNER, [
      ({ path, method }) =>
        path === '/v1/connect/connections' && method === 'POST'
          ? { status: 201, body: { authorize_url: 'http://localhost:5173/public/v1/connect/simulator/consent?state=s1', expires_at: '', mode: 'simulator', platform: 'woocommerce' } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Connect WooCommerce' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: /Shop address/ }), 'http://shop.example.com')
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    expect(within(dialog).getByText(/must start with https/)).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
    const field = within(dialog).getByRole('textbox', { name: /Shop address/ })
    await user.clear(field)
    await user.type(field, 'https://shop.example.com')
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    await waitFor(() => expect(go).toHaveBeenCalledWith('http://localhost:5173/public/v1/connect/simulator/consent?state=s1'))
    const post = calls.find((c) => c.method === 'POST' && c.path === '/v1/connect/connections')
    expect(post?.body).toMatchObject({ platform: 'woocommerce', shop_domain: 'https://shop.example.com', return_path: '/apps' })
  })

  it('Shopify: takes the admin link the owner has open, says which store it is, and starts with the cookie the consent binding needs', async () => {
    const user = userEvent.setup()
    const go = vi.spyOn(browser, 'go').mockImplementation(() => {})
    const { client, calls } = api(OWNER, [
      ({ path, method }) =>
        path === '/v1/connect/connections' && method === 'POST'
          ? { status: 201, body: { authorize_url: 'http://localhost:5173/public/v1/connect/simulator/consent?state=s2', expires_at: '', mode: 'simulator', platform: 'shopify' } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Connect another Shopify store' }))
    const dialog = await screen.findByRole('dialog')
    const field = within(dialog).getByRole('textbox', { name: /Shopify store/ })
    expect(within(dialog).getByText(/admin\.shopify\.com\/store\/your-store/)).toBeInTheDocument()
    await user.type(field, 'https://admin.shopify.com/store/dhaka-threads/products')
    expect(within(dialog).getByText('Owletly connects dhaka-threads.myshopify.com.')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    await waitFor(() => expect(go).toHaveBeenCalledWith('http://localhost:5173/public/v1/connect/simulator/consent?state=s2'))
    const post = calls.find((c) => c.method === 'POST' && c.path === '/v1/connect/connections')
    expect(post?.body).toMatchObject({ platform: 'shopify', shop_domain: 'https://admin.shopify.com/store/dhaka-threads/products' })
    // the API is on another origin than this page (VITE_OWLETLY_API_URL): Start carries cookies so the binding cookie is
    // stored (consent binding, connect.md §10); every other call stays same-origin
    expect(post?.credentials).toBe('include')
    expect(calls.filter((c) => c !== post).every((c) => c.credentials === 'same-origin')).toBe(true)
  })

  it('shows the API’s refusal of a shop address under the field', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, [
      ({ path, method }) =>
        path === '/v1/connect/connections' && method === 'POST'
          ? { status: 422, body: { type: 'x', title: 'Unprocessable Entity', status: 422, code: 'unsafe_url', detail: 'URLs with credentials are not accepted' } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Connect WooCommerce' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: /Shop address/ }), 'https://a:b@shop.example.com')
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    expect(await within(dialog).findByText(/Owletly cannot use that address \(URLs with credentials are not accepted\)/)).toBeInTheDocument()
  })

  it('Whop: connects with a pasted account API key and never shows it again', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/api-key' && method === 'POST' ? { status: 201, body: conn({ id: 'w1', platform: 'whop', credential_kind: 'api_key' }) } : undefined),
    ])
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Connect Whop' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByText('Paste an account API key'))
    await user.type(within(dialog).getByRole('textbox', { name: /Business id/ }), 'biz_ABC123')
    await user.type(within(dialog).getByLabelText(/Account API key/), 'secret-key')
    await user.click(within(dialog).getByRole('button', { name: 'Check and connect' }))
    expect(await screen.findByText(/sealed it, and starts syncing now/)).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/v1/connect/connections/api-key')?.body).toMatchObject({ platform: 'whop', account_id: 'biz_ABC123', api_key: 'secret-key' })
    expect(screen.queryByText('secret-key')).toBeNull()
  })

  it('celebrates a connection the consent page sent back, and explains a refusal', async () => {
    const { client } = api(OWNER)
    renderAt(<Home />, { path: '/apps?connect=connected&platform=shopify&connection=c1', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify is connected')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Review listings' })).toHaveAttribute('href', '/apps/connections/c1?tab=listings')
  })

  it('explains a consent the owner denied', async () => {
    const { client } = api(OWNER)
    renderAt(<Home />, { path: '/apps?connect=error&platform=woocommerce&code=access_denied', client, roles: OWNER.roles })
    expect(await screen.findByText('WooCommerce was not connected')).toBeInTheDocument()
    expect(screen.getByText('You chose not to allow access, so nothing was connected.')).toBeInTheDocument()
  })

  it('Facebook & Instagram: finishes the TEST consent once and says what reached the inbox', async () => {
    const status: MetaConnectStatus = {
      ...META,
      assets: [
        { id: 'a1', login_id: 'l1', channel: 'messenger', account_id: '10', name: 'Page', status: 'active', token_hint: '••••x', token_valid: true, subscribed_fields: [], subscription_state: 'subscribed', registration_state: 'not_applicable', reauth_required: false },
        { id: 'a2', login_id: 'l1', channel: 'instagram', account_id: '17', parent_id: '10', name: '@ig', status: 'active', token_hint: '••••x', token_valid: true, subscribed_fields: [], subscription_state: 'subscribed', registration_state: 'not_applicable', reauth_required: false },
      ],
    }
    const { client, calls } = api(OWNER, [({ path, method }) => (path === '/v1/connect/meta/facebook/complete' && method === 'POST' ? { body: status } : undefined)])
    renderAt(<Home />, { path: '/apps/channels?meta=facebook&state=st1&code=SIMCODE.x', client, roles: OWNER.roles })
    expect(await screen.findByText('Facebook & Instagram is connected')).toBeInTheDocument()
    expect(screen.getByText('1 Facebook page and 1 Instagram account now reach your inbox.')).toBeInTheDocument()
    const completes = calls.filter((c) => c.path === '/v1/connect/meta/facebook/complete')
    expect(completes).toHaveLength(1)
    expect(completes[0]!.body).toEqual({ state: 'st1', code: 'SIMCODE.x' })
  })

  it('live Meta: after the start call, opens Meta’s window from a second click when the first click’s activation is gone', async () => {
    const user = userEvent.setup()
    const live: MetaConnectStatus = { ...META, mode: 'live' }
    const start = { kind: 'facebook', mode: 'live', state: 'st9', expires_at: new Date(Date.now() + 15 * 60_000).toISOString(), app_id: '123', config_id: 'cfg', graph_version: 'v26.0' }
    const login = vi.fn((cb: (r: { authResponse: { code: string } }) => void) => cb({ authResponse: { code: 'LIVECODE' } }))
    window.FB = { init: vi.fn(), login } // the SDK the page preloads in live mode
    try {
      const { client, calls } = api(OWNER, [
        ({ path, method }) => (path === '/v1/connect/meta' && method === 'GET' ? { body: live } : undefined),
        ({ path, method }) => (path === '/v1/connect/meta/facebook/start' && method === 'POST' ? { body: start } : undefined),
        ({ path, method }) => (path === '/v1/connect/meta/facebook/complete' && method === 'POST' ? { body: live } : undefined),
      ])
      renderAt(<Home />, { path: '/apps/channels', client, roles: OWNER.roles })
      await user.click(await screen.findByRole('button', { name: 'Connect Facebook & Instagram' }))
      // jsdom has no navigator.userActivation: the window is not opened outside a click
      const open = await screen.findByRole('button', { name: 'Open Meta’s window' })
      expect(login).not.toHaveBeenCalled()
      await user.click(open)
      expect(login).toHaveBeenCalledTimes(1)
      await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/meta/facebook/complete')?.body).toEqual({ state: 'st9', code: 'LIVECODE' }))
    } finally {
      delete window.FB
    }
  })

  it('WhatsApp: asks for the PIN, validates the owner’s own, or lets Owletly seal one', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [({ path, method }) => (path === '/v1/connect/meta/whatsapp/complete' && method === 'POST' ? { body: META } : undefined)])
    renderAt(<Home />, { path: '/apps/channels?meta=whatsapp&state=st2&code=SIMCODE.w&waba_id=30&phone_number_id=21&business_id=40', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: 'Finish connecting WhatsApp' })
    await user.click(within(dialog).getByText('Use my own PIN'))
    await user.type(within(dialog).getByLabelText(/6-digit PIN/), '12a34')
    await user.click(within(dialog).getByRole('button', { name: 'Connect WhatsApp' }))
    expect(within(dialog).getByText('The PIN is exactly 6 digits.')).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/v1/connect/meta/whatsapp/complete')).toBe(false)
    await user.click(within(dialog).getByText('Let Owletly create the PIN (recommended)'))
    await user.click(within(dialog).getByRole('button', { name: 'Connect WhatsApp' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/connect/meta/whatsapp/complete')).toBe(true))
    expect(calls.find((c) => c.path === '/v1/connect/meta/whatsapp/complete')?.body).toEqual({ state: 'st2', code: 'SIMCODE.w', waba_id: '30', phone_number_id: '21', business_id: '40' })
  })
})

const LINKS: Link[] = [
  { id: 'l1', connection_id: 'c1', external_listing_id: 'x1', external_variant_id: 'v1', external_title: 'Lawn Three-Piece (Mint)', external_sku: 'DT-1', status: 'linked', match_method: 'sku', product_id: 'p1', paused: false, push_dirty: false, last_pushed_qty: '18', push_failures: 0, channel_held: false, issues: [], created_at: '', updated_at: '' },
  { id: 'l2', connection_id: 'c1', external_listing_id: 'x2', external_variant_id: 'v2', external_title: 'Jamdani Silk Saree', external_sku: 'SIM-2', status: 'proposed', match_method: 'title', product_id: 'p1', paused: false, push_dirty: false, push_failures: 0, channel_held: false, issues: [], created_at: '', updated_at: '' },
]

describe('connection detail', () => {
  it('confirms a proposed title match', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/connections/c1/links' ? { body: { data: LINKS } } : undefined),
      ({ path, method }) => (path === '/v1/connect/links/l2/confirm' && method === 'POST' ? { body: { ...LINKS[1], status: 'linked', match_method: 'manual' } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('1 suggestion needs your OK')).toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: 'Confirm Jamdani Silk Saree' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/links/l2/confirm')).toBe(true))
  })

  it('disconnects only after the owner reads what goes and types the platform name', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'DELETE' ? { body: conn({ status: 'disconnected' }) } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'More actions' }))
    await user.click(await screen.findByRole('menuitem', { name: /Disconnect/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Every imported order, with its status and history/)).toBeInTheDocument()
    expect(within(dialog).getByText(/erased from your CRM/)).toBeInTheDocument()
    const confirm = within(dialog).getByRole('button', { name: 'Disconnect' })
    expect(confirm).toBeDisabled()
    await user.type(within(dialog).getByRole('textbox'), 'Shopify')
    await user.click(confirm)
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/v1/connect/connections/c1')).toBe(true))
  })

  it('is read-only for a sales role: no privacy tab, no sync, no publish', async () => {
    const { client } = api(VIEWER, [({ path }) => (path === '/v1/connect/connections/c1/links' ? { body: { data: LINKS } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=listings', route: '/apps/connections/:connectionId', client, roles: VIEWER.roles })
    expect(await screen.findByRole('tab', { name: 'Listings' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Sync now' })).toBeDisabled())
    expect(screen.queryByRole('tab', { name: 'Privacy requests' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Publish products' })).toBeDisabled()
    expect(await screen.findByRole('button', { name: 'Confirm Jamdani Silk Saree' })).toBeDisabled()
  })

  it('saves only the settings that changed, with the version', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'PATCH' ? { body: conn({ version: 4 }) } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('switch', { name: 'Read payouts' }))
    const buffer = screen.getByRole('textbox', { name: /Units held back/ })
    await user.clear(buffer)
    await user.type(buffer, '2')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
    expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({
      version: 3,
      default_buffer: 2,
      sync: { orders: true, inventory: true, catalog: true, payouts: false, fulfillment: true },
    })
  })
})

describe('consent that came back to another browser (?connect=confirm)', () => {
  const pending = (over: Record<string, unknown> = {}) => ({
    platform: 'shopify',
    platform_name: 'Shopify',
    account: 'Dhaka Threads',
    shop_domain: 'dhaka.myshopify.com',
    reconnect: false,
    started_at: new Date(Date.now() - 2 * 60_000).toISOString(),
    expires_at: new Date(Date.now() + 13 * 60_000).toISOString(),
    ...over,
  })

  it('asks the starter, names the account, and connects only on yes', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/consent/pending' && method === 'POST' ? { body: pending() } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/consent/confirm' && method === 'POST' ? { body: { outcome: 'connected', connection: conn({ id: 'c9', display_name: 'Dhaka Threads on Shopify' }) } } : undefined,
    ])
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=shopify&confirm=tok1', route: '/apps', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect Shopify to this workspace\?/ })
    expect(await within(dialog).findByText('dhaka.myshopify.com')).toBeInTheDocument()
    expect(within(dialog).getByText(/you do not recognise Dhaka Threads \(dhaka\.myshopify\.com\)/)).toBeInTheDocument()
    expect(within(dialog).getByText(/in a browser that did not start the request/)).toBeInTheDocument()
    expect(calls.find((c) => c.path === '/v1/connect/consent/pending')?.body).toEqual({ confirm: 'tok1' })
    expect(calls.some((c) => c.path === '/v1/connect/consent/confirm')).toBe(false)
    await user.click(within(dialog).getByRole('button', { name: 'Yes, connect Shopify' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/consent/confirm')?.body).toEqual({ confirm: 'tok1' }))
    expect(await screen.findByText(/is connected$/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Review listings' })).toHaveAttribute('href', '/apps/connections/c9?tab=listings')
    expect(screen.queryByRole('dialog', { name: /Connect Shopify/ })).toBeNull()
  })

  it('declining stores nothing and closes', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/consent/pending' && method === 'POST' ? { body: pending() } : undefined),
      ({ path, method }) => (path === '/v1/connect/consent/decline' && method === 'POST' ? { status: 204, body: null } : undefined),
    ])
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=shopify&confirm=tok1', route: '/apps', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect Shopify/ })
    await within(dialog).findByText('dhaka.myshopify.com')
    await user.click(within(dialog).getByRole('button', { name: 'No, I did not start this' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: /Connect Shopify/ })).toBeNull())
    expect(calls.find((c) => c.path === '/v1/connect/consent/decline')?.body).toEqual({ confirm: 'tok1' })
    expect(calls.some((c) => c.path === '/v1/connect/consent/confirm')).toBe(false)
    expect(screen.queryByText(/is connected/)).toBeNull()
  })

  it('someone else’s request (or an expired one) can only be closed', async () => {
    const { client } = api(OWNER, [
      ({ path }) =>
        path === '/v1/connect/consent/pending'
          ? { status: 403, body: { type: 'x', title: 'Forbidden', status: 403, code: 'not_the_starter', detail: 'only the person who started this connection request can confirm it' } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=shopify&confirm=tok1', route: '/apps', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect Shopify/ })
    expect(await within(dialog).findByText(/Only the person who started this connection can confirm it/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /Yes, connect/ })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'OK' })).toBeInTheDocument()
  })

  it('WooCommerce needs the one-time code Owletly placed in the shop (NEW-22): typed with spaces, sent as 8 digits', async () => {
    const user = userEvent.setup()
    const woo = pending({
      platform: 'woocommerce',
      platform_name: 'WooCommerce',
      account: 'Dhaka Threads outlet',
      shop_domain: 'https://outlet.dhakathreads.test',
      verification: { required: true, placed: true, where: 'WooCommerce → Settings → Advanced → Owletly', attempts_left: 3 },
    })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/consent/pending' && method === 'POST' ? { body: woo } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/consent/confirm' && method === 'POST'
          ? { body: { outcome: 'connected', connection: conn({ id: 'c9', platform: 'woocommerce', display_name: 'Dhaka Threads outlet' }) } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=woocommerce&confirm=tok1&verify=1', route: '/apps', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect WooCommerce to this workspace\?/ })
    expect(within(dialog).getByText(/Owletly placed a one-time code in its admin/)).toBeInTheDocument()
    const field = await within(dialog).findByRole('textbox', { name: 'Code from your shop' })
    expect(within(dialog).getByText(/Find it in WooCommerce → Settings → Advanced → Owletly\. 3 tries left\./)).toBeInTheDocument()
    const go = within(dialog).getByRole('button', { name: 'Check the code and connect' })
    expect(go).toBeDisabled()
    await user.type(field, '1234 5678')
    expect(field).toHaveValue('12345678')
    await user.click(go)
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/consent/confirm')?.body).toEqual({ confirm: 'tok1', code: '12345678' }))
    expect(await screen.findByText(/is connected$/)).toBeInTheDocument()
  })

  it('when the code could not be placed, "Assist me" asks Owletly’s team instead of connecting', async () => {
    const user = userEvent.setup()
    const woo = pending({
      platform: 'woocommerce',
      platform_name: 'WooCommerce',
      account: 'Dhaka Threads outlet',
      shop_domain: 'https://outlet.dhakathreads.test',
      verification: { required: true, placed: false, error: 'The shop refused the request.', attempts_left: 3 },
    })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/consent/pending' && method === 'POST' ? { body: woo } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/assist-requests' && method === 'POST'
          ? { status: 201, body: { id: 'a1', platform: 'woocommerce', status: 'open', requested_by: 'u1', created_at: '', updated_at: '' } }
          : undefined,
    ])
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=woocommerce&confirm=tok1&verify=1', route: '/apps', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect WooCommerce/ })
    expect(await within(dialog).findByText('Owletly could not place the code in your shop')).toBeInTheDocument()
    expect(within(dialog).queryByRole('button', { name: /Check the code/ })).toBeNull()
    await user.click(within(dialog).getByRole('button', { name: 'Assist me' }))
    await waitFor(() =>
      expect(calls.find((c) => c.path === '/v1/connect/assist-requests' && c.method === 'POST')?.body).toEqual({
        platform: 'woocommerce',
        shop: 'https://outlet.dhakathreads.test',
        message: 'The shop code could not be placed during connect.',
      }),
    )
    expect(await screen.findByText('Owletly’s team will help')).toBeInTheDocument()
    expect(calls.some((c) => c.path === '/v1/connect/consent/confirm')).toBe(false)
  })

  it('a reconnect approval lands on the connection and renews it after yes', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/consent/pending' && method === 'POST' ? { body: pending({ reconnect: true, connection_id: 'c1' }) } : undefined),
      ({ path, method }) => (path === '/v1/connect/consent/confirm' && method === 'POST' ? { body: { outcome: 'reconnected', connection: conn() } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?connect=confirm&platform=shopify&confirm=tok2&connection=c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Renew Owletly’s access to Shopify\?/ })
    await within(dialog).findByText('dhaka.myshopify.com')
    await user.click(within(dialog).getByRole('button', { name: 'Yes, renew access' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/consent/confirm')?.body).toEqual({ confirm: 'tok2' }))
    expect(await screen.findByText(/is reconnected$/)).toBeInTheDocument()
  })

  it('a viewer is told only an owner or admin can confirm, and nothing is asked of the API', async () => {
    const { client, calls } = api(VIEWER)
    renderAt(<Home />, { path: '/apps?connect=confirm&platform=shopify&confirm=tok1', route: '/apps', client, roles: VIEWER.roles })
    const dialog = await screen.findByRole('dialog', { name: /Connect Shopify/ })
    expect(await within(dialog).findByText('Only an owner or admin can confirm this')).toBeInTheDocument()
    expect(calls.some((c) => c.path.startsWith('/v1/connect/consent/'))).toBe(false)
  })
})

describe('reconnect in place', () => {
  const errored = conn({ status: 'error', last_error_code: 'reconnect_required', last_error: 'the channel refused the credentials; reconnect it' })

  it('renews access through the consent page and never disconnects first', async () => {
    const user = userEvent.setup()
    const go = vi.spyOn(browser, 'go').mockImplementation(() => {})
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: errored } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/connections/c1/reconnect' && method === 'POST'
          ? {
              status: 201,
              body: { authorize_url: 'http://localhost:5173/public/v1/connect/simulator/consent?state=r1', expires_at: '', mode: 'simulator', platform: 'shopify', connection_id: 'c1', reconnect: true },
            }
          : undefined,
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect((await screen.findAllByText('Reconnect needed')).length).toBeGreaterThan(0)
    await user.click(screen.getByRole('button', { name: 'Reconnect' }))
    const dialog = await screen.findByRole('dialog', { name: /Reconnect Dhaka Threads on Shopify/ })
    expect(within(dialog).getByText('Dhaka Threads (dhaka.myshopify.com)')).toBeInTheDocument()
    expect(within(dialog).getByText('This channel, its listing links, buffers and settings')).toBeInTheDocument()
    expect(within(dialog).getByText(/If you sign in to a different Shopify account, nothing changes here/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    await waitFor(() => expect(go).toHaveBeenCalledWith('http://localhost:5173/public/v1/connect/simulator/consent?state=r1'))
    expect(calls.find((c) => c.path === '/v1/connect/connections/c1/reconnect')?.body).toEqual({ return_path: '/apps/connections/c1' })
    // the old workaround started a new connection and disconnected this one: neither happens any more
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
    expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/connections')).toBe(false)
  })

  it('offers to renew access on a healthy connection too, from the menu', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER)
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'More actions' }))
    await user.click(await screen.findByRole('menuitem', { name: /Renew access \(reconnect\)/ }))
    expect(await screen.findByRole('dialog', { name: /Reconnect Dhaka Threads on Shopify/ })).toBeInTheDocument()
  })

  it('shows why a reconnect could not start, and keeps the dialog open', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: errored } : undefined),
      ({ path }) =>
        path === '/v1/connect/connections/c1/reconnect'
          ? { status: 503, body: { type: 'x', title: 'Service Unavailable', status: 503, code: 'platform_disabled', detail: 'Shopify is switched off by operations' } }
          : undefined,
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Reconnect' }))
    const dialog = await screen.findByRole('dialog', { name: /Reconnect/ })
    await user.click(within(dialog).getByRole('button', { name: 'Continue to the TEST page' }))
    expect(await within(dialog).findByText(/switched off by the Owletly team/)).toBeInTheDocument()
  })

  it('Whop: renews a pasted key in place, never showing it', async () => {
    const user = userEvent.setup()
    const whop = conn({ id: 'c1', platform: 'whop', platform_name: 'Whop', display_name: 'Courses on Whop', credential_kind: 'api_key', external_account_id: 'biz_ABC', external_account_name: 'Dhaka Courses', shop_domain: undefined, status: 'error', last_error_code: 'reconnect_required' })
    let attempt = 0
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: whop } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/connections/c1/reconnect' || method !== 'POST') return undefined
        attempt++
        return attempt === 1
          ? { status: 409, body: { type: 'x', title: 'Conflict', status: 409, code: 'account_mismatch', detail: 'you signed in to another Whop account (biz_OTHER)' } }
          : { body: { ...whop, status: 'active', last_error_code: '', reconnected_at: '2026-12-05T03:00:00Z' } }
      },
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Reconnect' }))
    const dialog = await screen.findByRole('dialog', { name: /Reconnect Courses on Whop/ })
    expect(within(dialog).getByText('Dhaka Courses (biz_ABC)')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Check and reconnect' }))
    expect(within(dialog).getByText('Paste the new API key.')).toBeInTheDocument()
    expect(calls.some((c) => c.path.endsWith('/reconnect'))).toBe(false)
    await user.type(within(dialog).getByLabelText(/New account API key/), 'key-of-another-business-0000')
    await user.click(within(dialog).getByRole('button', { name: 'Check and reconnect' }))
    expect(await within(dialog).findByText(/different account than the one this channel belongs to/)).toBeInTheDocument()
    await user.clear(within(dialog).getByLabelText(/New account API key/))
    await user.type(within(dialog).getByLabelText(/New account API key/), 'whop_live_same_business_1234')
    await user.click(within(dialog).getByRole('button', { name: 'Check and reconnect' }))
    expect(await screen.findByRole('dialog', { name: 'Courses on Whop is reconnected' })).toBeInTheDocument()
    expect(calls.filter((c) => c.path.endsWith('/reconnect')).map((c) => c.body)).toEqual([{ api_key: 'key-of-another-business-0000' }, { api_key: 'whop_live_same_business_1234' }])
    expect(screen.queryByText('whop_live_same_business_1234')).toBeNull()
  })

  it('celebrates the consent return on the connection’s own page', async () => {
    const { client } = api(OWNER)
    renderAt(<Detail />, { path: '/apps/connections/c1?connect=reconnected&platform=shopify&connection=c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify is reconnected')).toBeInTheDocument()
    expect(screen.getByText(/Listings, settings, orders and customers are as they were/)).toBeInTheDocument()
  })

  it('explains another account signing in: nothing changed, try again with the same one', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER)
    renderAt(<Detail />, { path: '/apps/connections/c1?connect=error&platform=shopify&code=account_mismatch&connection=c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify was not reconnected')).toBeInTheDocument()
    expect(screen.getByText(/You signed in to a different Shopify account. Nothing changed: this channel belongs to Dhaka Threads \(dhaka.myshopify.com\)/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByRole('dialog', { name: /Reconnect Dhaka Threads on Shopify/ })).toBeInTheDocument()
  })

  it('home: says reconnected (not connected) and points a refused reconnect at its channel', async () => {
    const { client } = api(OWNER)
    const first = renderAt(<Home />, { path: '/apps?connect=reconnected&platform=shopify&connection=c1', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify is reconnected')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the channel' })).toHaveAttribute('href', '/apps/connections/c1')
    first.unmount()
    renderAt(<Home />, { path: '/apps?connect=error&platform=shopify&code=account_mismatch&connection=c1', client, roles: OWNER.roles })
    expect(await screen.findByText('Dhaka Threads on Shopify was not reconnected')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the channel' })).toHaveAttribute('href', '/apps/connections/c1')
    expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
  })
})

describe('channel locations', () => {
  const LOCS = {
    supported: true,
    data: [
      { external_id: 'L1', name: 'Main warehouse', active: true, primary: true, fulfills_online_orders: true, city: 'Dhaka', country: 'BD' },
      { external_id: 'L2', name: 'Gulshan pickup point', active: true, primary: false, fulfills_online_orders: false, city: 'Dhaka', country: 'BD' },
    ],
  }
  const WH = { data: [{ id: 'w1', code: 'DHK', name: 'Dhaka warehouse', archived_at: null }, { id: 'w2', code: 'CTG', name: 'Chattogram', archived_at: null }] }

  it('maps the locations Shopify reports to warehouses, sending the whole map', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/connections/c1/locations' ? { body: LOCS } : undefined),
      ({ path }) => (path === '/v1/stock/warehouses' ? { body: WH } : undefined),
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'PATCH' ? { body: conn({ version: 4 }) } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('Main warehouse')).toBeInTheDocument()
    expect(screen.getByText(/Right now Owletly sets stock only at Shopify’s primary location, from every warehouse/)).toBeInTheDocument()
    expect(screen.getByText(/Owletly sets its stock from every warehouse while no location is mapped/)).toBeInTheDocument()
    expect(screen.getByText('Not for online orders')).toBeInTheDocument()
    await user.selectOptions(screen.getByRole('combobox', { name: 'Gulshan pickup point' }), 'w1')
    expect(screen.getByText(/Owletly sets stock at the locations you map, each from its own warehouse\. Unmapped locations are left as they are on Shopify\./)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ version: 3, location_map: { L2: 'w1' } }))
    // no location id is ever typed by hand
    expect(screen.queryByRole('textbox', { name: /location id/ })).toBeNull()
  })

  it('lets one unmapped location sell the rest (NEW-37), never the same quantity twice', async () => {
    const user = userEvent.setup()
    const mapped = conn({ settings: { ...conn().settings, location_map: { L2: 'w1' } } })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: mapped } : undefined),
      ({ path }) => (path === '/v1/connect/connections/c1/locations' ? { body: LOCS } : undefined),
      ({ path }) => (path === '/v1/stock/warehouses' ? { body: WH } : undefined),
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'PATCH' ? { body: conn({ version: 4 }) } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    const field = await screen.findByRole('combobox', { name: 'Unmapped locations' })
    expect(screen.getByText(/never puts the same quantity at two locations/)).toBeInTheDocument()
    // only the unmapped location is offered
    expect(screen.queryByRole('option', { name: 'Gulshan pickup point gets the rest' })).toBeNull()
    await user.selectOptions(field, 'L1')
    expect(screen.getByText(/One unmapped location sells the rest/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ version: 3, default_location_id: 'L1' }))
  })

  it('offers to remove a saved mapping of a location the channel no longer lists', async () => {
    const user = userEvent.setup()
    const mapped = conn({ settings: { ...conn().settings, location_map: { L1: 'w1', GONE: 'w2' } } })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: mapped } : undefined),
      ({ path }) => (path === '/v1/connect/connections/c1/locations' ? { body: { ...LOCS, data: LOCS.data.map((l) => (l.external_id === 'L1' ? { ...l, warehouse_id: 'w1' } : l)) } } : undefined),
      ({ path }) => (path === '/v1/stock/warehouses' ? { body: WH } : undefined),
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'PATCH' ? { body: conn({ version: 4 }) } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/Saved mappings for locations Shopify no longer lists/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Remove the mapping of GONE' }))
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ version: 3, location_map: { L1: 'w1' } }))
  })

  it('hides the mapping on platforms without locations, and says when they cannot be read', async () => {
    const daraz = conn({ platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' })
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: daraz } : undefined),
      ({ path }) => (path === '/v1/connect/connections/c1/locations' ? { body: { supported: false, data: [] } } : undefined),
    ])
    const r = renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('Units held back from every listing')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText(/Daraz locations/)).toBeNull())
    r.unmount()
    const { client: c2 } = api(OWNER, [
      ({ path }) =>
        path === '/v1/connect/connections/c1/locations'
          ? { status: 503, body: { type: 'x', title: 'Service Unavailable', status: 503, code: 'connection_killed', detail: 'stopped' } }
          : undefined,
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=settings', route: '/apps/connections/:connectionId', client: c2, roles: OWNER.roles })
    expect(await screen.findByText('Shopify’s locations could not be read')).toBeInTheDocument()
    expect(screen.getByText(/The Owletly team stopped this connection for now/)).toBeInTheDocument()
  })
})

describe('channel orders', () => {
  const ol = (over: Partial<OrderLink> = {}): OrderLink => ({
    id: 'ol1',
    connection_id: 'c1',
    external_order_id: 'sh-O-1',
    external_number: '#SH-9034',
    state: 'failed',
    external_status: 'paid',
    payment_status: 'paid',
    platform_collected: true,
    fulfilled_by_channel: false,
    total_minor: 11000,
    currency: 'BDT',
    payment_recorded: false,
    import_error: 'invalid_tax: the channel charged tax on an order without amounts',
    attempts: 3,
    last_synced_at: '2026-12-04T12:00:00Z',
    created_at: '2026-12-04T12:00:00Z',
    tax_minor: 0,
    fee_minor: 0,
    ...over,
  })

  it('pages through every order with the server’s cursor (no 100-row ceiling)', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, url }) =>
        path === '/v1/connect/orders'
          ? url.searchParams.get('state') === 'failed'
            ? { body: { data: [ol()], next_cursor: null } }
            : url.searchParams.get('cursor') === 'p2'
              ? { body: { data: [ol({ id: 'ol9', external_number: '#SH-0001', state: 'imported', order_id: 'o9', import_error: undefined })], next_cursor: null } }
              : { body: { data: [ol()], next_cursor: 'p2' } }
          : undefined,
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('#SH-9034')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Not imported yet (1)' })).toBeInTheDocument()
    expect(screen.getByText(/tax on it does not add up/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Load more/ }))
    expect(await screen.findByText('#SH-0001')).toBeInTheDocument()
    expect(calls.some((c) => c.path.includes('cursor=p2') && c.path.includes('limit=50'))).toBe(true)
    expect(screen.getByRole('link', { name: /See them in Sales/ })).toHaveAttribute('href', '/sales/orders?channel=connection%3Ac1')
  })

  it('dismisses a failed import with a reason, then lists it as dismissed', async () => {
    const user = userEvent.setup()
    let dismissed = false
    const done = ol({ state: 'skipped', skip_reason: 'dismissed', dismissed_by: 'user:u1 (Owner)', dismissed_reason: 'A test order', dismissed_at: '2026-12-05T03:00:00Z' })
    const { client, calls } = api(OWNER, [
      ({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') === 'failed' ? (dismissed ? [] : [ol()]) : [dismissed ? done : ol()], next_cursor: null } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/order-links/ol1/dismiss' || method !== 'POST') return undefined
        dismissed = true
        return { body: done }
      },
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Dismiss #SH-9034' }))
    const dialog = await screen.findByRole('dialog', { name: 'Stop importing #SH-9034?' })
    expect(within(dialog).getByText(/Nothing is booked or reversed/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Dismiss import' }))
    expect(within(dialog).getByText(/Say why in a few words/)).toBeInTheDocument()
    expect(calls.some((c) => c.path.endsWith('/dismiss'))).toBe(false)
    await user.click(within(dialog).getByRole('button', { name: 'A test order' }))
    await user.click(within(dialog).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/order-links/ol1/dismiss')?.body).toEqual({ reason: 'A test order' }))
    expect(await screen.findByText(/Dismissed by Owner: “A test order”/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Dismiss #SH-9034' })).toBeNull()
  })

  it('a dismissal the channel may have paid out goes to Owletly’s team (202, NEW-33) and the row says so', async () => {
    const user = userEvent.setup()
    let asked = false
    const pendingOl = ol({ dismiss_requested_at: '2026-12-07T03:00:00Z', dismiss_requested_by: 'user:u1 (Owner)', dismiss_request_reason: 'A test order' })
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [asked ? pendingOl : ol()], next_cursor: null } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/order-links/ol1/dismiss' || method !== 'POST') return undefined
        asked = true
        return { status: 202, body: { requested: true, order_link: pendingOl, message: 'ops decides' } }
      },
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Dismiss #SH-9034' }))
    const dialog = await screen.findByRole('dialog', { name: 'Stop importing #SH-9034?' })
    await user.click(within(dialog).getByRole('button', { name: 'A test order' }))
    await user.click(within(dialog).getByRole('button', { name: 'Dismiss import' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/order-links/ol1/dismiss')?.body).toEqual({ reason: 'A test order' }))
    expect(await screen.findByText('#SH-9034: sent to Owletly’s team')).toBeInTheDocument()
    expect(await screen.findByText(/Dismissal asked by Owner: “A test order”\. Owletly’s team checks the payout first\./)).toBeInTheDocument()
    // it cannot be asked twice
    expect(screen.queryByRole('button', { name: 'Dismiss #SH-9034' })).toBeNull()
  })

  it('a role without connect.manage cannot dismiss', async () => {
    const { client } = api(VIEWER, [({ path }) => (path === '/v1/connect/orders' ? { body: { data: [ol()], next_cursor: null } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: VIEWER.roles })
    expect(await screen.findByText('#SH-9034')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Dismiss #SH-9034' })).toBeNull()
  })

  it('a queued ready-to-ship shows as waiting instead of done', async () => {
    const user = userEvent.setup()
    const dz = ol({ state: 'imported', order_id: 'o7', fulfilled_by_channel: true, import_error: undefined, external_number: '#DA-9499' })
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' }) } : undefined),
      ({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [dz], next_cursor: null } } : undefined),
      ({ path, method }) => (path === '/v1/connect/orders/o7/ready-to-ship' && method === 'POST' ? { status: 202, body: { queued: true, order: dz } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    const [button] = await screen.findAllByRole('button', { name: 'Packed, ready to ship' })
    await user.click(button!)
    expect(await screen.findByText(/Waiting for Daraz to confirm one parcel/)).toBeInTheDocument()
    expect(screen.getAllByText('Queued: waiting for Daraz').length).toBeGreaterThan(0)
    expect(screen.queryByText('Ready to ship')).toBeNull()
    expect(screen.queryAllByRole('button', { name: 'Packed, ready to ship' })).toHaveLength(0)
  })

  it('reads a waiting or refused ready-to-ship from the server (another device asked)', async () => {
    const user = userEvent.setup()
    const base = { state: 'imported' as const, fulfilled_by_channel: true, import_error: undefined }
    const waiting = ol({ ...base, id: 'ol7', order_id: 'o7', external_number: '#DA-9499', rts_requested_at: '2026-12-05T03:00:00Z' })
    const refused = ol({ ...base, id: 'ol8', order_id: 'o8', external_number: '#DA-9500', rts_error: 'not ready to ship: package already handed over' })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' }) } : undefined),
      ({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [waiting, refused], next_cursor: null } } : undefined),
      ({ path, method }) => (path === '/v1/connect/orders/o8/ready-to-ship' && method === 'POST' ? { body: { ...refused, rts_error: undefined, rts_at: '2026-12-05T03:05:00Z', channel_tracking: 'DZ8' } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/Waiting for Daraz to confirm one parcel/)).toBeInTheDocument()
    expect(screen.getAllByText('Queued: waiting for Daraz').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/did not take “ready to ship”: package already handed over/).length).toBeGreaterThan(0)
    // only the refused order offers the button again
    const buttons = screen.getAllByRole('button', { name: 'Packed, ready to ship' })
    expect(buttons.length).toBeGreaterThan(0)
    await user.click(buttons[0]!)
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/orders/o8/ready-to-ship')).toBe(true))
    expect(calls.some((c) => c.path === '/v1/connect/orders/o7/ready-to-ship')).toBe(false)
  })

  it('a request the server queued reads as waiting with the channel’s last answer, never as refused (setRTSQueued writes both fields)', async () => {
    const base = { state: 'imported' as const, fulfilled_by_channel: true, import_error: undefined }
    // exactly what ReadyToShip's 202 and connect's retry job leave on the link
    const queued = ol({ ...base, id: 'ol7', order_id: 'o7', external_number: '#DA-9499', rts_requested_at: '2026-12-05T03:00:00Z', rts_pending: true, rts_error: 'waiting for Daraz: channel_unavailable: Daraz did not answer' })
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: 'daraz', platform_name: 'Daraz', display_name: 'Dhaka Threads on Daraz' }) } : undefined),
      ({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [queued], next_cursor: null } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/Waiting for Daraz to confirm one parcel/)).toBeInTheDocument()
    const notes = screen.getAllByText('Queued: waiting for Daraz')
    expect(notes[0]!.closest('[title]')).toHaveAttribute('title', expect.stringContaining('Daraz’s last answer: channel_unavailable: Daraz did not answer'))
    expect(screen.queryByText(/did not take “ready to ship”/)).toBeNull()
    expect(screen.queryAllByRole('button', { name: 'Packed, ready to ship' })).toHaveLength(0)
  })

  it('shows what the channel took off an order after import, beside its total and fee', async () => {
    const reduced = ol({ state: 'imported', order_id: 'o9', import_error: undefined, payment_recorded: true, total_minor: 331000, fee_minor: 1000, reduced_minor: 50000 })
    const { client } = api(OWNER, [({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [reduced], next_cursor: null } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect((await screen.findAllByText(/taken off by Shopify/)).length).toBeGreaterThan(0)
    const note = screen.getAllByText(/taken off by Shopify/)[0]!
    expect(note).toHaveTextContent('−৳500.00 taken off by Shopify')
    expect(note).toHaveAttribute('title', expect.stringMatching(/cancelled or refunded after the order came in/))
    // tax Amazon remits itself is named only on Amazon
    expect(screen.queryByText(/marketplace facilitator/)).toBeNull()
  })

  it('the overview names what the orders need (exact health counts) and leads to them', async () => {
    const user = userEvent.setup()
    const base = conn()
    const { client } = api(OWNER, [
      ({ path, method }) =>
        path === '/v1/connect/connections/c1' && method === 'GET'
          ? { body: conn({ health: { ...base.health!, failed_imports: 2, fulfillments_due: 1, fulfillment_errors: 1, rts_pending: 0 } }) }
          : undefined,
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [], next_cursor: null } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/2 orders from Shopify not imported yet: each says why\./)).toBeInTheDocument()
    expect(screen.getByText(/Tracking of 1 shipment not sent to Shopify yet \(1 with a problem, said on the order\)\./)).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'See orders' })[0]!)
    expect(await screen.findByRole('button', { name: 'All' })).toHaveAttribute('aria-pressed', 'true')
  })

  it('a shipment the channel refused says so and how to send it again, instead of “retries by itself”', async () => {
    const refused = ol({ state: 'imported', order_id: 'o5', import_error: undefined, fulfillment_due_at: '2026-12-05T03:00:00Z', fulfillment_error: 'invalid_tracking: unknown carrier' })
    const { client } = api(OWNER, [({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [refused], next_cursor: null } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    // the Shipping column, and the state column on phones (where Shipping is hidden)
    expect(await screen.findAllByText('Shopify refused the tracking')).toHaveLength(2)
    expect(screen.getAllByText(/invalid_tracking: unknown carrier\. Fix the tracking number on the order, or use Sync now to send it again\./)).toHaveLength(2)
    expect(screen.queryByText(/retries by itself/)).toBeNull()
  })

  it('Amazon: says the facilitator tax is outside the totals', async () => {
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: 'amazon', platform_name: 'Amazon', display_name: 'Dhaka Threads on Amazon', currency: 'USD' }) } : undefined),
      ({ path }) => (path === '/v1/connect/orders' ? { body: { data: [], next_cursor: null } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/Sales tax Amazon charges as marketplace facilitator is shown under each order’s total/)).toBeInTheDocument()
    expect(screen.queryByText(/each order’s page shows it/)).toBeNull()
  })

  it('Amazon: shows each order’s tax Amazon remits itself under its total, never in it (channel_remitted_tax_minor)', async () => {
    const amz = { state: 'imported' as const, order_id: 'o1', import_error: undefined, payment_recorded: true, currency: 'USD', total_minor: 5000, tax_minor: 0 }
    const taxed = ol({ ...amz, id: 'ol1', external_number: '113-0000001', channel_remitted_tax_minor: 413 })
    // an order without facilitator tax, and one from an older server that does not send the field
    const untaxed = ol({ ...amz, id: 'ol2', order_id: 'o2', external_number: '113-0000002', channel_remitted_tax_minor: 0 })
    const older = ol({ ...amz, id: 'ol3', order_id: 'o3', external_number: '113-0000003' })
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: 'amazon', platform_name: 'Amazon', display_name: 'Dhaka Threads on Amazon', currency: 'USD' }) } : undefined),
      ({ path, url }) => (path === '/v1/connect/orders' ? { body: { data: url.searchParams.get('state') ? [] : [taxed, untaxed, older], next_cursor: null } } : undefined),
    ])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=orders', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    // the Total column, and the order column on phones (where Total is hidden): only the taxed order
    const notes = await screen.findAllByText(/tax Amazon remits itself/)
    expect(notes).toHaveLength(2)
    for (const n of notes) {
      expect(n).toHaveTextContent('$4.13 tax Amazon remits itself')
      expect(n).toHaveAttribute('title', expect.stringMatching(/pays to the tax office itself: not in this total or your tax/))
    }
    // beside the total, never added to it
    const row = notes[0]!.closest('tr')!
    expect(within(row).getAllByText('$50.00').length).toBeGreaterThan(0)
    expect(within(row).queryByText('$54.13')).toBeNull()
  })
})

describe('channel money', () => {
  const view = (over: Partial<ClearingView> = {}): ClearingView => ({
    connection_id: 'c1',
    platform: 'whop',
    display_name: 'Courses on Whop',
    account_code: '1158.0001',
    currency: 'USD',
    balance_minor: 4500,
    books_available: false,
    outstanding_minor: 4500,
    unexplained_minor: 0,
    ledger_balance_minor: 540000,
    ledger_currency: 'BDT',
    per_order: true,
    buckets: { '0_7': 4500, '8_14': 0, '15_30': 0, '31_60': 0, '61_plus': 0 },
    by_method: { card: 4500 },
    oldest_days: 2,
    orders: [{ order_link_id: 'ol1', external_order_id: 'w-1', external_number: '#W-1', amount_minor: 4500, currency: 'USD', collected_at: '2026-12-03T00:00:00Z', age_days: 2 }],
    ...over,
  })
  const money = (v: ClearingView, platform = 'whop') =>
    api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn({ platform: platform as Connection['platform'], platform_name: 'Whop', display_name: 'Courses on Whop', currency: v.currency }) } : undefined),
      ({ path }) => (path === '/v1/connect/clearing' ? { body: { data: [v] } } : undefined),
      ({ path }) => (path === '/v1/connect/payouts' ? { body: { data: [] } } : undefined),
    ])

  it('a channel in another currency than books: says where the books balance is, and never calls books down', async () => {
    const { client } = money(view())
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=money', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    const note = await screen.findByText(/Books keeps Whop’s clearing account in BDT, your workspace’s currency/)
    expect(note).toHaveTextContent('৳5,400')
    expect(note).toHaveTextContent(/amounts below are Whop’s own, in USD, worked out from its orders/)
    expect(screen.queryByText(/Books did not answer/)).toBeNull()
    expect(screen.getByText('Balance from orders')).toBeInTheDocument()
    expect(screen.getByText(/payouts list the orders they pay, so every order not paid out yet is owed/)).toBeInTheDocument()
    expect(screen.getByText(/anything Whop took off it after it came in/)).toBeInTheDocument()
  })

  it('books not answering says so; a FIFO channel says how the balance is matched', async () => {
    const { client } = money(view({ currency: 'BDT', ledger_currency: undefined, ledger_balance_minor: 0, per_order: false }), 'daraz')
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=money', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText(/Books did not answer, so the balance below is worked out from/)).toBeInTheDocument()
    expect(screen.getByText(/Every order not paid out yet is counted as owed/)).toBeInTheDocument()
  })

  it('books in the same currency: the ledger balance, and payouts that do not name orders are matched newest first', async () => {
    const { client } = money(view({ currency: 'BDT', books_available: true, ledger_currency: 'BDT', per_order: false }), 'daraz')
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=money', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect(await screen.findByText('Ledger balance')).toBeInTheDocument()
    expect(screen.queryByText(/Books keeps/)).toBeNull()
    expect(screen.queryByText(/Books did not answer/)).toBeNull()
    expect(screen.getByText(/matched to the newest orders first/)).toBeInTheDocument()
  })
})

describe('privacy requests', () => {
  it('a disconnect erasure cancelled by connecting again says nothing was erased, and is never overdue', async () => {
    const req = (over: Partial<PrivacyRequest>): PrivacyRequest => ({
      id: 'pr1',
      connection_id: 'c1',
      kind: 'disconnect_erasure',
      external_order_ids: [],
      status: 'cancelled',
      orders_found: 0,
      orders_redacted: 0,
      contacts_erased: 0,
      contacts_kept: 0,
      error: 'cancelled: the account was connected again before the erasure ran',
      due_at: '2026-12-01T00:00:00Z',
      cancelled_at: '2026-12-05T03:00:00Z',
      created_at: '2026-12-05T02:59:00Z',
      ...over,
    })
    const { client } = api(OWNER, [({ path }) => (path === '/v1/connect/privacy' ? { body: { data: [req({}), req({ id: 'pr2', status: 'received', error: undefined, cancelled_at: undefined })] } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=privacy', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    await screen.findByText('Nothing erased')
    const [cancelled, open] = within(screen.getByRole('table')).getAllByRole('row').slice(1)
    // the status badge and the due column
    expect(within(cancelled!).getAllByText(/^Cancelled/)).toHaveLength(2)
    expect(within(cancelled!).getByText('Not run: you connected this Shopify account again before it ran, so nothing was erased.')).not.toHaveClass('text-down')
    expect(within(cancelled!).queryByText(/Overdue/)).toBeNull()
    expect(within(cancelled!).getByText('Nothing erased')).toBeInTheDocument()
    expect(within(open!).getByText(/Overdue/)).toBeInTheDocument()
    expect(screen.getByText(/Connecting the same account again before it runs cancels it/)).toBeInTheDocument()
  })
})

describe('sync runs', () => {
  it('a failed run says what failed, item by item', async () => {
    const user = userEvent.setup()
    const run = {
      id: 'r1',
      connection_id: 'c1',
      kind: 'orders_pull',
      trigger: 'schedule',
      status: 'partial',
      items_ok: 1,
      items_failed: 2,
      error_code: 'items_failed',
      error: '2 of 3 items failed: unlinked_listing listings not linked to Owletly products: v-s1 (#DA-8937)',
      detail: { item_errors: [{ ref: '#DA-8937', code: 'unlinked_listing', message: 'listings not linked to Owletly products: v-s1' }, { ref: '#DA-7070', code: 'invalid_tax', message: 'the channel charged tax on an order without amounts' }], pulled: 3 },
      started_at: '2026-12-05T02:00:00Z',
      finished_at: '2026-12-05T02:00:02Z',
    }
    const { client } = api(OWNER, [({ path }) => (path === '/v1/connect/connections/c1/runs' ? { body: { data: [run], next_cursor: null } } : undefined)])
    renderAt(<Detail />, { path: '/apps/connections/c1?tab=runs', route: '/apps/connections/:connectionId', client, roles: OWNER.roles })
    expect((await screen.findAllByText(/2 of 3 items failed/)).length).toBeGreaterThan(0)
    await user.click(within(screen.getByRole('table')).getByText('Orders imported'))
    const drawer = await screen.findByRole('dialog')
    expect(within(drawer).getByText('What failed')).toBeInTheDocument()
    expect(within(drawer).getByText('#DA-8937')).toBeInTheDocument()
    expect(within(drawer).getByText(/Link them under Listings/)).toBeInTheDocument()
    expect(within(drawer).getByText(/tax on it does not add up/)).toBeInTheDocument()
    expect(within(drawer).getByText('Technical detail')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'See orders not imported yet' })).toBeInTheDocument()
  })
})
