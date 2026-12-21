import { describe, expect, it } from 'vitest'
import type { AttemptDetail, PaymentSettings, ProviderStats } from '@owletly/sdk/modules/payments'
import { canManageBilling, canReadBilling, hasPermission } from './access'
import { bkashPatch, credentialRows } from './credentials'
import { activeFilterCount, rangeError, readFilters, toAttemptFilter, writeFilters } from './filters'
import {
  ACCOUNT_ERROR_FALLBACK,
  ACCOUNT_ERROR_TEXT,
  accountErrorText,
  modeLook,
  paymentMethodText,
  paymentStatusLook,
  providerLabel,
  reasonText,
  statusesForGroup,
  stripeAccountGone,
  stripeNeedsReconnect,
} from './labels'
import { checkRefund, moneySplit, orderCurrencies, pctText, totalsByCurrency } from './money'
import { problemMessage } from './problem'
import { buildTimeline, createdByText } from './timeline'
import { formatWhen, isoDay, zoneCity, zonedDayEnd, zonedDayStart } from './time'
import { ProblemError } from '@owletly/sdk'

const bdt = (minor: number) => ({ minor, currency: 'BDT' })

describe('labels', () => {
  it('names every status with a word, and unknown ones readably', () => {
    expect(paymentStatusLook('captured').label).toBe('Paid')
    expect(paymentStatusLook('requires_action').label).toBe('Waiting for payer')
    expect(paymentStatusLook('something_new').label).toBe('Something new')
  })
  it('marks simulator and test modes as test (no real money), live as live', () => {
    expect(modeLook('simulator')).toMatchObject({ test: true, label: 'Simulator' })
    expect(modeLook('test')).toMatchObject({ test: true, label: 'Test mode' })
    expect(modeLook('live')).toMatchObject({ test: false, label: 'Live' })
    // unknown modes are treated as not live: never claim real money by accident
    expect(modeLook(undefined).test).toBe(true)
  })
  it('expands status groups to the server comma list', () => {
    expect(statusesForGroup('paid')).toBe('captured,partially_refunded')
    expect(statusesForGroup('unpaid')).toBe('failed,expired,cancelled,voided')
    expect(statusesForGroup('nope')).toBeUndefined()
  })
  it('shows only brand, last four and expiry of a payment method', () => {
    expect(paymentMethodText({ type: 'card', brand: 'visa', last4: '4242', exp_month: 4, exp_year: 2029 })).toBe('Visa ending 4242, expires 04/29')
    expect(paymentMethodText({ type: 'bkash', last4: '0001' })).toBe('bKash ending 0001')
    expect(paymentMethodText(undefined)).toBeUndefined()
  })
  it('names providers as merchants know them and explains reasons', () => {
    expect(providerLabel('bkash')).toBe('bKash')
    expect(providerLabel('stripe')).toBe('Stripe')
    expect(reasonText('credentials_missing')).toMatch(/bKash merchant credentials/)
    expect(reasonText(undefined)).toBeUndefined()
  })
  // BUG-0481: a provider an operator override withholds reads as paused by Owletly, never as a code
  it('says a provider withheld by an operator override is paused by Owletly', () => {
    expect(reasonText('operator_override')).toMatch(/^Paused for your shop by the Owletly operations team\./)
    expect(reasonText('operator_override')).not.toMatch(/_/)
  })
  // BUG-1003: the Stripe card showed the connected account's last_error code as it is (account_other_environment)
  it('turns the Stripe account’s last_error into a sentence with the next step, never the code', () => {
    expect(accountErrorText('account_other_environment')).toMatch(/another Owletly environment.*Connect Stripe again/)
    expect(accountErrorText('account_not_merchant_owned')).toMatch(/not your own full Stripe account.*Connect Stripe again/)
    expect(accountErrorText('provider_unavailable')).toBe(ACCOUNT_ERROR_FALLBACK)
    expect(ACCOUNT_ERROR_FALLBACK).not.toMatch(/_/)
    expect(accountErrorText('')).toBeUndefined()
    expect(accountErrorText(undefined)).toBeUndefined()
  })
  // BUG-1003 (review): not_found said "Connect Stripe again", but the card has no such button for it, and Connect Stripe
  // reuses a same-mode account Stripe no longer finds, so its onboarding link fails with not_found again
  it('sends an account Stripe no longer finds to support, and never promises a button the card does not offer', () => {
    expect(accountErrorText('not_found')).toBe(
      'Stripe no longer finds this account, so Owletly cannot take card payments on it. Contact Owletly support to set up a new one.',
    )
    expect(accountErrorText('not_found')).not.toMatch(/Connect Stripe/)
    expect(stripeAccountGone({ last_error: 'not_found' })).toBe(true)
    for (const code of ['account_other_environment', 'account_not_merchant_owned', 'integration_not_configured', '']) {
      expect(stripeAccountGone({ last_error: code })).toBe(false)
    }
    expect(stripeAccountGone({ last_error: null })).toBe(false)
    expect(stripeAccountGone(undefined)).toBe(false)
    // the text names "Connect Stripe again" exactly when the card offers that button
    for (const [code, text] of Object.entries(ACCOUNT_ERROR_TEXT)) {
      expect([code, /Connect Stripe again/.test(text)]).toEqual([code, stripeNeedsReconnect({ account: { last_error: code } })])
    }
  })
  // BUG-1004: reconnect_required read "Reconnect required", and an active account with it had no connect button
  it('says what to do about an account Owletly does not charge on, and when the card must offer Connect Stripe again', () => {
    expect(reasonText('reconnect_required')).toBe('This Stripe account cannot be used for card payments here. Connect Stripe again to replace it.')
    expect(stripeNeedsReconnect({ reason: 'reconnect_required', account: { last_error: undefined } })).toBe(true)
    // the account's own last_error decides too: a switched-off provider reports disabled_for_tenant first
    expect(stripeNeedsReconnect({ reason: 'disabled_for_tenant', account: { last_error: 'account_other_environment' } })).toBe(true)
    expect(stripeNeedsReconnect({ reason: undefined, account: { last_error: 'account_not_merchant_owned' } })).toBe(true)
    // Connect Stripe reuses an account that only failed a status pull: no "again"
    expect(stripeNeedsReconnect({ reason: 'onboarding_incomplete', account: { last_error: 'not_found' } })).toBe(false)
    expect(stripeNeedsReconnect({ reason: undefined, account: undefined })).toBe(false)
  })
})

