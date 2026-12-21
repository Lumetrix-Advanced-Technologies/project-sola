import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { can, channelRemittedTax, connect, isDismissalRequested, isReadyToShipQueued, parseConnectReturn, parseConsentConfirm, payoutBalances, pushQuantity, readyToShipLink, type OrderLink, type ReadyToShipResult } from './connect'

type Call = { url: string; init: RequestInit }

function mockFetch(body: unknown = { data: [] }) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

describe('connect API', () => {
  it('builds paths, methods, queries and bodies', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.listPlatforms(c)
    await connect.startConnect(c, { platform: 'shopify', shop_domain: 'my-shop', return_path: '/apps' })
    await connect.updateConnection(c, 'c 1', { default_buffer: 2, sync: { orders: true, inventory: true, catalog: true, payouts: false, fulfillment: true } })
    await connect.pause(c, 'c1', 'holiday')
    await connect.syncNow(c, 'c1', { streams: ['orders'], full: true })
    await connect.listLinks(c, 'c1', 'proposed')
    await connect.updateLink(c, 'l1', { buffer_qty: '2', paused: false })
    await connect.confirmLink(c, 'l1')
    await connect.publish(c, 'c1', ['p1', 'p2'])
    await connect.listOrders(c, { connection_id: 'c1', state: 'failed' })
    await connect.disconnect(c, 'c1')
    await connect.simulate(c, 'c1', { action: 'order', order: { lines: [{ external_variant_id: 'v1', quantity: 2 }] } })
    await connect.searchOffers(c, 'c9', 'cotton tee')
    const u = m.calls.map((x) => `${x.init.method} ${x.url}`)
    expect(u).toEqual([
      'GET /v1/connect/platforms',
      'POST /v1/connect/connections',
      'PATCH /v1/connect/connections/c%201',
      'POST /v1/connect/connections/c1/pause',
      'POST /v1/connect/connections/c1/sync',
      'GET /v1/connect/connections/c1/links?status=proposed',
      'PATCH /v1/connect/links/l1',
      'POST /v1/connect/links/l1/confirm',
      'POST /v1/connect/connections/c1/publish',
      'GET /v1/connect/orders?connection_id=c1&state=failed',
      'DELETE /v1/connect/connections/c1',
      'POST /v1/connect/connections/c1/simulate',
      'GET /v1/connect/sourcing/offers?connection_id=c9&q=cotton+tee',
    ])
    expect(JSON.parse(String(m.calls[1]!.init.body))).toEqual({ platform: 'shopify', shop_domain: 'my-shop', return_path: '/apps' })
    expect(JSON.parse(String(m.calls[8]!.init.body))).toEqual({ product_ids: ['p1', 'p2'] })
    expect(m.calls[7]!.init.body).toBeUndefined()
  })

  it('drives the simulator levers (payout status, channel inventory)', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.simulate(c, 'c1', { action: 'payout', status: 'in_transit' })
    await connect.simulate(c, 'c1', { action: 'payout_status', external_payout_id: 'P-1', status: 'paid' })
    await connect.simulate(c, 'c1', { action: 'inventory', external_variant_ids: ['v1', 'v2'] })
    await connect.simulate(c, 'c1', { action: 'order', order: { fulfilled_by_channel: false } })
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual(Array(4).fill('POST /v1/connect/connections/c1/simulate'))
    expect(m.calls.map((x) => JSON.parse(String(x.init.body)))).toEqual([
      { action: 'payout', status: 'in_transit' },
      { action: 'payout_status', external_payout_id: 'P-1', status: 'paid' },
      { action: 'inventory', external_variant_ids: ['v1', 'v2'] },
      { action: 'order', order: { fulfilled_by_channel: false } },
    ])
  })
})

describe('connect consent binding', () => {
  it('confirms, describes and declines a pending connect request', async () => {
    const m = mockFetch({ outcome: 'connected', connection: { id: 'c1' } })
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.pendingConsent(c, 'tok1')
    const res = await connect.confirmConsent(c, 'tok1')
    await connect.declineConsent(c, 'tok2')
    expect(res.outcome).toBe('connected')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'POST /v1/connect/consent/pending',
      'POST /v1/connect/consent/confirm',
      'POST /v1/connect/consent/decline',
    ])
    expect(m.calls.map((x) => JSON.parse(String(x.init.body)))).toEqual([{ confirm: 'tok1' }, { confirm: 'tok1' }, { confirm: 'tok2' }])
    // the token travels in the body, never in the URL
    expect(m.calls.every((x) => !x.url.includes('tok'))).toBe(true)
  })
})

