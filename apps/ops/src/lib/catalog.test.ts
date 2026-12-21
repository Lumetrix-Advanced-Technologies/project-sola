import { describe, expect, it } from 'vitest'
import {
  annualFreeMonths,
  applyDrafts,
  bundleListPrice,
  catalogCurrencies,
  catalogPatch,
  everythingPrice,
  isIsoDate,
  nextCatalog,
  parseCatalogSetting,
  parsePrice,
  priceChanges,
  priceInput,
  priceKey,
  validateCatalog,
  type CatalogSettings,
} from './catalog'

import { CATALOG } from '../test/fixtures'

const cat = parseCatalogSetting({ catalog: CATALOG })!

describe('the module catalogue as ops edits it', () => {
  it('reads billing’s catalog setting; none without modules', () => {
    expect(cat.status).toBe('proposal')
    expect(cat.modules.map((m) => m.code)).toEqual(['base', 'checkout', 'closer', 'shield', 'edu', 'pos'])
    expect(cat.modules[2]!.requires).toEqual(['checkout'])
    expect(cat.pilot).toEqual({ charging: false, discount_bps: 5000, months: 6, note: 'free until CF-24' })
    expect(parseCatalogSetting({ catalog: { ...CATALOG, modules: [] } })).toBeNull()
    expect(parseCatalogSetting({})).toBeNull()
    expect(catalogCurrencies(cat)).toEqual(['BDT', 'USD', 'AUD'])
    expect(catalogCurrencies({ modules: [{ ...cat.modules[0]!, prices: { EUR: 1, AUD: 1, BDT: 1, CAD: 1, USD: 1 } }], bundles: [] })).toEqual(['BDT', 'USD', 'AUD', 'CAD', 'EUR'])
  })

  it('prices as typed: major units in, minor units out', () => {
    expect(priceInput(149_000, 'BDT')).toBe('1490')
    expect(priceInput(1_950, 'USD')).toBe('19.50')
    expect(priceInput(undefined, 'USD')).toBe('')
    expect(parsePrice('1490', 'BDT')).toBe(149_000)
    expect(parsePrice('1,490.5', 'BDT')).toBe(149_050)
    expect(parsePrice('19.99', 'USD')).toBe(1_999)
    for (const bad of ['', '-5', '12.345', 'abc', '1e3']) expect(parsePrice(bad, 'USD'), bad).toBeNull()
  })

  it('drafts apply to the catalogue and list as changes; free modules never get a price', () => {
    const drafts = { [priceKey({ kind: 'module', code: 'closer', currency: 'BDT' })]: '3490', 'bundle:social_seller:USD': '64', 'module:edu:BDT': '10' }
    const edited = applyDrafts(cat, drafts)
    expect(edited.modules.find((m) => m.code === 'closer')!.prices!.BDT).toBe(349_000)
    expect(edited.modules.find((m) => m.code === 'edu')!.prices).toEqual({})
    expect(priceChanges(cat, edited)).toEqual([
      { kind: 'module', code: 'closer', currency: 'BDT', name: 'owlKEEPER Inbox & AI agent', from: 299_000, to: 349_000 },
      { kind: 'bundle', code: 'social_seller', currency: 'USD', name: 'Social seller', from: 5_900, to: 6_400 },
    ])
    expect(priceChanges(cat, cat)).toEqual([])
  })

  it('refuses what owletly-core refuses: bad input, a bundle above its modules’ sum or at 0, an approval without who and when', () => {
    expect(validateCatalog(cat)).toEqual({})
    expect(validateCatalog(cat, { 'module:shield:BDT': '19,90.x' })).toEqual({ 'module:shield:BDT': 'Type an amount like 1490 or 19.50.' })
    expect(validateCatalog(cat, { 'module:shield:BDT': '' })['module:shield:BDT']).toMatch(/needs a price in every currency/)
    expect(bundleListPrice(cat, cat.bundles[0]!, 'BDT')).toBe(597_000)
    const tooDear = applyDrafts(cat, { 'bundle:social_seller:BDT': '6000' })
    expect(validateCatalog(tooDear)['bundle:social_seller:BDT']).toMatch(/At most its modules’ sum \(৳5,970\)/)
    expect(validateCatalog(applyDrafts(cat, { 'bundle:social_seller:BDT': '0' }))['bundle:social_seller:BDT']).toMatch(/more than nothing/)
    const missing: CatalogSettings = { ...cat, modules: cat.modules.map((m) => (m.code === 'shield' ? { ...m, prices: { BDT: 1, USD: 1 } } : m)) }
    expect(validateCatalog(missing)['module:shield:AUD']).toBe('Every sold module needs a AUD price.')
    // a coming-soon module may miss a currency
    expect(validateCatalog({ ...cat, modules: cat.modules.map((m) => (m.code === 'pos' ? { ...m, prices: {} } : m)) })).toEqual({})
    expect(validateCatalog({ ...cat, status: 'approved' }).status).toMatch(/names who approved it/)
  })

  it('new prices on an approved catalogue make it a proposal again, unless the founders’ approval is recorded with them', () => {
    const approved: CatalogSettings = { ...cat, status: 'approved', approved_by: 'Founders (A. Rahman)', approved_on: '2026-12-20' }
    const edited = applyDrafts(approved, { 'module:checkout:BDT': '1190' })
    expect(nextCatalog(approved, edited, null)).toMatchObject({ status: 'proposal', approved_by: '', approved_on: '' })
    expect(nextCatalog(approved, approved, null).status).toBe('approved') // nothing changed
    expect(nextCatalog(approved, edited, { by: ' Founders ', on: '2026-12-21', note: 'Q1 prices' })).toMatchObject({
      status: 'approved',
      approved_by: 'Founders',
      approved_on: '2026-12-21',
      note: 'Q1 prices',
    })
    expect(nextCatalog(cat, cat, { by: 'Founders', on: '2026-12-21' }).note).toBe('Engineering’s proposal')
    expect(catalogPatch(cat)).toEqual({ catalog: cat })
  })

  it('small facts: dates, free months, the whole suite’s price', () => {
    expect(isIsoDate('2026-12-21')).toBe(true)
    expect(isIsoDate('21/12/2026')).toBe(false)
    expect(isIsoDate('2026-13-40')).toBe(false)
    expect(annualFreeMonths(10)).toBe(2)
    expect(everythingPrice(cat, 'BDT')).toEqual({ list: 746_000, bundle: 'social_seller', total: 628_000 })
  })
})