describe('checkRefund', () => {
  const refundable = bdt(49000)
  it('full refund sends no amount (everything still refundable) and previews it', () => {
    expect(checkRefund('full', '', refundable, true)).toEqual({ amount: undefined, preview: refundable })
  })
  it('partial refund parses major units into integer minor units', () => {
    expect(checkRefund('partial', '250', refundable, true).amount).toEqual(bdt(25000))
    expect(checkRefund('partial', '250.5', refundable, true).amount).toEqual(bdt(25050))
    expect(checkRefund('partial', '৳1,00', refundable, true).amount).toEqual(bdt(10000))
    expect(checkRefund('partial', '২৫০', refundable, true).amount).toEqual(bdt(25000))
    expect(checkRefund('partial', '490', refundable, true).amount).toEqual(bdt(49000))
  })
  it('refuses empty, zero, malformed, over-precise and too-large amounts', () => {
    expect(checkRefund('partial', '', refundable, true).error).toMatch(/Enter the amount/)
    expect(checkRefund('partial', '0', refundable, true).error).toMatch(/more than zero/)
    expect(checkRefund('partial', 'abc', refundable, true).error).toMatch(/like 250/)
    expect(checkRefund('partial', '1.234', refundable, true).error).toMatch(/like 250/)
    expect(checkRefund('partial', '490.01', refundable, true).error).toBe('At most ৳490 can be refunded.')
  })
  it('respects providers without partial refunds and payments with nothing left', () => {
    expect(checkRefund('partial', '10', refundable, false).error).toMatch(/only refunds the full amount/)
    expect(checkRefund('full', '', bdt(0), true).error).toMatch(/Nothing is left/)
  })
})

