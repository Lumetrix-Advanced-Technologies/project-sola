import { describe, expect, it } from 'vitest'
import type { NextAction, PublicOnlinePayment } from '@owletly/sdk/modules/checkout'
import { parseRoute, appPathOf } from '../lib/route'
import { SIM_COPY, outcomeOfStatus, providerName, safeReturnUrl } from '../sim/copy'
import {
  failureKeyOf,
  isOnlineChoice,
  isTestMode,
  methodOfProvider,
  onlineChoicesOf,
  onlineViewOf,
  payPageKey,
  paymentReturnOf,
  withoutPaymentReturn,
} from './online'
import { STATUS_COPY } from './statusCopy'

const pay = (over: Partial<PublicOnlinePayment> = {}): PublicOnlinePayment => ({
  state: 'awaiting_payment',
  provider: 'bkash',
  method: 'bkash',
  mode: 'simulator',
  amount_minor: 145000,
  currency: 'BDT',
  attempts: 1,
  can_retry: false,
  cod_available: false,
  ...over,
})
const act = (type: NextAction['type'], over: Partial<NextAction> = {}): NextAction => ({ type, ...over })

describe('online payment choices', () => {
  it('recognises the pay-now choices only', () => {
    expect(isOnlineChoice('online:bkash')).toBe(true)
    expect(isOnlineChoice('online:stripe')).toBe(true)
    expect(isOnlineChoice('cod')).toBe(false)
    expect(isOnlineChoice('bkash')).toBe(false) // legacy advance-fee wallet, paid after the order
    expect(isOnlineChoice(undefined)).toBe(false)
  })
  it('names the method a provider stands for', () => {
    expect(methodOfProvider('stripe')).toBe('card')
    expect(methodOfProvider('bkash')).toBe('bkash')
    expect(methodOfProvider('stripe', 'card')).toBe('card')
    expect(methodOfProvider(undefined)).toBe('')
  })
  it('treats simulator and test mode as no real money', () => {
    expect(isTestMode('simulator')).toBe(true)
    expect(isTestMode('test')).toBe(true)
    expect(isTestMode('live')).toBe(false)
    expect(isTestMode(undefined)).toBe(false)
  })
})

describe('the payments return marker', () => {
  it('folds attempt statuses into what to tell the shopper meanwhile', () => {
    expect(paymentReturnOf('?status=captured&payment_attempt=a1')).toEqual({ hint: 'paid', attempt: 'a1' })
    expect(paymentReturnOf('?status=authorised&payment_attempt=a1')?.hint).toBe('paid')
    expect(paymentReturnOf('?status=failed&payment_attempt=a1')?.hint).toBe('failed')
    expect(paymentReturnOf('?status=cancelled&payment_attempt=a1')?.hint).toBe('failed')
    expect(paymentReturnOf('?status=requires_action&payment_attempt=a1')?.hint).toBe('pending')
  })
  it('ignores anything that is not a payments return', () => {
    expect(paymentReturnOf('')).toBeNull()
    expect(paymentReturnOf('?status=captured')).toBeNull()
    expect(paymentReturnOf('?payment=paid')).toBeNull() // shield's advance-fee marker
  })
  it('is removed from the address bar, keeping everything else', () => {
    expect(withoutPaymentReturn('http://x/o/T0k?status=captured&payment_attempt=a1')).toBe('/o/T0k')
    expect(withoutPaymentReturn('http://x/o/T0k?lang=bn&status=failed&payment_attempt=a1#top')).toBe('/o/T0k?lang=bn#top')
  })
})

