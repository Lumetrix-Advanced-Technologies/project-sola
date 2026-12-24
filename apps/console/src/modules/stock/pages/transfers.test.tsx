import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { BranchPrice, PriceEvent, ProductDetail, Transfer, TransferLine } from '@owletly/sdk/modules/stock'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { CTG, MAIN, stockApi } from '../test/branches'
import { applyScan, countSummary, countsAsSent, differenceText, lineForCode, receiveBody } from '../lib/transfers'
import { BranchPricesCard } from '../components/BranchPricesCard'
import { eventsForProduct } from '../components/PricePreview'
import { Component as Transfers } from './Transfers'
import { Component as PriceEvents } from './PriceEvents'
import { Component as Products } from './Products'
import { ProductForm } from '../components/ProductForm'
import { emptyDraft } from '../lib/productDraft'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const line = (id: string, sku: string, barcode: string | null, sent: string | null): TransferLine => ({
  id,
  line_no: 1,
  product_id: `p-${id}`,
  sku,
  name: `Product ${sku}`,
  barcode,
  uom: 'pcs',
  requested_qty: '5',
  dispatched_qty: sent,
  received_qty: null,
  discrepancy_qty: null,
})

const panjabi = line('l1', 'DT-PANJ-001-M', '2026000000017', '3')
const saree = line('l2', 'DT-SAREE-002', null, '2')
const leftBehind = line('l3', 'DT-HIJAB-003', '2026000000031', '0')

function transfer(state: Transfer['state'], lines: TransferLine[] = [panjabi, saree, leftBehind]): Transfer {
  return {
    id: 't1',
    number: 'TR-2026-0007',
    state,
    source_branch_id: MAIN.id,
    source_warehouse_id: 'w-main',
    destination_branch_id: CTG.id,
    destination_warehouse_id: 'w-ctg',
    note: 'Eid restock',
    cancel_reason: '',
    requested_by: 'user:u2',
    dispatched_by: '',
    received_by: '',
    dispatch_operation_id: state === 'requested' ? null : 'op1',
    receive_operation_id: null,
    write_off_operation_id: null,
    adjustment_operation_id: null,
    return_operation_id: null,
    version: 2,
    created_at: '2026-12-20T04:00:00Z',
    updated_at: '2026-12-20T05:00:00Z',
    dispatched_at: state === 'requested' ? null : '2026-12-20T05:00:00Z',
    received_at: null,
    cancelled_at: null,
    lines,
  }
}

describe('transfer counts (stock B6)', () => {
  it('scans by barcode, then SKU, and sends every line that was sent', () => {
    const lines = [panjabi, saree, leftBehind]
    expect(lineForCode(lines, ' 2026000000017 ')?.id).toBe('l1')
    expect(lineForCode(lines, 'dt-saree-002')?.id).toBe('l2')
    expect(lineForCode(lines, 'nope')).toBeUndefined()
    let c = applyScan(lines, {}, '2026000000017').counts
    c = applyScan(lines, c, '2026000000017').counts
    c = applyScan(lines, c, 'DT-SAREE-002').counts
    expect(applyScan(lines, c, 'unknown')).toEqual({ counts: c })
    expect(c).toEqual({ l1: 2, l2: 1 })
    expect(countSummary(lines, c)).toEqual({ short: 2, surplus: 0 })
    // the line left behind (sent 0) is not counted unless something of it arrived
    expect(receiveBody(lines, c)).toEqual([
      { line_id: 'l1', qty: '2' },
      { line_id: 'l2', qty: '1' },
    ])
    expect(receiveBody(lines, { ...c, l3: 1 })).toContainEqual({ line_id: 'l3', qty: '1' })
    expect(countsAsSent(lines)).toEqual({ l1: 3, l2: 2, l3: 0 })
    expect([differenceText(-2), differenceText(1), differenceText(0)]).toEqual(['2 short', '1 extra', ''])
  })
})

