import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AttemptDetail, PaymentProvider, PaymentSettings } from '@owletly/sdk/modules/payments'
import { fakeApi, me, renderAt, type Handler } from '../test/harness'
import { Component as Overview } from './Overview'
import { Component as Providers } from './Providers'
import { Component as TransactionDetail } from './TransactionDetail'

const caps = (over: Partial<NonNullable<PaymentProvider['capabilities']>> = {}): NonNullable<PaymentProvider['capabilities']> => ({
  auth_capture: false,
  confirm_required: true,
  void: false,
  recurring: false,
  three_ds: false,
  refund_partial: true,
  settlements: false,
  signed_webhooks: false,
  connected_accounts: false,
  hosted_checkout: true,
  methods: ['bkash'],
  currencies: ['BDT'],
  ...over,
})

const bkash: PaymentProvider = { name: 'bkash', available: true, enabled: true, ready: true, default: true, mode: 'simulator', methods: ['bkash'], killed: false, test: true, capabilities: caps() }
const stripeOff: PaymentProvider = { name: 'stripe', available: false, enabled: false, ready: true, default: false, mode: 'simulator', methods: ['card'], killed: false, test: true, reason: 'not_in_country_pack' }

const settings = (over: Partial<PaymentSettings> = {}): PaymentSettings => ({
  providers_enabled: ['bkash'],
  attempt_ttl_minutes: 30,
  platform_fee_bps: 0,
  statement_descriptor: '',
  return_base_url: '',
  connect_return_url: '',
  credentials: { bkash: { app_key: '••••••••1234', app_secret: '', username: '', password: '', base_url: '', mode: 'test', complete: false } },
  platform: { stripe_configured: false, stripe_mode: 'test' },
  operator_only: [],
  pack: { code: 'BD', country: 'BD', providers: ['bkash'], default_provider: 'bkash', methods: ['cod', 'bkash'] },
  ...over,
})

const OWNER = { roles: ['owner'], permissions: ['*'] }
const VIEWER = { roles: ['viewer'], permissions: ['*.read'] }

function api(opts: { who: { roles: string[]; permissions: string[] }; pack: 'BD' | 'INTL'; providers: PaymentProvider[]; extra?: Handler[]; settings?: PaymentSettings }) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...opts.who, pack: opts.pack }) } : undefined),
    ({ path, method }) => (path === '/v1/payments/providers' && method === 'GET' ? { body: { data: opts.providers, simulated: true } } : undefined),
    ({ path, method }) => (path === '/v1/payments/settings' && method === 'GET' ? { body: opts.settings ?? settings() } : undefined),
    ...(opts.extra ?? []),
  ])
}

const sslcommerz = (over: Partial<PaymentProvider> = {}): PaymentProvider =>
  ({ name: 'sslcommerz', available: true, enabled: false, ready: true, default: false, mode: 'simulator', methods: ['card'], killed: false, test: true, contingency: true, reason: 'disabled_for_tenant', refund_mode: 'api', ...over }) as unknown as PaymentProvider