describe('connect helpers', () => {
  it('parses the console return of the consent round trip', () => {
    expect(parseConnectReturn('?connect=connected&platform=daraz&connection=abc')).toEqual({ result: 'connected', platform: 'daraz', connectionId: 'abc' })
    expect(parseConnectReturn('connect=error&platform=whop&code=access_denied')).toEqual({ result: 'error', platform: 'whop', code: 'access_denied' })
    expect(parseConnectReturn('?x=1')).toBeNull()
    expect(parseConnectReturn('?connect=connected')).toBeNull()
    // consent binding: a callback without the starting browser's cookie asks the starter to confirm
    expect(parseConnectReturn('?connect=confirm&platform=shopify&confirm=tok1')).toBeNull()
    expect(parseConsentConfirm('?connect=confirm&platform=shopify&confirm=tok1')).toEqual({ platform: 'shopify', confirm: 'tok1' })
    expect(parseConsentConfirm('?connect=confirm&platform=daraz&confirm=tok2&connection=c9')).toEqual({ platform: 'daraz', confirm: 'tok2', connectionId: 'c9' })
    expect(parseConsentConfirm('?connect=confirm&platform=daraz')).toBeNull()
    expect(parseConsentConfirm('?connect=connected&platform=daraz&confirm=x')).toBeNull()
  })

  it('computes the pushed quantity like the server', () => {
    expect(pushQuantity(10, 0)).toBe(10)
    expect(pushQuantity(10, 2)).toBe(8)
    expect(pushQuantity(10, 2, 5)).toBe(5)
    expect(pushQuantity(1, 2)).toBe(0)
    expect(pushQuantity(-3, 0)).toBe(0)
    expect(pushQuantity(10, 0, undefined, true)).toBe(0)
    expect(pushQuantity(7.5, 0)).toBe(7)
  })

  it('checks capabilities and payout arithmetic', () => {
    expect(can({ capabilities: ['orders.read', 'sourcing'] }, 'sourcing')).toBe(true)
    expect(can({ capabilities: ['orders.read'] }, 'inventory.write')).toBe(false)
    expect(payoutBalances({ gross_minor: 1000, fees_minor: 100, shipping_minor: 50, refunds_minor: 0, adjustments_minor: -10, net_minor: 840 })).toBe(true)
    expect(payoutBalances({ gross_minor: 1000, fees_minor: 100, shipping_minor: 50, refunds_minor: 0, adjustments_minor: 0, net_minor: 851 })).toBe(false)
  })
})

describe('connect API (run 2)', () => {
  it('builds the settlement, privacy, sourcing, listing-data and API-key routes', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.connectApiKey(c, { platform: 'whop', api_key: 'apik_x', account_id: 'biz_AbC' })
    await connect.getPayout(c, 'p1')
    await connect.clearing(c, 'c1')
    await connect.clearing(c)
    await connect.settleClearing(c, 'c1', { external_order_ids: ['o1'], fees_minor: 100, reference: 'SSL-1' })
    await connect.setChannelListing(c, 'c1', 'p 1', { category: '10002019', attributes: { brand: 'Dhaka Clay' } })
    await connect.getChannelListing(c, 'c1', 'p1')
    await connect.readyToShip(c, 'o1')
    await connect.listPrivacy(c, { connection_id: 'c1', status: 'export_ready' })
    await connect.exportPrivacy(c, 'r1')
    await connect.draftSourcingOrders(c, { connection_id: 'c9', order_id: 'o1' })
    await connect.listSourcingOrders(c, { order_id: 'o1' })
    await connect.confirmSourcingOrder(c, 's1')
    await connect.cancelSourcingOrder(c, 's1')
    await connect.updateLink(c, 'l1', { channel_held: true })
    const u = m.calls.map((x) => `${x.init.method} ${x.url}`)
    expect(u).toEqual([
      'POST /v1/connect/connections/api-key',
      'GET /v1/connect/payouts/p1',
      'GET /v1/connect/clearing?connection_id=c1',
      'GET /v1/connect/clearing',
      'POST /v1/connect/connections/c1/clearing/settle',
      'PUT /v1/connect/connections/c1/listings/p%201',
      'GET /v1/connect/connections/c1/listings/p1',
      'POST /v1/connect/orders/o1/ready-to-ship',
      'GET /v1/connect/privacy?connection_id=c1&status=export_ready',
      'GET /v1/connect/privacy/r1/export',
      'POST /v1/connect/sourcing/orders',
      'GET /v1/connect/sourcing/orders?order_id=o1',
      'POST /v1/connect/sourcing/orders/s1/confirm',
      'POST /v1/connect/sourcing/orders/s1/cancel',
      'PATCH /v1/connect/links/l1',
    ])
    expect(JSON.parse(String(m.calls[0]?.init.body))).toEqual({ platform: 'whop', api_key: 'apik_x', account_id: 'biz_AbC' })
    expect(JSON.parse(String(m.calls[4]?.init.body))).toEqual({ external_order_ids: ['o1'], fees_minor: 100, reference: 'SSL-1' })
  })
})

