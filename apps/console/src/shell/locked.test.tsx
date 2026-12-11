import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { MODULES } from '../modules'
import { fakeApi, me, renderAt } from '../modules/payments/test/harness'
import { lockedModules, moduleOfPath, unlocksOf } from './locked'
import { ModuleLocked } from './ModuleLocked'

describe('module entitlements in the nav (P2b)', () => {
  it('locks the modules /me reports switched off, never billing, and nothing while /me loads', () => {
    const locked = lockedModules([
      { id: 'connect', enabled: false },
      { id: 'billing', enabled: false },
      { id: 'books', enabled: true },
      { id: 'edu', enabled: false },
    ])
    expect([...locked].sort()).toEqual(['connect', 'edu'])
    expect(lockedModules(undefined).size).toBe(0)
  })

  it('maps a page to its module by the first path segment', () => {
    expect(moduleOfPath('/apps/connections/c1', MODULES)).toBe('connect')
    expect(moduleOfPath('/edu/lessons/x', MODULES)).toBe('edu')
    expect(moduleOfPath('/billing/modules', MODULES)).toBe('billing')
    expect(moduleOfPath('/', MODULES)).toBeNull()
    expect(moduleOfPath('/settings', MODULES)).toBeNull()
  })

  it('says what each module unlocks; base modules are part of every plan', () => {
    expect(unlocksOf('connect').code).toBe('connect')
    expect(unlocksOf('edu').free).toBe(true)
    expect(unlocksOf('books').code).toBe('base')
  })
})

describe('<ModuleLocked>', () => {
  const catalog = {
    currency: 'BDT',
    country: 'BD',
    status: 'proposal',
    annual_months: 10,
    tax_inclusive: true,
    tax_label: 'includes VAT 5%',
    issuer: 'Lumetrix · Owletly team',
    modules: [
      {
        code: 'connect',
        name: 'Owletly connect',
        description: 'Sell on WooCommerce, Shopify, Daraz, Meta and more from one stock and one order list.',
        suite: 'Owletly',
        kind: 'paid',
        availability: 'available',
        requires: [],
        modules: ['connect'],
        monthly_minor: 249000,
        yearly_minor: 2490000,
      },
    ],
    bundles: [],
  }

  it('offers the owner "Add to my plan" with the module picked, and its price', async () => {
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/billing/catalog' ? { body: catalog } : undefined),
    ])
    renderAt(<ModuleLocked moduleId="connect" />, { path: '/apps', client, roles: ['owner'] })
    expect(await screen.findByRole('heading', { name: 'Owletly connect is not in your plan' })).toBeInTheDocument()
    expect(screen.getByText(/Sell on WooCommerce, Shopify, Daraz/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Add to my plan' })).toHaveAttribute('href', '/billing/modules?add=connect')
    expect(screen.getByText(/a month, includes VAT 5%/)).toBeInTheDocument()
  })

  // Review 2 (S4): the page quoted only the module's own price and said "It starts as soon as you add it; you pay only
  // for the rest of this period", while the configurator also adds what it requires (live → inbox → checkout) and a
  // workspace without a paid modular plan pays first (purchase) or starts at its renewal (scheduled).
  it('names the modules it needs with the price together, and promises no timing the configurator may not keep', async () => {
    const mod = (code: string, name: string, monthly: number, requires: string[] = [], over: object = {}) => ({
      code,
      name,
      suite: 'owlKEEPER',
      kind: 'paid',
      availability: 'available',
      requires,
      modules: [code],
      monthly_minor: monthly,
      yearly_minor: monthly * 10,
      ...over,
    })
    const withLive = (checkoutCurrent: boolean) => ({
      ...catalog,
      modules: [
        mod('checkout', 'owlKEEPER Checkout', 99000, [], checkoutCurrent ? { current: true, status: 'active' } : {}),
        mod('closer', 'owlKEEPER Inbox & AI agent', 299000, ['checkout']),
        mod('live', 'owlLIVE', 199000, ['closer'], { suite: 'owlLIVE' }),
      ],
    })
    const render = (cat: object) => {
      const { client } = fakeApi([
        ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
        ({ path }) => (path === '/v1/billing/catalog' ? { body: cat } : undefined),
      ])
      return renderAt(<ModuleLocked moduleId="live" />, { path: '/live', client, roles: ['owner'] })
    }
    const first = render(withLive(false))
    const price = await screen.findByText(/a month, includes VAT 5%/)
    expect(price).toHaveTextContent(/It needs owlKEEPER Inbox & AI agent and owlKEEPER Checkout, which are added with it: .*5,970 a month together/)
    expect(price).not.toHaveTextContent(/starts as soon as you add it|only for the rest of this period/)
    expect(screen.getByText(/before you pay/)).toBeInTheDocument()
    first.unmount()
    // a module the workspace already has is not added again
    render(withLive(true))
    const again = await screen.findByText(/a month, includes VAT 5%/)
    expect(again).toHaveTextContent(/It needs owlKEEPER Inbox & AI agent, which is added with it: .*4,980 a month together/)
    expect(again).not.toHaveTextContent(/Checkout/)
  })

  it('tells other roles to ask the owner, without reading billing', async () => {
    const { client, calls } = fakeApi([({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['sales'], permissions: ['*.read'], pack: 'BD' }) } : undefined)])
    renderAt(<ModuleLocked moduleId="edu" />, { path: '/edu', client, roles: ['sales'] })
    expect(await screen.findByText('Ask the workspace owner to add it.')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'owlEDU Academy is switched off' })).toBeInTheDocument()
    expect(calls.some((c) => c.path.startsWith('/v1/billing'))).toBe(false)
  })
})
