import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { ShopView } from '@owletly/sdk/modules/checkout'
import type { PaymentProvider, PaymentSettings } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../../test/harness'
import { SSLCommerzCard } from './SSLCommerzCard'

// BUG-0600: SSLCommerz's website review binds the page its card is offered on, so checkout offers the card only once the
// shop's details and policies are complete. Where the merchant switches the card on, the card says so and leads to them.

const sslcommerz = { name: 'sslcommerz', available: true, enabled: true, ready: true, default: false, mode: 'simulator', methods: ['card'], killed: false, test: true } as unknown as PaymentProvider

const settings = {
  providers_enabled: ['bkash', 'sslcommerz'],
  attempt_ttl_minutes: 30,
  platform_fee_bps: 0,
  statement_descriptor: '',
  return_base_url: '',
  connect_return_url: '',
  credentials: {
    bkash: { app_key: '', app_secret: '', username: '', password: '', base_url: '', mode: 'test', complete: false },
    sslcommerz: { store_id: 'dhaka0001', store_passwd: '••••', channels: 'auto', base_url: '', mode: 'test', complete: true, available: true },
  },
  platform: { stripe_configured: false, stripe_mode: 'test' },
  operator_only: [],
  pack: { code: 'BD', country: 'BD', providers: ['bkash'], default_provider: 'bkash', methods: ['cod', 'bkash'] },
} as unknown as PaymentSettings

function shop(done: number): ShopView {
  const keys = ['legal_name', 'address', 'phone', 'email', 'identity_number', 'policy.terms', 'policy.refund', 'policy.privacy', 'policy.delivery'] as const
  return {
    seller_name: 'Dhaka Threads',
    details: { legal_name: 'Dhaka Threads Ltd', address: '', phone: '', email: '' },
    identity: { type: '', number: '' },
    policies: [],
    checklist: keys.map((key, i) => ({ key, done: i < done, module: key === 'identity_number' ? 'shield' : 'checkout' })),
    complete: done === keys.length,
    card_needs_complete: true,
    country: 'BD',
    identity_required: true,
  }
}

function render(view: ShopView | null) {
  const api = fakeApi([({ method, path }) => (method === 'GET' && path === '/v1/checkout/shop' && view ? { body: view } : undefined)])
  renderAt(<SSLCommerzCard p={sslcommerz} settings={settings} canManage />, { path: '/payments/providers', client: api.client, roles: ['owner'] })
}

describe('SSLCommerzCard: the shop details and policies the card waits for', () => {
  it('says how much of the checklist is done and leads to it', async () => {
    render(shop(1))
    const link = await screen.findByRole('link', { name: /Shop details and policies/ })
    expect(link).toHaveAttribute('href', '/checkout/shop')
    expect(link).toHaveTextContent('1 of 9 done')
    expect(link).toHaveTextContent('card payments through SSLCommerz need all of it')
  })

  it('says the pages carry everything once the checklist is complete', async () => {
    render(shop(9))
    expect(await screen.findByRole('link', { name: /Shop details and policies/ })).toHaveTextContent('are on your checkout pages')
  })

  it('shows nothing of it when the checklist cannot be read', async () => {
    render(null)
    expect(await screen.findByRole('heading', { name: 'SSLCommerz' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /Shop details and policies/ })).toBeNull()
  })
})
