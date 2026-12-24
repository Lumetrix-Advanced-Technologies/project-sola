import { describe, expect, it } from 'vitest'
import type { Banner, CheckoutResult, Plan, Subscription } from '@owletly/sdk/modules/billing'
import { billedBy, intervalText, limitRows } from './labels'
import { isCardSubscribed, planEffect, resultMessage } from './plan'
import { bannerDismissible, bannerKey, bannerText, bannerTone, dunningStages, periodProgress, showGlobalBanner } from './state'

const fmt = (iso: string) => iso.slice(0, 10)

const sub = (over: Partial<Subscription> = {}): Subscription => ({
  id: 's1',
  plan: 'growth',
  plan_name: 'Owletly suite: Growth',
  plan_name_bn: 'ওলেটলি স্যুট: গ্রোথ',
  status: 'active',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 499000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-11-20T18:00:00Z',
  current_period_end: '2026-12-20T18:00:00Z',
  cancel_at_period_end: false,
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team' },
  banner: { state: 'none' },
  entitlements: { plan: 'growth', status: 'active', modules: [], limits: {} },
  notifications: [],
  portal_available: false,
  provider_mode: 'simulator',
  ...over,
})

const plan = (code: string, minor: number, over: Partial<Plan> = {}): Plan => ({
  code,
  name: code === 'free' ? 'Owletly free' : `Owletly ${code}`,
  amount: { minor, currency: 'BDT' },
  interval: 'month',
  trial_days: 0,
  placeholder: false,
  current: false,
  pending: false,
  entitlements: { plan: code, status: 'active', modules: [], limits: {} },
  ...over,
})

describe('planEffect (mirrors billing.md §3.2 and §6.2)', () => {
  it('blocks plan changes while an invoice is unpaid', () => {
    for (const status of ['past_due', 'grace', 'suspended'] as const) expect(planEffect(sub({ status }), plan('scale', 1499000), fmt).kind).toBe('blocked')
  })
  it('knows the current plan, and that choosing it again drops a scheduled change or cancellation', () => {
    expect(planEffect(sub(), plan('growth', 499000), fmt).kind).toBe('current')
    expect(planEffect(sub({ pending_plan: 'closer' }), plan('growth', 499000), fmt)).toMatchObject({ kind: 'keep', action: 'Keep Owletly growth' })
    expect(planEffect(sub({ cancel_at_period_end: true }), plan('growth', 499000), fmt).text).toMatch(/cancellation is dropped/)
  })
  it('bKash: a paying workspace switches at the next cycle without paying now', () => {
    const e = planEffect(sub(), plan('scale', 1499000), fmt)
    expect(e).toMatchObject({ kind: 'scheduled', redirects: false })
    expect(e.text).toBe('Your plan changes to Owletly scale on 2026-12-20. Nothing is charged now; the next invoice is ৳14,990.')
  })
  it('bKash: a trial, free or cancelled workspace pays an invoice now on the bKash page', () => {
    for (const s of [sub({ status: 'trialing' }), sub({ status: 'cancelled' }), sub({ plan: 'free', amount: { minor: 0, currency: 'BDT' } })]) {
      const e = planEffect(s, plan('closer', 149000), fmt)
      expect(e).toMatchObject({ kind: 'pay_now', redirects: true, action: 'Pay ৳1,490 with bKash' })
    }
    expect(planEffect(sub({ status: 'trialing' }), plan('free', 0), fmt).kind).toBe('free_now')
  })
  it('Stripe: paid plans go to Stripe Checkout; moving a card subscription to free ends it at the period end', () => {
    const s = sub({ rail: 'stripe', collection: 'provider_managed', currency: 'AUD', amount: { minor: 5900, currency: 'AUD' } })
    const aud = (code: string, minor: number) => plan(code, minor, { amount: { minor, currency: 'AUD' } })
    expect(planEffect(s, aud('scale', 17900), fmt)).toMatchObject({ kind: 'stripe', redirects: true, action: 'Continue to Stripe' })
    expect(planEffect(s, aud('scale', 17900), fmt).text).toMatch(/starts when your paid period ends on 2026-12-20/)
    expect(planEffect(sub({ rail: 'stripe', status: 'trialing', trial_end: '2026-12-10T00:00:00Z' }), aud('growth', 5900), fmt).text).toMatch(/charged when the trial ends on 2026-12-10/)
    expect(planEffect(s, aud('free', 0), fmt).kind).toBe('stripe_cancel')
    expect(planEffect(sub({ rail: 'stripe', status: 'trialing' }), aud('free', 0), fmt).kind).toBe('free_now')
    // a card trial that already went through Stripe Checkout is subscribed: its plan is current, not for sale again
    const subscribed = sub({ rail: 'stripe', status: 'trialing', trial_end: '2026-12-16T00:00:00Z', next_invoice: { date: '2026-12-16T00:00:00Z', plan: 'growth', amount: { minor: 5900, currency: 'AUD' } } })
    expect(planEffect(subscribed, aud('growth', 5900), fmt).kind).toBe('current')
    expect(planEffect(sub({ rail: 'stripe', status: 'trialing', next_invoice: undefined }), aud('growth', 5900), fmt).kind).toBe('stripe')
    expect(isCardSubscribed(subscribed)).toBe(true)
    expect(isCardSubscribed({ ...subscribed, rail: 'bkash' })).toBe(false)
    // BUG-0462: the server's flag wins over the next charge (a card trial whose plan is cancelled has none, yet keeping
    // the plan only drops the cancellation)
    const cancelled = { ...subscribed, next_invoice: undefined, cancel_at_period_end: true, has_provider_subscription: true }
    expect(isCardSubscribed(cancelled)).toBe(true)
    expect(planEffect(cancelled, aud('growth', 5900), fmt).kind).toBe('keep')
    expect(isCardSubscribed({ ...subscribed, has_provider_subscription: false })).toBe(false)
  })
  it('says what happened after a change that stayed in the console', () => {
    const r = (s: Partial<Subscription>, scheduled = false): CheckoutResult => ({ subscription: sub(s), next_action: { type: 'none' }, scheduled })
    const names = (c: string) => (c === 'scale' ? 'Owletly scale' : c)
    expect(resultMessage(r({ pending_plan: 'scale' }, true), names, fmt)).toBe('Owletly scale starts on 2026-12-20.')
    expect(resultMessage(r({ cancel_at_period_end: true }), names, fmt)).toBe('Your plan ends on 2026-12-20.')
    expect(resultMessage(r({}), names, fmt)).toBe('You are on Owletly suite: Growth.')
  })
})

