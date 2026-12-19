import { describe, expect, it } from 'vitest'
import { PRICING, publishedOf } from '../test/fixtures'
import { parsePricingSetting } from './pricingV2'
import { PUBLISHED_PRICING, parsePublished, pricingDrift } from './publicPricing'

const prices = parsePricingSetting({ pricing: PRICING })!

describe('owletly.com/pricing next to the v2 prices (review 2, S3)', () => {
  it('reads the committed snapshot the site is built from (v2: tiers, packs, actions)', () => {
    expect(PUBLISHED_PRICING).not.toBeNull()
    expect(PUBLISHED_PRICING!.views.map((v) => v.currency)).toEqual(['BDT', 'USD', 'AUD'])
    expect(PUBLISHED_PRICING!.fetched_at).toMatch(/^\d{4}-\d{2}-\d{2}T/)
    expect(PUBLISHED_PRICING!.views[0]!.tiers.find((t) => t.code === 'keeper')).toMatchObject({ name: 'owlKEEPER · Keeper', monthly_minor: 129_000 })
    expect(PUBLISHED_PRICING!.views[0]!.packs.length).toBeGreaterThan(0)
    expect(parsePublished({ catalogs: 'x' })).toBeNull()
    expect(parsePublished(null)).toBeNull()
    // a v1-only snapshot (modules, no products) is not what the page shows any more
    expect(parsePublished({ catalogs: [{ currency: 'BDT', modules: [{ code: 'base' }] }] })).toBeNull()
  })

  it('nothing differs when the page was built from these prices', () => {
    expect(pricingDrift(prices, publishedOf(prices))).toEqual([])
  })

  it('lists the approval, tier and pack prices, tiers added, bundles removed, per-country tokens and the yearly months that differ', () => {
    const page = publishedOf(prices)
    const now = {
      ...prices,
      status: 'approved' as const,
      annual_months: 11,
      products: prices.products.map((pr) =>
        pr.code !== 'keeper'
          ? pr
          : {
              ...pr,
              tiers: [
                ...pr.tiers.map((t) => (t.code === 'keeper' ? { ...t, prices: { ...t.prices, BDT: 139_000 } } : t)),
                { code: 'keeper_max', kind: 'plan' as const, name: 'Keeper Max', prices: { BDT: 599_000, USD: 12_900, AUD: 19_900 } },
              ],
            },
      ),
      packs: prices.packs.map((k) => (k.code === 'pack_1k' ? { ...k, prices: { ...k.prices, AUD: 500 } } : k)),
      actions: prices.actions.map((a) => (a.code === 'sms' ? { ...a, country_tokens: { BD: 9, AU: 10, default: 20 } } : a)),
      bundles: [],
    }
    const lines = pricingDrift(now, page)
    expect(lines.map((l) => l.kind).sort()).toEqual(['added', 'annual', 'price', 'price', 'removed', 'removed', 'removed', 'status', 'tokens'])
    expect(lines.find((l) => l.kind === 'status')!.text).toBe('Approval: the page still shows the prices as proposed and is not indexed; these prices are approved.')
    expect(lines.filter((l) => l.kind === 'price').map((l) => l.text)).toEqual([
      expect.stringMatching(/^owlKEEPER · Keeper \(BDT\): .*1,290 on the page, .*1,390 here\.$/),
      expect.stringMatching(/^1,000-token pack \(AUD\): .*4\.50 on the page, .*5 here\.$/),
    ])
    expect(lines.find((l) => l.kind === 'added')!.text).toBe('owlKEEPER · Keeper Max is not on the page yet.')
    expect(lines.find((l) => l.kind === 'tokens')!.text).toBe('SMS (BD): 8 tokens on the page, 9 here.')
    expect(lines.find((l) => l.kind === 'annual')!.text).toBe('A year costs 10 months on the page, 11 here.')
    expect(lines.filter((l) => l.kind === 'removed').map((l) => l.text)).toEqual(['Owletly Business (BDT) is still on the page.', 'Owletly Business (USD) is still on the page.', 'Owletly Business (AUD) is still on the page.'])
  })

  // BUG-0982: the page states the plan-token rollover and the untouched-pack refund (N-11), but the card compared neither
  it('lists the token rules the page states differently: plan rollover and the untouched-pack refund', () => {
    const page = publishedOf(prices)
    expect(page.views[0]).toMatchObject({ plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 })
    const now = { ...prices, buckets: { ...prices.buckets, plan_rollover: { enabled: false, cap_months: 1 } }, refunds: { unused_pack_refund_business_days: 5 } }
    expect(pricingDrift(now, page)).toEqual([
      { kind: 'rules', text: 'Unused plan tokens: carried over once (up to 1 month’s allowance) on the page, not carried over here.' },
      { kind: 'rules', text: 'Untouched pack refund: within 3 business days on the page, within 5 business days here.' },
    ])
    const capped = { ...prices, buckets: { ...prices.buckets, plan_rollover: { enabled: true, cap_months: 2 } }, refunds: { unused_pack_refund_business_days: 0 } }
    expect(pricingDrift(capped, page).map((l) => l.text)).toEqual([
      'Unused plan tokens: carried over once (up to 1 month’s allowance) on the page, carried over once (up to 2 months’ allowance) here.',
      'Untouched pack refund: within 3 business days on the page, none here.',
    ])
    // the cap means nothing while carrying over is off
    const off = (cap: number) => ({ ...prices, buckets: { ...prices.buckets, plan_rollover: { enabled: false, cap_months: cap } } })
    expect(pricingDrift(off(1), publishedOf(off(3)))).toEqual([])
    // a snapshot from before the endpoint carried the rules reads as the site reads it: D-1131 and D-1133
    const old = parsePublished({ catalogs: [{ currency: 'BDT', country: 'BD', products: [{ code: 'keeper', name: 'owlKEEPER', tiers: [{ code: 'keeper', name: 'Keeper' }] }] }] })!
    expect(old.views[0]).toMatchObject({ plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 })
    // the committed snapshot carries them (N-11)
    expect(PUBLISHED_PRICING!.views[0]).toMatchObject({ plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 })
  })
})