describe('stats', () => {
  const row = (over: Partial<ProviderStats>): ProviderStats => ({
    provider: 'bkash',
    currency: 'BDT',
    attempts: 2,
    paid: 2,
    failed: 0,
    volume: bdt(712000),
    refunded: bdt(0),
    dispute_lost: bdt(0),
    fees: bdt(10680),
    application_fees: bdt(0),
    net: bdt(701320),
    conversion_rate: 1,
    refund_rate: 0,
    ...over,
  })
  it('sums per currency and never adds currencies together', () => {
    const t = totalsByCurrency([
      row({}),
      row({ provider: 'stripe', currency: 'AUD', volume: { minor: 5900, currency: 'AUD' }, net: { minor: 5700, currency: 'AUD' }, fees: { minor: 200, currency: 'AUD' }, refunded: { minor: 0, currency: 'AUD' }, dispute_lost: { minor: 0, currency: 'AUD' }, application_fees: { minor: 0, currency: 'AUD' } }),
      row({ attempts: 1, paid: 1, volume: bdt(1000), net: bdt(985), fees: bdt(15) }),
    ])
    expect(t.map((x) => [x.currency, x.volume, x.attempts])).toEqual([
      ['BDT', 713000, 3],
      ['AUD', 5900, 2],
    ])
    expect(orderCurrencies(t, 'AUD')[0]!.currency).toBe('AUD')
  })
  it('splits the volume into kept, fees, refunds and lost disputes that add up', () => {
    const parts = moneySplit({ volume: 100000, net: 80000, fees: 2000, refunded: 15000, disputeLost: 3000 })
    expect(parts.map((p) => p.key)).toEqual(['net', 'fees', 'refunded', 'disputeLost'])
    expect(parts.reduce((n, p) => n + p.share, 0)).toBeCloseTo(1)
    expect(moneySplit({ volume: 100, net: 100, fees: 0, refunded: 0, disputeLost: 0 }).map((p) => p.key)).toEqual(['net'])
    expect(moneySplit({ volume: 0, net: 0, fees: 0, refunded: 0, disputeLost: 0 })).toEqual([])
  })
  it('formats shares', () => {
    expect(pctText(1)).toBe('100%')
    expect(pctText(0.015)).toBe('1.5%')
    expect(pctText(0.0)).toBe('0%')
    expect(pctText(Number.NaN)).toBe('—')
  })
})

