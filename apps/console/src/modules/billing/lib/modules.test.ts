import { describe, expect, it } from 'vitest'
import type { Catalog, CatalogModule, ModuleChange } from '@owletly/sdk/modules/billing'
import { catalogTaxLine, changeCopy, dependentsOf, groupBySuite, initialSelection, isOn, listNames, modulePrice, requiresClosure, sameSelection, taxAside, toggle } from './modules'

const mod = (code: string, over: Partial<CatalogModule> = {}): CatalogModule => ({
  code,
  name: code,
  suite: 'owlKEEPER',
  kind: 'paid',
  availability: 'available',
  requires: [],
  modules: [code],
  monthly_minor: 100000,
  yearly_minor: 1000000,
  ...over,
})

const catalog: Catalog = {
  currency: 'BDT',
  country: 'BD',
  status: 'proposal',
  annual_months: 10,
  tax_inclusive: true,
  tax_label: 'includes VAT 5%',
  issuer: 'Lumetrix · Owletly team',
  modules: [
    mod('base', { name: 'Owletly base', suite: 'Owletly', kind: 'core' }),
    mod('checkout', { name: 'Checkout' }),
    mod('closer', { name: 'Inbox', requires: ['checkout'] }),
    mod('live', { name: 'owlLIVE', suite: 'owlLIVE', requires: ['closer'] }),
    mod('shield', { name: 'Shield', suite: 'owlERP' }),
    mod('connect', { name: 'Connect', suite: 'Owletly' }),
    mod('edu', { name: 'owlEDU Academy', suite: 'owlEDU', kind: 'free', monthly_minor: 0, yearly_minor: 0 }),
    mod('pos', { name: 'Point of sale', suite: 'owlERP', availability: 'coming_soon' }),
  ],
  bundles: [],
}

const none: ModuleChange = { kind: 'none', added: [], removed: [], restored: [], switched_off: [], switched_on: [], prorated_minor: 0, renewal_minor: 0 }
const fmt = (iso: string) => iso.slice(0, 10)
const name = (c: string) => catalog.modules.find((m) => m.code === c)?.name ?? c
const VAT5 = { status: 'computed', inclusive: true, code: 'VAT5', rate_bps: 500, label: 'includes VAT 5%' }
const q = { currency: 'BDT', interval: 'month' as const, total_minor: 497000, tax: VAT5 }

