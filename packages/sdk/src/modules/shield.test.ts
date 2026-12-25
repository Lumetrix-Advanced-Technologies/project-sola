import { describe, expect, expectTypeOf, it, vi } from 'vitest'
import { createClient } from '../client'
import { calibrationVerdict, shield } from './shield'
import type { AdvancePayment, AdvanceProvider, AdvanceView, CalibrationView, Evidence, PayStart, ReasonCode } from './shield'

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })

/**
 * The advance fee's provider is whatever usable payments provider the workspace has (shield lists them with no country
 * filter): '' on the payments rail until the shopper chooses, `sslcommerz` for the Bangladesh card contingency, `stripe`
 * outside Bangladesh. These cases compile without casts; the SDK's typecheck covers this file.
 */
describe('advance-fee providers', () => {
  // BUG-1053: AdvanceProvider was modelled on the Bangladesh rails only, so an Australian workspace's 'stripe' did not type
  it('types any payments provider the server lists, stripe included', async () => {
    const view: Pick<AdvanceView, 'providers' | 'provider' | 'provider_options'> = {
      providers: ['stripe'],
      provider: 'stripe',
      provider_options: [{ name: 'stripe', label: 'card', label_bn: 'কার্ড', refund_mode: 'api' }],
    }
    expectTypeOf<'stripe'>().toExtend<AdvanceProvider>()
    expectTypeOf<'sslcommerz'>().toExtend<AdvanceProvider>()
    expectTypeOf<'bkash'>().toExtend<AdvanceProvider>()
    const fetch = vi.fn(async () => json({ provider: 'stripe', redirect_url: 'https://checkout.stripe.com/c/pay/x', payment_id: 'pa1', rail: 'payments' } satisfies PayStart))
    const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch })
    const start = await shield.payAdvance(c, 'tok', { provider: view.providers[0] })
    expect(start.provider).toBe('stripe')
    expect(JSON.parse(String((fetch.mock.calls[0] as unknown as [string, RequestInit])[1].body))).toEqual({ provider: 'stripe' })
  })

  // BUG-1052: AdvancePayment.provider was typed as a wallet ('bkash' | 'nagad'), so '' and 'sslcommerz' had no type
  it('types an advance before the shopper chooses and one paid by card', () => {
    expectTypeOf<''>().toExtend<AdvancePayment['provider']>()
    expectTypeOf<'sslcommerz'>().toExtend<AdvancePayment['provider']>()
    expectTypeOf<'stripe'>().toExtend<AdvancePayment['provider']>()
    const rows: Array<Pick<AdvancePayment, 'rail' | 'provider'>> = [
      { rail: 'payments', provider: '' },
      { rail: 'payments', provider: 'sslcommerz' },
      { rail: 'wallet', provider: 'bkash' },
    ]
    expect(rows.map((r) => r.provider)).toEqual(['', 'sslcommerz', 'bkash'])
  })
})

// D-1683 / D-1686 (beta plan D1, D2): the manual call queue and the shopper notice
describe('manual calls and the network notice', () => {
  const calls: Array<{ url: string; init?: RequestInit }> = []
  const fetch = vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
    calls.push({ url: String(url), init })
    return json({})
  })
  const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch })

  it('marks a call with its result and reads the script and the notice', async () => {
    await shield.markCalled(c, 'o1', { result: 'no_answer', attempt: 2, note: 'switched off' })
    await shield.callScript(c, 'o1', { language: 'bn' })
    await shield.networkNotice(c)
    await shield.listVerifications(c, { state: 'manual_review', include: 'call' })
    expect(calls[0]!.url).toBe('https://api.test/v1/shield/orders/o1/manual-call')
    expect(calls[0]!.init?.method).toBe('POST')
    expect(JSON.parse(String(calls[0]!.init?.body))).toEqual({ result: 'no_answer', attempt: 2, note: 'switched off' })
    // a retried request replays instead of recording a second unanswered call
    expect(new Headers(calls[0]!.init?.headers).get('Idempotency-Key')).toBeTruthy()
    expect(calls[1]!.url).toBe('https://api.test/v1/shield/orders/o1/call-script?language=bn')
    expect(calls[2]!.url).toBe('https://api.test/v1/shield/network-notice')
    expect(calls[3]!.url).toBe('https://api.test/v1/shield/verifications?include=call&state=manual_review')
  })

  it('requires the attempt being marked', () => {
    type Input = Parameters<typeof shield.markCalled>[2]
    expectTypeOf<Input>().toHaveProperty('attempt').toEqualTypeOf<number>()
  })

  it('never lets a workspace patch the platform-wide notice version', () => {
    type Patch = Parameters<typeof shield.updateSettings>[1]
    expectTypeOf<Patch>().not.toHaveProperty('network_notice_version')
  })
})

// Beta D6 (ADR-0031): srs-2.1's DEVICE_REUSE and the calibration snapshot
describe('device reuse and calibration', () => {
  it('reads the workspace calibration with its history', async () => {
    const view: CalibrationView = { latest: null, history: [] }
    const fetch = vi.fn(async () => json(view))
    const c = createClient({ baseUrl: 'https://api.test', fetch: fetch as unknown as typeof globalThis.fetch })
    expect(await shield.calibration(c, { history: 7 })).toEqual(view)
    expect(String((fetch.mock.calls[0] as unknown as [string])[0])).toBe('https://api.test/v1/shield/calibration?history=7')
  })

  it('words a snapshot: none, gathering below min_labels, then skilled or not by the Brier skill', () => {
    expect(calibrationVerdict(null)).toBe('none')
    expect(calibrationVerdict({ labelled: 0, ready: false, brier_skill: null })).toBe('none')
    expect(calibrationVerdict({ labelled: 12, ready: false, brier_skill: 0.3 })).toBe('gathering')
    expect(calibrationVerdict({ labelled: 400, ready: true, brier_skill: 0.04 })).toBe('skilled')
    expect(calibrationVerdict({ labelled: 400, ready: true, brier_skill: -0.01 })).toBe('unskilled')
    expect(calibrationVerdict({ labelled: 400, ready: true, brier_skill: null })).toBe('unskilled')
  })

  it('types the new reason code and the what-if device count', () => {
    expectTypeOf<'DEVICE_REUSE'>().toExtend<ReasonCode>()
    expectTypeOf<Evidence>().toHaveProperty('device_phones').toEqualTypeOf<number | undefined>()
  })
})
