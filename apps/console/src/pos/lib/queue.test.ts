import { describe, expect, it } from 'vitest'
import type { SaleInput } from '@owletly/sdk/modules/pos'
import { fakeApi, type Handler } from '../../modules/connect/test/harness'
import { memoryStore } from './db'
import { deviceTag, discardHeld, enqueue, provisionalNumber, queued, recentSales, reringHeld, replay, retryHeld } from './queue'
import type { LocalReceipt } from './receipt'

const REG = 'r1'
const receipt = (seq: number) => ({ number: `MIR-1-P${seq}`, totalMinor: 100, soldAt: '2026-12-25T04:00:00Z' }) as unknown as LocalReceipt
const sale = (id: string, sold = '2026-12-25T04:00:00Z'): SaleInput => ({
  client_id: id,
  session_id: 's1',
  sold_at: sold,
  lines: [{ product_id: 'p1', qty: '1', unit_price_minor: 100 }],
  payments: [{ method: 'cash', amount_minor: 100 }],
})

/** A server that records sales in arrival order, refusing the client ids in `refuse` and answering a known one with 200. */
function server(opts: { down?: () => boolean; refuse?: Record<string, [number, string]> } = {}) {
  const seen: string[] = []
  const handler: Handler = ({ method, path, body }) => {
    if (method !== 'POST' || path !== `/v1/pos/registers/${REG}/sales`) return undefined
    const b = body as SaleInput
    if (opts.down?.()) return { status: 503, body: { type: 'about:blank', title: 'Unavailable', status: 503, code: 'unavailable' } }
    const r = opts.refuse?.[b.client_id]
    if (r) return { status: r[0], body: { type: 'about:blank', title: 'Refused', status: r[0], code: r[1], detail: `refused: ${r[1]}` } }
    const again = seen.includes(b.client_id)
    if (!again) seen.push(b.client_id)
    return { status: again ? 200 : 201, body: { id: `sale-${b.client_id}`, number: `MIR-1-00000${seen.indexOf(b.client_id) + 1}`, late: false, oversold: false, replayed: again } }
  }
  return { seen, ...fakeApi([handler]) }
}