describe('module selection', () => {
  it('adds what a module needs, transitively, and says so', () => {
    expect(requiresClosure('live', catalog)).toEqual(['closer', 'checkout'])
    const r = toggle({ modules: [], switchOff: [] }, 'live', catalog)
    expect(r.selection.modules.sort()).toEqual(['checkout', 'closer', 'live'])
    expect(r.alsoAdded.sort()).toEqual(['checkout', 'closer'])
  })

  it('removing a module removes the ones that need it (never leaves an impossible selection)', () => {
    expect(dependentsOf('checkout', ['checkout', 'closer', 'live', 'shield'], catalog).sort()).toEqual(['closer', 'live'])
    const r = toggle({ modules: ['checkout', 'closer', 'live', 'shield'], switchOff: [] }, 'checkout', catalog)
    expect(r.selection.modules).toEqual(['shield'])
    expect(r.alsoRemoved.sort()).toEqual(['closer', 'live'])
  })

  it('core modules cannot be toggled, coming-soon ones cannot be added, owlEDU switches off and on (free)', () => {
    const sel = { modules: ['shield'], switchOff: [] }
    expect(toggle(sel, 'base', catalog).selection).toBe(sel)
    expect(toggle(sel, 'pos', catalog).selection).toBe(sel)
    const off = toggle(sel, 'edu', catalog).selection
    expect(off.switchOff).toEqual(['edu'])
    expect(isOn(catalog.modules.find((m) => m.code === 'edu')!, off)).toBe(false)
    expect(toggle(off, 'edu', catalog).selection.switchOff).toEqual([])
    expect(isOn(catalog.modules[0]!, off)).toBe(true)
  })

  it('starts from the items that renew (a module ending with the period is not picked) and the switched-off free modules', () => {
    const sel = initialSelection(
      { ...catalog, switched_off: ['edu'] },
      {
        items: [
          { code: 'shield', status: 'active', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '' },
          { code: 'connect', status: 'removing', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '', remove_at: '2027-01-01' },
          { code: 'base', status: 'active', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '' },
        ],
      },
    )
    expect(sel).toEqual({ modules: ['shield'], switchOff: ['edu'] })
  })

  it('a locked page’s ?add= picks the module with what it needs; a ladder workspace starts from the catalogue’s current modules', () => {
    const withCurrent = { ...catalog, modules: catalog.modules.map((m) => (m.code === 'shield' ? { ...m, current: true } : m)) }
    expect(initialSelection(withCurrent, null, 'closer').modules.sort()).toEqual(['checkout', 'closer', 'shield'])
    expect(initialSelection(withCurrent, null, 'unknown').modules).toEqual(['shield'])
    expect(initialSelection({ ...catalog, switched_off: ['edu'] }, null, 'edu').switchOff).toEqual([])
  })

  it('a ladder plan (no items) starts from the catalogue modules its plan already gives, never silently dropping them', () => {
    const growth = { items: [], switched_off: [], entitlements: { modules: ['books', 'stock', 'checkout', 'closer', 'shield', 'edu', 'pos'] } }
    // live needs owlLIVE (not in the plan), connect is not in it, pos is not sold yet
    expect(initialSelection(catalog, growth).modules.sort()).toEqual(['checkout', 'closer', 'shield'])
    // the catalogue's own current marks win when the server sends them
    const withCurrent = { ...catalog, modules: catalog.modules.map((m) => (m.code === 'shield' ? { ...m, current: true } : m)) }
    expect(initialSelection(withCurrent, growth).modules).toEqual(['shield'])
    // items (the per-module plan) win over the plan's entitlements
    expect(initialSelection(catalog, { ...growth, items: [{ code: 'connect', status: 'active', unit_amount_minor: 1, currency: 'BDT', source: 'checkout', added_at: '' }] }).modules).toEqual(['connect'])
  })

  it('compares selections ignoring order and groups suites in the family order', () => {
    expect(sameSelection({ modules: ['a', 'b'], switchOff: [] }, { modules: ['b', 'a'], switchOff: [] })).toBe(true)
    expect(sameSelection({ modules: ['a'], switchOff: ['edu'] }, { modules: ['a'], switchOff: [] })).toBe(false)
    expect(groupBySuite(catalog.modules).map((g) => g.suite)).toEqual(['Owletly', 'owlERP', 'owlKEEPER', 'owlLIVE', 'owlEDU'])
  })

  it('prices and names read naturally', () => {
    expect(listNames(['a', 'b', 'c'], (c) => c.toUpperCase())).toBe('A, B and C')
    expect(modulePrice(catalog.modules[1]!, 'BDT', 'year')).toBe(modulePrice({ monthly_minor: 1000000, yearly_minor: 1000000, kind: 'paid' }, 'BDT', 'month'))
    expect(modulePrice(catalog.modules[6]!, 'BDT', 'month')).toBe('Free')
  })
})

