import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AssistRequest, LastUnitDecision, ReconciliationItem, SourcingOrder } from '@owletly/sdk/modules/connect'
import { fakeApi, me, renderAt, type Handler } from '../test/harness'
import { conn } from '../test/fixtures'
import { lastUnitOrders, lastUnitOutcome, reconActions, reconDetail, settlementCsvProblem } from '../lib/decisions'
import { normalizeShopCode } from '../components/ConsentConfirmDialog'
import { dismissalRequestedText } from '../components/DismissImportDialog'
import { AssistRequests, visibleAssist, waitingText } from '../components/Queues'
import { accountMoveOpen } from '../components/ReconnectDialog'
import { parseSafetyQty, safetyText, SafetyBufferDialog } from '../components/SafetyBufferDialog'
import { Settlements } from '../components/Settlements'
import { parseQty } from './detail/ChannelStock'
import { sourcingNote } from './detail/Sourcing'
import { Component as Home } from './Home'
import { Component as LastUnit } from './LastUnit'
import { Component as Reconciliation } from './Reconciliation'
import { Component as Detail } from './ConnectionDetail'

const OWNER = { roles: ['owner'], permissions: ['*'] }
const VIEWER = { roles: ['sales'], permissions: ['connect.read', 'sales.read'] }

const PRODUCTS = {
  data: [
    { id: 'p1', sku: 'DT-1', name: 'Lawn Three-Piece (Mint)', parent_id: null, variant_count: 0, archived_at: null, type: 'stockable' },
    { id: 'p2', sku: 'DT-2', name: 'Silk Scarf', parent_id: null, variant_count: 0, archived_at: null, type: 'stockable' },
  ],
  next_cursor: null,
}

function api(who: { roles: string[]; permissions: string[] }, extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/connect/platforms' ? { body: { data: [], mode: 'simulator' } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections' && method === 'GET' ? { body: { data: [conn()] } } : undefined),
    ({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: conn() } : undefined),
    ({ path }) => (path === '/v1/connect/alerts' ? { body: { data: [] } } : undefined),
    ({ path }) => (path.endsWith('/runs') ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/stock/products' ? { body: PRODUCTS } : undefined),
    ({ path }) => (path === '/v1/stock/warehouses' ? { body: { data: [] } } : undefined),
  ])
}

afterEach(() => vi.restoreAllMocks())

const decision = (over: Partial<LastUnitDecision> = {}): LastUnitDecision => ({
  id: 'd1',
  product_id: 'p1',
  winner_order_id: 'o1',
  loser_order_id: 'o2',
  loser_link_id: 'ol2',
  loser_connection_id: 'c2',
  loser_platform: 'daraz',
  loser_external_order_id: '660123',
  rule: 'arrival',
  action: 'owner_approval',
  status: 'pending_approval',
  created_at: '2026-12-07T09:00:00Z',
  updated_at: '2026-12-07T09:00:00Z',
  ...over,
})

const recon = (over: Partial<ReconciliationItem> = {}): ReconciliationItem => ({
  id: 'r1',
  connection_id: 'c1',
  import_id: 'si1',
  external_order_id: '#SH-4057',
  reason: 'amount_mismatch',
  gross_minor: 120000,
  fee_minor: 2400,
  refund_minor: 0,
  expected_minor: 125000,
  currency: 'BDT',
  status: 'open',
  attempts: 0,
  created_at: '2026-12-07T09:00:00Z',
  updated_at: '2026-12-07T09:00:00Z',
  ...over,
})

const assist = (over: Partial<AssistRequest> = {}): AssistRequest => ({
  id: 'a1',
  platform: 'woocommerce',
  shop: 'https://shop.example.com',
  requested_by: 'u1',
  status: 'open',
  created_at: '2026-12-07T09:00:00Z',
  updated_at: '2026-12-07T09:00:00Z',
  ...over,
})

