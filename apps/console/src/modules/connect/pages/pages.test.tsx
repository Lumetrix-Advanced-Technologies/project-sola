import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Link } from '@owletly/sdk/modules/connect'
import type { MetaConnectStatus } from '@owletly/sdk/modules/connectMeta'
import { OWNER, renderAt } from '../../../test/harness'
import { conn } from '../test/fixtures'
import { browser } from '../lib/returns'
import { resetRtsQueueForTests } from '../lib/rtsQueue'
import { Component as Home } from './Home'
import { Component as Detail } from './ConnectionDetail'
import { META, VIEWER, api } from './../test/pagesFixtures'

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