describe('global banner', () => {
  const b = (over: Partial<Banner>): Banner => ({ state: 'past_due', severity: 'warning', invoice_id: 'i1', ...over })
  const never = () => false
  it('shows trial ending, due, overdue, final notice and suspended everywhere except the billing pages', () => {
    for (const state of ['trial_ending', 'invoice_due', 'past_due', 'grace', 'suspended'] as const) expect(showGlobalBanner(b({ state }), '/sales', never)).toBe(true)
    for (const state of ['none', 'trial', 'cancel_scheduled', 'cancelled'] as const) expect(showGlobalBanner(b({ state }), '/sales', never)).toBe(false)
    expect(showGlobalBanner(b({}), '/billing', never)).toBe(false)
    expect(showGlobalBanner(b({}), '/billing/invoices/1', never)).toBe(false)
    expect(showGlobalBanner(b({}), '/billingx', never)).toBe(true)
    expect(showGlobalBanner(undefined, '/', never)).toBe(false)
  })
  it('lets people hide warnings for the session, never the final notice or a suspension', () => {
    const hidden = (key: string) => key === bannerKey(b({}))
    expect(showGlobalBanner(b({}), '/', hidden)).toBe(false)
    // a new invoice brings it back
    expect(showGlobalBanner(b({ invoice_id: 'i2' }), '/', hidden)).toBe(true)
    expect(bannerDismissible(b({ state: 'grace' }))).toBe(false)
    expect(bannerDismissible(b({ state: 'invoice_due', severity: 'critical' }))).toBe(false)
    const hideAll = () => true
    expect(showGlobalBanner(b({ state: 'suspended', severity: 'critical' }), '/', hideAll)).toBe(true)
  })
  it('picks a tone and falls back to its own sentence when the server sends none', () => {
    expect(bannerTone(b({ state: 'grace', severity: 'warning' }))).toBe('down')
    expect(bannerTone(b({ state: 'past_due', severity: undefined }))).toBe('degraded')
    expect(bannerTone(b({ state: 'trial_ending', severity: 'info' }))).toBe('info')
    expect(bannerText(b({ message: 'Server says' }), fmt)).toBe('Server says')
    // dated sentences are ours, so the date is in the workspace's zone (the server formats in UTC)
    expect(bannerText(b({ state: 'trial', message: 'You are trying growth until 15 Dec 2026.', trial_end: '2026-12-15T14:14:39Z' }), fmt)).toBe('Your free trial runs until 2026-12-15. Choose a plan any time to keep going after it.')
    expect(bannerText(b({ state: 'trial', message: 'Server trial text' }), fmt)).toBe('Server trial text')
    expect(bannerText(b({ state: 'grace', suspend_at: '2026-12-12T00:00:00Z' }), fmt)).toBe(
      'Final notice: the workspace will be suspended on 2026-12-12 unless the invoice is paid.',
    )
    expect(bannerText(b({ state: 'trial_ending', trial_end: '2026-12-05T00:00:00Z' }), fmt)).toMatch(/ends on 2026-12-05/)
  })
})