describe('connect Phase 2 words', () => {
  it('says what happened to the order that lost the last unit, and what is left to do', () => {
    expect(lastUnitOutcome(decision())).toMatch(/^Cancelling on Daraz can lower your seller rating there, so Owletly waits for you/)
    expect(lastUnitOutcome(decision({ status: 'cancelled', action: 'auto_cancel', loser_platform: 'shopify', cancel_on_channel: 'done' }))).toBe(
      'Cancelled automatically on Shopify: a cancellation there costs you nothing.',
    )
    expect(lastUnitOutcome(decision({ status: 'cancelled', cancel_on_channel: 'by_hand' }))).toMatch(/cancel it in Daraz’s seller centre too/)
    expect(lastUnitOutcome(decision({ status: 'failed', error: 'order already shipped' }))).toBe('Daraz did not accept the cancellation (order already shipped). Cancel it in Daraz’s seller centre.')
    expect(lastUnitOutcome(decision({ status: 'kept' }))).toBe('You kept both orders.')
  })

  it('offers only the reconciliation actions the server allows', () => {
    expect(reconActions(recon())).toEqual({ accept: true, ignore: true, retry: true })
    expect(reconActions(recon({ reason: 'currency_mismatch' })).accept).toBe(false)
    expect(reconActions(recon({ reason: 'already_settled' })).accept).toBe(false)
    expect(reconActions(recon({ reason: 'unknown_line', external_order_id: undefined })).retry).toBe(false)
    expect(reconActions(recon({ status: 'accepted' }))).toEqual({ accept: false, ignore: false, retry: false })
  })

  it('shows the server’s note on a line as a sentence, but not amounts in minor units', () => {
    expect(reconDetail(recon({ detail: 'the report settles 656000, Owletly expected 606000' }))).toBeNull()
    expect(reconDetail(recon({ detail: 'the order was settled already (payout)' }))).toBe('The order was settled already (payout).')
    expect(reconDetail(recon({ detail: 'Owletly has no collected payment for this order' }))).toBe('Owletly has no collected payment for this order.')
    expect(reconDetail(recon({ detail: 'Bank charge.' }))).toBe('Bank charge.')
    expect(reconDetail(recon({ detail: undefined }))).toBeNull()
  })

  it('checks a settlement CSV’s header before upload', () => {
    expect(settlementCsvProblem('  ')).toMatch(/Paste the report/)
    expect(settlementCsvProblem('id,amount\n1,2')).toMatch(/^The first row must be: settlement_id,/)
    expect(settlementCsvProblem('settlement_id,external_order_id,type,amount,currency,settled_at,description')).toMatch(/no lines under the header/)
    expect(settlementCsvProblem('Settlement_ID, external_order_id,type,amount,currency,settled_at,description\nS1,#1,sale,10,BDT,2026-12-07,')).toBeNull()
  })

  it('queue cards, assist requests, safety buffers, trusted suppliers and account moves read naturally', () => {
    expect([waitingText(undefined), waitingText(0), waitingText(1), waitingText(4)]).toEqual(['…', 'Nothing waits', '1 waits for you', '4 wait for you'])
    const rows = [assist({ id: 'x', status: 'cancelled' }), assist({ id: 'd1', status: 'done' }), assist({ id: 'o1' }), assist({ id: 'd2', status: 'done' }), assist({ id: 'i1', status: 'in_progress' })]
    expect(visibleAssist(rows, 1).map((r) => r.id)).toEqual(['o1', 'i1', 'd1'])
    expect(parseSafetyQty(' 3 ')).toEqual({ qty: 3 })
    expect(parseSafetyQty('0')).toEqual({ qty: 0 })
    expect(parseSafetyQty('-1')).toHaveProperty('error')
    expect(parseSafetyQty('2.5')).toHaveProperty('error')
    expect(parseSafetyQty('100001')).toEqual({ error: 'At most 100,000 units.' })
    expect(safetyText(0)).toBe('No buffer: every channel shows all the stock.')
    expect(safetyText(1)).toMatch(/see 1 unit less than you have, so your last unit sells where/)
    expect(safetyText(2)).toMatch(/your last 2 units sell where/)
    expect(sourcingNote([])).toMatch(/Nothing is ordered until you place it\. You pay the supplier in your own AliExpress account/)
    expect(sourcingNote(['A', 'B'])).toMatch(/trusted suppliers \(A, B\) are placed without asking you; the rest wait for you\. You pay/)
    expect(sourcingNote(['A', 'B', 'C', 'D', 'E'])).toMatch(/\(A, B, C and 2 more\)/)
    expect(sourcingNote(['A'])).toMatch(/Owletly never pays or holds money/)
    expect(dismissalRequestedText('Daraz')).toMatch(/^Daraz may already have paid this order out/)
    const now = Date.parse('2026-12-07T10:00:00Z')
    expect(accountMoveOpen({ account_move_until: '2026-12-08T10:00:00Z' }, now)).toBe(true)
    expect(accountMoveOpen({ account_move_until: '2026-12-07T09:00:00Z' }, now)).toBe(false)
    expect(accountMoveOpen({}, now)).toBe(false)
    expect([parseQty('7'), parseQty(' 0 '), parseQty('-2'), parseQty('1.5'), parseQty('')]).toEqual([7, 0, null, null, null])
    expect(normalizeShopCode('1234 5678')).toBe('12345678')
    expect(normalizeShopCode('1234-5678-9')).toBe('12345678')
  })
})