describe('Providers: the Bangladesh card contingency (SSLCommerz)', () => {
  const withStore = (available: boolean) =>
    settings({
      credentials: {
        bkash: { app_key: '', app_secret: '', username: '', password: '', base_url: '', mode: 'test', complete: false },
        sslcommerz: { store_id: '', store_passwd: '', channels: 'auto', base_url: '', mode: 'test', complete: false, available },
      },
    })

  it('stays out of sight while the operators’ switch is off', async () => {
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash, sslcommerz({ available: false, reason: 'contingency_off' as never })], settings: withStore(false) })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'bKash' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'SSLCommerz' })).toBeNull()
    expect(screen.getByText(/Card payments are not offered to shoppers in Bangladesh/)).toBeInTheDocument()
  })

  it('when it is on: says the shop is paid into its own store, connects the store and switches cards on', async () => {
    const user = userEvent.setup()
    const { client, calls } = api({
      who: OWNER,
      pack: 'BD',
      providers: [bkash, sslcommerz()],
      settings: withStore(true),
      extra: [
        ({ path, method }) => (path === '/v1/payments/settings' && method === 'PUT' ? { body: withStore(true) } : undefined),
        ({ path }) => (path === '/v1/payments/providers/sslcommerz/enable' ? { body: { data: [bkash, sslcommerz({ enabled: true, reason: undefined })], simulated: true } } : undefined),
      ],
    })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'SSLCommerz' })).toBeInTheDocument()
    expect(screen.getByText(/into your own SSLCommerz store/)).toBeInTheDocument()
    expect(screen.getByText(/never holds the money/)).toBeInTheDocument()
    expect(screen.queryByText(/Card payments are not offered to shoppers in Bangladesh/)).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Connect your SSLCommerz store' }))
    const dialog = await screen.findByRole('dialog', { name: 'Your SSLCommerz store' })
    await user.type(within(dialog).getByLabelText('Store ID'), 'dhaka0001')
    await user.type(within(dialog).getByLabelText('Store password'), 'sandbox-pass')
    await user.selectOptions(within(dialog).getByLabelText(/What shoppers see/), 'cards')
    await user.click(within(dialog).getByRole('button', { name: 'Save store details' }))
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'PUT' && c.path === '/v1/payments/settings')?.body).toEqual({
        credentials: { sslcommerz: { store_id: 'dhaka0001', store_passwd: 'sandbox-pass', channels: 'cards' } },
      }),
    )

    await user.click(screen.getByRole('switch', { name: /Take card payments at checkout/ }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/payments/providers/sslcommerz/enable')).toBe(true))
  })
})

describe('Providers: a wallet paused by Owletly’s operators (the Bangladesh contingency)', () => {
  it('says Owletly paused it, not the shop, and keeps the shop’s own switch out of reach', async () => {
    const killed: PaymentProvider = { ...bkash, enabled: false, killed: true, reason: 'provider_killed' as never }
    const { client } = api({ who: OWNER, pack: 'BD', providers: [killed], settings: settings() })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByText(/Paused by the Owletly operations team/)).toBeInTheDocument()
    expect(screen.queryByText(/Switched off: shoppers do not see it/)).toBeNull()
    expect(screen.getByRole('switch', { name: /Take bKash payments at checkout/ })).toBeDisabled()
  })
})

