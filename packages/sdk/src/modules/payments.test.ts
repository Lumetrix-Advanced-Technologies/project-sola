import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { BD_CARD_CONTINGENCY_FLAG, payments } from './payments'
import type { AnyProviderName, ConnectReason, ConnectResult, OverrideReason, PaymentProvider, PaymentSettings, PaymentSettingsPatch } from './payments'
import { shield } from './shield'
import type { AdvanceProviderOption } from './shield'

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

describe('the Bangladesh card contingency (SSLCommerz, dormant; 2026-12-03)', () => {
  it('names the operator switch', () => {
    expect(BD_CARD_CONTINGENCY_FLAG).toBe('payments.bd_card_contingency')
  })

  it('sends the merchant store credentials without a base_url', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const patch: PaymentSettingsPatch = { credentials: { sslcommerz: { store_id: 'shop01', store_passwd: 'secret', channels: 'auto' } } }
    await payments.updateSettings(c, patch)
    const put = m.calls.find((x) => x.url.endsWith('/v1/payments/settings'))
    expect(put?.init.method).toBe('PUT')
    expect(bodyOf(put!)).toEqual({ credentials: { sslcommerz: { store_id: 'shop01', store_passwd: 'secret', channels: 'auto' } } })
  })

  it('lets the advance page pay by card through the shop’s own store', async () => {
    const m = mockFetch({ provider: 'sslcommerz', redirect_url: 'https://sandbox.sslcommerz.com/gwprocess/v4/gw.php', payment_id: 'a1' })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await shield.payAdvance(c, 'tok', { provider: 'sslcommerz' })
    expect(bodyOf(m.calls[0]!)).toEqual({ provider: 'sslcommerz' })
    const option: AdvanceProviderOption = { name: 'sslcommerz', label: 'Card (Visa / Mastercard)', label_bn: 'কার্ড', note: 'You pay the shop directly' }
    expect(option.note).toContain('shop directly')
  })

  it('types a dormant provider listing', () => {
    const p = { name: 'sslcommerz' as AnyProviderName, available: false, contingency: true, reason: 'contingency_off' } as unknown as PaymentProvider
    expect(p.contingency).toBe(true)
  })
})

describe('Stripe Connect: the merchant\'s own full Stripe account, no cut (D-587; 2026-12-03)', () => {
  it('connects through one POST and reads who holds the account', async () => {
    const res: ConnectResult = {
      account: { provider: 'stripe', status: 'pending', external_account_id: 'acct_2' } as ConnectResult['account'],
      onboarding_url: 'https://connect.stripe.com/setup/s/acct_2/x',
      expires_at: '2026-12-03T00:05:00Z',
      test: true,
      replaced_account_id: 'acct_1',
      relationship: {
        account_holder: 'merchant',
        seller: 'merchant',
        owletly_takes_cut: false,
        dashboard: 'stripe_full',
        dashboard_url: 'https://dashboard.stripe.com/',
        notice: 'You hold your own full Stripe account and you are the seller …',
      },
    }
    const m = mockFetch(res)
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const got = await payments.connectStripe(c)
    expect(m.calls[0]!.url).toBe('https://api.test/v1/payments/providers/stripe/connect')
    expect(m.calls[0]!.init.method).toBe('POST')
    expect(got.relationship?.owletly_takes_cut).toBe(false)
    expect(got.replaced_account_id).toBe('acct_1')
  })

  it('types a refused (not merchant-owned) account', () => {
    const reason: ConnectReason = 'reconnect_required'
    const p = { name: 'stripe', available: true, ready: false, reason } as unknown as PaymentProvider
    expect(p.reason).toBe('reconnect_required')
  })
})

// BUG-0481: an operator override of the workspace's providers arrives in the settings, its providers with a reason
describe('the operator provider override (2026-12-18)', () => {
  it('reads the override from the settings and types the withheld reason', async () => {
    const override = { active: true, providers: [], withheld: ['bkash'], reason: 'bKash account under review', set_at: '2026-12-18T09:00:00Z' }
    const m = mockFetch({ providers_enabled: ['bkash'], override })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const got: PaymentSettings = await payments.getSettings(c)
    expect(m.calls[0]!.url).toBe('https://api.test/v1/payments/settings')
    expect(got.override?.withheld).toEqual(['bkash'])
    const reason: OverrideReason = 'operator_override'
    const p = { name: 'bkash', available: false, reason } as unknown as PaymentProvider
    expect(p.reason).toBe('operator_override')
  })
})

// CRED-2 (D-1676): the platform Stripe account comes from the server environment; the settings view names what is missing
describe('the platform Stripe account from the server environment (2026-12-22)', () => {
  it('types stripe_missing as the OWLETLY_STRIPE_* variables still to add', async () => {
    const platform = { stripe_configured: false, stripe_mode: 'test', stripe_missing: ['OWLETLY_STRIPE_SECRET_KEY', 'OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET'] }
    const m = mockFetch({ platform })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const got: PaymentSettings = await payments.getSettings(c)
    expect(got.platform.stripe_configured).toBe(false)
    expect(got.platform.stripe_missing).toEqual(['OWLETLY_STRIPE_SECRET_KEY', 'OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET'])
    const configured: PaymentSettings['platform'] = { stripe_configured: true, stripe_mode: 'live', stripe_publishable_key: 'pk_live_x' }
    expect(configured.stripe_missing).toBeUndefined()
  })
})

describe('linking an existing Stripe account (C-15, 2026-12-07)', () => {
  it('starts the Stripe Connect OAuth link', async () => {
    const m = mockFetch({ authorize_url: 'https://connect.stripe.com/oauth/authorize?x=1', expires_at: '', test: true })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const res = await payments.linkStripe(c)
    expect(m.calls[0]!.url).toBe('https://api.test/v1/payments/providers/stripe/link')
    expect(m.calls[0]!.init.method).toBe('POST')
    expect(res.authorize_url).toContain('oauth/authorize')
  })
})