describe('last-unit decisions (P2g)', () => {
  it('the owner cancels the Daraz order that lost the last unit', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [decision()] } } : undefined),
      ({ path, method }) => (path === '/v1/connect/last-unit/d1/approve' && method === 'POST' ? { body: decision({ status: 'cancelling' }) } : undefined),
    ])
    renderAt(<LastUnit />, { path: '/apps/last-unit', client, roles: OWNER.roles })
    expect(await screen.findByText('Daraz order 660123 lost the last unit')).toBeInTheDocument()
    expect(await screen.findByText('Lawn Three-Piece (Mint) · DT-1')).toBeInTheDocument()
    expect(screen.getByText('The other order reached Owletly first.')).toBeInTheDocument()
    expect(calls.find((c) => c.path.startsWith('/v1/connect/last-unit'))?.path).toBe('/v1/connect/last-unit?status=pending_approval')
    await user.click(screen.getByRole('button', { name: 'Cancel the Daraz order' }))
    const dialog = await screen.findByRole('dialog', { name: 'Cancel Daraz order 660123?' })
    expect(within(dialog).getByText(/may count a seller cancellation against your rating/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel on Daraz' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/last-unit/d1/approve')?.body).toEqual({}))
    expect(await screen.findByText('The Daraz order is being cancelled')).toBeInTheDocument()
  })

  it('keeping both needs a note on how both are fulfilled', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [decision()] } } : undefined),
      ({ path, method }) => (path === '/v1/connect/last-unit/d1/keep' && method === 'POST' ? { body: decision({ status: 'kept' }) } : undefined),
    ])
    renderAt(<LastUnit />, { path: '/apps/last-unit', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Keep both' }))
    const dialog = await screen.findByRole('dialog', { name: 'Keep both orders?' })
    await user.click(within(dialog).getByRole('button', { name: 'Keep both' }))
    expect(within(dialog).getByText(/Say how both orders will be fulfilled/)).toBeInTheDocument()
    expect(calls.some((c) => c.path.endsWith('/keep'))).toBe(false)
    await user.type(within(dialog).getByRole('textbox'), 'One more unit arrives Tuesday')
    await user.click(within(dialog).getByRole('button', { name: 'Keep both' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/last-unit/d1/keep')?.body).toEqual({ note: 'One more unit arrives Tuesday' }))
  })

  // Review 2 gap: the server names both orders by their channel numbers (loser_order_number, winner_*) since
  // 2026-12-08, but the page showed the losing order's channel id and an anonymous "Order that kept it".
  it('names both orders by the numbers the owner looks up on the channels', async () => {
    const user = userEvent.setup()
    const d = decision({ loser_order_number: '#DA-9499', winner_platform: 'shopify', winner_external_order_id: '5551234', winner_order_number: '#1042' })
    const { client } = api(OWNER, [({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [d] } } : undefined)])
    renderAt(<LastUnit />, { path: '/apps/last-unit', client, roles: OWNER.roles })
    expect(await screen.findByText('Daraz order #DA-9499 lost the last unit')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Kept by Shopify order #1042' })).toHaveAttribute('href', '/sales/orders/o1')
    await user.click(screen.getByRole('button', { name: 'Keep both' }))
    expect(await screen.findByText(/^Daraz order #DA-9499 and Shopify order #1042 both stay\./)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Not now' }))
    await user.click(screen.getByRole('button', { name: 'Cancel the Daraz order' }))
    expect(await screen.findByRole('dialog', { name: 'Cancel Daraz order #DA-9499?' })).toBeInTheDocument()
    // without numbers: the channel's id; a winner Owletly has no channel link for stays unnamed
    expect(lastUnitOrders(decision())).toEqual({ loser: 'Daraz order 660123', winner: null })
    expect(lastUnitOrders(decision({ loser_order_number: ' ', winner_platform: 'woocommerce', winner_external_order_id: '88' }))).toEqual({
      loser: 'Daraz order 660123',
      winner: 'WooCommerce order 88',
    })
    expect(lastUnitOrders(decision({ winner_platform: '', winner_order_number: '#1' })).winner).toBeNull()
  })

  it('a role without connect.manage sees the decision but cannot act', async () => {
    const { client } = api(VIEWER, [({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [decision()] } } : undefined)])
    renderAt(<LastUnit />, { path: '/apps/last-unit', client, roles: VIEWER.roles })
    expect(await screen.findByText('Daraz order 660123 lost the last unit')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel the Daraz order' })).toBeDisabled())
    expect(screen.getByRole('button', { name: 'Keep both' })).toBeDisabled()
  })

  it('sets a product’s safety buffer (P2g): 0 removes it, a fraction is refused', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/products/p2/safety-buffer' && method === 'GET' ? { body: { product_id: 'p2', safety_qty: 0 } } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/products/p2/safety-buffer' && method === 'PUT' ? { body: { product_id: 'p2', safety_qty: 2, updated_at: '2026-12-07T10:00:00Z' } } : undefined,
    ])
    renderAt(<SafetyBufferDialog open onClose={() => undefined} canManage />, { path: '/apps/last-unit', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('radio', { name: /Silk Scarf/ }))
    const field = await screen.findByRole('textbox', { name: 'Units withheld' })
    expect(field).toHaveValue('0')
    expect(screen.getByText('No buffer: every channel shows all the stock.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    await user.clear(field)
    await user.type(field, '1.5')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(screen.getByText('A whole number of units, 0 or more.')).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'PUT')).toBe(false)
    await user.clear(field)
    await user.type(field, '2')
    expect(screen.getByText(/your last 2 units sell where Owletly hears of the order first/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ safety_qty: 2 }))
    expect(await screen.findByText('Buffer of 2 saved')).toBeInTheDocument()
  })
})

