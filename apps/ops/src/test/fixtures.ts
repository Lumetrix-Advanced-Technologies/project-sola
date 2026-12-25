/** Shared fixtures of the ops tests. */
import { parsePublished, type PublishedPricing } from '../lib/publicPricing'
import type { PricingV2 } from '../lib/pricingV2'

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
    // 'pos' stays coming soon here on purpose: it is the fixture's coming-soon module (the real catalogue has it available)
    { code: 'pos', name: 'owlERP POS', suite: 'owlERP', kind: 'paid', modules: ['stock'], prices: m3(199_000, 2_500, 3_900), availability: 'coming_soon' },
  ],
  bundles: [{ code: 'social_seller', name: 'Social seller', modules: ['checkout', 'closer', 'shield'], prices: m3(479_000, 5_900, 8_900) }],
  pilot: { charging: false, discount_bps: 5000, months: 6, note: 'free until CF-24' },
}

/** A trimmed pricing v2 catalogue (billing setting `pricing`, kb/product/pricing-v2.json). */
export const PRICING = {
  spec: 'owletly.pricing',
  version: 2,
  status: 'proposal',
  approved_by: null,
  approved_on: null,
  note: 'PROPOSAL for the founders',
  currencies: { BDT: { minor_per_major: 100 }, USD: { minor_per_major: 100 }, AUD: { minor_per_major: 100 } },
  annual_months: 10,
  token: { name: 'action token', list_price_per_1000: m3(10_000, 300, 450) },
  actions: [
    { code: 'ai_chat', name: 'AI chat', tokens: 15, unit: 'customer conversation', supersedes: 'auto_reply' },
    { code: 'auto_reply', name: 'Auto-reply', tokens: 3, unit: 'customer conversation' },
    { code: 'sms', name: 'SMS', tokens: 8, unit: 'SMS segment', country_tokens: { BD: 8, AU: 10, default: 20 }, availability: 'coming_soon' },
    { code: 'sms_branded', name: 'Branded SMS', tokens: 8, unit: 'SMS segment', country_tokens: { BD: 8, AU: 10, default: 20 }, availability: 'coming_soon' },
  ],
  products: [
    {
      code: 'keeper',
      name: 'owlKEEPER',
      tiers: [
        { code: 'keeper_free', kind: 'free', name: 'Free start', prices: m3(0, 0, 0), free_start_tokens: 1500, seats: 1, entitlements: ['checkout', 'closer'], features: ['order_page'] },
        { code: 'keeper_payg', kind: 'payg', name: 'Pay as you go', prices: m3(0, 0, 0), seats: 2, entitlements: ['checkout', 'closer', 'shield'], features: ['order_page'] },
        { code: 'keeper', kind: 'plan', name: 'Keeper', recommended: true, prices: m3(129_000, 2_900, 4_500), tokens_per_period: 16_500, seats: 3, entitlements: ['checkout', 'closer', 'shield'], features: ['order_page', 'full_shield'] },
        { code: 'keeper_pro', kind: 'plan', name: 'Keeper Pro', prices: m3(299_000, 6_900, 10_500), tokens_per_period: 51_000, seats: 5, entitlements: ['checkout', 'closer', 'shield', 'play'], features: ['order_page', 'full_shield', 'whatsapp_cloud_api'] },
      ],
    },
    {
      code: 'erp',
      name: 'owlERP',
      tiers: [
        { code: 'erp_free', kind: 'free', name: 'Free start', prices: m3(0, 0, 0), seats: 1, entitlements: ['base'], features: ['orders'] },
        { code: 'erp', kind: 'plan', name: 'ERP', prices: m3(99_000, 1_900, 2_900), tokens_per_period: 2_000, seats: 3, entitlements: ['base', 'shield'], features: ['orders', 'full_shield'] },
      ],
    },
  ],
  bundles: [{ code: 'business', name: 'Owletly Business', tiers: ['keeper', 'erp'], prices: m3(209_000, 4_500, 6_900) }],
  packs: [
    { code: 'pack_1k', tokens: 1_000, prices: m3(10_000, 300, 450) },
    { code: 'pack_10k', tokens: 10_000, prices: m3(90_000, 2_700, 4_000) },
    { code: 'pack_100k', tokens: 100_000, prices: m3(800_000, 24_000, 35_500) },
  ],
  buckets: { consumption_order: ['free_start', 'grant', 'plan', 'pack'], pack_expiry_days: 365, plan_rollover: { enabled: true, cap_months: 1, rule: 'D-1131' } },
  refunds: { unused_pack_refund_business_days: 3 },
  ops: { grant: { second_approver_above_tokens: 50_000 } },
}

const COUNTRY: Record<string, string> = { BDT: 'BD', USD: 'US', AUD: 'AU' }

/** The owletly.com/pricing snapshot billing's public catalogue would publish for these v2 prices (pricing_quote.go), per currency. */
export function publishedOf(p: PricingV2, status = p.status, fetched_at = '2026-12-11T10:33:32.145Z'): PublishedPricing {
  return parsePublished({
    source: 'https://api.owletly.com',
    fetched_at,
    catalogs: ['BDT', 'USD', 'AUD'].map((cur) => ({
      currency: cur,
      country: COUNTRY[cur],
      pricing_status: status,
      annual_months: p.annual_months,
      token: { plan_rollover: p.buckets?.plan_rollover, pack_refund_business_days: p.refunds?.unused_pack_refund_business_days },
      products: p.products.map((pr) => ({ code: pr.code, name: pr.name, tiers: pr.tiers.map((t) => ({ code: t.code, name: t.name, monthly_minor: t.prices[cur] ?? 0 })) })),
      packs: p.packs.map((k) => ({ code: k.code, tokens: k.tokens, price_minor: k.prices[cur] ?? 0 })),
      actions: p.actions.map((a) => ({ code: a.code, name: a.name, tokens: a.country_tokens?.[COUNTRY[cur]!] ?? a.country_tokens?.default ?? a.tokens })),
      tier_bundles: p.bundles.filter((b) => b.prices[cur] !== undefined).map((b) => ({ code: b.code, name: b.name, monthly_minor: b.prices[cur] })),
    })),
  })!
}