describe('what the status page shows for a pay-first order', () => {
  const back = { hint: 'paid' as const, attempt: 'a1' }
  it('sends the shopper to pay while an attempt is open', () => {
    expect(onlineViewOf({ next_action: act('pay_online'), payment: pay() }, act('pay_online', { payment_url: 'http://x/pay/sim/sim_1.2' }), null, false)).toBe('pay')
  })
  it('holds the pay button back right after a return, until the order moves or the marker goes stale', () => {
    const a = act('pay_online', { payment_url: 'http://x/pay/sim/sim_1.2' })
    expect(onlineViewOf({ next_action: a, payment: pay() }, a, back, true)).toBe('checking')
    expect(onlineViewOf({ next_action: a, payment: pay() }, a, { hint: 'failed', attempt: 'a1' }, true)).toBe('checking')
    expect(onlineViewOf({ next_action: a, payment: pay() }, a, back, false)).toBe('pay')
    // the provider page was left without an answer: nothing to wait for
    expect(onlineViewOf({ next_action: a, payment: pay() }, a, { hint: 'pending', attempt: 'a1' }, true)).toBe('pay')
  })
  it('waits when the attempt has no page yet', () => {
    expect(onlineViewOf({ next_action: act('pay_online'), payment: pay() }, act('pay_online'), null, false)).toBe('checking')
  })
  it('follows the server once it has decided', () => {
    expect(onlineViewOf({ next_action: act('paid'), payment: pay({ state: 'paid' }) }, act('paid'), back, true)).toBe('paid')
    expect(onlineViewOf({ next_action: act('payment_failed'), payment: pay({ state: 'failed' }) }, act('payment_failed'), back, true)).toBe('failed')
    expect(onlineViewOf({ next_action: act('none'), payment: pay({ state: 'needs_review' }) }, act('none'), null, false)).toBe('review')
  })
  it('stays out of the way for cash on delivery and ordinary orders', () => {
    expect(onlineViewOf({ next_action: act('none'), payment: pay({ state: 'cod_fallback' }) }, act('none'), null, false)).toBeNull()
    expect(onlineViewOf({ next_action: act('await_call'), payment: undefined }, act('await_call'), null, false)).toBeNull()
    expect(onlineViewOf(undefined, undefined, null, false)).toBeNull()
  })
})

// BUG-0456: the cash-on-delivery button showed only after a failure, although the server offers the fallback (and
// POST …/cod cancels the open attempt) while the shopper is still on the pay view. OnlinePay renders exactly these
// buttons (OnlinePay.test.ts renders the component itself).
describe('the buttons each view renders', () => {
  const url = 'http://x/pay/sim/sim_1.2'
  it('offers cash on delivery beside the pay button while an attempt is open', () => {
    const a = act('pay_online', { payment_url: url, cod_available: true })
    const p = pay({ cod_available: true })
    expect(onlineViewOf({ next_action: a, payment: p }, a, null, false)).toBe('pay')
    expect(onlineChoicesOf('pay', a, p)).toEqual({ panel: 'pay', retry: false, cod: true })
  })
  it('hides it where the shop does not take cash on delivery (the false flag is omitted from next_action)', () => {
    const open = act('pay_online', { payment_url: url })
    expect(onlineChoicesOf('pay', open, pay())).toEqual({ panel: 'pay', retry: false, cod: false })
    expect(onlineChoicesOf('pay', open, undefined)).toEqual({ panel: 'pay', retry: false, cod: false })
  })
  it('renders no button while checking, once paid or under review, whatever the flags say', () => {
    const a = act('pay_online', { payment_url: url, cod_available: true, can_retry: true })
    const p = pay({ cod_available: true, can_retry: true })
    for (const view of ['checking', 'paid', 'review', null] as const) {
      expect(onlineChoicesOf(view, a, p)).toEqual({ panel: null, retry: false, cod: false })
    }
  })
  it('offers a retry and cash on delivery after a failure, each as the server says', () => {
    const failed = act('payment_failed', { can_retry: true, cod_available: true })
    expect(onlineChoicesOf('failed', failed, pay({ state: 'failed', can_retry: true, cod_available: true }))).toEqual({
      panel: 'failed',
      retry: true,
      cod: true,
    })
    expect(onlineChoicesOf('failed', act('payment_failed', { can_retry: true }), pay({ state: 'failed', can_retry: true }))).toEqual({
      panel: 'failed',
      retry: true,
      cod: false,
    })
    expect(onlineChoicesOf('failed', act('payment_failed'), pay({ state: 'failed' }))).toEqual({ panel: 'failed', retry: false, cod: false })
  })
  it('gives a pay view without a link the failure’s ways forward', () => {
    expect(onlineChoicesOf('pay', act('pay_online', { cod_available: true }), pay({ cod_available: true }))).toEqual({
      panel: 'failed',
      retry: false,
      cod: true,
    })
  })
})

describe('failure codes', () => {
  it('maps provider and checkout codes to one sentence each', () => {
    expect(failureKeyOf('card_declined')).toBe('declined')
    expect(failureKeyOf('insufficient_balance')).toBe('balance')
    expect(failureKeyOf('payment_expired')).toBe('expired')
    expect(failureKeyOf('customer_cancelled')).toBe('cancelled')
    expect(failureKeyOf('payments_unavailable')).toBe('unavailable')
    expect(failureKeyOf('something_new')).toBe('generic')
    expect(failureKeyOf(undefined)).toBe('generic')
  })
})

