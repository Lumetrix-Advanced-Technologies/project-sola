import { describe, expect, it } from 'vitest'
import { DISTRICTS, DIVISIONS } from './districts'
import { fixtureOrder } from './fixture'
import { clampQty, computeTotals, normalizeBdMobile, validate } from './order'

describe('districts', () => {
  it('has all 64 districts with unique ids, each in a known division', () => {
    expect(DISTRICTS).toHaveLength(64)
    expect(new Set(DISTRICTS.map((d) => d.id)).size).toBe(64)
    const divisions = new Set(DIVISIONS.map((d) => d.id))
    for (const d of DISTRICTS) expect(divisions.has(d.division)).toBe(true)
  })
})

describe('computeTotals', () => {
  const order = fixtureOrder('t')
  it('adds lines, delivery by district and the advance discount', () => {
    const cod = computeTotals(order, order.lines, 'dhaka', 'cod')
    expect(cod.itemsMinor).toBe(450000 + 2 * 165000 + 68000)
    expect(cod.itemCount).toBe(4)
    expect(cod.deliveryMinor).toBe(7000)
    expect(cod.totalMinor).toBe(848000 + 7000)
    const adv = computeTotals(order, order.lines, 'sylhet', 'advance')
    expect(adv.deliveryMinor).toBe(13000)
    expect(adv.discountMinor).toBe(5000)
    expect(adv.totalMinor).toBe(848000 + 13000 - 5000)
  })
  it('leaves delivery unknown until a district is chosen', () => {
    const t = computeTotals(order, order.lines, '', 'cod')
    expect(t.deliveryMinor).toBeNull()
    expect(t.totalMinor).toBe(t.itemsMinor)
  })
})

describe('normalizeBdMobile', () => {
  it.each([
    ['01712345678', '01712345678'],
    ['+880 1712-345678', '01712345678'],
    ['8801912345678', '01912345678'],
    ['১৭১২৩৪৫৬৭৮', '01712345678'],
    ['০১৭১২৩৪৫৬৭৮', '01712345678'],
  ])('%s → %s', (raw, want) => expect(normalizeBdMobile(raw)).toBe(want))
  it.each(['0171234567', '01212345678', '1712345', 'abc', ''])('rejects %s', (raw) => expect(normalizeBdMobile(raw)).toBeNull())
})

describe('form rules', () => {
  it('clamps quantities to 1..max', () => {
    expect(clampQty(0, 3)).toBe(1)
    expect(clampQty(9, 3)).toBe(3)
  })
  it('flags missing fields', () => {
    expect(validate({ name: '', phone: '123', district: '', area: '', address: '', note: '' })).toEqual({ name: true, phone: true, district: true, address: true })
    expect(validate({ name: 'Nusrat', phone: '01712345678', district: 'dhaka', area: '', address: 'House 12, Road 5', note: '' })).toEqual({})
  })
})

describe('route', () => {
  it('matches /o/:token only', async () => {
    const { matchOrderToken } = await import('./route')
    expect(matchOrderToken('/o/abc123XYZ_-')).toBe('abc123XYZ_-')
    expect(matchOrderToken('/o/abc123/')).toBe('abc123')
    expect(matchOrderToken('/o/')).toBeNull()
    expect(matchOrderToken('/x/abc123')).toBeNull()
    expect(matchOrderToken('/o/abc/../x')).toBeNull()
  })
})
