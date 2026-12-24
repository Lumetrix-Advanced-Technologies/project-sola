import { describe, expect, expectTypeOf, it, vi } from 'vitest'
import { createClient } from '../client'
import { books } from './books'
import { pulse } from './pulse'
import { sales } from './sales'
import { stock, stockKeys } from './stock'
import type { Branch, BranchInput, Operation, OperationInput, Warehouse } from './stock'

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })

/**
 * Branches (public beta, track B1): the branch entity and the branch dimension every module's rows carry. These
 * cases compile without casts; the SDK's typecheck covers this file.
 */
describe('branches', () => {
  it('types a branch, its warehouse and the branch on operations', () => {
    const b: Branch = {
      id: 'b1', code: 'CTG', name: 'Chattogram Agrabad', address: { line1: 'Plot 7', district: 'Chattogram', country: 'BD' },
      trade_licence: 'TRAD/CCC/118204/2026', bin: '', phone: '+8801811000002', opening_hours: { sat: '10:00-21:00', fri: 'closed' },
      timezone: 'Asia/Dhaka', is_default: false, default_warehouse_id: 'w1', created_at: '', updated_at: '', archived_at: null,
    }
    expectTypeOf<Warehouse['branch_id']>().toEqualTypeOf<string>()
    expectTypeOf<Operation['branch_id']>().toEqualTypeOf<string>()
    expectTypeOf<OperationInput['branch_id']>().toEqualTypeOf<string | undefined>()
    const input: BranchInput = { code: 'SYL', name: 'Sylhet', warehouse_id: 'w2' }
    expect([b.code, input.code, stockKeys.branches()]).toEqual(['CTG', 'SYL', ['stock', 'branches']])
  })

  it('calls the branch routes and passes branch_id on the branch-aware lists', async () => {
    const fetch = vi.fn(async () => json({ data: [] }))
    const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch })
    await stock.listBranches(c, { include_archived: true })
    await stock.createBranch(c, { code: 'CTG', name: 'Chattogram' })
    await stock.updateBranch(c, 'b1', { archived: true })
    await stock.listMoves(c, { branch_id: 'b1' })
    await stock.listOperations(c, { branch_id: 'b1' })
    await sales.listOrders(c, { branch_id: 'b1' })
    await pulse.orders(c, { from: '2026-11-01', to: '2026-11-30', branch_id: 'b1' })
    await pulse.overview(c, { branch_id: 'b1' })
    await books.profitAndLoss(c, { from: '2026-11-01', to: '2026-11-30', branch_id: 'b1' })
    const urls = (fetch.mock.calls as unknown as [string, RequestInit][]).map(([u, init]) => `${init.method ?? 'GET'} ${String(u).replace('https://api.test', '')}`)
    expect(urls).toEqual([
      'GET /v1/stock/branches?include_archived=true',
      'POST /v1/stock/branches',
      'PATCH /v1/stock/branches/b1',
      'GET /v1/stock/moves?branch_id=b1',
      'GET /v1/stock/operations?branch_id=b1',
      'GET /v1/sales/orders?branch_id=b1',
      'GET /v1/pulse/orders?from=2026-11-01&to=2026-11-30&branch_id=b1',
      'GET /v1/pulse/overview?branch_id=b1',
      'GET /v1/books/reports/profit-and-loss?from=2026-11-01&to=2026-11-30&branch_id=b1',
    ])
    expect(JSON.parse(String((fetch.mock.calls[1] as unknown as [string, RequestInit])[1].body))).toEqual({ code: 'CTG', name: 'Chattogram' })
  })
})

/** Branch transfers (B6) and branch prices and promotions (B7). */
describe('branch transfers and branch pricing', () => {
  it('calls the transfer and branch-price routes with their bodies', async () => {
    const fetch = vi.fn(async (_url: RequestInfo | URL, _init?: RequestInit) => json({ data: [] }))
    const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch })
    await stock.listTransfers(c, { state: 'dispatched', branch_id: 'b1' })
    await stock.createTransfer(c, { source_branch_id: 'b0', destination_branch_id: 'b1', lines: [{ product_id: 'p1', qty: 2 }] })
    await stock.dispatchTransfer(c, 't1')
    await stock.receiveTransfer(c, 't1', [{ line_id: 'l1', qty: '1' }])
    await stock.cancelTransfer(c, 't1', 'van broke down')
    await stock.listBranchPrices(c, { product_id: 'p1' })
    await stock.setBranchPrice(c, 'b1', 'p1', { price_minor: 199000 })
    await stock.deleteBranchPrice(c, 'b1', 'p1')
    await stock.quote(c, 'p1', undefined, { branchId: 'b1' })
    await stock.listPriceEvents(c, { branch_id: 'b1' })
    const calls = fetch.mock.calls.map(([url, init]) => `${init?.method ?? 'GET'} ${String(url).replace('https://api.test', '')}`)
    expect(calls).toEqual([
      'GET /v1/stock/transfers?state=dispatched&branch_id=b1',
      'POST /v1/stock/transfers',
      'POST /v1/stock/transfers/t1/dispatch',
      'POST /v1/stock/transfers/t1/receive',
      'POST /v1/stock/transfers/t1/cancel',
      'GET /v1/stock/branch-prices?product_id=p1',
      'PUT /v1/stock/branches/b1/prices/p1',
      'DELETE /v1/stock/branches/b1/prices/p1',
      'GET /v1/stock/quote?product_id=p1&branch_id=b1',
      'GET /v1/stock/price-events?branch_id=b1',
    ])
    const body = (i: number) => JSON.parse(String(fetch.mock.calls[i]?.[1]?.body ?? 'null'))
    expect(body(2)).toBeNull() // no body: everything as requested
    expect(body(3)).toEqual({ lines: [{ line_id: 'l1', qty: '1' }] })
    expect(body(6)).toEqual({ price_minor: 199000 })
    expect([stockKeys.transfers(), stockKeys.transfer('t1'), stockKeys.branchPrices({ product_id: 'p1' })]).toEqual([
      ['stock', 'transfers', {}], ['stock', 'transfer', 't1'], ['stock', 'branch-prices', { product_id: 'p1' }],
    ])
  })
})
