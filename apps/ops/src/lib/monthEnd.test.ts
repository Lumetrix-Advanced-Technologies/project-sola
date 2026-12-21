import { describe, expect, it } from 'vitest'
import { closedTotal, latestPerPair, listOf, monthEnded, monthName, monthState, pairLine, previousMonth, recentMonths, type FXProposal, type RevenueMonth } from './monthEnd'

const p = (over: Partial<FXProposal>): FXProposal => ({
  id: over.id ?? 'p1',
  month: '2026-11',
  from_currency: 'AUD',
  to_currency: 'USD',
  rate: '0.65000000',
  as_of: '2026-11-28',
  source: 'Reserve Bank of Australia F11.1',
  status: 'proposed',
  fetched_at: '2026-11-30T06:00:00Z',
  ...over,
})
const dec7 = new Date('2026-12-07T10:00:00Z')

describe('month-end rates (P2d)', () => {
  it('months: the previous one, the last n, whether one has ended (as the server: in every holder\'s zone and in UTC)', () => {
    expect(previousMonth(dec7)).toBe('2026-11')
    expect(previousMonth(new Date('2027-01-03T00:00:00Z'))).toBe('2026-12')
    expect(recentMonths(3, dec7)).toEqual(['2026-12', '2026-11', '2026-10'])
    expect(monthEnded('2026-11', dec7)).toBe(true)
    expect(monthEnded('2026-12', dec7)).toBe(false)
    // BUG-0548: ended in Sydney (13:00 UTC) and Dhaka (18:00 UTC), not yet in UTC: the server still refuses approval and closing
    expect(monthEnded('2026-11', new Date('2026-11-30T13:00:00Z'))).toBe(false)
    expect(monthEnded('2026-11', new Date('2026-11-30T23:59:59Z'))).toBe(false)
    expect(monthEnded('2026-11', new Date('2026-12-01T00:00:00Z'))).toBe(true)
    expect(monthEnded('nope', dec7)).toBe(false)
    expect(monthName('2026-11')).toBe('November 2026')
  })

  it('where a month stands: running, no rates, waiting for review, rejected, approved, closed', () => {
    expect(monthState('2026-12', [p({ month: '2026-12' })], [], dec7)).toBe('running')
    expect(monthState('2026-11', [], [], dec7)).toBe('no_rates')
    expect(monthState('2026-11', [p({})], [], dec7)).toBe('to_review')
    expect(monthState('2026-11', [p({ status: 'rejected' })], [], dec7)).toBe('rejected')
    expect(monthState('2026-11', [p({ status: 'approved' }), p({ id: 'p2', from_currency: 'USD', to_currency: 'BDT', status: 'approved' })], [], dec7)).toBe('approved')
    // a newer proposal after a rejection is what counts
    expect(monthState('2026-11', [p({ status: 'rejected', fetched_at: '2026-11-30T00:00:00Z' }), p({ id: 'p2', fetched_at: '2026-12-01T00:00:00Z' })], [], dec7)).toBe('to_review')
    expect(monthState('2026-11', [p({})], [{ month: '2026-11' }], dec7)).toBe('closed')
    // BUG-0548: approved rates before November has ended in UTC: still running, so Close is not offered before the server allows it
    const both = [p({ status: 'approved' }), p({ id: 'p2', from_currency: 'USD', to_currency: 'BDT', status: 'approved' })]
    expect(monthState('2026-11', both, [], new Date('2026-11-30T20:00:00Z'))).toBe('running')
    expect(monthState('2026-11', both, [], new Date('2026-12-01T00:00:00Z'))).toBe('approved')
  })

  it('the newest proposal per pair, a readable rate, the lists of the list actions', () => {
    const rows = latestPerPair([
      p({ id: 'old', fetched_at: '2026-11-29T00:00:00Z', rate: '0.64' }),
      p({ id: 'new', fetched_at: '2026-11-30T00:00:00Z' }),
      p({ id: 'bdt', from_currency: 'USD', to_currency: 'BDT', rate: '122.50000000' }),
    ])
    expect(rows.map((r) => r.id)).toEqual(['new', 'bdt'])
    expect(pairLine(rows[0]!)).toBe('1 AUD = 0.65 USD')
    expect(pairLine(rows[1]!)).toBe('1 USD = 122.5 BDT')
    expect(pairLine({ from_currency: 'AUD', to_currency: 'BDT', rate: '80' })).toBe('1 AUD = 80 BDT')
    expect(listOf({ data: [{ a: 1 }, 'x'] })).toEqual([{ a: 1 }])
    expect(listOf(null)).toEqual([])
  })

  it('a closed month’s frozen total (net revenue first)', () => {
    const m: RevenueMonth = { month: '2026-11', reporting_currency: 'AUD', closed_at: '', closed_by: 'ops', rates: [], totals: { currency: 'AUD', net_revenue_minor: 12_345, collected_minor: 13_000 } }
    expect(closedTotal(m)).toBe(12_345)
    expect(closedTotal({ ...m, totals: { currency: 'AUD' } })).toBeNull()
  })
})
