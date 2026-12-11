// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { readSnapshot, type CatalogView } from './catalog'
import { bringers, closedSelections, closure, formatPrice, maximal, pickable, priceSelection } from './quote'

const data = readSnapshot()
const view = (c: string) => data.catalogs.find((v) => v.currency === c)!
const bdt = view('BDT')

describe('pricing a selection like owletly-core’s quote', () => {
  it('the base alone; owlEDU is free and coming-soon modules are not sold', () => {
    const p = priceSelection(bdt, [])
    expect(p.monthly_minor).toBe(149_000)
    expect(p.bundle).toBeNull()
    expect(priceSelection(bdt, ['edu', 'pos']).monthly_minor).toBe(149_000)
    expect(pickable(bdt).map((m) => m.code)).not.toContain('pos')
    expect(pickable(bdt).map((m) => m.code)).not.toContain('edu')
  })

  it('the proposal’s worked examples (kb/product/pricing.md §2.2): base + social seller, the whole suite', () => {
    // checked against GET /public/v1/billing/quote on owletly-core: 628000 BDT with the social_seller bundle
    const social = priceSelection(bdt, ['closer', 'shield']) // checkout comes with the inbox
    expect(social.modules).toEqual(['checkout', 'closer', 'shield'])
    expect(social.bundle).toEqual({ code: 'social_seller', name: 'Social seller', saving_minor: 118_000 })
    expect(social.monthly_minor).toBe(628_000)
    expect(social.yearly_minor).toBe(6_280_000) // 10 months
    const all = pickable(bdt).map((m) => m.code)
    expect(priceSelection(bdt, all).monthly_minor).toBe(998_000)
    expect(priceSelection(view('USD'), all)).toMatchObject({ monthly_minor: 11_800, bundle: { code: 'suite', saving_minor: 7_100 } })
    expect(priceSelection(view('AUD'), all).monthly_minor).toBe(17_800)
  })

  it('the largest saving wins when several bundles fit; a tie keeps the first', () => {
    const multi = priceSelection(bdt, ['connect', 'checkout', 'shield', 'pulse', 'closer'])
    // social seller saves Tk 1,180; multichannel saves Tk 1,470
    expect(multi.bundle?.code).toBe('multichannel')
    const c: CatalogView = {
      ...bdt,
      bundles: [
        { code: 'a', name: 'A', description: '', modules: ['checkout', 'shield'], monthly_minor: 100_000, list_minor: 0, saving_minor: 0 },
        { code: 'b', name: 'B', description: '', modules: ['shield', 'checkout'], monthly_minor: 100_000, list_minor: 0, saving_minor: 0 },
      ],
    }
    expect(priceSelection(c, ['checkout', 'shield']).bundle?.code).toBe('a')
  })

  it('requires: the inbox brings checkout, live brings the inbox and checkout', () => {
    expect([...closure(bdt, ['live'])].sort()).toEqual(['checkout', 'closer', 'live'])
    expect(bringers(bdt, 'checkout').sort()).toEqual(['checkout', 'closer', 'live'])
    expect(bringers(bdt, 'shield')).toEqual(['shield'])
  })

  it('every distinct selection once: 4 states of checkout/inbox/live × 2^5 others = 128', () => {
    const sel = closedSelections(bdt)!
    expect(sel).toHaveLength(128)
    expect(new Set(sel.map((s) => s.join(','))).size).toBe(128)
    for (const s of sel) expect([...closure(bdt, s)].sort()).toEqual([...s].sort()) // closed
    expect(closedSelections(bdt, 100)).toBeNull() // the page then shows no running total
  })

  it('maximal members: picking exactly these makes the selection', () => {
    expect(maximal(bdt, ['checkout', 'closer', 'shield'])).toEqual(['closer', 'shield'])
    expect(maximal(bdt, ['checkout', 'closer', 'live'])).toEqual(['live'])
    for (const s of closedSelections(bdt)!) expect([...closure(bdt, maximal(bdt, s))].sort()).toEqual([...s].sort())
  })

  it('formats each currency the way its buyers read it', () => {
    expect(formatPrice(628_000, 'BDT')).toBe('Tk 6,280')
    expect(formatPrice(14_900_000, 'BDT')).toBe('Tk 1,49,000')
    expect(formatPrice(11_800, 'USD')).toBe('US$118')
    expect(formatPrice(178_000, 'AUD')).toBe('A$1,780')
    expect(formatPrice(2_950, 'AUD')).toBe('A$29.50')
    expect(formatPrice(5, 'USD')).toBe('US$0.05')
  })
})
