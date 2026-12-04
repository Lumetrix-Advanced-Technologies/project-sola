import { describe, expect, it } from 'vitest'
import { documentTitle, isActivePath, navItemFor, OPS_NAV } from '../shell/nav'
import { sectionKey } from '../shell/OpsLayout'
import { familyOf, featureName, groupByFamily } from './family'

describe('the owletly family in ops', () => {
  it('puts every module in its product (D-662), ops with the parent', () => {
    expect(['books', 'stock', 'shield', 'pulse'].map((m) => familyOf(m))).toEqual(['erp', 'erp', 'erp', 'erp'])
    expect(['crm', 'sales', 'closer', 'checkout', 'play'].map((m) => familyOf(m))).toEqual(['keeper', 'keeper', 'keeper', 'keeper', 'keeper'])
    expect(familyOf('live')).toBe('live')
    expect(familyOf('edu')).toBe('edu')
    expect(familyOf('try')).toBe('xr')
    expect(['identity', 'payments', 'billing', 'ops'].map((m) => familyOf(m))).toEqual(['platform', 'platform', 'platform', 'platform'])
    // a module the brand map does not know yet follows its manifest
    expect(familyOf('newthing', 'live')).toBe('live')
    expect(familyOf('newthing', 'owletly')).toBe('platform')
  })

  it('groups in family order and keeps each group in the incoming order', () => {
    const mods = ['try', 'books', 'ops', 'closer', 'identity', 'stock', 'edu'].map((id) => ({ id }))
    const groups = groupByFamily(mods, (m) => m)
    expect(groups.map((g) => g.id)).toEqual(['platform', 'erp', 'keeper', 'edu', 'xr'])
    expect(groups[0]!.items.map((m) => m.id)).toEqual(['ops', 'identity'])
    expect(groups[1]!.items.map((m) => m.id)).toEqual(['books', 'stock'])
    expect(groups[0]!.product.name).toBe('owletly')
    expect(groups.find((g) => g.id === 'xr')!.product.name).toBe('owlXR')
  })

  it('names a module by its feature inside the product', () => {
    expect(featureName('owlERP · Books')).toBe('Books')
    expect(featureName('owlKEEPER · Inbox & AI agent')).toBe('Inbox & AI agent')
    expect(featureName('owletly ops')).toBe('owletly ops')
  })
})

describe('ops navigation', () => {
  it('has the owlEDU academy and no user-visible Owletly', () => {
    const academy = OPS_NAV.find((n) => n.to === '/academy')
    expect(academy?.label).toBe('Academy')
    expect(academy?.product).toBe('edu')
    for (const n of OPS_NAV) expect(`${n.label} ${n.description}`).not.toMatch(/\bS[o]la\b|\bs[o]la\b(?!-)/)
  })

  it('titles the tab per section', () => {
    expect(documentTitle('/')).toBe('owletly ops')
    expect(documentTitle('/academy/lessons/123')).toBe('Academy · owletly ops')
    expect(documentTitle('/payments/contingency')).toBe('Payments · owletly ops')
    expect(documentTitle('/nowhere')).toBe('owletly ops')
    expect(navItemFor('/modules/books')?.label).toBe('Modules')
    expect(isActivePath('/academy/courses/1', '/academy')).toBe(true)
  })

  it('plays the page entrance per section and record, not per tab', () => {
    expect(sectionKey('/')).toBe('/')
    expect(sectionKey('/academy')).toBe('/academy')
    expect(sectionKey('/academy/lessons/abc')).toBe('/academy/lessons/abc')
    expect(sectionKey('/academy/lessons/abc/extra')).toBe('/academy/lessons/abc')
  })
})
