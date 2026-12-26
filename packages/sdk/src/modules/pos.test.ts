import { describe, expect, it, vi } from 'vitest'
import { ProblemError } from '../problem'
import { createClient } from '../client'
import { POS_METHOD_LABEL, pos, posKeys } from './pos'
import { ops, opsKeys } from './ops'

type Call = { url: string; init: RequestInit }

function mockFetch(status = 200, body: unknown = {}) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status, headers: { 'content-type': status >= 400 ? 'application/problem+json' : 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const headers = (c: Call) => (c.init.headers ?? {}) as Record<string, string>
const json = (c: Call) => JSON.parse(String(c.init.body)) as Record<string, unknown>

describe('pos client (owlERP POS, B3/B4)', () => {
  it('pages the catalogue from the last as_of and sells by client_id without an Idempotency-Key of its own', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await pos.catalogue(c, 'r 1', { updated_since: '2026-12-25T04:00:00Z', cursor: 'abc', limit: 200 })
    await pos.sell(c, 'r1', { client_id: 'till-1', session_id: 's1', sold_at: '2026-12-25T04:01:00Z', provisional_number: 'MIR-1-PK7Q-00001',
      lines: [{ product_id: 'p1', qty: 1 }], payments: [{ method: 'cash', amount_minor: 100 }] })
    await pos.findCustomer(c, '01711000101')
    await pos.openSession(c, 'r1', { opening_float_minor: 50_000 })
    await pos.listSales(c, { session_id: 's1', late: true })
    const [cat, sell, lookup, open, sales] = m.calls
    expect(cat!.url).toBe('https://api.test/v1/pos/registers/r%201/catalogue?updated_since=2026-12-25T04%3A00%3A00Z&cursor=abc&limit=200')
    expect(sell!.url).toBe('https://api.test/v1/pos/registers/r1/sales')
    expect(headers(sell!)['Idempotency-Key']).toBeUndefined() // the sale's client_id is its key (server dedupe)
    expect(json(sell!)).toMatchObject({ client_id: 'till-1', session_id: 's1', sold_at: '2026-12-25T04:01:00Z', provisional_number: 'MIR-1-PK7Q-00001' })
    expect(lookup!.url).toBe('https://api.test/v1/pos/customers/lookup') // the phone never in a URL
    expect(json(lookup!)).toEqual({ phone: '01711000101' })
    expect(headers(open!)['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
    expect(sales!.url).toBe('https://api.test/v1/pos/sales?session_id=s1&late=true')
  })

  it('finds a sale by the number on a receipt, provisional or not, in the query (no phone, no name)', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await pos.listSales(c, { register_id: 'r1', number: 'MIR-1-PK7Q-00001', limit: 5 })
    await pos.listSales(c, { oversold: true })
    expect(m.calls[0]!.url).toBe('https://api.test/v1/pos/sales?register_id=r1&number=MIR-1-PK7Q-00001&limit=5')
    expect(m.calls[1]!.url).toBe('https://api.test/v1/pos/sales?oversold=true')
  })

  it('reaches every register, session, cash and return route with an Idempotency-Key where the server takes one', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await pos.listRegisters(c, { branch_id: 'b1' })
    await pos.createRegister(c, { branch_id: 'b1', code: 'MIR-1', name: 'Counter 1', receipt_width_mm: 58 })
    await pos.updateRegister(c, 'r1', { receipt_owletly_footer: true, archived: false })
    await pos.closeSession(c, 's1', { counted_cash_minor: 120_000, note: 'short a note' })
    await pos.addMovement(c, 's1', { kind: 'out', amount_minor: 5_000, reason: 'tea', account_code: '6100' })
    await pos.listMovements(c, 's1')
    await pos.report(c, 's1')
    await pos.getSale(c, 'x/1')
    await pos.receipt(c, 'x1')
    await pos.listReturns(c, 'x1')
    await pos.takeBack(c, 'x1', { client_id: 'ret-1', refunds: [{ method: 'cash', amount_minor: 100 }] })
    const urls = m.calls.map((x) => `${x.init.method ?? 'GET'} ${x.url.replace('https://api.test', '')}`)
    expect(urls).toEqual([
      'GET /v1/pos/registers?branch_id=b1',
      'POST /v1/pos/registers',
      'PATCH /v1/pos/registers/r1',
      'POST /v1/pos/sessions/s1/close',
      'POST /v1/pos/sessions/s1/cash-movements',
      'GET /v1/pos/sessions/s1/cash-movements',
      'GET /v1/pos/sessions/s1/report',
      'GET /v1/pos/sales/x%2F1',
      'GET /v1/pos/sales/x1/receipt',
      'GET /v1/pos/sales/x1/returns',
      'POST /v1/pos/sales/x1/returns',
    ])
    for (const i of [1, 3, 4]) expect(headers(m.calls[i]!)['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
    for (const i of [2, 10]) expect(headers(m.calls[i]!)['Idempotency-Key']).toBeUndefined() // a PATCH; a return's client_id is its key
    expect(json(m.calls[10]!)).toEqual({ client_id: 'ret-1', refunds: [{ method: 'cash', amount_minor: 100 }] })
  })

  it('surfaces the replay bounds and the manager-only earlier price as problems the till can hold', async () => {
    const m = mockFetch(422, { type: 'urn:owletly:problem:sold_too_long_ago', title: 'Unprocessable', status: 422, code: 'sold_too_long_ago',
      detail: 'the sale was rung up longer ago than a till may keep a sale offline' })
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    const err = await pos
      .sell(c, 'r1', { client_id: 'old', sold_at: '2026-12-20T04:00:00Z', priced_at: '2026-12-20T03:00:00Z', lines: [{ product_id: 'p1', qty: 1 }], payments: [] })
      .catch((e: unknown) => e)
    expect(ProblemError.is(err) && err.status === 422 && err.code === 'sold_too_long_ago').toBe(true)
    expect(json(m.calls[0]!)).toMatchObject({ priced_at: '2026-12-20T03:00:00Z' })
  })

  it('keys and labels', () => {
    expect(posKeys.report('s1')).toEqual(['pos', 'report', 's1'])
    expect(posKeys.sales({ register_id: 'r1', number: 'A' })).toEqual(['pos', 'sales', { register_id: 'r1', number: 'A' }])
    expect(posKeys.registers()).toEqual(['pos', 'registers', 'all'])
    expect(POS_METHOD_LABEL.merchant_bkash_qr).toBe('bKash (your QR)')
    expect(POS_METHOD_LABEL.merchant_card_terminal).toBe('Card (your terminal)')
  })

  it('reads the POS day and ops reads it per workspace with the access reason in the query (B5)', async () => {
    const m = mockFetch()
    const c = createClient({ baseUrl: 'https://api.test', fetch: m.fetch })
    await pos.day(c)
    await pos.day(c, { date: '2026-12-25', branch_id: 'b1' })
    await ops.tenantPOSDay(c, 't 1', { date: '2026-12-24' }, { reason: 'INC-0101 till short' })
    expect(m.calls.map((x) => x.url)).toEqual([
      'https://api.test/v1/pos/day',
      'https://api.test/v1/pos/day?date=2026-12-25&branch_id=b1',
      'https://api.test/ops/v1/tenants/t%201/pos/day?date=2026-12-24&reason=INC-0101+till+short',
    ])
    expect(posKeys.day({ date: '2026-12-25' })).toEqual(['pos', 'day', { date: '2026-12-25' }])
    expect(opsKeys.tenantPOSDay('t1')).toEqual(['ops', 'tenants', 'detail', 't1', 'pos-day', 'today'])
  })
})