describe('Providers', () => {
  it('Bangladesh: shows cash on delivery and bKash only, with masked credentials and a TEST badge', async () => {
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash, stripeOff] })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'bKash' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Stripe' })).toBeNull()
    expect(screen.getByRole('heading', { name: 'Cash on delivery' })).toBeInTheDocument()
    expect(screen.getAllByText('Simulator').length).toBeGreaterThan(0)
    expect(await screen.findByText('••••••••1234')).toBeInTheDocument()
    expect(screen.getAllByText('Not set')).toHaveLength(3)
    expect(screen.getByText(/Card payments are not offered to shoppers in Bangladesh/)).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /Take bKash payments/ })).toBeEnabled()
  })

  it('switching bKash off calls the disable endpoint', async () => {
    const user = userEvent.setup()
    const { client, calls } = api({
      who: OWNER,
      pack: 'BD',
      providers: [bkash],
      extra: [({ path }) => (path === '/v1/payments/providers/bkash/disable' ? { body: { data: [{ ...bkash, enabled: false, reason: 'disabled_for_tenant' }], simulated: true } } : undefined)],
    })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('switch', { name: /Take bKash payments/ }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/payments/providers/bkash/disable')).toBe(true))
    expect(await screen.findByText(/Switched off: shoppers do not see it/)).toBeInTheDocument()
  })

  // BUG-0481: an operator override withholds bKash for this shop: the page says so, why and since when, and never
  // claims the country offers nothing
  it('says which providers Owletly paused for the shop, why and since when (an operator override)', async () => {
    const withheld = { ...bkash, available: false, default: false, reason: 'operator_override' } as unknown as PaymentProvider
    const overridden = settings({
      pack: { code: 'BD', country: 'BD', providers: [], default_provider: '' as never, methods: ['cod'] },
      override: { active: true, providers: [], withheld: ['bkash'], reason: 'Your bKash merchant account is under review by bKash', set_at: '2026-12-18T09:00:00Z' },
    })
    const { client } = api({ who: OWNER, pack: 'BD', providers: [withheld, stripeOff], settings: overridden })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    const notice = await screen.findByRole('heading', { name: 'bKash is paused for your shop' })
    const box = notice.closest('[role="status"]') as HTMLElement
    expect(within(box).getByText('Reason: Your bKash merchant account is under review by bKash')).toBeInTheDocument()
    expect(within(box).getByText(/Payments already started still finish/)).toBeInTheDocument()
    expect(within(box).getByText(/2026|Dec/)).toBeInTheDocument()
    expect(screen.getByText(/No online payment provider is open to your shop right now/)).toBeInTheDocument()
    expect(screen.queryByText(/No online payment provider is offered in your country yet/)).toBeNull()
    expect(screen.queryByRole('heading', { name: 'bKash' })).toBeNull()
  })

  it('the payments overview names a provider the operator override paused (BUG-0481)', async () => {
    const withheld = { ...bkash, available: false, enabled: false, default: false, reason: 'operator_override' } as unknown as PaymentProvider
    const { client } = api({
      who: OWNER,
      pack: 'BD',
      providers: [withheld],
      extra: [({ path }) => (path === '/v1/payments/stats' ? { body: { from: '', to: '', attempts: 0, by_status: {}, by_provider: [], open_disputes: 0, settlements: [] } } : undefined)],
    })
    renderAt(<Overview />, { path: '/payments', client, roles: OWNER.roles })
    expect(await screen.findByText(/bKash: Paused for your shop by the Owletly operations team\./)).toBeInTheDocument()
    expect(screen.queryByText(/bKash: switched off/)).toBeNull()
  })

  it('shows no override notice while none is in force', async () => {
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash], settings: settings({ override: { active: false, providers: [], withheld: [] } }) })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'bKash' })).toBeInTheDocument()
    expect(screen.queryByText(/paused for your shop/)).toBeNull()
  })

  it('a viewer sees the providers but cannot change them', async () => {
    const { client } = api({ who: VIEWER, pack: 'BD', providers: [bkash] })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: VIEWER.roles })
    expect(await screen.findByRole('heading', { name: 'bKash' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('switch', { name: /Take bKash payments/ })).toBeDisabled())
    expect(screen.getByRole('button', { name: 'Add bKash credentials' })).toBeDisabled()
  })

  it('Bangladesh: bKash and Nagad are both first-class cards, each with its own credentials and switch', async () => {
    const user = userEvent.setup()
    const nagad = { ...bkash, name: 'nagad', default: false, methods: ['nagad'], refund_mode: 'manual' } as unknown as PaymentProvider
    const { client, calls } = api({
      who: OWNER,
      pack: 'BD',
      providers: [bkash, nagad, stripeOff],
      settings: settings({
        providers_enabled: ['bkash', 'nagad' as never],
        credentials: {
          bkash: { app_key: '••••••••1234', app_secret: '', username: '', password: '', base_url: '', mode: 'test', complete: false },
          nagad: { merchant_id: '••••••••6789', merchant_number: '', merchant_private_key: '', pg_public_key: '', base_url: '', mode: 'test', complete: false },
        },
      }),
      extra: [({ path, method }) => (path === '/v1/payments/settings' && method === 'PUT' ? { body: settings() } : undefined)],
    })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'Nagad' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'bKash' })).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: /Take Nagad payments/ })).toBeEnabled()
    expect(screen.getByText(/Nagad has no refund API/)).toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: 'Add Nagad credentials' }))
    const dialog = await screen.findByRole('dialog', { name: 'Nagad merchant credentials' })
    expect(within(dialog).getByText('Saved: ••••••••6789')).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText('Merchant number'), ' 01700000000 ')
    await user.click(within(dialog).getByRole('button', { name: 'Save credentials' }))
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'PUT' && c.path === '/v1/payments/settings')?.body).toEqual({ credentials: { nagad: { merchant_number: '01700000000' } } }),
    )
  })

  it('international: shows only Stripe with the Connect Stripe onboarding and no cash on delivery', async () => {
    const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true, reason: 'onboarding_incomplete', capabilities: caps({ methods: ['card'], currencies: null, settlements: true, signed_webhooks: true }) }
    const { client } = api({ who: OWNER, pack: 'INTL', providers: [{ ...bkash, available: false, reason: 'not_in_country_pack' }, stripe] })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: 'Stripe' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'bKash' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Cash on delivery' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Connect Stripe' })).toBeEnabled()
    expect(screen.getByText('Test mode')).toBeInTheDocument()
    expect(screen.getByText(/Finish the Stripe onboarding/)).toBeInTheDocument()
  })

  it('shows the connected account checks after onboarding', async () => {
    const account = {
      id: 'pa1',
      provider: 'stripe' as const,
      mode: 'test' as const,
      status: 'active' as const,
      external_account_id: 'acct_1Test',
      charges_enabled: true,
      payouts_enabled: false,
      details_submitted: true,
      capabilities: {},
      requirements: ['external_account'],
      country: 'AU',
      default_currency: 'aud',
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
      version: 1,
    }
    const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: true, default: true, mode: 'test', methods: ['card'], killed: false, test: true, account }
    const { client } = api({ who: OWNER, pack: 'INTL', providers: [stripe] })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByText('acct_1Test')).toBeInTheDocument()
    expect(screen.getByText('Charges: yes')).toBeInTheDocument()
    expect(screen.getByText('Details submitted: yes')).toBeInTheDocument()
    expect(screen.getByText('Payouts: no')).toBeInTheDocument()
    expect(screen.getByText('External account')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Update details in Stripe' })).toBeInTheDocument()
  })

  // BUG-1003: an account recorded in the other environment (BUG-0493) showed 'account_other_environment' in red
  it('says why the Stripe account cannot be used in words, not with its last_error code', async () => {
    const account = {
      id: 'pa1',
      provider: 'stripe' as const,
      mode: 'test' as const,
      status: 'restricted' as const,
      external_account_id: 'acct_1Other',
      charges_enabled: false,
      payouts_enabled: false,
      details_submitted: true,
      capabilities: {},
      requirements: [],
      last_error: 'account_other_environment',
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
      version: 1,
    }
    const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'simulator', methods: ['card'], killed: false, test: true, account }
    const { client } = api({ who: OWNER, pack: 'INTL', providers: [stripe] })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByText('acct_1Other')).toBeInTheDocument()
    expect(screen.getByText(/connected in another Owletly environment .* Connect Stripe again/)).toBeInTheDocument()
    expect(screen.queryByText(/account_other_environment/)).toBeNull()
  })

  // BUG-1003 (review): last_error not_found read "Connect Stripe again", but the card had no such button, and its "Continue
  // Stripe setup" reused the account Stripe no longer finds, so the onboarding link failed with not_found again
  const GONE = 'Stripe no longer finds this account, so Owletly cannot take card payments on it. Contact Owletly support to set up a new one.'
  const goneAccount = (over: Record<string, unknown> = {}) => ({
    id: 'pa1',
    provider: 'stripe' as const,
    mode: 'test' as const,
    status: 'pending' as const,
    external_account_id: 'acct_1Gone',
    charges_enabled: false,
    payouts_enabled: false,
    details_submitted: false,
    capabilities: {},
    requirements: ['external_account'],
    last_error: 'not_found',
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    version: 1,
    ...over,
  })
  const notFound = { status: 404, body: { type: 'urn:Owletly:problem:not_found', title: 'Not Found', status: 404, code: 'not_found', detail: 'stripe: No such account' } }

  it('sends an account Stripe no longer finds to support and offers no setup button that would fail', async () => {
    const user = userEvent.setup()
    const stripe = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true, reason: 'onboarding_incomplete', account: goneAccount() } as unknown as PaymentProvider
    const { client, calls } = api({
      who: OWNER,
      pack: 'INTL',
      providers: [stripe],
      extra: [({ method, path }) => (method === 'GET' && path === '/v1/payments/providers/stripe/status' ? notFound : undefined)],
    })
    renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
    expect(await screen.findByText('acct_1Gone')).toBeInTheDocument()
    expect(screen.getByText(GONE)).toBeInTheDocument()
    expect(screen.queryByText(/not_found/)).toBeNull()
    for (const name of ['Connect Stripe again', 'Continue Stripe setup', 'Update details in Stripe', 'Connect Stripe']) {
      expect(screen.queryByRole('button', { name })).toBeNull()
    }
    expect(screen.getByRole('button', { name: 'Disconnect' })).toBeEnabled()

    // Refresh status: Stripe still does not find it; the toast says what the card says and the card is reloaded
    const listed = calls.filter((c) => c.method === 'GET' && c.path === '/v1/payments/providers').length
    await user.click(screen.getByRole('button', { name: 'Refresh status' }))
    expect(await screen.findByText('This Stripe account cannot be used here')).toBeInTheDocument()
    expect(screen.getAllByText(GONE)).toHaveLength(2)
    expect(screen.queryByText('Could not reach Stripe')).toBeNull()
    await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === '/v1/payments/providers').length).toBeGreaterThan(listed))
  })

  it('after Disconnect, Connect Stripe on an account Stripe no longer finds says to contact support, not "record does not exist"', async () => {
    const user = userEvent.setup()
    const assign = vi.fn()
    const loc = window.location
    Object.defineProperty(window, 'location', { configurable: true, value: { ...loc, assign } })
    try {
      const account = goneAccount({ status: 'disabled', disconnected_at: '2026-12-02T00:00:00Z' })
      const stripe = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true, reason: 'disconnected', account } as unknown as PaymentProvider
      const providers = [stripe]
      const { client, calls } = api({
        who: OWNER,
        pack: 'INTL',
        providers,
        extra: [
          ({ method, path }) => {
            if (method !== 'POST' || path !== '/v1/payments/providers/stripe/connect') return undefined
            // the server records the account as connecting again (connect.go upserts it) before Stripe refuses the link
            providers[0] = { ...stripe, reason: 'onboarding_incomplete', account: goneAccount() } as unknown as PaymentProvider
            return notFound
          },
        ],
      })
      renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
      expect(await screen.findByText('Not connected yet.')).toBeInTheDocument()
      // linking another Stripe account the merchant owns stays open
      expect(screen.getByRole('button', { name: 'Link an existing account' })).toBeEnabled()
      const listed = calls.filter((c) => c.method === 'GET' && c.path === '/v1/payments/providers').length
      await user.click(screen.getByRole('button', { name: 'Connect Stripe' }))
      expect(await screen.findByText('Could not open Stripe')).toBeInTheDocument()
      expect(screen.getAllByText(GONE).length).toBeGreaterThan(0)
      expect(screen.queryByText('This record does not exist in this workspace.')).toBeNull()
      expect(assign).not.toHaveBeenCalled()
      // the card is reloaded: it shows the account as the server now has it, with the same words and no setup button
      await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === '/v1/payments/providers').length).toBeGreaterThan(listed))
      expect(await screen.findByText('acct_1Gone')).toBeInTheDocument()
      expect(screen.getAllByText(GONE)).toHaveLength(2)
      for (const name of ['Connect Stripe again', 'Continue Stripe setup', 'Update details in Stripe', 'Connect Stripe']) {
        expect(screen.queryByRole('button', { name })).toBeNull()
      }
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: loc })
    }
  })

  // BUG-1004: an active, charges-enabled account recorded in the other environment is never charged on (reason
  // reconnect_required), but the card offered only Disconnect and Refresh status
  it('offers "Connect Stripe again" for an active account Owletly cannot charge on here (reconnect_required)', async () => {
    const user = userEvent.setup()
    const assign = vi.fn()
    const loc = window.location
    Object.defineProperty(window, 'location', { configurable: true, value: { ...loc, assign } })
    try {
      const account = {
        id: 'pa1',
        provider: 'stripe' as const,
        mode: 'test' as const,
        status: 'active' as const,
        external_account_id: 'acct_1Other',
        charges_enabled: true,
        payouts_enabled: true,
        details_submitted: true,
        capabilities: {},
        requirements: [],
        last_error: 'account_other_environment',
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
        version: 1,
      }
      const stripe = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'simulator', methods: ['card'], killed: false, test: true, reason: 'reconnect_required', account } as unknown as PaymentProvider
      const { client, calls } = api({
        who: OWNER,
        pack: 'INTL',
        providers: [stripe],
        extra: [
          ({ method, path }) =>
            method === 'GET' && path === '/v1/payments/providers/stripe/status'
              ? { status: 409, body: { type: 'urn:Owletly:problem:account_other_environment', title: 'Conflict', status: 409, code: 'account_other_environment', detail: 'connect Stripe again' } }
              : undefined,
          ({ method, path }) =>
            method === 'POST' && path === '/v1/payments/providers/stripe/connect'
              ? { body: { account: { ...account, id: 'pa2', mode: 'simulator', external_account_id: 'acct_sim_new', last_error: undefined }, onboarding_url: 'https://connect.stripe.test/setup/x', expires_at: '2026-12-18T01:00:00Z', test: true } }
              : undefined,
        ],
      })
      renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
      expect(await screen.findByText('acct_1Other')).toBeInTheDocument()
      expect(screen.getByText('Charges: yes')).toBeInTheDocument()
      expect(screen.getByText('This Stripe account cannot be used for card payments here. Connect Stripe again to replace it.')).toBeInTheDocument()
      expect(screen.queryByText('Reconnect required')).toBeNull()
      expect(screen.queryByText(/account_other_environment/)).toBeNull()
      expect(screen.queryByRole('button', { name: 'Update details in Stripe' })).toBeNull()

      // Refresh status is refused (409): the toast names the way out instead of "Could not reach Stripe"
      await user.click(screen.getByRole('button', { name: 'Refresh status' }))
      expect(await screen.findByText('This Stripe account cannot be used here')).toBeInTheDocument()
      expect(screen.queryByText('Could not reach Stripe')).toBeNull()

      await user.click(screen.getByRole('button', { name: /Connect Stripe again/ }))
      await waitFor(() => expect(assign).toHaveBeenCalledWith('https://connect.stripe.test/setup/x'))
      expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/payments/providers/stripe/connect')).toBe(true)
      expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: loc })
    }
  })

  it('refreshes the Stripe account once when coming back from onboarding', async () => {
    const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true }
    const { client, calls } = api({
      who: OWNER,
      pack: 'INTL',
      providers: [stripe],
      extra: [({ path }) => (path === '/v1/payments/providers/stripe/status' ? { body: { charges_enabled: true, details_submitted: true, requirements: [] } } : undefined)],
    })
    renderAt(<Providers />, { path: '/payments/providers?stripe=return', client, roles: OWNER.roles })
    expect(await screen.findByText('Back from Stripe')).toBeInTheDocument()
    expect(calls.filter((c) => c.path === '/v1/payments/providers/stripe/status')).toHaveLength(1)
  })

  it('links an existing Stripe account (C-15): the owner goes to Stripe’s page; the return says what happened', async () => {
    const user = userEvent.setup()
    const assign = vi.fn()
    const loc = window.location
    Object.defineProperty(window, 'location', { configurable: true, value: { ...loc, assign } })
    try {
      const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true }
      const { client, calls } = api({
        who: OWNER,
        pack: 'INTL',
        providers: [stripe],
        extra: [
          ({ method, path }) =>
            method === 'POST' && path === '/v1/payments/providers/stripe/link'
              ? { body: { authorize_url: 'https://connect.stripe.test/oauth/authorize?x=1', expires_at: '2026-12-07T01:00:00Z', test: true } }
              : undefined,
        ],
      })
      renderAt(<Providers />, { path: '/payments/providers', client, roles: OWNER.roles })
      await user.click(await screen.findByRole('button', { name: 'Link an existing account' }))
      await waitFor(() => expect(assign).toHaveBeenCalledWith('https://connect.stripe.test/oauth/authorize?x=1'))
      expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/payments/providers/stripe/link')).toBe(true)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: loc })
    }
  })

  it('explains a refused link: only the merchant’s own Standard account is kept', async () => {
    const stripe: PaymentProvider = { name: 'stripe', available: true, enabled: true, ready: false, default: true, mode: 'test', methods: ['card'], killed: false, test: true }
    const { client } = api({ who: OWNER, pack: 'INTL', providers: [stripe] })
    renderAt(<Providers />, { path: '/payments/providers?stripe=link&result=not_merchant_owned', client, roles: OWNER.roles })
    expect(await screen.findByText('That account cannot be linked')).toBeInTheDocument()
    expect(screen.getByText(/Only your own full \(Standard\) Stripe account can be linked/)).toBeInTheDocument()
  })

  it('explains a link that came back after Stripe was withheld for the shop (BUG-0481)', async () => {
    const stripe = { name: 'stripe', available: false, enabled: true, ready: false, default: false, mode: 'test', methods: ['card'], killed: false, test: true, reason: 'operator_override' } as unknown as PaymentProvider
    const { client } = api({ who: OWNER, pack: 'INTL', providers: [stripe] })
    renderAt(<Providers />, { path: '/payments/providers?stripe=link&result=unavailable', client, roles: OWNER.roles })
    expect(await screen.findByText('Stripe is not open to your shop right now')).toBeInTheDocument()
    expect(screen.getByText(/paused Stripe for this shop, so nothing was linked/)).toBeInTheDocument()
  })
})