describe('the simulator TEST page', () => {
  it('has its own route, and issued simulator links stay in the app', () => {
    const tok = 'sim_eyJwIjoiYmthc2gifQ.AbC-d_9'
    expect(parseRoute(`/pay/sim/${tok}`)).toEqual({ name: 'sim', token: tok })
    expect(appPathOf(`http://localhost:5175/pay/sim/${tok}`)).toBe(`/pay/sim/${tok}`)
    expect(parseRoute('/pay/sim/')).toEqual({ name: 'none' })
    expect(parseRoute('/pay/sim/.hidden')).toEqual({ name: 'none' })
    expect(parseRoute('/pay/sim/a/b')).toEqual({ name: 'none' })
    expect(parseRoute('/o/has.dot')).toEqual({ name: 'none' }) // dots only on the simulator route
  })
  it('only sends the payer back to http(s) URLs', () => {
    expect(safeReturnUrl('http://localhost:8080/public/v1/payments/return/rt_1?paymentID=x')).toBe('http://localhost:8080/public/v1/payments/return/rt_1?paymentID=x')
    expect(safeReturnUrl('javascript:alert(1)')).toBeNull()
    expect(safeReturnUrl('/relative')).toBeNull()
    expect(safeReturnUrl('')).toBeNull()
  })
  it('reads the outcome of a session that finished earlier', () => {
    expect(outcomeOfStatus('captured')).toBe('approve')
    expect(outcomeOfStatus('enabled')).toBe('approve')
    expect(outcomeOfStatus('failed')).toBe('other')
  })
  it('names providers in plain text only and says TEST in both languages', () => {
    expect(providerName('bkash')).toBe('bKash')
    expect(providerName('stripe')).toBe('Stripe')
    for (const t of Object.values(SIM_COPY)) {
      expect(t.lede.length).toBeGreaterThan(20)
      expect(t.title.payment).toMatch(/Test|টেস্ট/)
    }
    expect(SIM_COPY.en.tape).toMatch(/TEST/)
    expect(SIM_COPY.en.tape).toMatch(/SIMULATOR/)
  })
})

describe('the Bangladesh card contingency (SSLCommerz, the shop’s own store)', () => {
  it('is a card choice, paid now', () => {
    expect(isOnlineChoice('online:sslcommerz')).toBe(true)
    expect(methodOfProvider('sslcommerz')).toBe('card')
    expect(methodOfProvider('sslcommerz', 'card')).toBe('card')
  })
  it('says on the pay button that the shop is paid directly, naming neither Owletly nor Owletly (D-587)', () => {
    expect(payPageKey('sslcommerz', 'card')).toBe('sslcommerz')
    expect(payPageKey('stripe', 'card')).toBe('card')
    expect(payPageKey('bkash', undefined)).toBe('bkash')
    expect(payPageKey('nagad', 'nagad')).toBe('other') // never a shopper's wallet (founders 2026-12-07)
    expect(payPageKey('somethingnew', undefined)).toBe('other')
    for (const t of Object.values(STATUS_COPY)) {
      expect(t.online.leaving.sslcommerz).toMatch(/SSLCommerz/)
      expect(t.online.leaving.sslcommerz).not.toMatch(/owletly/i)
      expect(t.online.leaving.sslcommerz).toMatch(/this page|এই পেজ/)
      expect(t.online.payWith.sslcommerz?.('৳1,450')).toContain('৳1,450')
      expect(t.online.failed.amount).toBeTruthy()
    }
    expect(STATUS_COPY.en.online.leaving.sslcommerz).toMatch(/pay the shop directly/)
  })
  it('explains an amount SSLCommerz does not take (10 – 500,000 BDT)', () => {
    expect(failureKeyOf('amount_out_of_range')).toBe('amount')
  })
  it('names SSLCommerz in plain text on the TEST page', () => {
    expect(providerName('sslcommerz')).toBe('SSLCommerz')
    expect(SIM_COPY.en.title.invoice).toMatch(/Test/)
    expect(SIM_COPY.bn.title.invoice).toMatch(/টেস্ট/)
  })
})
