import { describe, expect, expectTypeOf, it, vi } from 'vitest'
import { createClient } from '../client'
import { shield } from './shield'
import type { AdvancePayment, AdvanceProvider, AdvanceView, PayStart } from './shield'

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
