import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { billing, usablePayProviders } from './billing'
import type { PayProvider } from './billing'
import { HOLDER_ACCOUNTS, isRevenueHolder } from './ops'

type Call = { url: string; init: RequestInit }

function mockFetch(body: unknown) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const bodyOf = (c: Call) => (c.init.body ? JSON.parse(String(c.init.body)) : undefined)

describe('billing: the payer chooses bKash or Nagad (2026-12-02)', () => {
  it('sends the provider choice only when one is made', async () => {
    const m = mockFetch({ invoice: {}, next_action: { type: 'redirect', url: 'https://pay.test' } })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.payInvoice(c, 'inv-1', { provider: 'nagad' })
    await billing.payInvoice(c, 'inv-1')
    await billing.checkout(c, 'closer', { provider: 'bkash' })
    await billing.checkout(c, 'closer')
    await billing.changePlan(c, 'growth', { provider: 'nagad' })
    await billing.checkoutWithTaxProfile(c, 'growth', { legal_name: 'Dhaka Threads' }, { provider: 'nagad' })
    const [pay, payDefault, buy, buyDefault, change, buyTax] = m.calls
    expect(pay!.url).toBe('https://api.test/v1/billing/invoices/inv-1/pay')
    expect(bodyOf(pay!)).toEqual({ provider: 'nagad' })
    expect(bodyOf(payDefault!)).toBeUndefined()
    expect(bodyOf(buy!)).toEqual({ plan_code: 'closer', provider: 'bkash' })
    expect(bodyOf(buyDefault!)).toEqual({ plan_code: 'closer' })
    expect(bodyOf(change!)).toEqual({ plan_code: 'growth', provider: 'nagad' })
    expect(bodyOf(buyTax!)).toEqual({ plan_code: 'growth', tax_profile: { legal_name: 'Dhaka Threads' }, provider: 'nagad' })
    // the provider never leaks into the request options (headers)
    expect((pay!.init.headers as Record<string, string>).provider).toBeUndefined()
  })

  it('shows a pay button per usable provider, default first', () => {
    const p = (name: PayProvider['name'], usable: boolean, def = false): PayProvider => ({
      name, label: name, label_bn: name, account_label: name, holder: 'patihash', holder_entity: 'patiHash · SOLA team',
      default: def, enabled: usable, ready: true, usable, mode: 'simulator',
    })
    expect(usablePayProviders({ pay_providers: [p('nagad', true), p('bkash', true, true)] }).map((x) => x.name)).toEqual(['bkash', 'nagad'])
    expect(usablePayProviders({ pay_providers: [p('bkash', false, true), p('nagad', true)] }).map((x) => x.name)).toEqual(['nagad'])
    expect(usablePayProviders({})).toEqual([])
  })
})

describe('revenue levels: accounts and holders', () => {
  it('maps every settlement account to one holder', () => {
    expect(HOLDER_ACCOUNTS.patihash).toEqual(['bkash', 'nagad'])
    expect(HOLDER_ACCOUNTS.lumetrix).toEqual(['stripe'])
    expect(isRevenueHolder('patihash')).toBe(true)
    expect(isRevenueHolder('bkash')).toBe(false) // a pre-2026-12-02 server's account id
  })
})