describe('settlement reconciliation (P2h)', () => {
  it('books an amount mismatch as reported with a note, and matches another line again', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) =>
        path === '/v1/connect/reconciliation'
          ? { body: { data: [recon(), recon({ id: 'r2', reason: 'currency_mismatch', external_order_id: '#SH-4058', expected_minor: undefined, currency: 'USD' })] } }
          : undefined,
      ({ path, method }) => (path === '/v1/connect/reconciliation/r1/accept' && method === 'POST' ? { body: recon({ status: 'accepted' }) } : undefined),
      ({ path, method }) => (path === '/v1/connect/reconciliation/r2/retry' && method === 'POST' ? { body: recon({ id: 'r2', status: 'resolved' }) } : undefined),
    ])
    renderAt(<Reconciliation />, { path: '/apps/reconciliation', client, roles: OWNER.roles })
    const first = (await screen.findByText('Amount differs')).closest('li')!
    expect(within(first).getByText('Owletly expected')).toBeInTheDocument()
    expect(within(first).getByRole('link', { name: 'Dhaka Threads on Shopify' })).toHaveAttribute('href', '/apps/connections/c1?tab=money')
    const second = screen.getByText('Another currency').closest('li')!
    // another currency cannot be booked as reported
    expect(within(second).queryByRole('button', { name: 'Book as reported' })).toBeNull()
    await user.click(within(second).getByRole('button', { name: 'Match again' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/connect/reconciliation/r2/retry' && c.method === 'POST')).toBe(true))
    expect(await screen.findByText('Matched and booked')).toBeInTheDocument()

    await user.click(within(first).getByRole('button', { name: 'Book as reported' }))
    const dialog = await screen.findByRole('dialog', { name: 'Book this line as reported?' })
    await user.click(within(dialog).getByRole('button', { name: 'Book it' }))
    expect(within(dialog).getByText('Say why, so your accountant knows.')).toBeInTheDocument()
    await user.type(within(dialog).getByRole('textbox'), 'Gateway kept a promo fee')
    await user.click(within(dialog).getByRole('button', { name: 'Book it' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/reconciliation/r1/accept')?.body).toEqual({ note: 'Gateway kept a promo fee' }))
    expect(calls.some((c) => c.path === '/v1/connect/reconciliation?status=open')).toBe(true)
  })

  it('imports a settlement CSV from the Money tab and points to the queue', async () => {
    const user = userEvent.setup()
    const csv = 'settlement_id,external_order_id,type,amount,currency,settled_at,description\nS-1,#SH-4057,sale,1200,BDT,2026-12-07,\nS-1,#SH-4057,fee,-24,BDT,2026-12-07,'
    let imported = false
    const report = { id: 'si1', connection_id: 'c1', source: 'csv', external_id: 'S-1', currency: 'BDT', settled_at: '2026-12-07T00:00:00Z', lines: 2, gross_minor: 120000, fees_minor: 2400, refunds_minor: 0, net_minor: 117600, matched: 1, queued: 1, booked_minor: 117600, status: 'partial', created_at: '2026-12-07T10:00:00Z' }
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/connections/c1/settlements' && method === 'GET' ? { body: { data: imported ? [report] : [] } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/connections/c1/settlements/import' || method !== 'POST') return undefined
        imported = true
        return { body: { data: [report] } }
      },
    ])
    renderAt(<Settlements connection={conn()} canManage />, { path: '/apps/connections/c1?tab=money', client, roles: OWNER.roles })
    expect(await screen.findByText(/No settlement report yet/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Import a report' }))
    const dialog = await screen.findByRole('dialog', { name: 'Import a settlement report' })
    await user.click(within(dialog).getByRole('button', { name: 'Import' }))
    expect(within(dialog).getByText(/Paste the report/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('textbox', { name: /Or paste it/ }))
    await user.paste(csv)
    await user.click(within(dialog).getByRole('button', { name: 'Import' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/connections/c1/settlements/import')?.body).toEqual({ csv }))
    expect(await screen.findByText('1 line waits for you in the reconciliation queue.')).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: 'Open the queue' })).toHaveAttribute('href', '/apps/reconciliation?connection=c1')
    expect(screen.getByText('1 matched, 1 waiting')).toBeInTheDocument()
  })
})

describe('Apps & channels home: decisions and help (P2g, P2h, P2k)', () => {
  it('shows what waits in each queue, and the "Assist me" requests with Owletly’s answer', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/last-unit' ? { body: { data: [decision(), decision({ id: 'd2' })] } } : undefined),
      ({ path }) => (path === '/v1/connect/reconciliation' ? { body: { data: [] } } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/assist-requests' && method === 'GET'
          ? { body: { data: [assist(), assist({ id: 'a2', platform: 'shopify', status: 'done', ops_note: 'Connected together on a call.', connection_id: 'c1', shop: undefined }), assist({ id: 'a3', status: 'cancelled' })] } }
          : undefined,
      ({ path, method }) => (path === '/v1/connect/assist-requests/a1/cancel' && method === 'POST' ? { body: assist({ status: 'cancelled' }) } : undefined),
    ])
    renderAt(<Home />, { path: '/apps', client, roles: OWNER.roles })
    const lastUnit = (await screen.findByText('Last-unit decisions')).closest('a')!
    expect(lastUnit).toHaveAttribute('href', '/apps/last-unit')
    expect(await within(lastUnit).findByText('2 wait for you')).toBeInTheDocument()
    const reconCard = screen.getByText('Settlement reconciliation').closest('a')!
    expect(await within(reconCard).findByText('Nothing waits')).toBeInTheDocument()

    const help = await screen.findByRole('region', { name: 'Help connecting' })
    expect(within(help).getByText('Sent to Owletly')).toBeInTheDocument()
    expect(within(help).getByText('Connected together on a call.')).toBeInTheDocument()
    expect(within(help).getByRole('link', { name: 'Open the channel' })).toHaveAttribute('href', '/apps/connections/c1')
    expect(within(help).getAllByRole('listitem')).toHaveLength(2)
    await user.click(within(help).getByRole('button', { name: 'Withdraw the WooCommerce request' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/connect/assist-requests/a1/cancel' && c.method === 'POST')).toBe(true))
    expect(await screen.findByText('Request withdrawn')).toBeInTheDocument()
  })

  it('shows nothing about help when nothing was asked; a viewer cannot withdraw', async () => {
    const { client } = api(VIEWER, [({ path }) => (path === '/v1/connect/assist-requests' ? { body: { data: [assist()] } } : undefined)])
    renderAt(<AssistRequests canManage={false} />, { path: '/apps', client, roles: VIEWER.roles })
    expect(await screen.findByRole('button', { name: 'Withdraw the WooCommerce request' })).toBeDisabled()
    const empty = api(OWNER, [({ path }) => (path === '/v1/connect/assist-requests' ? { body: { data: [assist({ status: 'cancelled' })] } } : undefined)])
    const { container } = renderAt(<AssistRequests canManage />, { path: '/apps', client: empty.client, roles: OWNER.roles })
    await waitFor(() => expect(empty.calls.some((c) => c.path === '/v1/connect/assist-requests')).toBe(true))
    expect(container).toBeEmptyDOMElement()
  })
})

describe('connection detail, alpha Phase 2', () => {
  const at = (c: ReturnType<typeof conn>, tab = 'overview', extra: Handler[] = [], who = OWNER) => {
    const { client, calls } = api(who, [({ path, method }) => (path === '/v1/connect/connections/c1' && method === 'GET' ? { body: c } : undefined), ...extra])
    renderAt(<Detail />, { path: `/apps/connections/c1?tab=${tab}`, route: '/apps/connections/:connectionId', client, roles: who.roles })
    return calls
  }

  it('a Meta catalog disconnected after a data-deletion request offers the one-click reconnect (P2i)', async () => {
    at(
      conn({
        platform: 'meta_catalog',
        display_name: 'Dhaka Threads catalog',
        status: 'disconnected',
        privacy_review: { reason: 'meta_data_deletion', ref: 'DEL-77', disconnected_at: '2026-12-07T08:00:00Z', due_at: '2026-12-21T08:00:00Z' },
      }),
    )
    expect(await screen.findByText('Disconnected after a Meta data-deletion request')).toBeInTheDocument()
    expect(screen.getByText(/asked Meta to delete their data \(request DEL-77\), so Owletly erased it and disconnected the catalog/)).toBeInTheDocument()
    expect(screen.getByText(/Your listings, orders and history are kept/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Reconnect the catalog' })).toHaveAttribute('href', '/apps?connect=meta_catalog')
  })

  it('an account move window opened by Owletly’s team offers the reconnect to another account (NEW-35)', async () => {
    const user = userEvent.setup()
    const until = new Date(Date.now() + 86_400_000).toISOString()
    at(conn({ account_move_until: until }))
    expect(await screen.findByText('You may move this channel to another account')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Reconnect' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/allowed moving this channel to another Shopify account until/)).toBeInTheDocument()
    expect(within(dialog).getByRole('textbox', { name: 'The new Shopify shop' })).toBeInTheDocument()
  })

  it('lists Daraz-held stock apart from your own and corrects a count with a reason (P2l)', async () => {
    const user = userEvent.setup()
    const daraz = conn({ platform: 'daraz', display_name: 'Dhaka Threads on Daraz', capabilities: ['catalog.read', 'inventory.write', 'orders.read'] })
    const calls = at(daraz, 'channel_stock', [
      ({ path }) =>
        path === '/v1/connect/connections/c1/channel-stock'
          ? {
              body: {
                connection_id: 'c1',
                platform: 'daraz',
                name: 'Daraz fulfilment (FBD)',
                lines: [{ link_id: 'l1', product_id: 'p1', external_variant_id: 'v1', external_sku: 'DT-1-DZ', qty: '5', source: 'channel', updated_at: '2026-12-07T09:00:00Z' }],
              },
            }
          : undefined,
      ({ path, method }) => (path === '/v1/connect/links/l1/channel-stock' && method === 'PUT' ? { body: { id: 'l1' } } : undefined),
    ])
    expect(await screen.findByText('Daraz fulfilment (FBD)')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Channel-held stock' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByText('5')).toBeInTheDocument()
    expect(screen.getByText(/DT-1-DZ · read from the channel/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Correct' }))
    const dialog = await screen.findByRole('dialog', { name: 'Correct the count at Daraz' })
    const qty = within(dialog).getByRole('textbox', { name: /Units at the channel/ })
    await user.clear(qty)
    await user.type(qty, '4')
    await user.click(within(dialog).getByRole('button', { name: 'Save the count' }))
    expect(within(dialog).getByText(/Say why, for example/)).toBeInTheDocument()
    await user.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'FBD report, 7 Dec')
    await user.click(within(dialog).getByRole('button', { name: 'Save the count' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/links/l1/channel-stock')?.body).toEqual({ qty: 4, reason: 'FBD report, 7 Dec' }))
  })

  it('a store’s own stock has no channel-held tab', async () => {
    at(conn())
    expect(await screen.findByRole('tab', { name: 'Overview' })).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'Channel-held stock' })).toBeNull()
  })

  it('supplier orders placed for a trusted supplier say so (P2m)', async () => {
    const ali = conn({
      platform: 'aliexpress',
      display_name: 'AliExpress sourcing',
      capabilities: ['sourcing'],
      settings: { ...conn().settings, auto_order_suppliers: ['Shenzhen Silk Co'] },
    })
    const order: SourcingOrder = {
      id: 'so1',
      connection_id: 'c1',
      order_id: 'o1',
      order_number: 'SO-2026-000061',
      offer_id: '1005001',
      quantity: 2,
      status: 'placed',
      supplier: 'Shenzhen Silk Co',
      auto: true,
      created_at: '2026-12-07T09:00:00Z',
      updated_at: '2026-12-07T09:00:00Z',
    } as SourcingOrder
    at(ali, 'sourcing', [({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [order] } } : undefined)])
    expect((await screen.findAllByText('SO-2026-000061')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('Placed automatically (trusted supplier)').length).toBeGreaterThan(0)
    expect(screen.getByText(/Orders for your trusted suppliers \(Shenzhen Silk Co\) are placed without asking you/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Change trusted suppliers' })).toBeInTheDocument()
  })

  it('a sourced product is priced in the workspace currency, not the supplier’s or an assumed BDT (BUG-0490)', async () => {
    // AliExpress quotes its offers in USD: that is the connection's currency, never the owner's selling currency
    const ali = conn({ platform: 'aliexpress', display_name: 'AliExpress sourcing', capabilities: ['sourcing'], currency: 'USD' })
    const offer = { external_id: '1005009', title: 'Silk scarf', supplier: 'Shenzhen Silk Co', price: { minor: 450, currency: 'USD' }, shipping_cost: { minor: 100, currency: 'USD' } }
    const calls = at(ali, 'sourcing', [
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'INTL' }) } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/orders' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/sourcing/offers' ? { body: { data: [offer] } } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/sourcing/import' && method === 'POST' ? { status: 201, body: { product: { id: 'p9', sku: 'AE-005009', name: 'Silk scarf' }, offer } } : undefined,
    ])
    const user = userEvent.setup()
    await user.type(await screen.findByLabelText('Search supplier offers'), 'scarf')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await user.click(await screen.findByRole('button', { name: 'Add to my products' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText(/Your selling price \(AUD\)/), '45')
    await user.click(within(dialog).getByRole('button', { name: 'Add product' }))
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/v1/connect/sourcing/import'))).toBe(true))
    expect(calls.find((c) => c.path.startsWith('/v1/connect/sourcing/import'))?.body).toEqual({ offer_id: '1005009', sku: 'AE-005009', price_minor: 4500 })
  })
})