describe('connect run 4 (2026-12-05)', () => {
  it('reconnects in place, lists locations, pages and dismisses order links', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.reconnect(c, 'c1', { return_path: '/apps/connections/c1' })
    await connect.reconnect(c, 'c2', { api_key: 'k'.repeat(24) })
    await connect.locations(c, 'c1')
    await connect.listOrders(c, { order_id: 'o1', limit: 2, cursor: 'abc' })
    await connect.dismissImport(c, 'l 1', 'a test order')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'POST /v1/connect/connections/c1/reconnect',
      'POST /v1/connect/connections/c2/reconnect',
      'GET /v1/connect/connections/c1/locations',
      'GET /v1/connect/orders?order_id=o1&limit=2&cursor=abc',
      'POST /v1/connect/order-links/l%201/dismiss',
    ])
    expect(JSON.parse(String(m.calls[0]?.init.body))).toEqual({ return_path: '/apps/connections/c1' })
    expect(JSON.parse(String(m.calls[4]?.init.body))).toEqual({ reason: 'a test order' })
  })

  it('reads the reconnect return and a queued ready-to-ship answer', () => {
    expect(parseConnectReturn('?connect=reconnected&platform=shopify&connection=c1')).toEqual({ result: 'connected', platform: 'shopify', connectionId: 'c1', reconnected: true })
    expect(parseConnectReturn('?connect=error&platform=shopify&code=account_mismatch&connection=c1')).toEqual({
      result: 'error', platform: 'shopify', code: 'account_mismatch', connectionId: 'c1',
    })
    const queued: ReadyToShipResult = { queued: true, order: { id: 'l1' } as OrderLink }
    const done: ReadyToShipResult = { id: 'l2', channel_tracking: 'T1' }
    expect(isReadyToShipQueued(queued)).toBe(true)
    expect(isReadyToShipQueued(done)).toBe(false)
    expect(readyToShipLink(queued).id).toBe('l1')
    expect(readyToShipLink(done).channel_tracking).toBe('T1')
  })
})

describe('consent binding across origins (2026-12-05)', () => {
  it('starts and reconnects with credentials include only when the API is another origin', async () => {
    const page = globalThis.location?.origin
    const m = mockFetch({ authorize_url: 'x' })
    // a console on its own origin talking to the API on another one (VITE_OWLETLY_API_URL)
    const cross = createClient({ baseUrl: 'https://api.owletly.example', getToken: () => 'tok', fetch: m.fetch })
    await connect.startConnect(cross, { platform: 'shopify' })
    await connect.reconnect(cross, 'c1')
    // every other call stays same-origin: bearer tokens, no cookies
    await connect.listConnections(cross)
    // same origin (behind a proxy): nothing to include
    const same = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.startConnect(same, { platform: 'shopify' })
    // a caller can still choose (e.g. a browser app on an origin the API gives no credentials to)
    await connect.startConnect(cross, { platform: 'shopify' }, { credentials: 'same-origin' })
    const creds = m.calls.map((x) => x.init.credentials)
    if (page && page !== 'null' && page !== 'https://api.owletly.example') {
      expect(creds).toEqual(['include', 'include', 'same-origin', 'same-origin', 'same-origin'])
    } else {
      // no browser location (node): nothing is cross-origin
      expect(creds).toEqual(['same-origin', 'same-origin', 'same-origin', 'same-origin', 'same-origin'])
    }
  })
})

