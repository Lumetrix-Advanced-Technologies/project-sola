import { describe, expect, it } from 'vitest'
import type { Catalog, Subscription } from '@owletly/sdk/modules/billing'
import { extraSeatPrice, heldExtraSeats, holdsBoughtTiers, intervalLocked, itemName, linesBuyTiers, tierChange, tierSaleBlock } from './tiers'

const base = {
  id: 's1',
  plan: 'trial',
  plan_name: 'Free trial',
  status: 'trialing',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 0, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-12-01T00:00:00Z',
  current_period_end: '2027-01-01T00:00:00Z',
  cancel_at_period_end: false,
} as unknown as Subscription

const sub = (over: Partial<Subscription> = {}): Subscription => ({ ...base, ...over }) as Subscription

const bought = sub({
  plan: 'modules',
  plan_name: 'Modules',
  status: 'active',
  amount: { minor: 167000, currency: 'BDT' },
  items: [
    { code: 'tier_keeper', status: 'active', unit_amount_minor: 129000, currency: 'BDT', source: 'checkout', added_at: '' },
    { code: 'tier_extra_seat', status: 'active', unit_amount_minor: 38000, currency: 'BDT', source: 'checkout', added_at: '', quantity: 2 },
  ],
})

const fmt = (iso: string) => iso.slice(0, 10)
const money = (minor: number) => `Tk ${(minor / 100).toLocaleString('en-US')}`
const q = (price: number, interval: 'month' | 'year' = 'month') => ({ price_minor: price, total_minor: price, interval })

describe('bought plans on the subscription', () => {
  it('tells bought tiers from v1 modules and reads the extra seats', () => {
    expect(holdsBoughtTiers(bought)).toBe(true)
    expect(heldExtraSeats(bought)).toBe(2)
    expect(holdsBoughtTiers(sub({ plan: 'modules', items: [{ code: 'base', status: 'active', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '' }] }))).toBe(false)
    expect(heldExtraSeats(sub())).toBe(0)
    // a seat item that already ended is not held
    expect(heldExtraSeats(sub({ items: [{ code: 'tier_extra_seat', status: 'scheduled', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '', quantity: 3 }] }))).toBe(0)
  })

  it('locks monthly or yearly only while bought plans run', () => {
    expect(intervalLocked(bought)).toBe(true)
    expect(intervalLocked({ ...bought, cancel_at_period_end: true })).toBe(false)
    expect(intervalLocked(sub())).toBe(false)
  })
})

describe('tierSaleBlock', () => {
  it('the alpha is managed, an unapproved catalogue is not on sale, an unpaid workspace pays first', () => {
    expect(tierSaleBlock(sub({ plan: 'alpha', status: 'active' }), 'approved')).toBe('managed')
    expect(tierSaleBlock(sub(), 'proposal')).toBe('not_on_sale')
    expect(tierSaleBlock(sub(), undefined)).toBe('not_on_sale')
    expect(tierSaleBlock(sub({ status: 'past_due' }), 'approved')).toBe('unpaid')
    expect(tierSaleBlock(sub(), 'approved')).toBeNull()
  })
})

