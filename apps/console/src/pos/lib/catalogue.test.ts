import { describe, expect, it } from 'vitest'
import type { Catalogue } from '@owletly/sdk/modules/pos'
import { fakeApi } from '../../modules/connect/test/harness'
import { catalogueMeta, findByCode, fullSyncDue, loadCatalogue, searchCatalogue, subQty, syncCatalogue, takeStock } from './catalogue'
import { memoryStore } from './db'
import { shortfalls } from './oversell'
import { enqueue, type QueuedSale } from './queue'
import type { LocalReceipt } from './receipt'
import { PRICING, REG, item } from '../test/fixtures'

const page = (over: Partial<Catalogue>): Catalogue => ({
  register_id: REG,
  branch_id: 'b1',
  warehouse_id: 'w1',
  currency: 'BDT',
  as_of: '2026-12-25T04:00:00Z',
  full: true,
  pricing: PRICING,
  max_offline_hours: 72,
  data: [],
  stock: [],
  next_cursor: null,
  ...over,
})

describe('the till’s catalogue (B4)', () => {
  it('syncs in full by pages, then by delta from as_of: dropped products leave, a variant replaces its template, stock moves', async () => {
    const store = memoryStore()
    const pages: Record<string, Catalogue> = {
      full1: page({ data: [item('a', { barcode: '8941000000017' }), item('tpl')], next_cursor: 'c2' }),
      full2: page({ data: [item('b', { valid_until: '2026-12-26T18:00:00Z' })] }),
      delta: page({
        full: false,
        as_of: '2026-12-25T05:00:00Z',
        data: [item('b', { sellable: false }), item('v1', { parent_id: 'tpl' }), item('c', { price_minor: 7000 })],
        stock: [{ product_id: 'a', available: '-1' }],
      }),
    }
    const { client, calls } = fakeApi([
      ({ path, url }) => {
        if (path !== `/v1/pos/registers/${REG}/catalogue`) return undefined
        if (url.searchParams.get('updated_since')) return { body: pages.delta }
        return { body: url.searchParams.get('cursor') === 'c2' ? pages.full2 : pages.full1 }
      },
    ])
    const now = () => new Date('2026-12-25T04:05:00Z')
    const full = await syncCatalogue(client, store, REG, { now })
    expect(full).toMatchObject({ full: true, changed: 3 })
    expect((await loadCatalogue(store, REG)).map((i) => i.product_id).sort()).toEqual(['a', 'b', 'tpl'])
    expect(await catalogueMeta(store, REG)).toMatchObject({ asOf: '2026-12-25T04:00:00Z', minValidUntil: '2026-12-26T18:00:00.000Z', warehouseId: 'w1', pricing: PRICING })

    const delta = await syncCatalogue(client, store, REG, { now })
    expect(delta.full).toBe(false)
    expect(calls.at(-1)!.path).toContain('updated_since=2026-12-25T04%3A00%3A00Z')
    const held = await loadCatalogue(store, REG)
    expect(held.map((i) => i.product_id).sort()).toEqual(['a', 'c', 'v1'])
    expect(held.find((i) => i.product_id === 'a')!.available).toBe('-1')
    expect((await catalogueMeta(store, REG))!.asOf).toBe('2026-12-25T05:00:00Z')

    // a held price past its valid_until, or a day without a full sync, asks for everything again
    const meta = (await catalogueMeta(store, REG))!
    expect(fullSyncDue(meta, new Date('2026-12-25T06:00:00Z'))).toBe(false)
    expect(fullSyncDue({ ...meta, minValidUntil: '2026-12-25T05:30:00Z' }, new Date('2026-12-25T06:00:00Z'))).toBe(true)
    expect(fullSyncDue(meta, new Date('2026-12-26T05:00:00Z'))).toBe(true)
    expect(fullSyncDue(undefined, new Date())).toBe(true)
  })

  it('finds by barcode, SKU or live code and searches names, Bangla too', () => {
    const items = [item('a', { name: 'Eid Panjabi', name_bn: 'ঈদ পাঞ্জাবি', barcode: '8941000000017', codes: ['A12'] }), item('b', { name: 'Jamdani Saree' })]
    expect(findByCode(items, '8941000000017')?.product_id).toBe('a')
    expect(findByCode(items, 'b')?.product_id).toBe('b') // SKU "B", any case
    expect(findByCode(items, '#a12')?.product_id).toBe('a')
    expect(findByCode(items, 'nothing')).toBeUndefined()
    expect(searchCatalogue(items, 'saree').map((i) => i.product_id)).toEqual(['b'])
    expect(searchCatalogue(items, 'পাঞ্জাবি').map((i) => i.product_id)).toEqual(['a'])
    expect(searchCatalogue(items, '')).toEqual([])
  })

  it('a synced sale lowers the held stock until the next sync brings the server’s figure', async () => {
    const store = memoryStore()
    await store.put('catalogue', `${REG}:a`, item('a', { available: '2' }))
    await takeStock(store, REG, [{ product_id: 'a', qty: '3' }])
    expect((await loadCatalogue(store, REG))[0]!.available).toBe('-1')
    expect((await store.get<{ available: string }>('catalogue', `${REG}:a`))!.available).toBe('2') // the server's figure stays as sent
    expect(subQty('1.5', '0.25')).toBe('1.25')
  })

  it('a sync that runs while the queue is replayed never overstates the stock: only sales sent before it began leave the ledger', async () => {
    const store = memoryStore()
    let clock = Date.parse('2026-12-25T04:00:00Z')
    const now = () => new Date(clock)
    let serverHas = '5'
    let during: (() => void) | undefined
    const { client } = fakeApi([
      ({ path }) => {
        if (path !== `/v1/pos/registers/${REG}/catalogue`) return undefined
        const figure = serverHas // the server reads its stock now…
        during?.() // …while the till's replay records a sale and notes its take (the in-memory store writes at once)
        return { body: page({ data: [item('a', { available: figure })] }) }
      },
    ])
    await takeStock(store, REG, [{ product_id: 'a', qty: '1' }], new Date(clock - 1000)) // sent before the sync: counted by the server
    serverHas = '4'
    clock += 1000
    during = () => {
      void takeStock(store, REG, [{ product_id: 'a', qty: '2' }], new Date(clock + 500))
      serverHas = '2'
    }
    await syncCatalogue(client, store, REG, { now, force: true })
    // the figure (4) was read before the sale of 2: it stays subtracted, the earlier sale of 1 is in the figure
    expect((await loadCatalogue(store, REG))[0]!.available).toBe('2')
    during = undefined
    clock += 60_000
    await syncCatalogue(client, store, REG, { now, force: true })
    expect((await loadCatalogue(store, REG))[0]!.available).toBe('2') // now in the server's figure, gone from the ledger
    expect(await store.get('kv', `${REG}:taken`)).toEqual([])
  })
})

describe('selling past the last synced stock (D-1680)', () => {
  it('counts what the queue still has to send against the synced stock; consumables and services are never short', async () => {
    const store = memoryStore()
    const items = new Map([
      ['a', item('a', { available: '3' })],
      ['c', item('c', { type: 'consumable', available: '0' })],
      ['s', item('s', { type: 'service', tracked: false, available: '0' })],
    ])
    expect(shortfalls([{ productId: 'a', qty: '3' }], items, [])).toEqual([])
    const q: QueuedSale = await enqueue(
      store,
      REG,
      { client_id: 'x', lines: [{ product_id: 'a', qty: '2' }], payments: [] },
      () => ({}) as LocalReceipt,
      [],
    )
    expect(shortfalls([{ productId: 'a', qty: '1' }, { productId: 'a', qty: '1' }, { productId: 'c', qty: 4 }, { productId: 's', qty: 1 }], items, [q])).toEqual([
      { productId: 'a', name: 'Product a', wanted: '2', available: '1' },
    ])
    // a held sale is not taking stock
    expect(shortfalls([{ productId: 'a', qty: '3' }], items, [{ ...q, status: 'held' }])).toEqual([])
  })
})
