import { describe, expect, it } from 'vitest'
import { CATALOG, publishedOf } from '../test/fixtures'
import { parseCatalogSetting } from './catalog'
import { PUBLISHED_PRICING, parsePublished, pricingDrift } from './publicPricing'

const catalogue = parseCatalogSetting({ catalog: CATALOG })!

describe('owletly.com/pricing next to the catalogue (review 2, S3)', () => {
  it('reads the committed snapshot the site is built from', () => {
    expect(PUBLISHED_PRICING).not.toBeNull()
    expect(PUBLISHED_PRICING!.views.map((v) => v.currency)).toEqual(['BDT', 'USD', 'AUD'])
    expect(PUBLISHED_PRICING!.fetched_at).toMatch(/^\d{4}-\d{2}-\d{2}T/)
    expect(parsePublished({ catalogs: 'x' })).toBeNull()
    expect(parsePublished(null)).toBeNull()
  })

  it('nothing differs when the page was built from this catalogue', () => {
    expect(pricingDrift(catalogue, publishedOf(catalogue))).toEqual([])
  })

  it('lists the approval, the prices, the modules and the yearly months that differ', () => {
    const page = publishedOf(catalogue)
    const now = {
      ...catalogue,
      status: 'approved' as const,
      annual_months: 11,
      modules: [
        ...catalogue.modules.map((m) => (m.code === 'checkout' ? { ...m, prices: { ...m.prices, BDT: 119_000 } } : m.code === 'pos' ? { ...m, availability: 'available' as const } : m)),
        { code: 'live', name: 'owlLIVE', suite: 'owlLIVE', kind: 'paid' as const, modules: ['live'], prices: { BDT: 199_000, USD: 2_500, AUD: 3_900 }, availability: 'available' as const },
      ],
      bundles: [],
    }
    const lines = pricingDrift(now, page)
    expect(lines.map((l) => l.kind).sort()).toEqual(['added', 'annual', 'availability', 'price', 'removed', 'removed', 'removed', 'status'])
    expect(lines.find((l) => l.kind === 'status')!.text).toBe('Approval: the page still shows the prices as proposed and is not indexed; this catalogue is approved.')
    expect(lines.find((l) => l.kind === 'price')!.text).toMatch(/^owlKEEPER Checkout \(BDT\): .*990 on the page, .*1,190 here\.$/)
    expect(lines.find((l) => l.kind === 'added')!.text).toBe('owlLIVE is not on the page yet.')
    expect(lines.find((l) => l.kind === 'availability')!.text).toBe('owlERP POS & branches: coming soon on the page, on sale here.')
    expect(lines.find((l) => l.kind === 'annual')!.text).toBe('A year costs 10 months on the page, 11 here.')
    expect(lines.filter((l) => l.kind === 'removed').map((l) => l.text)).toEqual(['Social seller (BDT) is still on the page.', 'Social seller (USD) is still on the page.', 'Social seller (AUD) is still on the page.'])
  })
})
