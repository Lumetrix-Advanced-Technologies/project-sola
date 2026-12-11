/** Shared fixtures of the ops tests. */
import type { CatalogSettings } from '../lib/catalog'
import { parsePublished, type PublishedPricing } from '../lib/publicPricing'

const m3 = (bdt: number, usd: number, aud: number) => ({ BDT: bdt, USD: usd, AUD: aud })
/** The shape of billing's default catalogue (catalog.go catalogDefaults), trimmed. */
export const CATALOG = {
  status: 'proposal',
  note: 'Engineering’s proposal',
  annual_months: 10,
  offer_legacy_plans: true,
  modules: [
    { code: 'base', name: 'Owletly base', suite: 'Owletly', kind: 'core', modules: ['books', 'stock'], prices: m3(149_000, 1_900, 2_900), availability: 'available' },
    { code: 'checkout', name: 'owlKEEPER Checkout', suite: 'owlKEEPER', kind: 'paid', modules: ['checkout'], prices: m3(99_000, 1_200, 1_900), availability: 'available' },
    { code: 'closer', name: 'owlKEEPER Inbox & AI agent', suite: 'owlKEEPER', kind: 'paid', modules: ['closer'], requires: ['checkout'], prices: m3(299_000, 3_900, 5_900), availability: 'available' },
    { code: 'shield', name: 'owlERP Shield', suite: 'owlERP', kind: 'paid', modules: ['shield'], prices: m3(199_000, 2_500, 3_900), availability: 'available' },
    { code: 'edu', name: 'owlEDU Academy', suite: 'owlEDU', kind: 'free', modules: ['edu'], availability: 'available' },
    { code: 'pos', name: 'owlERP POS & branches', suite: 'owlERP', kind: 'paid', modules: ['stock'], prices: m3(199_000, 2_500, 3_900), availability: 'coming_soon' },
  ],
  bundles: [{ code: 'social_seller', name: 'Social seller', modules: ['checkout', 'closer', 'shield'], prices: m3(479_000, 5_900, 8_900) }],
  pilot: { charging: false, discount_bps: 5000, months: 6, note: 'free until CF-24' },
}

/** The owletly.com/pricing snapshot billing's catalogView would publish for this catalogue (quote.go), per currency. */
export function publishedOf(c: CatalogSettings, status = c.status, fetched_at = '2026-12-07T11:12:54.827Z'): PublishedPricing {
  return parsePublished({
    source: 'https://api.owletly.com',
    fetched_at,
    catalogs: ['BDT', 'USD', 'AUD'].map((cur) => ({
      currency: cur,
      status,
      annual_months: c.annual_months,
      modules: c.modules.map((m) => ({ code: m.code, name: m.name, availability: m.availability, monthly_minor: m.prices?.[cur] ?? 0 })),
      bundles: c.bundles.filter((b) => b.prices[cur] !== undefined).map((b) => ({ code: b.code, name: b.name, monthly_minor: b.prices[cur] })),
    })),
  })!
}