describe('dunning track', () => {
  it('places an unpaid workspace between due and suspended', () => {
    const s = sub({
      status: 'past_due',
      past_due_since: '2026-11-21T18:00:00Z',
      suspend_at: '2026-12-04T18:00:00Z',
      banner: { state: 'past_due', due_at: '2026-11-20T18:00:00Z' },
    })
    const st = dunningStages(s)!
    expect(st.map((x) => [x.key, x.state])).toEqual([
      ['due', 'done'],
      ['overdue', 'current'],
      ['final', 'next'],
      ['suspended', 'next'],
    ])
    expect(st[0]!.at).toBe('2026-11-20T18:00:00Z')
    expect(st[3]!.at).toBe('2026-12-04T18:00:00Z')
    expect(dunningStages(sub({ banner: { state: 'suspended' } }))!.at(-1)!.state).toBe('current')
    expect(dunningStages(sub())).toBeNull()
  })
})

describe('period', () => {
  it('measures the period elapsed and the days left', () => {
    const p = periodProgress('2026-11-20T18:00:00Z', '2026-12-20T18:00:00Z', Date.parse('2026-12-05T18:00:00Z'))!
    expect(p.elapsed).toBeCloseTo(0.5)
    expect(p.daysLeft).toBe(15)
    expect(periodProgress('2026-11-20T18:00:00Z', '2026-12-20T18:00:00Z', Date.parse('2027-01-01T00:00:00Z'))).toEqual({ elapsed: 1, daysLeft: 0 })
    expect(periodProgress(undefined, '2026-12-20T18:00:00Z', 0)).toBeNull()
    expect(periodProgress('2026-12-20T18:00:00Z', '2026-11-20T18:00:00Z', 0)).toBeNull()
  })
})

describe('labels', () => {
  it('reads missing limits as unlimited, in a fixed order', () => {
    expect(limitRows({ seats: 5, shield_checks: 1000 }).map((r) => [r.key, r.value])).toEqual([
      ['seats', 5],
      ['orders_per_month', null],
      ['ai_conversations', null],
      ['shield_checks', 1000],
      ['locations', null],
    ])
    expect(limitRows({ seats: 1, ai_conversations: 100 }).map((r) => r.unit)).toEqual(['team seat', 'orders a month', 'AI conversations a month', 'order risk checks a month', 'branches and warehouses'])
    expect(limitRows({ locations: 1 }).at(-1)).toEqual({ key: 'locations', label: 'Branches and warehouses', value: 1, unit: 'branch or warehouse' })
  })
  it('shows POS outlets only when the plan sets them (track B9)', () => {
    expect(limitRows({ seats: 3 }).map((r) => r.key)).not.toContain('pos_outlets')
    expect(limitRows({ locations: 3, pos_outlets: 1 }).at(-1)).toEqual({ key: 'pos_outlets', label: 'POS outlets', value: 1, unit: 'POS outlet' })
    expect(limitRows({ pos_outlets: 4 }).at(-1)?.unit).toBe('POS outlets')
  })
  it('prints the legal issuer line from the setting, and the interval', () => {
    expect(billedBy('Lumetrix · Owletly team')).toBe('Billed by Lumetrix · Owletly team')
    expect(billedBy('Lumetrix · Owletly team')).toBe('Billed by Lumetrix · Owletly team')
    expect(billedBy('  ')).toBeUndefined()
    expect(intervalText('month')).toBe('a month')
    expect(intervalText('year', 2)).toBe('every 2 years')
  })
})