describe('timeline', () => {
  const attempt = (over: Partial<AttemptDetail> = {}): AttemptDetail =>
    ({
      id: 'a1',
      number: 1,
      purpose: 'order_prepayment',
      ref_type: 'sales.order',
      ref_id: 'o1',
      provider: 'bkash',
      mode: 'simulator',
      status: 'partially_refunded',
      amount: bdt(49000),
      amount_captured: bdt(49000),
      amount_refunded: bdt(10000),
      amount_dispute_lost: bdt(0),
      amount_refundable: bdt(39000),
      application_fee: bdt(0),
      next_action: { type: 'none' },
      description: 'Order SO-1',
      return_url: '',
      late_capture: false,
      created_by: 'system:checkout-link:x (customer via checkout link)',
      created_at: '2026-12-01T10:00:00Z',
      authorised_at: '2026-12-01T10:01:00Z',
      captured_at: '2026-12-01T10:01:05Z',
      updated_at: '2026-12-01T10:05:00Z',
      version: 3,
      refunds: [
        { id: 'r1', attempt_id: 'a1', seq: 1, amount: bdt(10000), status: 'succeeded', origin: 'owletly', reason: 'Size exchange', created_at: '2026-12-01T11:00:00Z', updated_at: '2026-12-01T11:00:01Z', completed_at: '2026-12-01T11:00:01Z' },
      ],
      disputes: [],
      webhooks: [
        { id: 'w1', provider: 'bkash', event_id: 'e1', type: 'payment.succeeded', provider_type: 'x', verified: false, payload_digest: 'd', status: 'processed', process_count: 1, received_at: '2026-12-01T10:01:04Z' },
      ],
      ...over,
    }) as AttemptDetail

  it('tells the story in time order with amounts and who started it', () => {
    const t = buildTimeline(attempt())
    expect(t.map((e) => e.kind)).toEqual(['created', 'authorised', 'webhook', 'captured', 'refund'])
    expect(t[0]).toMatchObject({ title: 'Payment #1 created', detail: 'By customer via checkout link' })
    expect(t[2]!.title).toBe('bKash reported: payment succeeded')
    expect(t[2]!.detail).toMatch(/checked the payment with the provider/)
    expect(t[4]).toMatchObject({ title: 'Refunded', amount: bdt(10000), detail: 'Size exchange' })
  })
  it('flags a late capture and a closed failure with its message', () => {
    expect(buildTimeline(attempt({ late_capture: true })).find((e) => e.kind === 'captured')).toMatchObject({ tone: 'degraded', title: 'Paid after the payment was closed' })
    const failed = buildTimeline(attempt({ status: 'failed', captured_at: undefined, refunds: [], webhooks: [], finished_at: '2026-12-01T10:02:00Z', failure_message: 'Insufficient balance' }))
    expect(failed.at(-1)).toMatchObject({ kind: 'finished', title: 'Payment failed', detail: 'Insufficient balance', tone: 'down' })
  })
  it('names disputes opened and closed, and provider-made refunds', () => {
    const t = buildTimeline(
      attempt({
        refunds: [{ id: 'r2', attempt_id: 'a1', seq: 1, amount: bdt(500), status: 'succeeded', origin: 'provider', reason: '', created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' }],
        disputes: [{ id: 'd1', attempt_id: 'a1', provider: 'stripe', provider_dispute_id: 'dp_1', status: 'lost', provider_status: 'lost', reason: 'fraudulent', amount: bdt(1000), opened_at: '2026-12-03T00:00:00Z', closed_at: '2026-12-04T00:00:00Z', updated_at: '2026-12-04T00:00:00Z' }],
      }),
    )
    expect(t.map((e) => e.title)).toContain('Refunded in the bKash dashboard')
    expect(t.map((e) => e.title)).toContain('Dispute lost')
  })
  it('says the next step of a refund bKash refused, and the code of any other (BUG-0505)', () => {
    const refused = (failure_code: string) =>
      buildTimeline(
        attempt({
          refunds: [{ id: 'r3', attempt_id: 'a1', seq: 1, amount: bdt(500), status: 'failed', origin: 'owletly', reason: 'Order cancelled', failure_code, created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' }],
        }),
      ).find((e) => e.kind === 'refund')
    expect(refused('refund_window_closed')).toMatchObject({ title: 'Refund failed', tone: 'down' })
    expect(refused('refund_window_closed')!.detail).toMatch(/^Order cancelled\. bKash refunds only within 60 days.*outside Owletly/)
    expect(refused('insufficient_provider_balance')!.detail).toMatch(/collection balance is too low.*Add funds/)
    expect(refused('payment_rejected')!.detail).toBe('Order cancelled. Code payment_rejected')
  })
  it('turns actors into words', () => {
    expect(createdByText('user:01ab (Nusrat Jahan)')).toBe('By Nusrat Jahan')
    expect(createdByText('user:01ab')).toBe('By a teammate')
    expect(createdByText('system:seed')).toBe('Demo data')
    expect(createdByText('apikey:9')).toBe('By an API key')
  })
})

describe('time zones', () => {
  it('starts a day at local midnight in the workspace zone', () => {
    expect(zonedDayStart('2026-12-01', 'Asia/Dhaka')).toBe('2026-11-30T18:00:00.000Z')
    // Sydney is on daylight time (UTC+11) in December and standard time (UTC+10) in June
    expect(zonedDayStart('2026-12-01', 'Australia/Sydney')).toBe('2026-11-30T13:00:00.000Z')
    expect(zonedDayStart('2026-06-01', 'Australia/Sydney')).toBe('2026-05-31T14:00:00.000Z')
    expect(zonedDayEnd('2026-12-31', 'Asia/Dhaka')).toBe('2026-12-31T18:00:00.000Z')
    expect(zonedDayStart('not-a-day', 'Asia/Dhaka')).toBeUndefined()
  })
  it('formats in the workspace zone and names it', () => {
    expect(formatWhen('2026-11-30T19:00:00Z', 'date', 'Asia/Dhaka')).toBe('1 Dec 2026')
    expect(formatWhen('2026-11-30T19:00:00Z', 'date', 'America/New_York')).toBe('30 Nov 2026')
    expect(isoDay(new Date('2026-11-30T19:00:00Z'), 'Asia/Dhaka')).toBe('2026-12-01')
    expect(zoneCity('America/Los_Angeles')).toBe('Los Angeles')
  })
})

describe('transaction filters', () => {
  it('reads only known values from the URL and writes back only what is set', () => {
    const f = readFilters(new URLSearchParams('status=paid&provider=paypal&purpose=advance_fee&from=2026-12-01&to=yesterday'))
    expect(f).toEqual({ status: 'paid', provider: '', purpose: 'advance_fee', from: '2026-12-01', to: '' })
    expect(writeFilters(f).toString()).toBe('status=paid&purpose=advance_fee&from=2026-12-01')
    expect(activeFilterCount(f)).toBe(3)
  })
  it('builds the API filter with statuses expanded and days as zone instants', () => {
    const api = toAttemptFilter({ status: 'open', provider: 'bkash', purpose: '', from: '2026-12-01', to: '2026-12-01' }, 'Asia/Dhaka')
    expect(api).toEqual({ limit: 50, status: 'created,requires_action,authorised', provider: 'bkash', from: '2026-11-30T18:00:00.000Z', to: '2026-12-01T18:00:00.000Z' })
  })
  it('flags an end date before the start date', () => {
    expect(rangeError({ status: '', provider: '', purpose: '', from: '2026-12-02', to: '2026-12-01' })).toMatch(/before the start/)
    expect(rangeError({ status: '', provider: '', purpose: '', from: '2026-12-01', to: '2026-12-01' })).toBeUndefined()
  })
})

describe('bKash credentials', () => {
  const stored: PaymentSettings['credentials']['bkash'] = { app_key: '••••••••1234', app_secret: '', username: '', password: '', base_url: '', mode: 'test', complete: false }
  it('sends only the boxes typed in (trimmed) and a changed mode; nothing when untouched', () => {
    expect(bkashPatch({ app_key: '', app_secret: '', username: '', password: '', mode: 'test' }, stored)).toBeNull()
    expect(bkashPatch({ app_key: '', app_secret: ' s3cret ', username: 'merchant', password: '', mode: 'live' }, stored)).toEqual({
      credentials: { bkash: { app_secret: 's3cret', username: 'merchant', mode: 'live' } },
    })
  })
  it('lists the four credentials with their masked state', () => {
    expect(credentialRows(stored).map((r) => [r.key, r.masked])).toEqual([
      ['app_key', '••••••••1234'],
      ['app_secret', null],
      ['username', null],
      ['password', null],
    ])
  })
})

describe('access', () => {
  it('matches exact, wildcard and module-wide grants', () => {
    expect(hasPermission(['*'], 'payments.refund')).toBe(true)
    expect(hasPermission(['payments.*'], 'payments.refund')).toBe(true)
    expect(hasPermission(['*.read'], 'payments.read')).toBe(true)
    expect(hasPermission(['*.read'], 'payments.refund')).toBe(false)
    expect(hasPermission(undefined, 'payments.read')).toBe(false)
  })
  it('lets owner, admin and accountant read billing and only the owner change it', () => {
    expect(canReadBilling(['accountant'], ['*.read'])).toBe(true)
    expect(canReadBilling(['agent'], ['*.read'])).toBe(false)
    expect(canReadBilling(['viewer'])).toBe(false)
    expect(canManageBilling(['admin'], ['*'])).toBe(false)
    expect(canManageBilling(['owner'], ['*'])).toBe(true)
    expect(canManageBilling(['owner'])).toBe(true)
  })
})

describe('problem messages', () => {
  const p = (status: number, code: string) => new ProblemError({ type: 'x', title: 'T', status, code, detail: 'raw detail' })
  it('says payments and billing problems in words', () => {
    expect(problemMessage(p(409, 'refund_in_progress'))).toMatch(/still being processed/)
    expect(problemMessage(p(503, 'provider_disabled'))).toMatch(/switched off/)
    expect(problemMessage(p(409, 'subscription_unpaid'))).toMatch(/Pay the open invoice first/)
    expect(problemMessage(p(403, 'permission_denied'))).toMatch(/Your role cannot/)
    expect(problemMessage(ProblemError.network('network_error', 'down'))).toMatch(/Could not reach Owletly/)
    expect(problemMessage(p(422, 'other'))).toBe('raw detail')
    // BUG-0505: bKash's two refund refusals the merchant can act on
    expect(problemMessage(p(422, 'refund_window_closed'))).toMatch(/within 60 days.*outside Owletly/)
    expect(problemMessage(p(422, 'insufficient_provider_balance'))).toMatch(/collection balance is too low.*Add funds/)
  })
})
