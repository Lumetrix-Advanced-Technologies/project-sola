// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it, vi } from 'vitest'
import { PRICING_CURRENCIES, SNAPSHOT_PATH, fetchPricing, loadPricing, parseCatalog, parsePricing, pricingDiff, readSnapshot } from './catalog'

const raw = JSON.parse(readFileSync(SNAPSHOT_PATH, 'utf8')) as { catalogs: Record<string, unknown>[] }
const respond = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })

describe('the pricing page’s catalogue', () => {
  it('the snapshot is GET /public/v1/billing/catalog in BDT, USD and AUD, the same modules in each', () => {
    const data = readSnapshot()
    expect(data.catalogs.map((c) => c.currency)).toEqual([...PRICING_CURRENCIES])
    expect(data.catalogs.map((c) => c.country)).toEqual(['BD', 'US', 'AU'])
    for (const c of data.catalogs) {
      expect(c.issuer).toBe('Lumetrix · Owletly team') // B-01: the only public issuer line
      expect(c.modules.find((m) => m.code === 'edu')).toMatchObject({ kind: 'free', monthly_minor: 0 }) // B-10
      expect(c.modules.filter((m) => m.kind === 'core').map((m) => m.code)).toEqual(['base'])
    }
  })

  it('refuses a shape it cannot price, naming the field', () => {
    const bdt = raw.catalogs[0]!
    expect(() => parseCatalog({ ...bdt, status: 'draft' })).toThrow(/status "draft"/)
    expect(() => parseCatalog({ ...bdt, modules: [{ ...(bdt.modules as object[])[0], monthly_minor: 1.5 }] })).toThrow(/monthly_minor must be a whole number/)
    expect(() => parseCatalog({ ...bdt, modules: (bdt.modules as Array<{ kind: string }>).filter((m) => m.kind !== 'core') })).toThrow(/no core module/)
    expect(() => parseCatalog({ ...bdt, modules: (bdt.modules as Array<{ code: string }>).filter((m) => m.code !== 'checkout') })).toThrow(/closer requires unknown module checkout/)
    const usd = raw.catalogs[1]!
    expect(() => parsePricing({ catalogs: [bdt, { ...usd, modules: (usd.modules as object[]).slice(0, -1) }] })).toThrow(/USD catalogue lists other modules/)
    expect(() => parsePricing({ catalogs: [{ ...bdt, currency: 'EUR' }] })).toThrow(/none of BDT, USD, AUD/)
  })

  it('fetches every currency from the API named at build time', async () => {
    const fetchFn = vi.fn(async (url: string) => respond(raw.catalogs.find((c) => url.endsWith(`currency=${c.currency as string}`))))
    const data = await fetchPricing('https://api.owletly.test/', fetchFn as unknown as typeof fetch, new Date('2026-12-07T10:00:00Z'))
    expect(fetchFn.mock.calls.map((c) => c[0])).toEqual(PRICING_CURRENCIES.map((c) => `https://api.owletly.test/public/v1/billing/catalog?currency=${c}`))
    expect(data).toMatchObject({ source: 'https://api.owletly.test', fetched_at: '2026-12-07T10:00:00.000Z' })
    expect(data.catalogs).toHaveLength(3)
  })

  it('a failed fetch stops the build; without OWLETLY_PRICING_API the snapshot is used', async () => {
    const down = vi.fn(async () => respond({ code: 'catalog_not_configured' }, 503))
    await expect(loadPricing({ OWLETLY_PRICING_API: 'https://api.owletly.test' }, down as unknown as typeof fetch)).rejects.toThrow(/answered 503/)
    const never = vi.fn()
    expect((await loadPricing({}, never as unknown as typeof fetch)).catalogs).toHaveLength(3)
    expect(never).not.toHaveBeenCalled()
  })

  // Review 2 (S3): owletly.com/pricing is built from the committed snapshot, and nothing told anyone when it fell behind
  // the catalogue ops approves. `npm run pricing:check -w @owletly/site` (scripts/pricing-snapshot.mjs --check) compares
  // the snapshot with the live catalogue and fails the release while they differ.
  it('lists what the snapshot shows differently from the live catalogue; nothing when only the read time differs', () => {
    const snap = readSnapshot()
    expect(pricingDiff(snap, { ...snap, source: 'https://api.owletly.com', fetched_at: '2027-01-01T00:00:00Z' })).toEqual([])
    const live = parsePricing({
      catalogs: raw.catalogs.map((c) =>
        c.currency !== 'BDT'
          ? c
          : {
              ...c,
              status: 'approved',
              tax_label: 'includes VAT 15%',
              modules: (c.modules as Array<{ code: string; monthly_minor: number }>).map((m) => (m.code === 'checkout' ? { ...m, monthly_minor: 119_000 } : m)),
              bundles: (c.bundles as Array<{ code: string }>).filter((b) => b.code !== 'suite'),
            },
      ),
    })
    expect(pricingDiff(snap, live)).toEqual([
      'BDT: status proposal in the snapshot, approved in the catalogue',
      'BDT: tax "includes VAT 5%" in the snapshot, "includes VAT 15%" in the catalogue',
      'BDT checkout: 99000 in the snapshot, 119000 in the catalogue (minor units a month)',
      'BDT bundle suite: in the snapshot, not in the catalogue',
    ])
    const renamed = parsePricing({ catalogs: raw.catalogs.map((c) => ({ ...c, modules: (c.modules as Array<{ code: string }>).map((m) => (m.code === 'try' ? { ...m, name: 'owlXR Try-on 2' } : m)) })) })
    expect(pricingDiff(snap, renamed)).toEqual(['BDT: names, descriptions, requirements or limits differ', 'USD: names, descriptions, requirements or limits differ', 'AUD: names, descriptions, requirements or limits differ'])
  })
})