describe('the offline sales queue (B4, D-1680)', () => {
  it('replays in the order the sales were rung up, stops at a server that cannot take them and starts there again', async () => {
    const store = memoryStore()
    for (const id of ['a', 'b', 'c']) await enqueue(store, REG, sale(id), receipt, [])
    expect((await queued(store, REG)).map((q) => [q.input.client_id, q.seq, q.receipt.number])).toEqual([
      ['a', 1, 'MIR-1-P1'],
      ['b', 2, 'MIR-1-P2'],
      ['c', 3, 'MIR-1-P3'],
    ])
    let down = true
    const s = server({ down: () => down })
    const first = await replay(s.client, store, REG)
    expect(first.stoppedAt?.input.client_id).toBe('a') // nothing after the first is tried: order is kept
    expect(s.calls.filter((c) => c.method === 'POST')).toHaveLength(1)
    expect((await queued(store, REG)).map((q) => [q.input.client_id, q.attempts])).toEqual([
      ['a', 1],
      ['b', 0],
      ['c', 0],
    ])
    down = false
    const second = await replay(s.client, store, REG)
    expect(second.synced.map((x) => x.queued.input.client_id)).toEqual(['a', 'b', 'c'])
    expect(s.seen).toEqual(['a', 'b', 'c'])
    // each carries its own client id, session and sold_at: the server dedupes and attributes it
    expect(s.calls.filter((c) => c.method === 'POST').map((c) => (c.body as SaleInput).session_id)).toEqual(['s1', 's1', 's1', 's1'])
    expect(await queued(store, REG)).toEqual([])
    expect((await recentSales(store, REG)).map((r) => [r.clientId, r.number])).toEqual([
      ['c', 'MIR-1-000003'],
      ['b', 'MIR-1-000002'],
      ['a', 'MIR-1-000001'],
    ])
  })

  it('a sale the server already has (a send that timed out) counts as synced, never sold twice', async () => {
    const store = memoryStore()
    const s = server()
    await enqueue(store, REG, sale('a'), receipt, [])
    await replay(s.client, store, REG)
    await enqueue(store, REG, sale('a'), receipt, []) // the till sent it, the answer was lost, it is queued again
    const r = await replay(s.client, store, REG)
    expect(r.synced).toHaveLength(1)
    expect(s.seen).toEqual(['a'])
  })

  it('holds a refused sale for the manager and goes on with the next one; signed out stops the replay', async () => {
    const store = memoryStore()
    const s = server({ refuse: { b: [422, 'sold_outside_session'], d: [401, 'unauthenticated'] } })
    for (const id of ['a', 'b', 'c', 'd', 'e']) await enqueue(store, REG, sale(id), receipt, [])
    const r = await replay(s.client, store, REG)
    expect(r.synced.map((x) => x.queued.input.client_id)).toEqual(['a', 'c'])
    expect(r.held.map((h) => [h.input.client_id, h.error?.code])).toEqual([['b', 'sold_outside_session']])
    expect(r.stoppedAt?.input.client_id).toBe('d')
    const q = await queued(store, REG)
    expect(q.map((x) => [x.input.client_id, x.status])).toEqual([
      ['b', 'held'],
      ['d', 'pending'],
      ['e', 'pending'],
    ])

    // the manager rings the held one up again in the open session: its time is now and its note says when it was sold
    await reringHeld(store, q[0]!.key, 's2', new Date('2026-12-25T09:00:00Z'))
    const again = (await queued(store, REG))[0]!
    expect(again).toMatchObject({ status: 'pending', error: undefined })
    expect(again.input).toMatchObject({ client_id: 'b', session_id: 's2', sold_at: '2026-12-25T09:00:00.000Z' })
    expect(again.input.notes).toMatch(/Offline sale of 2026-12-25T04:00:00Z/)

    await retryHeld(store, q[1]!.key) // a pending one stays pending
    await discardHeld(store, q[2]!.key)
    expect((await queued(store, REG)).map((x) => x.input.client_id)).toEqual(['b', 'd'])
    expect((await recentSales(store, REG)).find((x) => x.clientId === 'e')?.status).toBe('discarded')
  })

  it('numbers provisional receipts by register, device and sequence, never twice, and sends the number with the sale', async () => {
    const store = memoryStore()
    const tag = await deviceTag(store, () => 0.5)
    expect(tag).toBe('GGGG')
    expect(await deviceTag(store, () => 0)).toBe('GGGG') // made once, then kept
    expect(provisionalNumber('MIR-1', tag, 7)).toBe('MIR-1-PGGGG-00007')
    // five sales rung up at once (two tabs of the till): five numbers
    const qs = await Promise.all(
      ['a', 'b', 'c', 'd', 'e'].map((id) =>
        enqueue(store, REG, sale(id), (seq, device) => ({ number: provisionalNumber('MIR-1', device, seq) }) as unknown as LocalReceipt, []),
      ),
    )
    expect(new Set(qs.map((q) => q.seq)).size).toBe(5)
    expect(qs.map((q) => q.input.provisional_number).sort()).toEqual([1, 2, 3, 4, 5].map((n) => `MIR-1-PGGGG-0000${n}`))
    const s = server()
    await replay(s.client, store, REG)
    expect((s.calls.find((c) => c.method === 'POST')!.body as SaleInput).provisional_number).toMatch(/^MIR-1-PGGGG-0000\d$/)
  })

  it('a branch manager rings a held sale up again at the price the customer paid; a second re-ring keeps the first time', async () => {
    const store = memoryStore()
    const s = server({ refuse: { a: [422, 'sold_outside_session'] } })
    await enqueue(store, REG, sale('a'), receipt, [])
    await replay(s.client, store, REG)
    const [held] = await queued(store, REG)
    await reringHeld(store, held!.key, 's2', new Date('2026-12-25T09:00:00Z'), { atPaidPrice: true })
    let again = (await queued(store, REG))[0]!
    expect(again.input).toMatchObject({ session_id: 's2', sold_at: '2026-12-25T09:00:00.000Z', priced_at: '2026-12-25T04:00:00Z' })
    await reringHeld(store, held!.key, 's3', new Date('2026-12-25T10:00:00Z'))
    again = (await queued(store, REG))[0]!
    expect(again.input.priced_at).toBeUndefined() // a cashier's re-ring is priced now
    expect(again.input).toMatchObject({ session_id: 's3', sold_at: '2026-12-25T10:00:00.000Z' })
    expect(again.input.notes).toBe('Offline sale of 2026-12-25T04:00:00Z, recorded again by the manager')
  })

  it('one replay per register at a time: a second call joins the first', async () => {
    const store = memoryStore()
    const s = server()
    for (const id of ['a', 'b']) await enqueue(store, REG, sale(id), receipt, [])
    const [x, y] = await Promise.all([replay(s.client, store, REG), replay(s.client, store, REG)])
    expect(x).toBe(y)
    expect(s.seen).toEqual(['a', 'b'])
    expect(s.calls.filter((c) => c.method === 'POST')).toHaveLength(2)
  })
})