describe('Transfers page (stock B6)', () => {
  it('says the feature is off while the flag is', async () => {
    const { client } = stockApi([MAIN, CTG], [
      ({ path }) => (path === '/v1/stock/transfers' ? { status: 403, body: { type: 'about:blank', title: 'Forbidden', status: 403, code: 'feature_disabled' } } : undefined),
    ])
    renderAt(<Transfers />, { path: '/stock/transfers', client, roles: OWNER.roles })
    expect(await screen.findByText('Transfers are turned off')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Request goods' })).toBeNull()
  })

  it('receives a dispatched transfer by scanning, and posts the count', async () => {
    const user = userEvent.setup()
    const t = transfer('dispatched')
    const { client, calls } = stockApi([MAIN, CTG], [
      ({ path, method }) => (path === '/v1/stock/transfers' && method === 'GET' ? { body: { data: [t], next_cursor: null } } : undefined),
      ({ path, method }) => (path === '/v1/stock/transfers/t1' && method === 'GET' ? { body: t } : undefined),
      ({ path, method }) => (path === '/v1/stock/transfers/t1/receive' && method === 'POST' ? { body: { ...t, state: 'received' } } : undefined),
    ])
    renderAt(<Transfers />, { path: '/stock/transfers', client, roles: OWNER.roles })
    await user.click(await screen.findByText('TR-2026-0007'))
    const detail = await screen.findByRole('dialog', { name: 'Transfer TR-2026-0007' })
    expect(within(detail).getByText('In transit')).toBeInTheDocument()
    expect(within(detail).queryByRole('button', { name: 'Dispatch' })).toBeNull()
    await user.click(within(detail).getByRole('button', { name: 'Receive' }))
    const dialog = await screen.findByRole('dialog', { name: 'Receive TR-2026-0007' })
    expect(within(dialog).queryByText('Product DT-HIJAB-003')).toBeNull() // sent 0: nothing to count
    const scan = within(dialog).getByLabelText(/^Scan/)
    await user.type(scan, '2026000000017{Enter}')
    await user.type(scan, '2026000000017{Enter}')
    await user.type(scan, 'DT-SAREE-002{Enter}')
    await user.type(scan, '999{Enter}')
    expect(within(dialog).getByRole('status')).toHaveTextContent('999 is not on this transfer.')
    expect(within(dialog).getByLabelText('Counted Product DT-PANJ-001-M')).toHaveValue('2')
    expect(within(dialog).getAllByText('1 short')).toHaveLength(2) // 2 of 3 panjabis, 1 of 2 sarees
    expect(within(dialog).getByText('2 short')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Receive' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/transfers/t1/receive')).toBeTruthy())
    expect(calls.find((c) => c.path === '/v1/stock/transfers/t1/receive')!.body).toEqual({
      lines: [
        { line_id: 'l1', qty: '2' },
        { line_id: 'l2', qty: '1' },
      ],
    })
  })

  it('dispatches a requested transfer with what the source sends', async () => {
    const user = userEvent.setup()
    const t = transfer('requested', [{ ...panjabi, dispatched_qty: null }, { ...saree, dispatched_qty: null }])
    const { client, calls } = stockApi([MAIN, CTG], [
      ({ path, method }) => (path === '/v1/stock/transfers' && method === 'GET' ? { body: { data: [t], next_cursor: null } } : undefined),
      ({ path, method }) => (path === '/v1/stock/transfers/t1' && method === 'GET' ? { body: t } : undefined),
      ({ path, method }) => (path === '/v1/stock/transfers/t1/dispatch' && method === 'POST' ? { body: { ...t, state: 'dispatched' } } : undefined),
    ])
    renderAt(<Transfers />, { path: '/stock/transfers', client, roles: OWNER.roles })
    await user.click(await screen.findByText('TR-2026-0007'))
    const detail = await screen.findByRole('dialog', { name: 'Transfer TR-2026-0007' })
    const send = within(detail).getByLabelText('Send Product DT-SAREE-002')
    await user.clear(send)
    await user.type(send, '0')
    await user.click(within(detail).getByRole('button', { name: 'Dispatch' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/transfers/t1/dispatch')).toBeTruthy())
    expect(calls.find((c) => c.path === '/v1/stock/transfers/t1/dispatch')!.body).toEqual({
      lines: [
        { line_id: 'l1', qty: '5' },
        { line_id: 'l2', qty: '0' },
      ],
    })
  })
})

const event = (id: string, branchIds: string[]): PriceEvent => ({
  id,
  code: id,
  name: id === 'e1' ? 'Eid ul-Fitr' : 'Agrabad opening week',
  name_bn: '',
  kind: 'festival',
  starts_at: new Date(Date.now() - 86_400_000).toISOString(),
  ends_at: new Date(Date.now() + 7 * 86_400_000).toISOString(),
  price_minor: null,
  percent_off_bps: 1000,
  currency: 'BDT',
  scope: 'all',
  product_id: null,
  category_id: null,
  priority: 0,
  branch_ids: branchIds,
  version: 1,
  created_at: '',
  updated_at: '',
  archived_at: null,
})

describe('branch prices and promotions (stock B7)', () => {
  it("the price events list shows each event's branches and the editor limits a new one to a branch", async () => {
    const user = userEvent.setup()
    const { client, calls } = stockApi([MAIN, CTG], [
      ({ path }) => (path === '/v1/stock/branch-prices' ? { body: { data: [] } } : undefined),
      ({ path, method }) => (path === '/v1/stock/price-events' && method === 'GET' ? { body: { data: [event('e1', []), event('e2', [CTG.id])] } } : undefined),
      ({ path }) => (path === '/v1/stock/categories' ? { body: { data: [] } } : undefined),
      ({ path, method, body }) => (path === '/v1/stock/price-events' && method === 'POST' ? { status: 201, body: { ...event('e3', []), ...(body as object) } } : undefined),
    ])
    renderAt(<PriceEvents />, { path: '/stock/price-events', client, roles: OWNER.roles })
    expect(await screen.findByRole('columnheader', { name: 'Branches' })).toBeInTheDocument()
    expect(screen.getByText('Every branch and online')).toBeInTheDocument()
    expect(screen.getByText('Chattogram Agrabad')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'New price event' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'New price event' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'Agrabad flash')
    await user.click(within(dialog).getByRole('button', { name: 'Whole store' }))
    await user.click(within(dialog).getByLabelText('CTG · Chattogram Agrabad'))
    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/price-events')).toBeTruthy())
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ name: 'Agrabad flash', scope: 'all', branch_ids: [CTG.id] })
  })

  it("a branch manager writes their branches' promotions, never a workspace-wide event", async () => {
    const user = userEvent.setup()
    // a branch manager's effective permissions: stock.* minus stock.pricing.manage (rbac Denies), so branch_price.manage
    const manager = { roles: ['branch_manager'], permissions: ['stock.read', 'stock.product.manage', 'stock.move.manage', 'stock.purchase.manage', 'stock.branch_price.manage'] }
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...manager, pack: 'BD', branch_ids: [CTG.id] }) } : undefined),
      ({ path }) => (path === '/v1/stock/branches' ? { body: { data: [MAIN, CTG] } } : undefined),
      ({ path }) => (path === '/v1/stock/branch-prices' ? { body: { data: [] } } : undefined),
      ({ path, method }) => (path === '/v1/stock/price-events' && method === 'GET' ? { body: { data: [event('e1', []), event('e2', [CTG.id])] } } : undefined),
      ({ path }) => (path === '/v1/stock/categories' || path === '/v1/stock/products' ? { body: { data: [], next_cursor: null } } : undefined),
      ({ path, method, body }) => (path === '/v1/stock/price-events' && method === 'POST' ? { status: 201, body: { ...event('e3', [CTG.id]), ...(body as object) } } : undefined),
    ])
    renderAt(<PriceEvents />, { path: '/stock/price-events', client, roles: manager.roles })
    expect(await screen.findByRole('button', { name: 'Actions for Agrabad opening week' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Actions for Eid ul-Fitr' })).toBeNull() // the workspace's
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'New price event' })[0]).toBeEnabled())
    await user.click(screen.getAllByRole('button', { name: 'New price event' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'New price event' })
    await user.type(within(dialog).getByLabelText(/^Name/), 'Agrabad flash')
    await user.click(within(dialog).getByRole('button', { name: 'Whole store' }))
    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    expect(await within(dialog).findByText(/Tick at least one of your branches/)).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
    await user.click(within(dialog).getByLabelText('CTG · Chattogram Agrabad'))
    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/stock/price-events')).toBeTruthy())
    expect(calls.find((c) => c.method === 'POST')!.body).toMatchObject({ name: 'Agrabad flash', branch_ids: [CTG.id] })
  })

  it("the product page's workspace price preview leaves branch promotions out", () => {
    const events = eventsForProduct([event('e1', []), event('e2', [CTG.id])], { id: 'p1', parent_id: null, category_id: null }, new Map())
    expect(events.map((e) => e.id)).toEqual(['e1'])
  })

  it('a workspace without branch pricing sees no branch column', async () => {
    const { client } = stockApi([MAIN, CTG], [
      ({ path }) => (path === '/v1/stock/branch-prices' ? { status: 403, body: { type: 'about:blank', title: 'Forbidden', status: 403, code: 'feature_disabled' } } : undefined),
      ({ path, method }) => (path === '/v1/stock/price-events' && method === 'GET' ? { body: { data: [event('e1', [])] } } : undefined),
      ({ path }) => (path === '/v1/stock/categories' ? { body: { data: [] } } : undefined),
    ])
    renderAt(<PriceEvents />, { path: '/stock/price-events', client, roles: OWNER.roles })
    expect((await screen.findAllByText('Eid ul-Fitr')).length).toBeGreaterThan(0)
    expect(screen.queryByRole('columnheader', { name: 'Branches' })).toBeNull()
  })

  it('the product page sets a branch price', async () => {
    const user = userEvent.setup()
    const product = { id: 'p1', sku: 'DT-PANJ-001-M', name: 'Panjabi', list_price_minor: 245_000, currency: 'BDT', variant_count: 0, archived_at: null } as unknown as ProductDetail
    const bp: BranchPrice = { id: 'bp1', branch_id: CTG.id, product_id: 'p1', sku: product.sku, price_minor: 199_000, currency: 'BDT', version: 1, created_at: '', updated_at: '' }
    const { client, calls } = stockApi([MAIN, CTG], [
      ({ path }) => (path === '/v1/stock/branch-prices' ? { body: { data: [bp] } } : undefined),
      ({ path, method, body }) => (path === `/v1/stock/branches/${MAIN.id}/prices/p1` && method === 'PUT' ? { body: { ...bp, branch_id: MAIN.id, ...(body as object) } } : undefined),
    ])
    renderAt(<BranchPricesCard product={product} />, { path: '/stock/products/p1', client, roles: OWNER.roles })
    expect(await screen.findByText('Branch prices')).toBeInTheDocument()
    expect(screen.getByText(/List price/)).toBeInTheDocument() // MAIN has none
    await user.click(screen.getByRole('button', { name: 'Set the price at Dhaka Mirpur' }))
    const input = screen.getByLabelText('Price at Dhaka Mirpur')
    await user.clear(input)
    await user.type(input, '2300')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeTruthy())
    expect(calls.find((c) => c.method === 'PUT')!.body).toEqual({ price_minor: 230_000 })
  })

  describe("the catalogue's prices are the workspace's (B7 review fix)", () => {
    const manager = { roles: ['branch_manager'], permissions: ['stock.read', 'stock.product.manage', 'stock.move.manage', 'stock.purchase.manage', 'stock.branch_price.manage'] }
    const scopedWarehouse = { roles: ['warehouse'], permissions: ['stock.*'] }
    const api = (who: { roles: string[]; permissions: string[] }, branchIds: string[] | null) =>
      fakeApi([
        ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD', ...(branchIds ? { branch_ids: branchIds } : {}) }) } : undefined),
        ({ path }) => (path === '/v1/stock/branches' ? { body: { data: [MAIN, CTG] } } : undefined),
        ({ path }) => (path.startsWith('/v1/stock/') ? { body: { data: [], next_cursor: null } } : undefined),
      ])

    it('a branch manager edits a product but not its list price, category or season', () => {
      const { client } = api(manager, [CTG.id])
      renderAt(<ProductForm draft={{ ...emptyDraft(), name: 'Panjabi' }} onChange={() => {}} errors={{}} mode="edit" categories={[]} currency="BDT" pricesLocked />, {
        path: '/stock/products/p1',
        client,
        roles: manager.roles,
      })
      expect(screen.getByLabelText(/^Name/)).toBeEnabled()
      expect(screen.getByLabelText(/^List price/)).toBeDisabled()
      expect(screen.getByLabelText(/^Category/)).toBeDisabled()
      expect(screen.getByRole('switch', { name: 'Sold by season' })).toBeDisabled()
      expect(screen.getByText(/an owner or admin sets them/)).toBeInTheDocument()
    })

    it('an owner prices the catalogue', () => {
      const { client } = api(OWNER, null)
      renderAt(<ProductForm draft={emptyDraft()} onChange={() => {}} errors={{}} mode="edit" categories={[]} currency="BDT" />, { path: '/stock/products/p1', client, roles: OWNER.roles })
      expect(screen.getByLabelText(/^List price/)).toBeEnabled()
      expect(screen.getByRole('switch', { name: 'Sold by season' })).toBeEnabled()
    })

    it.each([
      ['a branch manager', manager, [CTG.id], false],
      ['a warehouse member narrowed to CTG', scopedWarehouse, [CTG.id], false],
      ['a warehouse member of every branch', scopedWarehouse, null, true],
    ] as const)('%s %s a product', async (_who, who, branchIds, allowed) => {
      const { client } = api(who, branchIds ? [...branchIds] : null)
      renderAt(<Products />, { path: '/stock/products', client, roles: [...who.roles] })
      const button = () => screen.getAllByRole('button', { name: 'New product' })[0]!
      await screen.findAllByRole('button', { name: 'New product' })
      if (allowed) await waitFor(() => expect(button()).toBeEnabled())
      else {
        await waitFor(() => expect(button().closest('span[tabindex]')).not.toBeNull()) // the Gate's tooltip wrapper: /me answered
        expect(button()).toBeDisabled()
      }
    })
  })
})