describe('Transaction detail and refunds', () => {
  const attempt: AttemptDetail = {
    id: 'a1',
    number: 1,
    purpose: 'order_prepayment',
    ref_type: 'sales.order',
    ref_id: 'o1',
    provider: 'bkash',
    mode: 'simulator',
    status: 'captured',
    amount: { minor: 49000, currency: 'BDT' },
    amount_captured: { minor: 49000, currency: 'BDT' },
    amount_refunded: { minor: 0, currency: 'BDT' },
    amount_dispute_lost: { minor: 0, currency: 'BDT' },
    amount_refundable: { minor: 49000, currency: 'BDT' },
    fee: { minor: 735, currency: 'BDT' },
    application_fee: { minor: 0, currency: 'BDT' },
    net: { minor: 48265, currency: 'BDT' },
    next_action: { type: 'none' },
    payment_method: { type: 'bkash', last4: '5671' },
    description: 'Order SO-2026-000159',
    return_url: '',
    late_capture: false,
    created_at: '2026-12-01T13:40:23Z',
    captured_at: '2026-12-01T13:40:30Z',
    updated_at: '2026-12-01T13:40:30Z',
    version: 4,
    refunds: [],
    disputes: [],
    webhooks: [],
  }
  const handlers = (refund?: Handler): Handler[] => [
    ({ path }) => (path === '/v1/payments/attempts/a1' ? { body: attempt } : undefined),
    ...(refund ? [refund] : []),
  ]

  it('shows the money breakdown, the order link and the timeline', async () => {
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash], extra: handlers() })
    renderAt(<TransactionDetail />, { path: '/payments/transactions/a1', route: '/payments/transactions/:attemptId', client, roles: OWNER.roles })
    expect(await screen.findByText('Order SO-2026-000159')).toBeInTheDocument()
    expect(screen.getByText('৳482.65')).toBeInTheDocument() // kept
    expect(screen.getByRole('link', { name: 'SO-2026-000159' })).toHaveAttribute('href', '/sales/orders/o1')
    expect(screen.getByText('bKash ending 5671')).toBeInTheDocument()
    expect(screen.getByText('Payment #1 created')).toBeInTheDocument()
  })

  it('a partial refund validates the amount and sends integer minor units with one idempotency key', async () => {
    const user = userEvent.setup()
    const { client, calls } = api({
      who: OWNER,
      pack: 'BD',
      providers: [bkash],
      extra: handlers(({ path, method, body }) =>
        path === '/v1/payments/attempts/a1/refund' && method === 'POST'
          ? { status: 201, body: { id: 'r1', attempt_id: 'a1', seq: 1, amount: (body as { amount: unknown }).amount, status: 'succeeded', origin: 'owletly', reason: 'x', created_at: '', updated_at: '' } }
          : undefined,
      ),
    })
    renderAt(<TransactionDetail />, { path: '/payments/transactions/a1', route: '/payments/transactions/:attemptId', client, roles: OWNER.roles })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refund' })).toBeEnabled())
    await user.click(screen.getByRole('button', { name: 'Refund' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('radio', { name: /Part of it/ }))
    const amount = within(dialog).getByRole('textbox', { name: /Amount/ })
    await user.type(amount, '600')
    await user.click(within(dialog).getByRole('button', { name: /^Refund/ }))
    expect(await within(dialog).findByText('At most ৳490 can be refunded.')).toBeInTheDocument()
    expect(calls.some((c) => c.path.endsWith('/refund'))).toBe(false)
    await user.clear(amount)
    await user.type(amount, '150.50')
    await user.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'Size exchange')
    await user.click(within(dialog).getByRole('button', { name: 'Refund ৳150.50' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/payments/attempts/a1/refund')).toBe(true))
    const call = calls.find((c) => c.path === '/v1/payments/attempts/a1/refund')!
    expect(call.body).toEqual({ amount: { minor: 15050, currency: 'BDT' }, reason: 'Size exchange' })
    expect(call.headers['idempotency-key']).toBeTruthy()
    expect(await screen.findByText('Refunded ৳150.50')).toBeInTheDocument()
  })

  it('a viewer cannot refund', async () => {
    const { client } = api({ who: VIEWER, pack: 'BD', providers: [bkash], extra: handlers() })
    renderAt(<TransactionDetail />, { path: '/payments/transactions/a1', route: '/payments/transactions/:attemptId', client, roles: VIEWER.roles })
    expect(await screen.findByText('Order SO-2026-000159')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refund' })).toBeDisabled())
    expect(screen.getByRole('button', { name: 'Check status' })).toBeDisabled()
  })

  // BUG-1002: a bKash refund whose answer was lost is handed to the merchant as a manual refund. bKash may already have
  // made it, so the card must say to look in the bKash panel first, never to make the refund there (a second refund).
  it('a manual refund whose answer was lost says to look before refunding', async () => {
    const manual = { id: 'r1', attempt_id: 'a1', seq: 1, amount: { minor: 10000, currency: 'BDT' }, status: 'pending', origin: 'manual', reason: 'Size exchange', created_at: '2026-12-02T10:00:00Z', updated_at: '2026-12-02T10:00:00Z' }
    const lost: AttemptDetail = { ...attempt, refund_mode: 'api', refunds: [manual] } as AttemptDetail
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash], extra: [({ path }) => (path === '/v1/payments/attempts/a1' ? { body: lost } : undefined)] })
    renderAt(<TransactionDetail />, { path: '/payments/transactions/a1', route: '/payments/transactions/:attemptId', client, roles: OWNER.roles })
    expect(await screen.findByText(/lost its answer, so it may already be made/)).toBeInTheDocument()
    expect(screen.getByText(/Look for it in your bKash merchant panel before refunding/)).toBeInTheDocument()
    expect(screen.queryByText(/in your bKash merchant panel, then/)).toBeNull()
  })

  it('a manual refund on a provider without a refund API says to make it in the panel', async () => {
    const manual = { id: 'r1', attempt_id: 'a1', seq: 1, amount: { minor: 10000, currency: 'BDT' }, status: 'pending', origin: 'manual', reason: 'Size exchange', created_at: '2026-12-02T10:00:00Z', updated_at: '2026-12-02T10:00:00Z' }
    const nagadAttempt = { ...attempt, provider: 'nagad', refund_mode: 'manual', refunds: [manual] } as unknown as AttemptDetail
    const { client } = api({ who: OWNER, pack: 'BD', providers: [bkash], extra: [({ path }) => (path === '/v1/payments/attempts/a1' ? { body: nagadAttempt } : undefined)] })
    renderAt(<TransactionDetail />, { path: '/payments/transactions/a1', route: '/payments/transactions/:attemptId', client, roles: OWNER.roles })
    expect(await screen.findByText(/in your Nagad merchant panel, then/)).toBeInTheDocument()
    expect(screen.queryByText(/lost its answer/)).toBeNull()
  })
})
