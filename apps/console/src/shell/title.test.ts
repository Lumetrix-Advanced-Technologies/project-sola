import { describe, expect, it } from 'vitest'
import { MODULES } from '../modules'
import { allNavEntries } from './nav'
import { pageTitle } from './title'

describe('pageTitle', () => {
  const entries = allNavEntries(MODULES)

  it('names the page and the brand, lowercase Owletly', () => {
    expect(pageTitle('/closer', entries)).toBe('Inbox – Owletly')
    expect(pageTitle('/edu', entries)).toBe('Academy – Owletly')
    expect(pageTitle('/settings', entries)).toBe('Workspace settings – Owletly')
  })

  it('uses the deepest nav entry a detail page sits under', () => {
    expect(pageTitle('/sales/orders/123', entries)).toBe('Orders – Owletly')
    expect(pageTitle('/edu/lessons/connect-channels', entries)).toBe('Academy – Owletly')
    expect(pageTitle('/stock/products/', entries)).toBe('Products – Owletly')
  })

  it('falls back to the brand alone', () => {
    expect(pageTitle('/', entries)).toBe('Owletly')
    expect(pageTitle('/nowhere', entries)).toBe('Owletly')
  })

  it('never says the retired name', () => {
    for (const e of entries) expect(pageTitle(e.to, entries)).not.toMatch(/s[o]la/i)
  })
})
