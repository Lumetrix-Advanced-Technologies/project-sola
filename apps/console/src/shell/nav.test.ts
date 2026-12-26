import { describe, expect, it } from 'vitest'
import { MODULES } from '../modules'
import { activeOf, allNavEntries, buildNavGroups, isActivePath, platformNavEntries } from './nav'

describe('console module registry', () => {
  // connect lives at /apps: the path the API sends the owner back to after a platform's consent (connect's
  // console_url, D-748; Meta's /apps/channels).
  const PATH_OF: Record<string, string> = { connect: 'apps' }

  it('has unique module ids and route paths that start with the module id (or its documented path)', () => {
    const ids = MODULES.map((m) => m.id)
    expect(new Set(ids).size).toBe(ids.length)
    for (const m of MODULES) {
      const base = PATH_OF[m.id] ?? m.id
      for (const r of m.routes) expect(r.path?.split('/')[0]).toBe(base)
      for (const n of m.nav) expect(n.to.startsWith(`/${base}`)).toBe(true)
    }
  })

  // owletly product map (D-662), from @owletly/ui MODULE_PRODUCT / PRODUCT_ORDER. Order inside a product follows the
  // modules' `order` field.
  it('groups nav by Owletly product in family order, owlKEEPER opening on the inbox', () => {
    const groups = buildNavGroups(MODULES)
    expect(groups.map((g) => g.product)).toEqual(['erp', 'keeper', 'live', 'edu', 'xr'])
    const erp = groups.find((g) => g.product === 'erp')
    expect(erp?.items.map((i) => i.label)).toEqual(['Accounts', 'Stock', 'Point of sale', 'Order risk', 'Profit'])
    const keeper = groups.find((g) => g.product === 'keeper')
    expect(keeper?.items.map((i) => [i.moduleId, i.label])).toEqual([
      ['closer', 'Inbox'],
      ['crm', 'CRM'],
      ['sales', 'Sales'],
      ['checkout', 'Checkout links'],
      ['play', 'Games'],
      ['pilot', 'Autopilot'],
    ])
    expect(groups.find((g) => g.product === 'edu')?.items.map((i) => [i.moduleId, i.to])).toEqual([['edu', '/edu']])
    expect(groups.find((g) => g.product === 'xr')?.items.map((i) => i.moduleId)).toEqual(['try'])
  })

  it('lists the Owletly parent (apps & channels, payments, plan & billing, developer) after the products', () => {
    expect(platformNavEntries(MODULES).map((e) => [e.moduleId, e.to])).toEqual([
      ['connect', '/apps'],
      ['payments', '/payments'],
      ['billing', '/billing'],
      ['developer', '/developer'],
    ])
    expect(buildNavGroups(MODULES).flatMap((g) => g.items.map((i) => i.moduleId))).not.toContain('payments')
    const palette = allNavEntries(MODULES).map((e) => e.to)
    expect(palette).toEqual(expect.arrayContaining(['/billing', '/billing/tokens', '/billing/products', '/billing/plans', '/payments/providers', '/payments/transactions', '/edu', '/apps', '/apps/meta', '/developer']))
  })

  it('never shows the retired name in a nav label', () => {
    for (const e of allNavEntries(MODULES)) expect(e.label, e.to).not.toMatch(/s[o]la/i)
  })

  it('lists every nav entry for the palette', () => {
    expect(allNavEntries(MODULES)).toHaveLength(MODULES.reduce((n, m) => n + m.nav.length, 0))
  })
})

describe('activeOf', () => {
  it('marks only the most specific entry that matches', () => {
    expect(activeOf('/billing/tokens', ['/payments', '/billing', '/billing/tokens'])).toBe('/billing/tokens')
    expect(activeOf('/billing/invoices/1', ['/billing', '/billing/tokens'])).toBe('/billing')
    expect(activeOf('/settings', ['/billing'])).toBeNull()
  })
})

describe('isActivePath', () => {
  it('matches the page and its descendants only', () => {
    expect(isActivePath('/books', '/books')).toBe(true)
    expect(isActivePath('/books/journals/1', '/books')).toBe(true)
    expect(isActivePath('/bookshelf', '/books')).toBe(false)
    expect(isActivePath('/books', '/')).toBe(false)
    expect(isActivePath('/', '/')).toBe(true)
  })
})
