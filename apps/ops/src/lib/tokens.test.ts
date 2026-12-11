import { describe, expect, it } from 'vitest'
import { adjustInput, adjustable, bucketLabel, grantInput, tokenRevenueOf, tokenTotals, type TokenRevenueRow } from './tokens'

describe('ops action tokens', () => {
  it('a grant needs whole tokens, a kind, a reason and a future expiry when one is given', () => {
    const d = { tokens: '10,000', kind: 'goodwill' as const, reason: 'Courier outage, 3 days', expires: '' }
    expect(grantInput(d, '2026-12-11')).toEqual({ input: { tokens: 10_000, kind: 'goodwill', reason: 'Courier outage, 3 days' } })
    expect(grantInput({ ...d, expires: '2027-03-01' }, '2026-12-11')).toEqual({ input: { tokens: 10_000, kind: 'goodwill', reason: 'Courier outage, 3 days', expires_at: '2027-03-01T23:59:59Z' } })
    expect(grantInput({ ...d, tokens: '0' }, '2026-12-11')).toEqual({ error: 'Tokens: a whole number of at least 1.' })
    expect(grantInput({ ...d, tokens: '1.5' }, '2026-12-11')).toEqual({ error: 'Tokens: a whole number of at least 1.' })
    expect(grantInput({ ...d, tokens: '20000000' }, '2026-12-11')).toEqual({ error: 'Tokens: at most 10,000,000 in one grant.' })
    expect(grantInput({ ...d, kind: '' }, '2026-12-11')).toEqual({ error: 'Choose why the tokens are granted.' })
    expect(grantInput({ ...d, reason: ' x ' }, '2026-12-11')).toMatchObject({ error: expect.stringMatching(/Give a reason/) })
    expect(grantInput({ ...d, expires: '2026-12-11' }, '2026-12-11')).toEqual({ error: 'The expiry date is in the future.' })
  })

  it('an adjustment is signed, never zero and never takes a bucket below zero', () => {
    expect(adjustInput('-500', 'Double grant', 1_000)).toEqual({ input: { tokens: -500, reason: 'Double grant' } })
    expect(adjustInput('+250', 'Top up', 0)).toEqual({ input: { tokens: 250, reason: 'Top up' } })
    expect(adjustInput('0', 'x y z', 10)).toEqual({ error: 'A correction changes the balance: not zero.' })
    expect(adjustInput('-1,500', 'Too much', 1_000)).toEqual({ error: 'A correction never takes a bucket below zero (it has 1,000 left).' })
    expect(adjustInput('abc', 'x y z', 10)).toMatchObject({ error: expect.stringMatching(/whole number/) })
  })

  it('only open buckets without value can be adjusted; labels name the source', () => {
    expect(adjustable({ state: 'open', value_minor: 0 })).toBe(true)
    expect(adjustable({ state: 'open', value_minor: 85_714 })).toBe(false)
    expect(adjustable({ state: 'expired', value_minor: 0 })).toBe(false)
    expect(bucketLabel({ source: 'grant', grant_kind: 'alpha' })).toBe('Ops grant · alpha')
    expect(bucketLabel({ source: 'pack', pack: 'pack_10k' })).toBe('Pack · pack_10k')
    expect(bucketLabel({ source: 'plan', tier: 'keeper' })).toBe('Plan · keeper')
  })

  it('sums the token revenue per currency, never across currencies; tolerates a report without tokens', () => {
    const row = (over: Partial<TokenRevenueRow>): TokenRevenueRow => ({ holder: 'patihash', account: 'bkash', currency: 'BDT', deferred_in_minor: 0, usage_revenue_minor: 0, breakage_minor: 0, refunded_minor: 0, liability_minor: 0, tokens_sold: 0, tokens_used: 0, tokens_expired: 0, ...over })
    const t = tokenTotals([row({ deferred_in_minor: 85_714, liability_minor: 60_000 }), row({ account: 'nagad', deferred_in_minor: 9_524, liability_minor: 9_524 }), row({ holder: 'lumetrix', account: 'stripe', currency: 'AUD', liability_minor: 3_600 })])
    expect(t.map((x) => [x.currency, x.liability_minor, x.accounts])).toEqual([
      ['AUD', 3_600, 1],
      ['BDT', 69_524, 2],
    ])
    expect(tokenRevenueOf({})).toBeNull()
    expect(tokenRevenueOf({ tokens: { rows: [], notes: ['n'] } })).toEqual({ rows: [], promotional: [], notes: ['n'] })
  })
})
