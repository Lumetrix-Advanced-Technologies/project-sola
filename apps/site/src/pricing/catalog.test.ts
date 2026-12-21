// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it, vi } from 'vitest'
import { CATALOG_PATH, PRICING_CURRENCIES, SNAPSHOT_PATH, TOKEN_RULES_BEFORE_N11, fetchPricing, loadPricing, parseCatalog, parsePricing, pricingDiff, readSnapshot } from './catalog'

type Raw = Record<string, unknown> & { products: Array<Record<string, unknown> & { tiers: Array<Record<string, unknown>> }>; packs: Array<Record<string, unknown>>; actions: Array<Record<string, unknown>>; tier_bundles: Array<Record<string, unknown>> }
const raw = JSON.parse(readFileSync(SNAPSHOT_PATH, 'utf8')) as { catalogs: Raw[] }
const respond = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })

describe('the pricing page’s catalogue (v2: products, tiers, actions, packs)', () => {
  it('the snapshot is GET /public/v1/billing/catalog in BDT, USD and AUD, the same products and tiers in each', () => {
    const data = readSnapshot()
    expect(data.catalogs.map((c) => c.currency)).toEqual([...PRICING_CURRENCIES])
    expect(data.catalogs.map((c) => c.country)).toEqual(['BD', 'US', 'AU'])
    for (const c of data.catalogs) {
      expect(c.issuer).toBe('Lumetrix · Owletly team') // B-01: the only public issuer line
      expect(c.products.map((p) => p.code)).toEqual(['keeper', 'erp', 'connect', 'live', 'xr', 'edu', 'pos'])
      const keeper = c.products[0]!
      expect(keeper.tiers.map((t) => t.kind)).toEqual(['free', 'payg', 'plan', 'plan'])
      // owlEDU free (B-10); POS coming soon
      expect(c.products.find((p) => p.code === 'edu')!.tiers.every((t) => t.monthly_minor === 0)).toBe(true)
      expect(c.products.find((p) => p.code === 'pos')!.availability).toBe('coming_soon')
      expect(c.actions.find((a) => a.code === 'ai_chat')!.tokens).toBe(15)
    }
    // the founder's owlKEEPER table (D-1124): Keeper Tk 1,290, Keeper Pro Tk 2,990, an AI chat Tk 1.50
    const bdt = data.catalogs[0]!
    expect(bdt.products[0]!.tiers.find((t) => t.code === 'keeper')!.monthly_minor).toBe(129_000)
    expect(bdt.products[0]!.tiers.find((t) => t.code === 'keeper_pro')!.monthly_minor).toBe(299_000)
    expect(bdt.actions.find((a) => a.code === 'ai_chat')!.price_minor).toBe(150)
    // SMS costs more tokens abroad (the channel's own cost differs by country); 8 tokens (Tk 0.80) in Bangladesh since the
    // founders' fix of 2026-12-12 (an SMS costs Owletly Tk 0.31-0.64, so 5 tokens could lose money)
    expect(data.catalogs.map((c) => c.actions.find((a) => a.code === 'sms')!.tokens)).toEqual([8, 20, 10])
    expect(bdt.actions.find((a) => a.code === 'sms')!.price_minor).toBe(80)
    // the branded sender is never cheaper than a plain SMS, in any market
    for (const c of data.catalogs) expect(c.actions.find((a) => a.code === 'sms_branded')!.tokens).toBeGreaterThanOrEqual(c.actions.find((a) => a.code === 'sms')!.tokens)
    // a customer conversation: an auto-reply (3 tokens, Tk 0.30) or an AI chat (15), the AI chat replacing the auto-reply
    for (const c of data.catalogs) {
      expect(c.actions.find((a) => a.code === 'auto_reply')).toMatchObject({ tokens: 3, unit: 'customer conversation', supersedes: '' })
      expect(c.actions.find((a) => a.code === 'ai_chat')).toMatchObject({ unit: 'customer conversation', supersedes: 'auto_reply' })
    }
    expect(bdt.actions.find((a) => a.code === 'auto_reply')!.price_minor).toBe(30)
    // the founders approved the prices (D-1130), the international ones revised (D-1135)
    expect(data.catalogs.map((c) => c.pricing_status)).toEqual(['approved', 'approved', 'approved'])
    expect(data.catalogs.map((c) => c.products[0]!.tiers.find((t) => t.code === 'keeper')!.monthly_minor)).toEqual([129_000, 6_900, 10_500])
  })

  it('parses its own output again unchanged (the snapshot keeps the endpoint’s names)', () => {
    const data = readSnapshot()
    expect(parsePricing(JSON.parse(JSON.stringify(data)))).toEqual(data)
  })

  it('refuses a shape it cannot price, naming the field', () => {
    const bdt = raw.catalogs[0]!
    expect(() => parseCatalog({ ...bdt, pricing_status: undefined })).toThrow(/pricing_status "" \(the v2 catalogue is missing or invalid\)/)
    expect(() => parseCatalog({ ...bdt, products: [] })).toThrow(/has no products/)
    const free = { ...bdt.products[0]!, tiers: [{ ...bdt.products[0]!.tiers[0]!, monthly_minor: 100 }] }
    expect(() => parseCatalog({ ...bdt, products: [free] })).toThrow(/a free tier has no monthly fee/)
    const odd = { ...bdt.products[0]!, tiers: [{ ...bdt.products[0]!.tiers[2]!, monthly_minor: 1.5 }] }
    expect(() => parseCatalog({ ...bdt, products: [odd] })).toThrow(/monthly_minor must be a whole number/)
    expect(() => parseCatalog({ ...bdt, tier_bundles: [{ ...bdt.tier_bundles[0]!, tiers: ['keeper', 'nope'] }] })).toThrow(/names unknown tier nope/)
    expect(() => parseCatalog({ ...bdt, packs: [{ ...bdt.packs[0]!, price_minor: 0 }] })).toThrow(/a pack has tokens and a price/)
    const usd = raw.catalogs[1]!
    expect(() => parsePricing({ catalogs: [bdt, { ...usd, products: usd.products.slice(0, -1) }] })).toThrow(/USD catalogue lists other products or tiers/)
    expect(() => parsePricing({ catalogs: [bdt, { ...usd, packs: usd.packs.slice(1) }] })).toThrow(/USD catalogue sells other packs/)
    expect(() => parsePricing({ catalogs: [{ ...bdt, currency: 'EUR' }] })).toThrow(/none of BDT, USD, AUD/)
    expect(() => parseCatalog({ ...bdt, actions: bdt.actions.map((a) => (a.code === 'ai_chat' ? { ...a, supersedes: 'nope' } : a)) })).toThrow(/action ai_chat supersedes unknown action nope/)
  })

  it('fetches every currency from the API named at build time', async () => {
    const fetchFn = vi.fn(async (url: string) => respond(raw.catalogs.find((c) => url.endsWith(`currency=${c.currency as string}`))))
    const data = await fetchPricing('https://api.owletly.test/', fetchFn as unknown as typeof fetch, new Date('2026-12-11T10:00:00Z'))
    expect(fetchFn.mock.calls.map((c) => c[0])).toEqual(PRICING_CURRENCIES.map((c) => `https://api.owletly.test/public/v1/billing/catalog?currency=${c}`))
    // N-07: the endpoint's path, never the origin (the snapshot is bundled into ops and the demo; a local URL leaked there)
    expect(data).toMatchObject({ source: '/public/v1/billing/catalog', fetched_at: '2026-12-11T10:00:00.000Z' })
    expect(JSON.stringify(data)).not.toContain('api.owletly.test')
    expect(data.catalogs).toHaveLength(3)
  })

  it('N-07: the committed snapshot names the endpoint, not the API origin it was read from', () => {
    const committed = JSON.parse(readFileSync(SNAPSHOT_PATH, 'utf8')) as { source: string }
    expect(committed.source).toBe(CATALOG_PATH)
    expect(readFileSync(SNAPSHOT_PATH, 'utf8')).not.toMatch(/https?:\/\/(localhost|127\.0\.0\.1|\[::1\])/)
  })

  // N-10: billing rounds an action's price to whole minor units half to even (it truncated: a WhatsApp update in the US was
  // US$0), so the snapshot pricing:check compares with the catalogue must carry the rounded prices; N-06: its v1 note says
  // the module catalogue is the legacy one, superseded by plans and tokens
  it('carries billing’s rounded action prices and the legacy note of the v1 catalogue', () => {
    const halfEven = (n: number, d: number) => {
      const q = Math.floor(n / d)
      const r2 = 2 * (n - q * d)
      return r2 > d || (r2 === d && q % 2 === 1) ? q + 1 : q
    }
    for (const c of readSnapshot().catalogs) {
      for (const a of c.actions) expect([c.currency, a.code, a.price_minor]).toEqual([c.currency, a.code, halfEven(a.tokens * c.token.list_price_per_1000_minor, 1000)])
      expect(c.note).toMatch(/^Legacy per-module catalogue .*superseded by the plans and tokens/)
      expect(c.note).not.toMatch(/not approved by the founders/)
    }
    const usd = readSnapshot().catalogs.find((c) => c.currency === 'USD')!
    expect(usd.actions.find((a) => a.code === 'whatsapp_utility')?.price_minor).toBe(1) // 0.6 cents
    expect(usd.actions.find((a) => a.code === 'auto_reply')?.price_minor).toBe(2) // 1.8 cents
  })

  // N-11: the token rules the page states (D-1131 plan rollover, D-1133 the refund window of an untouched pack) come from
  // the catalogue; a catalogue from before it carried them falls back to the founders' rules, a broken one is refused
  it('reads the plan rollover and the pack refund window from the token object', () => {
    const data = readSnapshot()
    for (const c of data.catalogs) expect(c.token).toMatchObject({ plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 })
    const bdt = raw.catalogs[0]! as Raw & { token: Record<string, unknown> }
    const withToken = (token: Record<string, unknown>) => parseCatalog({ ...bdt, token: { ...bdt.token, ...token } })
    expect(withToken({ plan_rollover: { enabled: true, cap_months: 2 }, pack_refund_business_days: 5 }).token).toMatchObject({ plan_rollover: { enabled: true, cap_months: 2 }, pack_refund_business_days: 5 })
    expect(withToken({ plan_rollover: { enabled: false, cap_months: 0 }, pack_refund_business_days: 0 }).token).toMatchObject({ plan_rollover: { enabled: false }, pack_refund_business_days: 0 })
    const { plan_rollover: _r, pack_refund_business_days: _d, ...before } = bdt.token
    expect(parseCatalog({ ...bdt, token: before }).token).toMatchObject(TOKEN_RULES_BEFORE_N11)
    expect(() => withToken({ plan_rollover: { enabled: true, cap_months: 0 } })).toThrow(/plan_rollover.cap_months must be 1 to 12/)
    expect(() => withToken({ plan_rollover: 'once' })).toThrow(/plan_rollover must be \{enabled, cap_months\}/)
    expect(() => withToken({ pack_refund_business_days: -1 })).toThrow(/pack_refund_business_days must be a whole number/)
    expect(() => withToken({ pack_refund_business_days: 31 })).toThrow(/pack_refund_business_days must be 0 to 30/)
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
              pricing_status: 'proposal',
              tax_label: 'includes VAT 15%',
              products: c.products.map((p) => (p.code === 'keeper' ? { ...p, tiers: p.tiers.map((t) => (t.code === 'keeper' ? { ...t, monthly_minor: 139_000 } : t)) } : p)),
              packs: c.packs.map((p) => (p.code === 'pack_1k' ? { ...p, price_minor: 12_000 } : p)),
              actions: c.actions.map((a) => (a.code === 'ai_chat' ? { ...a, tokens: 12, price_minor: 120 } : a)),
              tier_bundles: c.tier_bundles.filter((b) => b.code !== 'business_pro'),
            },
      ),
    })
    expect(pricingDiff(snap, live)).toEqual([
      'BDT: status approved in the snapshot, proposal in the catalogue',
      'BDT: tax "includes VAT 5%" in the snapshot, "includes VAT 15%" in the catalogue',
      'BDT tier keeper: 129000 in the snapshot, 139000 in the catalogue (minor units a month)',
      'BDT pack pack_1k: 1000 tokens for 10000 in the snapshot, 1000 for 12000 in the catalogue',
      'BDT action ai_chat: 15 tokens (150) in the snapshot, 12 (120) in the catalogue',
      'BDT bundle business_pro: in the snapshot, not in the catalogue',
    ])
    // N-11: a changed rollover or refund window is a difference too
    const rules = parsePricing({
      catalogs: raw.catalogs.map((c) => (c.currency !== 'USD' ? c : { ...c, token: { ...(c.token as object), plan_rollover: { enabled: false, cap_months: 0 }, pack_refund_business_days: 5 } })),
    })
    expect(pricingDiff(snap, rules)).toEqual([
      'USD: unused plan tokens carry over once, up to 1 month(s) in the snapshot, do not carry over in the catalogue',
      'USD: an untouched pack is refundable within 3 business days in the snapshot, 5 in the catalogue',
    ])
    const renamed = parsePricing({ catalogs: raw.catalogs.map((c) => ({ ...c, products: c.products.map((p) => (p.code === 'xr' ? { ...p, summary: 'Try-on 2' } : p)) })) })
    expect(pricingDiff(snap, renamed)).toEqual(['BDT: names, descriptions, features or limits differ', 'USD: names, descriptions, features or limits differ', 'AUD: names, descriptions, features or limits differ'])
  })
})