describe('tierChange: what choosing a selection does, as the server does it', () => {
  it('nothing changed', () => {
    expect(tierChange({ sub: sub(), quote: q(129000), changed: false, fmt, money })).toMatchObject({ kind: 'none', pays: false, action: 'No changes yet' })
  })

  it('a trial buys: an invoice paid by bKash or Nagad, the plans start once paid', () => {
    const c = tierChange({ sub: sub(), quote: q(129000), changed: true, fmt, money })
    expect(c).toMatchObject({ kind: 'purchase', pays: true, action: 'Pay Tk 1,290 and start' })
    expect(c.lines.map((l) => l.text)).toEqual([
      'You pay Tk 1,290 now with bKash or Nagad.',
      'Your plans and their tokens start as soon as the payment is confirmed.',
      'Then Tk 1,290 a month: an invoice each period, paid by bKash or Nagad.',
    ])
  })

  it('on the card rail the purchase is a Stripe payment, renewed on the card', () => {
    const c = tierChange({ sub: sub({ rail: 'stripe', currency: 'USD' }), quote: q(6900, 'year'), changed: true, fmt, money })
    expect(c.lines[0]!.text).toBe('You pay Tk 69 by card on Stripe’s secure page.')
    expect(c.lines[2]!.text).toBe('Then Tk 69 a year, charged to the card when the period renews.')
  })

  it('nothing to pay (Pay as you go only, the pilot before charging) starts at once', () => {
    expect(tierChange({ sub: sub(), quote: q(0), changed: true, fmt, money })).toMatchObject({ kind: 'immediate', pays: false, action: 'Start these plans' })
  })

  it('bought plans: a dearer selection upgrades now with the prorated difference, a cheaper one waits for the renewal', () => {
    const up = tierChange({ sub: bought, quote: q(337000), current: { price_minor: 167000 }, changed: true, fmt, money })
    expect(up).toMatchObject({ kind: 'upgrade', pays: true, action: 'Upgrade and pay the difference' })
    expect(up.lines.at(-1)!.text).toBe('From 2027-01-01: Tk 3,370 a month.')
    const down = tierChange({ sub: bought, quote: q(129000), current: { price_minor: 167000 }, changed: true, fmt, money })
    expect(down).toMatchObject({ kind: 'scheduled', pays: false, action: 'Switch at the next renewal' })
    expect(down.lines[0]!.text).toBe('Your current plans keep running until 2027-01-01, as paid; the new ones start then at Tk 1,290 a month.')
    // the same price waits too
    expect(tierChange({ sub: bought, quote: q(167000), current: { price_minor: 167000 }, changed: true, fmt, money }).kind).toBe('scheduled')
  })

  it('a paid module selection or a paid ladder plan moves at the end of its paid period', () => {
    const modules = sub({ plan: 'modules', status: 'active', amount: { minor: 149000, currency: 'BDT' }, items: [{ code: 'base', status: 'active', unit_amount_minor: 149000, currency: 'BDT', source: 'checkout', added_at: '' }] })
    expect(tierChange({ sub: modules, quote: q(129000), changed: true, fmt, money }).lines[0]!.text).toBe(
      'Your modules keep running until 2027-01-01, as paid; these plans start then at Tk 1,290 a month.',
    )
    const ladder = sub({ plan: 'growth', plan_name: 'Growth', status: 'active', amount: { minor: 499000, currency: 'BDT' } })
    const c = tierChange({ sub: ladder, quote: q(129000), changed: true, fmt, money })
    expect(c).toMatchObject({ kind: 'scheduled', pays: false })
    expect(c.lines[0]!.text).toBe('Your Growth plan keeps running until 2027-01-01, as paid; these plans start then at Tk 1,290 a month.')
  })
})

describe('names and prices', () => {
  const catalog = {
    modules: [{ code: 'shield', name: 'owlERP Shield' }],
    products: [{ code: 'keeper', name: 'owlKEEPER', availability: 'available', tiers: [{ code: 'keeper', name: 'Keeper' }] }],
  } as unknown as Catalog

  it('names a tier item by product and tier, extra seats by count, a module by the catalogue', () => {
    expect(itemName('tier_keeper', catalog)).toBe('owlKEEPER · Keeper')
    expect(itemName('tier_extra_seat', catalog, 3)).toBe('Extra seats × 3')
    expect(itemName('tier_extra_seat', catalog)).toBe('Extra seat')
    expect(itemName('shield', catalog)).toBe('owlERP Shield')
    expect(itemName('tier_unknown', catalog, 1, (c) => `?${c}`)).toBe('?unknown')
  })

  it('knows an invoice that buys plans and the price of one extra seat', () => {
    expect(linesBuyTiers([{ code: 'tier_keeper' }])).toBe(true)
    expect(linesBuyTiers([{ code: 'base' }, {}])).toBe(false)
    const lines = [{ code: 'extra_seat', name: 'Extra seat', suite: 'seats', kind: 'add_on', reason: 'selected', list_minor: 38000, amount_minor: 38000 }] as const
    expect(extraSeatPrice({ lines: [...lines] }, 2)).toBe(19000)
    expect(extraSeatPrice({ lines: [{ ...lines[0], code: 'tier_extra_seat', quantity: 4, list_minor: 76000 }] }, 9)).toBe(19000)
    expect(extraSeatPrice({ lines: [] }, 2)).toBeUndefined()
  })
})
