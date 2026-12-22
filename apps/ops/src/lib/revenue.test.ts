import { describe, expect, it } from 'vitest'
import type { RevenueReport, RevenueRow } from '@owletly/sdk/modules/ops'
import {
  addFigures,
  csvFilename,
  customPeriod,
  entityShort,
  fxRateLine,
  fxRowsFromResult,
  accountTitle,
  holderCards,
  holderOf,
  holderTitle,
  isBangladeshRailCurrency,
  normaliseRow,
  railAccountsOf,
  share,
  inclusiveEnd,
  missingPairs,
  monthLabel,
  monthsBetween,
  oldestRate,
  presetPeriod,
  trimRate,
  validateFXRate,
  zeroFigures,
} from './revenue'

// ADR-0028: one holder, Lumetrix; a BDT row is the Bangladesh rail's (bKash + Nagad), an AUD / USD row the Stripe rail's
const row = (over: Partial<RevenueRow>): RevenueRow => ({
  ...zeroFigures(),
  holder: 'lumetrix',
  holder_entity: 'Lumetrix',
  holder_country: 'AU',
  currency: 'BDT',
  ...over,
})

const lum = { holder: 'lumetrix', holder_entity: 'Lumetrix', holder_country: 'AU' } as const

const report = (over: Partial<RevenueReport> = {}): RevenueReport => ({
  from: '2026-09-01T00:00:00Z',
  to: '2026-12-01T00:00:00Z',
  reporting_currency: 'USD',
  generated_at: '2026-12-02T00:00:00Z',
  by_holder: [],
  by_currency: [],
  rows: [],
  tax_by_regime: [],
  mrr: [],
  total: { ...zeroFigures(), currency: 'USD', label: '', complete: true, missing_currencies: [], mrr_minor: 0, mrr_net_minor: 0, arr_minor: 0, arr_net_minor: 0, rates: [] },
  notes: [],
  ...over,
})

