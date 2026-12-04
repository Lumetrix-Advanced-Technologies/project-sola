import { describe, expect, it } from 'vitest'
import { MODULES } from '../modules'
import { allNavEntries, buildNavGroups, isActivePath, platformNavEntries } from './nav'

describe('console module registry', () => {
  it('has unique module ids and route paths that start with the module id', () => {
    const ids = MODULES.map((m) => m.id)
    expect(new Set(ids).size).toBe(ids.length)
    for (const m of MODULES) {
      for (const r of m.routes) expect(r.path?.split('/')[0]).toBe(m.id)
      for (const n of m.nav) expect(n.to.startsWith(`/${m.id}`)).toBe(true)
    }
  })

  // owletly product map (D-662), from @owletly/ui MODULE_PRODUCT / PRODUCT_ORDER. Order inside a product follows the
  // modules' `order` field.
  it('groups nav by owletly product in family order, owlKEEPER opening on the inbox', () => {
    const groups = buildNavGroups(MODULES)
    expect(groups.map((g) => g.product)).toEqual(['erp', 'keeper', 'live', 'edu', 'xr'])
    const erp = groups.find((g) => g.product === 'erp')
    expect(erp?.items.map((i) => i.label)).toEqual(['Accounts', 'Stock', 'Order risk', 'Profit'])
    const keeper = groups.find((g) => g.product === 'keeper')
    expect(keeper?.items.map((i) => [i.moduleId, i.label])).toEqual([
      ['closer', 'Inbox'],
      ['crm', 'CRM'],
      ['sales', 'Sales'],
      ['checkout', 'Checkout links'],
      ['play', 'Games'],
    ])
    expect(groups.find((g) => g.product === 'edu')?.items.map((i) => [i.moduleId, i.to])).toEqual([['edu', '/edu']])
    expect(groups.find((g) => g.product === 'xr')?.items.map((i) => i.moduleId)).toEqual(['try'])
  })

  it('lists the owletly parent (payments, then plan & billing) after the products', () => {
    expect(platformNavEntries(MODULES).map((e) => [e.moduleId, e.to])).toEqual([
      ['payments', '/payments'],
      ['billing', '/billing'],
    ])
    expect(buildNavGroups(MODULES).flatMap((g) => g.items.map((i) => i.moduleId))).not.toContain('payments')
    const palette = allNavEntries(MODULES).map((e) => e.to)
    expect(palette).toEqual(expect.arrayContaining(['/billing', '/billing/plans', '/payments/providers', '/payments/transactions', '/edu']))
  })

  it('never shows the retired name in a nav label', () => {
    for (const e of allNavEntries(MODULES)) expect(e.label, e.to).not.toMatch(/s[o]la/i)
  })

  it('lists every nav entry for the palette', () => {
    expect(allNavEntries(MODULES)).toHaveLength(MODULES.reduce((n, m) => n + m.nav.length, 0))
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
