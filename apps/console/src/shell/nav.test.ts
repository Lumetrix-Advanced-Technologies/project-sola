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

  it('groups nav by product in family order, closer as inbox → crm → sales → checkout', () => {
    const groups = buildNavGroups(MODULES)
    expect(groups.map((g) => g.product)).toEqual(['books', 'stock', 'closer', 'shield', 'live', 'pulse', 'try', 'play'])
    const closer = groups.find((g) => g.product === 'closer')
    expect(closer?.items.map((i) => i.moduleId)).toEqual(['closer', 'crm', 'sales', 'checkout'])
    expect(closer?.items.map((i) => i.label)).toEqual(['Inbox', 'CRM', 'Sales', 'Checkout links'])
  })

  it('puts parent-family modules (payments) with the workspace items, billing only in the palette', () => {
    expect(platformNavEntries(MODULES).map((e) => [e.moduleId, e.to])).toEqual([['payments', '/payments']])
    const palette = allNavEntries(MODULES).map((e) => e.to)
    expect(palette).toEqual(expect.arrayContaining(['/billing', '/billing/plans', '/payments/providers', '/payments/transactions']))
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