describe('marketplace-facilitator tax on the order link (2026-12-05)', () => {
  it('reads channel_remitted_tax_minor from listOrders, outside the order total and tax', async () => {
    const amazon: Partial<OrderLink> = { id: 'l1', external_order_id: 'A-1', state: 'imported', total_minor: 5000, tax_minor: 0, currency: 'USD', channel_remitted_tax_minor: 413 }
    const m = mockFetch({ data: [amazon, { id: 'l2', external_order_id: 'D-1', state: 'imported', total_minor: 9000, tax_minor: 500 }], next_cursor: null })
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    const page = await connect.listOrders(c, { connection_id: 'c1' })
    expect(page.data[0]!.channel_remitted_tax_minor).toBe(413)
    expect(page.data.map(channelRemittedTax)).toEqual([413, 0])
    // what the buyer paid the channel: the order total plus the tax the channel remits itself
    expect(page.data[0]!.total_minor + channelRemittedTax(page.data[0]!)).toBe(5413)
    expect(channelRemittedTax({ channel_remitted_tax_minor: -5 })).toBe(0)
  })
})

describe('connect alpha Phase 2 (2026-12-07)', () => {
  it('calls the last-unit, safety-buffer, settlement, reconciliation, assist and channel-stock routes', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: '', getToken: () => 'tok', fetch: m.fetch })
    await connect.listLastUnit(c, 'pending_approval')
    await connect.approveLastUnit(c, 'd1')
    await connect.keepLastUnit(c, 'd1', 'restocking')
    await connect.setSafetyBuffer(c, 'p1', 2)
    await connect.importSettlementCsv(c, 'c1', 'settlement_id,type,amount\nS1,sale,10.00\n')
    await connect.rerunSettlement(c, 'i1')
    await connect.listReconciliation(c, { status: 'open' })
    await connect.ignoreReconciliation(c, 'r1', 'not ours')
    await connect.requestAssist(c, { platform: 'woocommerce', shop: 'https://shop.example.com' })
    await connect.correctChannelStock(c, 'l1', 8, 'FBA report')
    await connect.confirmConsent(c, 'tok1', '12345678')
    expect(m.calls.map((x) => `${x.init.method} ${x.url}`)).toEqual([
      'GET /v1/connect/last-unit?status=pending_approval',
      'POST /v1/connect/last-unit/d1/approve',
      'POST /v1/connect/last-unit/d1/keep',
      'PUT /v1/connect/products/p1/safety-buffer',
      'POST /v1/connect/connections/c1/settlements/import',
      'POST /v1/connect/settlements/i1/rerun',
      'GET /v1/connect/reconciliation?status=open',
      'POST /v1/connect/reconciliation/r1/ignore',
      'POST /v1/connect/assist-requests',
      'PUT /v1/connect/links/l1/channel-stock',
      'POST /v1/connect/consent/confirm',
    ])
    expect(JSON.parse(String(m.calls[3]?.init.body))).toEqual({ safety_qty: 2 })
    expect(JSON.parse(String(m.calls[9]?.init.body))).toEqual({ qty: 8, reason: 'FBA report' })
    expect(JSON.parse(String(m.calls[10]?.init.body))).toEqual({ confirm: 'tok1', code: '12345678' })
  })

  it('reads the shop-code confirmation return and a dismissal that went to ops', () => {
    expect(parseConsentConfirm('?connect=confirm&platform=woocommerce&confirm=t1&verify=1')).toEqual({ platform: 'woocommerce', confirm: 't1', verify: true })
    expect(parseConsentConfirm('?connect=confirm&platform=shopify&confirm=t2')).toEqual({ platform: 'shopify', confirm: 't2' })
    const link = { id: 'l1', state: 'failed' } as unknown as OrderLink
    expect(isDismissalRequested({ requested: true, order_link: link, message: 'ops decides' })).toBe(true)
    expect(isDismissalRequested(link)).toBe(false)
  })
})