describe('holders and settlement accounts', () => {
  it('names the holder and its accounts (Lumetrix holds every settlement account, ADR-0028)', () => {
    expect(holderTitle('lumetrix', 'Lumetrix · Owletly team')).toBe('Lumetrix')
    expect(holderTitle('lumetrix')).toBe('Lumetrix')
    expect(accountTitle('bkash', 'Lumetrix')).toBe('bKash · Lumetrix')
    expect(accountTitle('nagad')).toBe('Nagad · Lumetrix')
    expect(accountTitle('stripe')).toBe('Stripe · Lumetrix')
    expect(entityShort('', 'x')).toBe('x')
  })

  it('reads the pre-2026-12-02 vocabulary (holder = account id) as Lumetrix and keeps an unknown holder id as it is', () => {
    expect(holderOf('bkash')).toBe('lumetrix')
    expect(holderOf('stripe')).toBe('lumetrix')
    expect(holderOf('acme')).toBe('acme') // never hidden: an unexpected id in a report is something to look at
    expect(holderOf(undefined)).toBe('')
    expect(normaliseRow({ holder: 'stripe' as never, account: undefined })).toEqual({ holder: 'lumetrix', account: 'stripe' })
    expect(normaliseRow({ holder: 'acme' as never, account: 'nagad' })).toEqual({ holder: 'acme', account: 'nagad' })
    expect(normaliseRow({ holder: 'lumetrix', account: 'nagad' })).toEqual({ holder: 'lumetrix', account: 'nagad' })
  })

  it('always shows the one holder with every account, even with no activity', () => {
    const cards = holderCards(report())
    expect(cards.map((c) => c.holder)).toEqual(['lumetrix'])
    expect(cards[0]?.accounts.map((a) => a.title)).toEqual(['bKash · Lumetrix', 'Nagad · Lumetrix', 'Stripe · Lumetrix'])
    expect(cards.every((c) => c.groups.length === 0)).toBe(true)
  })

  it('splits the holder into currency groups with the accounts that collect each, sums plans and zero-fills every month', () => {
    const r = report({
      by_holder: [
        row({ invoiced_minor: 1497000, collected_minor: 998000, net_revenue_minor: 867826, tax_collected_minor: 130174, invoices: 3, paid_invoices: 2 }),
        row({ ...lum, currency: 'AUD', collected_minor: 5900, net_revenue_minor: 5364 }),
        row({ ...lum, currency: 'USD', collected_minor: 3900, net_revenue_minor: 3900 }),
      ],
      by_account: [
        row({ account: 'bkash', account_label: 'bKash merchant account', invoiced_minor: 998000, collected_minor: 499000, net_revenue_minor: 433913 }),
        row({ account: 'nagad', account_label: 'Nagad merchant account', invoiced_minor: 499000, collected_minor: 499000, net_revenue_minor: 433913 }),
        row({ ...lum, account: 'stripe', currency: 'AUD', collected_minor: 5900 }),
      ],
      rows: [
        row({ account: 'bkash', plan: 'growth', month: '2026-09', collected_minor: 499000, net_revenue_minor: 433913 }),
        row({ account: 'nagad', plan: 'growth', month: '2026-09', collected_minor: 499000 }),
        row({ account: 'bkash', plan: 'growth', month: '2026-11', invoiced_minor: 499000 }),
        row({ account: 'bkash', plan: 'closer', month: '2026-11', invoiced_minor: 149000 }),
        row({ ...lum, account: 'stripe', currency: 'AUD', plan: 'growth', month: '2026-10', collected_minor: 5900 }),
      ],
      mrr: [{ holder: 'lumetrix', holder_entity: 'Lumetrix', currency: 'BDT', subscriptions: 2, mrr_minor: 998000, mrr_net_minor: 867826, arr_minor: 11976000, arr_net_minor: 10413912 }],
    })
    const cards = holderCards(r)
    expect(cards).toHaveLength(1)
    const lx = cards[0]
    expect(lx?.title).toBe('Lumetrix')
    // one group per currency (never added together): BDT = the Bangladesh rail's accounts only, AUD = Stripe only
    expect(lx?.groups.map((x) => x.currency)).toEqual(['AUD', 'BDT', 'USD'])
    const g = lx!.groups[1]!
    expect(g.accounts.map((a) => [a.account, a.figures.collected_minor])).toEqual([
      ['bkash', 499000],
      ['nagad', 499000],
    ])
    expect(g.accounts[1]?.label).toBe('Nagad merchant account')
    expect(g.months.map((m) => m.month)).toEqual(['2026-09', '2026-10', '2026-11'])
    expect(g.months[0]?.accounts.nagad?.collected_minor).toBe(499000)
    expect(g.months[0]?.figures.collected_minor).toBe(998000)
    expect(g.months[1]?.figures.collected_minor).toBe(0)
    expect(g.months[2]?.figures.invoiced_minor).toBe(648000)
    expect(g.plans.map((p) => p.plan)).toEqual(['growth', 'closer'])
    expect(g.mrr?.mrr_minor).toBe(998000)
    expect(lx?.groups[0]?.accounts.map((a) => [a.account, a.figures.collected_minor])).toEqual([['stripe', 5900]])
    // a currency without account rows yet: its rail's account (Stripe for USD), zero-filled
    expect(lx?.groups[2]?.accounts.map((a) => [a.account, a.figures.collected_minor])).toEqual([['stripe', 0]])
    expect(lx?.groups[2]?.months.every((m) => m.figures.collected_minor === 0)).toBe(true)
  })

  it('keeps the Nagad column of a BDT group before its first payment (the server never zero-fills by_account)', () => {
    const r = report({
      by_holder: [row({ collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
      by_account: [row({ account: 'bkash', account_label: 'bKash merchant account', collected_minor: 499000, invoices: 1, paid_invoices: 1 })],
      rows: [row({ account: 'bkash', plan: 'growth', month: '2026-09', collected_minor: 499000 })],
    })
    const g = holderCards(r)[0]!.groups[0]!
    expect(g.currency).toBe('BDT')
    // bKash and Nagad, in order; Nagad zero-filled with the built-in label; never Stripe (it does not collect BDT)
    expect(g.accounts.map((a) => [a.account, a.figures.collected_minor, a.label])).toEqual([
      ['bkash', 499000, 'bKash merchant account'],
      ['nagad', 0, 'Nagad account'],
    ])
    expect(g.months[0]?.accounts.nagad).toBeUndefined()
  })

  it('shows an account the report puts in a currency its rail does not collect (a defect to look at, never hidden)', () => {
    const r = report({
      by_holder: [row({ collected_minor: 5 })],
      by_account: [row({ account: 'stripe', collected_minor: 5 })],
    })
    expect(holderCards(r)[0]!.groups[0]!.accounts.map((a) => [a.account, a.figures.collected_minor])).toEqual([
      ['bkash', 0],
      ['nagad', 0],
      ['stripe', 5],
    ])
  })

  it('maps a currency to its rail: BDT is the Bangladesh rail (bKash, Nagad), anything else is Stripe', () => {
    expect(isBangladeshRailCurrency('BDT')).toBe(true)
    expect(isBangladeshRailCurrency('bdt')).toBe(true)
    expect(isBangladeshRailCurrency('AUD')).toBe(false)
    expect(isBangladeshRailCurrency(undefined)).toBe(false)
    expect(railAccountsOf('BDT')).toEqual(['bkash', 'nagad'])
    expect(railAccountsOf('USD')).toEqual(['stripe'])
    expect(railAccountsOf('EUR')).toEqual(['stripe'])
  })

  it('derives account totals from detail rows when the server sends no by_account', () => {
    const r = report({
      by_holder: [row({ collected_minor: 3 })],
      rows: [row({ account: 'bkash', plan: 'p', month: '2026-09', collected_minor: 1 }), row({ account: 'nagad', plan: 'p', month: '2026-10', collected_minor: 2 })],
    })
    expect(holderCards(r)[0]?.groups[0]?.accounts.map((a) => a.figures.collected_minor)).toEqual([1, 2])
  })

  it('reads an old report whose holder is the account id as Lumetrix', () => {
    const r = report({
      by_holder: [row({ holder: 'bkash' as never, collected_minor: 7 })],
      rows: [row({ holder: 'bkash' as never, plan: 'p', month: '2026-09', collected_minor: 7 })],
      mrr: [{ holder: 'bkash' as never, holder_entity: 'Lumetrix · Owletly team', currency: 'BDT', subscriptions: 1, mrr_minor: 7, mrr_net_minor: 7, arr_minor: 84, arr_net_minor: 84 }],
    })
    const cards = holderCards(r)
    expect(cards).toHaveLength(1)
    const [lx] = cards
    expect(lx?.holder).toBe('lumetrix')
    expect(lx?.groups[0]?.accounts.find((a) => a.account === 'bkash')?.figures.collected_minor).toBe(7)
    expect(lx?.groups[0]?.mrr?.mrr_minor).toBe(7)
  })

  it('attaches the converted holder and account rows of the reporting total', () => {
    const conv = { ...zeroFigures(), holder: 'lumetrix' as const, holder_entity: 'Lumetrix', complete: true, missing_currencies: [], mrr_minor: 0, mrr_net_minor: 0, arr_minor: 0, arr_net_minor: 0, net_revenue_minor: 3500 }
    const r = report({
      total: { ...report().total, by_holder: [conv], by_account: [{ ...conv, account: 'bkash' }, { ...conv, account: 'nagad', net_revenue_minor: 0 }] },
    })
    const [lx] = holderCards(r)
    expect(lx?.converted?.net_revenue_minor).toBe(3500)
    expect(lx?.convertedAccounts.map((a) => a.account)).toEqual(['bkash', 'nagad'])
  })

  it('keeps a row whose month falls outside the UTC period (rail time zone)', () => {
    const r = report({ by_holder: [row({})], rows: [row({ account: 'bkash', plan: 'growth', month: '2026-12', collected_minor: 1 })] })
    const months = holderCards(r)[0]!.groups[0]!.months.map((m) => m.month)
    expect(months).toEqual(['2026-09', '2026-10', '2026-11', '2026-12'])
  })

  it('keeps an outstanding balance under its earlier month of issue in a date period (BUG-0992)', () => {
    const r = report({
      from: '2026-12-01T00:00:00Z',
      to: '2027-01-01T00:00:00Z',
      from_date: '2026-12-01',
      to_date: '2027-01-01',
      by_holder: [row({ outstanding_minor: 149_000, invoiced_minor: 99_000 })],
      rows: [
        row({ account: 'bkash', plan: 'growth', month: '2026-10', outstanding_minor: 50_000 }),
        row({ account: 'bkash', plan: 'growth', month: '2026-12', invoiced_minor: 99_000, outstanding_minor: 99_000 }),
      ],
    })
    const months = holderCards(r)[0]!.groups[0]!.months
    expect(months.map((m) => m.month)).toEqual(['2026-10', '2026-12'])
    expect(months[0]!.figures).toMatchObject({ outstanding_minor: 50_000, invoiced_minor: 0 })
  })

  it('adds figures key by key and computes safe shares', () => {
    const a = { ...zeroFigures(), collected_minor: 5, invoices: 1 }
    expect(addFigures(a, a)).toMatchObject({ collected_minor: 10, invoices: 2, refunded_minor: 0 })
    expect(share(1, 4)).toBe(0.25)
    expect(share(1, 0)).toBe(0)
    expect(share(-1, 4)).toBe(0)
  })
})

describe('periods', () => {
  const now = new Date('2026-12-02T10:00:00Z')
  it('builds calendar presets with an exclusive end', () => {
    expect(presetPeriod('this_month', now)).toEqual({ from: '2026-12-01', to: '2027-01-01' })
    expect(presetPeriod('last_month', now)).toEqual({ from: '2026-11-01', to: '2026-12-01' })
    expect(presetPeriod('this_quarter', now)).toEqual({ from: '2026-10-01', to: '2027-01-01' })
    expect(presetPeriod('ytd', now)).toEqual({ from: '2026-01-01', to: '2027-01-01' })
    expect(presetPeriod('last_12', now)).toEqual({ from: '2026-01-01', to: '2027-01-01' })
    expect(presetPeriod('last_12', new Date('2026-03-15T00:00:00Z'))).toEqual({ from: '2025-04-01', to: '2026-04-01' })
    expect(presetPeriod('last_month', new Date('2026-01-10T00:00:00Z'))).toEqual({ from: '2025-12-01', to: '2026-01-01' })
  })

  it('turns an inclusive custom range into an exclusive one and refuses reversed ranges', () => {
    expect(customPeriod('2026-02-01', '2026-02-28')).toEqual({ from: '2026-02-01', to: '2026-03-01' })
    expect(customPeriod('2026-03-01', '2026-02-01')).toBeNull()
    expect(customPeriod('', '2026-02-01')).toBeNull()
    expect(inclusiveEnd('2026-03-01')).toBe('2026-02-28')
  })

  it('lists the months of a period', () => {
    expect(monthsBetween('2026-11-01', '2027-02-01')).toEqual(['2026-11', '2026-12', '2027-01'])
    expect(monthsBetween('2026-11-15T00:00:00Z', '2026-11-20T00:00:00Z')).toEqual(['2026-11'])
    expect(monthsBetween('bad', '2026-01-01')).toEqual([])
    expect(monthLabel('2026-03')).toBe('Mar 2026')
    expect(monthLabel('2026-03', true)).toBe('Mar')
  })

  it('names CSV files with the inclusive dates', () => {
    expect(csvFilename('revenue', { from: '2026-01-01', to: '2027-01-01' })).toBe('owletly-revenue-20260101-20261231.csv')
  })
})

describe('FX', () => {
  it('discloses each rate as entered, and the inverted ones', () => {
    expect(fxRateLine({ from: 'BDT', to: 'USD', rate: '0.00817000', inverted: false })).toBe('1 BDT = 0.00817 USD')
    expect(fxRateLine({ from: 'AUD', to: 'USD', rate: '0.65', inverted: true })).toBe('1 AUD = 0.65 USD (from the reverse pair)')
    expect(trimRate('110.00000000')).toBe('110')
    expect(trimRate('110')).toBe('110')
  })

  it('finds the oldest rate the total depends on', () => {
    const r = (as_of: string) => ({ from: 'X', to: 'USD', rate: '1', as_of, source: 's', inverted: false })
    expect(oldestRate([r('2026-11-30'), r('2026-10-01')])?.as_of).toBe('2026-10-01')
    expect(oldestRate([])).toBeNull()
  })

  it('validates a rate like billing.set_fx_rate does', () => {
    const ok = { from_currency: 'BDT', to_currency: 'USD', rate: '0.00817', as_of: '2026-11-30', source: 'Bangladesh Bank' }
    expect(validateFXRate(ok)).toEqual({})
    expect(validateFXRate({ ...ok, to_currency: 'BDT' }).to_currency).toBeTruthy()
    expect(validateFXRate({ ...ok, from_currency: 'bdt' }).from_currency).toBeTruthy()
    expect(validateFXRate({ ...ok, rate: '0.123456789' }).rate).toBeTruthy()
    expect(validateFXRate({ ...ok, rate: '0' }).rate).toBeTruthy()
    expect(validateFXRate({ ...ok, rate: '-1' }).rate).toBeTruthy()
    expect(validateFXRate({ ...ok, as_of: '' }).as_of).toBeTruthy()
    expect(validateFXRate({ ...ok, source: ' x ' }).source).toBeTruthy()
  })

  it('reads the FX table from an action result defensively', () => {
    expect(fxRowsFromResult({ data: [{ from_currency: 'BDT', to_currency: 'USD', rate: '0.008', as_of: '2026-11-30', source: 's' }, { nope: 1 }] })).toHaveLength(1)
    expect(fxRowsFromResult(null)).toEqual([])
    expect(fxRowsFromResult({ data: 'x' })).toEqual([])
  })

  it('suggests the missing pairs into the reporting currency', () => {
    expect(missingPairs(['AUD', 'BDT', 'USD'], 'USD')).toEqual([
      { from: 'AUD', to: 'USD' },
      { from: 'BDT', to: 'USD' },
    ])
  })
})
