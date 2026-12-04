import { describe, expect, it } from 'vitest'
import { MODULES } from '../modules'
import { allNavEntries } from './nav'
import { pageTitle } from './title'

describe('pageTitle', () => {
  const entries = allNavEntries(MODULES)

  it('names the page and the brand, lowercase owletly', () => {
    expect(pageTitle('/closer', entries)).toBe('Inbox – owletly')
    expect(pageTitle('/edu', entries)).toBe('Academy – owletly')
    expect(pageTitle('/settings', entries)).toBe('Workspace settings – owletly')
  })

  it('uses the deepest nav entry a detail page sits under', () => {
    expect(pageTitle('/sales/orders/123', entries)).toBe('Orders – owletly')
    expect(pageTitle('/edu/lessons/connect-channels', entries)).toBe('Academy – owletly')
    expect(pageTitle('/stock/products/', entries)).toBe('Products – owletly')
  })

  it('falls back to the brand alone', () => {
    expect(pageTitle('/', entries)).toBe('owletly')
    expect(pageTitle('/nowhere', entries)).toBe('owletly')
  })

  it('never says the retired name', () => {
    for (const e of entries) expect(pageTitle(e.to, entries)).not.toMatch(/s[o]la/i)
  })
})