describe('what changes when (P2c)', () => {
  it('an upgrade starts now and charges the prorated difference to the period end', () => {
    const c = changeCopy({ ...none, kind: 'upgrade', added: ['connect'], prorated_minor: 124500, renewal_minor: 646000 }, q, name, fmt, '2027-01-07T00:00:00Z')
    expect(c.pays).toBe(true)
    expect(c.action).toMatch(/^Pay .*1,245 now$/)
    expect(c.lines.map((l) => l.when)).toEqual(['now', 'money', 'later'])
    expect(c.lines[0]!.text).toBe('Connect starts as soon as you pay.')
    expect(c.lines[1]!.text).toMatch(/1,245 today, tax included: the difference for the rest of this period, until 2027-01-07\./)
    expect(c.lines[2]!.text).toMatch(/^From 2027-01-07: .*6,460 a month, tax included\.$/)
  })

  it('a removal ends at the period end, is not refunded, and nothing is charged now', () => {
    const c = changeCopy({ ...none, kind: 'immediate', removed: ['shield'], remove_at: '2027-01-07T00:00:00Z', renewal_minor: 248000 }, q, name, fmt)
    expect(c.pays).toBe(false)
    expect(c.action).toBe('Confirm changes')
    expect(c.lines.find((l) => l.when === 'later' && l.text.startsWith('Shield'))!.text).toBe(
      'Shield keeps working until 2027-01-07, then ends. It is not renewed; the rest of this period is not refunded.',
    )
  })

  it('a purchase is paid now and starts on payment; a ladder plan’s change waits for its renewal', () => {
    const p = changeCopy({ ...none, kind: 'purchase', added: ['shield'], renewal_minor: 497000 }, q, name, fmt)
    expect(p.pays).toBe(true)
    expect(p.action).toMatch(/^Pay .*4,970 and start$/)
    const s = changeCopy({ ...none, kind: 'scheduled', starts_at: '2027-01-07T00:00:00Z', renewal_minor: 497000 }, q, name, fmt)
    expect(s.pays).toBe(false)
    expect(s.lines[0]!.text).toBe('Your modules start on 2027-01-07, when your current plan renews. Nothing is charged now.')
  })

  // Review 2 (S4): the copy said "tax included" even when the quote carried no tax (an issuer not registered for VAT,
  // an unconfigured regime: the server's tax.inclusive false, no code) while the summary said "No tax".
  it('says "tax included" only when the amount carries tax; otherwise no tax charged, or the zero-rated label', () => {
    const notRegistered = { ...q, tax: { status: 'not_registered', inclusive: false, rate_bps: 0 } }
    const up = { ...none, kind: 'upgrade' as const, added: ['connect'], prorated_minor: 124500, renewal_minor: 646000 }
    for (const c of [
      changeCopy(up, notRegistered, name, fmt, '2027-01-07T00:00:00Z'),
      changeCopy({ ...none, kind: 'purchase', added: ['shield'], renewal_minor: 497000 }, notRegistered, name, fmt),
    ]) {
      expect(c.lines.map((l) => l.text).join(' ')).not.toMatch(/tax included/)
      expect(c.lines.map((l) => l.text).join(' ')).toMatch(/no tax charged/)
    }
    expect(changeCopy(up, notRegistered, name, fmt, '2027-01-07T00:00:00Z').lines[1]!.text).toMatch(/1,245 today, no tax charged: the difference/)
    const exportQ = { currency: 'USD', interval: 'month' as const, total_minor: 7800, tax: { status: 'computed', inclusive: true, code: 'GST_EXPORT', rate_bps: 0, label: 'GST-free export' } }
    expect(changeCopy({ ...none, kind: 'purchase', added: ['shield'], renewal_minor: 7800 }, exportQ, name, fmt).lines[0]!.text).toMatch(/^You pay \S*78 now, GST-free export, with/)
    // the common case keeps its copy
    expect(changeCopy({ ...none, kind: 'purchase', added: ['shield'], renewal_minor: 497000 }, q, name, fmt).lines[0]!.text).toMatch(/4,970 now, tax included, with the wallet/)
    // an exclusive price list: the total carries the tax, a price-based amount does not
    const plus = { status: 'computed', inclusive: false, code: 'VAT15', rate_bps: 1500, label: 'plus VAT 15%' }
    expect(taxAside(plus, { total: true })).toBe('tax included')
    expect(taxAside(plus)).toBe('plus VAT 15%')
    expect(taxAside({ status: 'unconfigured', inclusive: false, rate_bps: 0 })).toBe('no tax charged')
    // the catalogue's line above the modules
    expect(catalogTaxLine({ tax_label: 'includes VAT 5%' })).toBe('Every price includes VAT 5%.')
    // a tax-exclusive price list reads as a sentence, not "Every price plus VAT 15%."
    expect(catalogTaxLine({ tax_label: 'plus VAT 15%' })).toBe('VAT 15% is added to every price.')
    expect(catalogTaxLine({ tax_label: 'GST-free export' })).toBe('GST-free export: no tax is added to these prices.')
    expect(catalogTaxLine({ tax_label: '' })).toBe('No tax is charged on these prices.')
  })

  it('owlEDU switches at once and is free; no change disables the button', () => {
    const c = changeCopy({ ...none, kind: 'immediate', switched_off: ['edu'] }, q, name, fmt)
    expect(c.lines).toEqual([{ when: 'now', text: 'owlEDU Academy switches off now for everyone in the workspace. It is free; switch it on again any time.' }])
    expect(changeCopy(none, q, name, fmt).nothing).toBe(true)
  })
})
