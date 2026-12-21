import { describe, expect, it } from 'vitest'
import type { CardContingency } from '@owletly/sdk/modules/billing'
import { cardFacts, cardOffered, cardPriceText, cardProblemText, cardUnavailableText, firstCharge, planCardPrice } from './card'

const base: CardContingency = {
  offered: true,
  active: false,
  provider: 'stripe',
  label: 'Card (Visa / Mastercard)',
  label_bn: 'কার্ড (ভিসা / মাস্টারকার্ড)',
  currency: 'USD',
  issuer: 'Lumetrix · Owletly team',
  holder: 'lumetrix',
  ready: true,
  mode: 'simulator',
  notice: '',
  notice_bn: '',
}
const fmt = (iso: string) => iso.slice(0, 10)
const amount = (minor: number) => ({ minor, currency: 'BDT' })

describe('the card option', () => {
  it('is offered only when billing offers it, the team’s Stripe is ready and the workspace is not already on it', () => {
    expect(cardOffered({ card_contingency: base })).toBe(true)
    expect(cardOffered({ card_contingency: { ...base, ready: false } })).toBe(false)
    expect(cardOffered({ card_contingency: { ...base, active: true } })).toBe(false)
    expect(cardOffered({ card_contingency: { ...base, offered: false, reason: 'contingency_off' } })).toBe(false)
    expect(cardOffered({})).toBe(false)
    expect(cardOffered(undefined)).toBe(false)
  })

  it('prices plans in the card currency and skips free ones', () => {
    const card = { provider: 'stripe' as const, amount: { minor: 2900, currency: 'USD' }, interval: 'month' as const, placeholder: false, tax_inclusive: false, issuer: 'Lumetrix · Owletly team' }
    expect(planCardPrice({ card })).toBe(card)
    expect(planCardPrice({ card: { ...card, amount: { minor: 0, currency: 'USD' } } })).toBeUndefined()
    expect(planCardPrice({})).toBeUndefined()
    expect(cardPriceText(card)).toBe('US$29 a month')
    expect(cardPriceText({ ...card, interval: 'year', amount: { minor: 29000, currency: 'USD' } })).toBe('US$290 a year')
  })

  it('says why it cannot be used', () => {
    expect(cardUnavailableText({ ...base, ready: false, reason: 'credentials_missing' })).toMatch(/not set up yet/)
    expect(cardUnavailableText({ ...base, offered: false, reason: 'counsel_not_cleared' })).toMatch(/closed right now/)
    expect(cardUnavailableText(base)).toBeNull()
    expect(cardUnavailableText({ ...base, active: true })).toBeNull()
  })

  it('names who bills, and the other issuer only when the card rail’s differs (B-01: one public issuer today)', () => {
    expect(cardFacts(base, 'Lumetrix · Owletly team')[0]).toEqual({ label: 'Billed by', value: 'Lumetrix · Owletly team' })
    expect(cardFacts(base, 'Owletly Bangladesh licensee')[0]).toEqual({ label: 'Billed by', value: 'Lumetrix · Owletly team, instead of Owletly Bangladesh licensee' })
    expect(cardFacts(base).map((f) => f.value)).toEqual(['Lumetrix · Owletly team', 'USD', 'Automatic, on your card', 'Stay with Stripe, never reach Owletly'])
  })
})

describe('when the card is first charged (mirrors billing’s card checkout)', () => {
  it('a trial keeps its remaining days', () => {
    expect(firstCharge({ status: 'trialing', trial_end: '2026-12-10T00:00:00Z', amount: amount(0), current_period_end: undefined, open_invoice: undefined }, fmt)).toMatchObject({ when: 'trial_end' })
  })
  it('a paid-up wallet period runs out first', () => {
    expect(firstCharge({ status: 'active', amount: amount(499000), current_period_end: '2026-12-20T18:00:00Z', open_invoice: undefined }, fmt)).toEqual({
      when: 'period_end',
      text: 'The period you paid by wallet runs out first: the card is first charged on 2026-12-20.',
    })
  })
  it('an overdue invoice is replaced and the card is charged now', () => {
    const r = firstCharge({ status: 'past_due', amount: amount(499000), current_period_end: '2026-12-20T18:00:00Z', open_invoice: { kind: 'renewal', number: 'OWL-BD-2026-000004' } as never }, fmt)
    expect(r.when).toBe('now')
    expect(r.text).toMatch(/OWL-BD-2026-000004 is replaced by the card subscription/)
    // an open renewal on an active subscription is charged now too (billing: openRenewal)
    expect(firstCharge({ status: 'active', amount: amount(499000), current_period_end: '2026-12-20T18:00:00Z', open_invoice: { kind: 'renewal', number: 'X' } as never }, fmt).when).toBe('now')
  })
  it('turns problem codes into the next step', () => {
    expect(cardProblemText('tax_review_required')).toMatch(/BIN/)
    expect(cardProblemText('card_contingency_off')).toMatch(/closed/)
    expect(cardProblemText('something_else')).toBeNull()
  })
})
