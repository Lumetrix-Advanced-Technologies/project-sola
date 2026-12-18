/**
 * The pricing page's data: owletly-core's public catalogue (GET /public/v1/billing/catalog?currency=, billing module,
 * quote.go CatalogView), one view per billing currency. The site has no script (deploy/web/headers.ts, app `site`), so
 * the catalogue is read at BUILD time: from the API named by OWLETLY_PRICING_API when it is set (a local preview against
 * a running owletly-core), otherwise from the committed snapshot of that endpoint (catalog.snapshot.json).
 *
 * Since 2026-12-11 the page shows pricing v2 (ADR-0027, founders D-1124): products with their tiers (Free start, Pay as
 * you go, monthly plans), the metered actions priced in action tokens, token packs and bundles of plans. The v1 module
 * prices the endpoint still carries are not read: they are retired when the founders approve v2.
 *
 * The release builds owletly.com from the committed snapshot (deploy/prod/web.Dockerfile sets no OWLETLY_PRICING_API),
 * and ops → Pricing compares its catalogue with that same snapshot (apps/ops/src/lib/publicPricing.ts). So a price change
 * or the founders' approval recorded in ops reaches the public page only through the refresh flow
 * (kb/runbooks/web-hosting.md §1): `OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:snapshot -w @owletly/site`,
 * commit, release; `npm run pricing:check -w @owletly/site` (pricingDiff) lists what the snapshot shows differently and
 * fails while it does.
 *
 * Prices are monthly, tax-inclusive, in minor units of the view's currency (P2-05). Nothing here is fetched by a visitor.
 * The snapshot stores the parsed views under the endpoint's own field names, so it parses again unchanged.
 */
import { readFileSync } from 'node:fs'

/** The billing currencies the page offers, in the order of the currency switch (Bangladesh first). */
export const PRICING_CURRENCIES = ['BDT', 'USD', 'AUD'] as const
export type PricingCurrency = (typeof PRICING_CURRENCIES)[number]

export const SNAPSHOT_PATH = new URL('./catalog.snapshot.json', import.meta.url)

/** billing's public catalogue, relative to an owletly-core API origin. */
export const CATALOG_PATH = '/public/v1/billing/catalog'

export type TierKind = 'free' | 'payg' | 'plan' | 'add_on'
export type Availability = 'available' | 'coming_soon'
export type PricingStatus = 'proposal' | 'approved'

/** A metered action priced for the view's country (tokens) and currency (`price_minor` at the smallest pack). */
export interface PricedAction {
  code: string
  name: string
  tokens: number
  unit: string
  definition: string
  availability: Availability
  at_zero: string
  extra_tokens: number
  extra_unit: string
  price_minor: number
  /**
   * The cheaper action this one replaces in the same customer conversation (`ai_chat` supersedes `auto_reply`: a
   * conversation is charged at the highest type used in it, never both; founders, 2026-12-12). Empty for the others.
   */
  supersedes: string
}

export interface PricedTier {
  code: string
  kind: TierKind
  name: string
  recommended: boolean
  monthly_minor: number
  yearly_minor: number
  tokens_per_period: number
  free_start_tokens: number
  /** What the tokens are worth, written for Bangladesh ("1,000 AI chats and 50 confirmation calls …"). */
  equivalent: string
  seats: number | null
  features: string[]
  limits: Record<string, number>
  /** An add-on's unit ("outlet"). */
  per: string
}

export interface PricedProduct {
  code: string
  name: string
  suite: string
  summary: string
  availability: Availability
  requires_product: string
  tiers: PricedTier[]
}

export interface PricedPack {
  code: string
  tokens: number
  price_minor: number
  per_1000_minor: number
  expiry_days: number
}

export interface PricedBundle {
  code: string
  name: string
  description: string
  tiers: string[]
  monthly_minor: number
  list_minor: number
  saving_minor: number
}

/** How unused plan tokens carry over (D-1131): once, into the next month, at most `cap_months` of the plan's allowance. */
export interface PlanRollover {
  enabled: boolean
  cap_months: number
}

export interface TokenInfo {
  name: string
  name_bn: string
  what: string
  /** The smallest pack's price per 1,000 tokens. */
  list_price_per_1000_minor: number
  /** Unused plan tokens carry over once (D-1131; billing's buckets.plan_rollover). */
  plan_rollover: PlanRollover
  /** An untouched pack is refunded on request within this many business days of buying it (D-1133; 0: never). */
  pack_refund_business_days: number
}

/**
 * The token rules of a catalogue read before the endpoint carried them (N-11, 2026-12-12): the founders' D-1131 (plan
 * tokens carry over once, up to one month's allowance) and D-1133 (an untouched pack is refundable within 3 business
 * days). Only an older snapshot or API falls back to them; the page states what the catalogue says.
 */
export const TOKEN_RULES_BEFORE_N11 = { plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 } as const

/** One currency's catalogue (CatalogView, v2 part). */
export interface CatalogView {
  currency: string
  country: string
  /** proposal: prices not approved by the founders yet (shown as proposed, page not indexed). The endpoint's name. */
  pricing_status: PricingStatus
  note: string
  /** A yearly plan costs this many months. */
  annual_months: number
  tax_inclusive: boolean
  tax_label: string
  issuer: string
  token: TokenInfo
  actions: PricedAction[]
  products: PricedProduct[]
  packs: PricedPack[]
  /** Bundles of plan tiers (the endpoint's `tier_bundles`; its `bundles` are v1's module bundles). */
  tier_bundles: PricedBundle[]
  never_metered: string[]
}

export interface PricingData {
  /**
   * Where the catalogue came from: the endpoint's path (CATALOG_PATH), never the API origin it was read from. The snapshot
   * is bundled into ops and the demo, so a local URL must not end up in it (N-07); pricing-snapshot.mjs prints the origin.
   */
  source: string
  fetched_at: string
  catalogs: CatalogView[]
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

function str(o: Obj, k: string, where: string, required = true): string {
  const v = o[k]
  if (typeof v === 'string') return v
  if (!required && (v === undefined || v === null)) return ''
  throw new Error(`pricing: ${where}.${k} must be a string`)
}

function int(o: Obj, k: string, where: string, required = true): number {
  const v = o[k]
  if (typeof v === 'number' && Number.isSafeInteger(v) && v >= 0) return v
  if (!required && (v === undefined || v === null)) return 0
  throw new Error(`pricing: ${where}.${k} must be a whole number`)
}

function strings(o: Obj, k: string, where: string): string[] {
  const v = o[k] ?? []
  if (Array.isArray(v) && v.every((x) => typeof x === 'string')) return v as string[]
  throw new Error(`pricing: ${where}.${k} must be a list of strings`)
}

function list(o: Obj, k: string, where: string): unknown[] {
  const v = o[k]
  if (Array.isArray(v)) return v
  throw new Error(`pricing: ${where} has no ${k}`)
}

function availability(o: Obj, where: string): Availability {
  const a = str(o, 'availability', where, false) || 'available'
  if (a !== 'available' && a !== 'coming_soon') throw new Error(`pricing: ${where}.availability "${a}"`)
  return a
}

function numbers(o: Obj, k: string): Record<string, number> {
  const out: Record<string, number> = {}
  const v = o[k]
  if (isObj(v)) for (const [key, n] of Object.entries(v)) if (typeof n === 'number') out[key] = n
  return out
}

function parseAction(raw: unknown, where: string): PricedAction {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  const tokens = int(raw, 'tokens', where)
  if (tokens < 1) throw new Error(`pricing: ${where}.tokens must be at least 1`)
  return {
    code: str(raw, 'code', where),
    name: str(raw, 'name', where),
    tokens,
    unit: str(raw, 'unit', where, false),
    definition: str(raw, 'definition', where, false),
    availability: availability(raw, where),
    at_zero: str(raw, 'at_zero', where, false),
    extra_tokens: int(raw, 'extra_tokens', where, false),
    extra_unit: str(raw, 'extra_unit', where, false),
    price_minor: int(raw, 'price_minor', where),
    supersedes: str(raw, 'supersedes', where, false),
  }
}

const KINDS: TierKind[] = ['free', 'payg', 'plan', 'add_on']

function parseTier(raw: unknown, where: string): PricedTier {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  const kind = str(raw, 'kind', where) as TierKind
  if (!KINDS.includes(kind)) throw new Error(`pricing: ${where}.kind "${kind}" is not free, payg, plan or add_on`)
  const monthly = int(raw, 'monthly_minor', where)
  if ((kind === 'free' || kind === 'payg') && monthly !== 0) throw new Error(`pricing: ${where}: a ${kind} tier has no monthly fee`)
  const seats = raw.seats
  return {
    code: str(raw, 'code', where),
    kind,
    name: str(raw, 'name', where),
    recommended: raw.recommended === true,
    monthly_minor: monthly,
    yearly_minor: int(raw, 'yearly_minor', where),
    tokens_per_period: int(raw, 'tokens_per_period', where, false),
    free_start_tokens: int(raw, 'free_start_tokens', where, false),
    equivalent: str(raw, 'equivalent', where, false),
    seats: typeof seats === 'number' && Number.isSafeInteger(seats) && seats >= 0 ? seats : null,
    features: strings(raw, 'features', where),
    limits: numbers(raw, 'limits'),
    per: str(raw, 'per', where, false),
  }
}

function parseProduct(raw: unknown, where: string): PricedProduct {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  const tiers = list(raw, 'tiers', where).map((t, i) => parseTier(t, `${where}.tiers[${i}]`))
  if (!tiers.length) throw new Error(`pricing: ${where} has no tiers`)
  return {
    code: str(raw, 'code', where),
    name: str(raw, 'name', where),
    suite: str(raw, 'suite', where, false),
    summary: str(raw, 'summary', where, false),
    availability: availability(raw, where),
    requires_product: str(raw, 'requires_product', where, false),
    tiers,
  }
}

function parsePack(raw: unknown, where: string): PricedPack {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  const tokens = int(raw, 'tokens', where)
  const price = int(raw, 'price_minor', where)
  if (tokens < 1 || price < 1) throw new Error(`pricing: ${where}: a pack has tokens and a price`)
  return { code: str(raw, 'code', where), tokens, price_minor: price, per_1000_minor: int(raw, 'per_1000_minor', where), expiry_days: int(raw, 'expiry_days', where, false) || 365 }
}

function parseRollover(token: Obj, where: string): PlanRollover {
  const raw = token.plan_rollover
  if (raw === undefined || raw === null) return { ...TOKEN_RULES_BEFORE_N11.plan_rollover }
  if (!isObj(raw) || typeof raw.enabled !== 'boolean') throw new Error(`pricing: ${where}.plan_rollover must be {enabled, cap_months}`)
  const cap = int(raw, 'cap_months', `${where}.plan_rollover`, false)
  if (raw.enabled && (cap < 1 || cap > 12)) throw new Error(`pricing: ${where}.plan_rollover.cap_months must be 1 to 12`)
  return { enabled: raw.enabled, cap_months: cap }
}

function parseRefundDays(token: Obj, where: string): number {
  if (token.pack_refund_business_days === undefined || token.pack_refund_business_days === null) return TOKEN_RULES_BEFORE_N11.pack_refund_business_days
  const days = int(token, 'pack_refund_business_days', where)
  if (days > 30) throw new Error(`pricing: ${where}.pack_refund_business_days must be 0 to 30`)
  return days
}

function parseBundle(raw: unknown, where: string): PricedBundle {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  return {
    code: str(raw, 'code', where),
    name: str(raw, 'name', where),
    description: str(raw, 'description', where, false),
    tiers: strings(raw, 'tiers', where),
    monthly_minor: int(raw, 'monthly_minor', where),
    list_minor: int(raw, 'list_minor', where),
    saving_minor: int(raw, 'saving_minor', where),
  }
}

/** One currency's view as the endpoint answers it; throws on a shape the page cannot price. */
export function parseCatalog(raw: unknown): CatalogView {
  if (!isObj(raw)) throw new Error('pricing: the catalogue is not an object')
  const currency = str(raw, 'currency', 'catalog')
  const where = `catalog(${currency})`
  const status = str(raw, 'pricing_status', where, false)
  if (status !== 'proposal' && status !== 'approved') throw new Error(`pricing: ${where}.pricing_status "${status}" (the v2 catalogue is missing or invalid)`)
  const products = list(raw, 'products', where).map((p, i) => parseProduct(p, `${where}.products[${i}]`))
  if (!products.length) throw new Error(`pricing: ${where} has no products`)
  const actions = list(raw, 'actions', where).map((a, i) => parseAction(a, `${where}.actions[${i}]`))
  const packs = list(raw, 'packs', where).map((p, i) => parsePack(p, `${where}.packs[${i}]`))
  const bundles = (Array.isArray(raw.tier_bundles) ? raw.tier_bundles : []).map((b, i) => parseBundle(b, `${where}.tier_bundles[${i}]`))
  const tiers = new Set(products.flatMap((p) => p.tiers.map((t) => t.code)))
  for (const b of bundles) for (const t of b.tiers) if (!tiers.has(t)) throw new Error(`pricing: ${where}: bundle ${b.code} names unknown tier ${t}`)
  for (const p of products) if (p.requires_product && !products.some((x) => x.code === p.requires_product)) throw new Error(`pricing: ${where}: ${p.code} requires unknown product ${p.requires_product}`)
  for (const a of actions) if (a.supersedes && !actions.some((x) => x.code === a.supersedes && x.code !== a.code)) throw new Error(`pricing: ${where}: action ${a.code} supersedes unknown action ${a.supersedes}`)
  const token = isObj(raw.token) ? raw.token : {}
  const annual = raw.annual_months
  return {
    currency,
    country: str(raw, 'country', where),
    pricing_status: status,
    note: str(raw, 'note', where, false),
    annual_months: typeof annual === 'number' && annual >= 1 && annual <= 12 ? annual : 12,
    tax_inclusive: raw.tax_inclusive === true,
    tax_label: str(raw, 'tax_label', where, false),
    issuer: str(raw, 'issuer', where),
    token: {
      name: str(token, 'name', `${where}.token`, false) || 'action token',
      name_bn: str(token, 'name_bn', `${where}.token`, false),
      what: str(token, 'what', `${where}.token`, false),
      list_price_per_1000_minor: int(token, 'list_price_per_1000_minor', `${where}.token`, false),
      plan_rollover: parseRollover(token, `${where}.token`),
      pack_refund_business_days: parseRefundDays(token, `${where}.token`),
    },
    actions,
    products,
    packs,
    tier_bundles: bundles,
    never_metered: Array.isArray(raw.never_metered) ? raw.never_metered.filter((s): s is string => typeof s === 'string') : [],
  }
}

/** The tier codes of a view, product by product, in catalogue order. */
const tierCodes = (v: CatalogView) => v.products.map((p) => `${p.code}:${p.tiers.map((t) => t.code).join('/')}`).join(',')

/** The page's data: every currency of PRICING_CURRENCIES present once, with the same products and tiers in the same order. */
export function parsePricing(raw: unknown): PricingData {
  if (!isObj(raw) || !Array.isArray(raw.catalogs)) throw new Error('pricing: expected {source, fetched_at, catalogs[]}')
  const catalogs = raw.catalogs.map(parseCatalog)
  const order = PRICING_CURRENCIES.filter((c) => catalogs.some((v) => v.currency === c))
  if (order.length === 0) throw new Error(`pricing: none of ${PRICING_CURRENCIES.join(', ')} is in the catalogue`)
  const sorted = order.map((c) => catalogs.find((v) => v.currency === c)!)
  const codes = tierCodes(sorted[0]!)
  for (const v of sorted) if (tierCodes(v) !== codes) throw new Error(`pricing: the ${v.currency} catalogue lists other products or tiers than ${sorted[0]!.currency}`)
  const packs = sorted[0]!.packs.map((p) => p.code).join(',')
  for (const v of sorted) if (v.packs.map((p) => p.code).join(',') !== packs) throw new Error(`pricing: the ${v.currency} catalogue sells other packs than ${sorted[0]!.currency}`)
  return { source: typeof raw.source === 'string' ? raw.source : '', fetched_at: typeof raw.fetched_at === 'string' ? raw.fetched_at : '', catalogs: sorted }
}

/** The committed snapshot of the endpoint. */
export function readSnapshot(path: URL | string = SNAPSHOT_PATH): PricingData {
  return parsePricing(JSON.parse(readFileSync(path, 'utf8')))
}

/** Reads the public catalogue of every currency from an owletly-core API origin (build time only). */
export async function fetchPricing(api: string, fetchFn: typeof fetch = fetch, now: Date = new Date()): Promise<PricingData> {
  const origin = api.replace(/\/+$/, '')
  const catalogs = await Promise.all(
    PRICING_CURRENCIES.map(async (currency) => {
      const url = `${origin}${CATALOG_PATH}?currency=${currency}`
      const res = await fetchFn(url, { headers: { accept: 'application/json' } })
      if (!res.ok) throw new Error(`pricing: ${url} answered ${res.status}`)
      return (await res.json()) as unknown
    }),
  )
  return parsePricing({ source: CATALOG_PATH, fetched_at: now.toISOString(), catalogs })
}

/** The build's pricing data: the API when OWLETLY_PRICING_API is set (a failure stops the build), else the snapshot. */
export async function loadPricing(env: Record<string, string | undefined> = process.env, fetchFn: typeof fetch = fetch): Promise<PricingData> {
  const api = env.OWLETLY_PRICING_API?.trim()
  return api ? fetchPricing(api, fetchFn) : readSnapshot()
}

/**
 * What the snapshot (`published`) shows differently from the live catalogue (`live`), one plain line per difference;
 * when and where each was read are ignored. Empty: the snapshot is current (review 2: the public page fell behind the
 * catalogue invisibly). Prices are in minor units, as the endpoint answers them.
 */
export function pricingDiff(published: PricingData, live: PricingData): string[] {
  const out: string[] = []
  const byCurrency = (d: PricingData) => new Map(d.catalogs.map((v) => [v.currency, v]))
  const a = byCurrency(published)
  const b = byCurrency(live)
  for (const currency of new Set([...a.keys(), ...b.keys()])) {
    const x = a.get(currency)
    const y = b.get(currency)
    if (!x || !y) {
      out.push(`${currency}: ${x ? 'in the snapshot, not in the catalogue' : 'in the catalogue, not in the snapshot'}`)
      continue
    }
    const before = out.length
    if (x.pricing_status !== y.pricing_status) out.push(`${currency}: status ${x.pricing_status} in the snapshot, ${y.pricing_status} in the catalogue`)
    if (x.annual_months !== y.annual_months) out.push(`${currency}: a year costs ${x.annual_months} months in the snapshot, ${y.annual_months} in the catalogue`)
    if (x.tax_label !== y.tax_label || x.tax_inclusive !== y.tax_inclusive) out.push(`${currency}: tax "${x.tax_label}" in the snapshot, "${y.tax_label}" in the catalogue`)
    if (x.issuer !== y.issuer) out.push(`${currency}: issuer "${x.issuer}" in the snapshot, "${y.issuer}" in the catalogue`)
    const rollover = (v: CatalogView) => (v.token.plan_rollover.enabled ? `carry over once, up to ${v.token.plan_rollover.cap_months} month(s)` : 'do not carry over')
    if (rollover(x) !== rollover(y)) out.push(`${currency}: unused plan tokens ${rollover(x)} in the snapshot, ${rollover(y)} in the catalogue`)
    if (x.token.pack_refund_business_days !== y.token.pack_refund_business_days)
      out.push(`${currency}: an untouched pack is refundable within ${x.token.pack_refund_business_days} business days in the snapshot, ${y.token.pack_refund_business_days} in the catalogue`)
    const items = <T extends { code: string }>(kind: string, xs: T[], ys: T[], diff: (m: T, n: T) => string) => {
      for (const m of xs) {
        const n = ys.find((o) => o.code === m.code)
        if (!n) out.push(`${currency} ${kind} ${m.code}: in the snapshot, not in the catalogue`)
        else {
          const d = diff(m, n)
          if (d) out.push(`${currency} ${kind} ${m.code}: ${d}`)
        }
      }
      for (const n of ys) if (!xs.some((m) => m.code === n.code)) out.push(`${currency} ${kind} ${n.code}: in the catalogue, not in the snapshot`)
    }
    const tiers = (v: CatalogView) => v.products.flatMap((p) => p.tiers.map((t) => ({ ...t, availability: p.availability })))
    items('tier', tiers(x), tiers(y), (m, n) =>
      m.monthly_minor !== n.monthly_minor
        ? `${m.monthly_minor} in the snapshot, ${n.monthly_minor} in the catalogue (minor units a month)`
        : m.tokens_per_period !== n.tokens_per_period
          ? `${m.tokens_per_period} tokens a month in the snapshot, ${n.tokens_per_period} in the catalogue`
          : m.availability !== n.availability
            ? `${m.availability} in the snapshot, ${n.availability} in the catalogue`
            : '',
    )
    items('pack', x.packs, y.packs, (m, n) =>
      m.price_minor !== n.price_minor || m.tokens !== n.tokens ? `${m.tokens} tokens for ${m.price_minor} in the snapshot, ${n.tokens} for ${n.price_minor} in the catalogue` : '',
    )
    items('action', x.actions, y.actions, (m, n) =>
      m.tokens !== n.tokens || m.price_minor !== n.price_minor
        ? `${m.tokens} tokens (${m.price_minor}) in the snapshot, ${n.tokens} (${n.price_minor}) in the catalogue`
        : m.availability !== n.availability
          ? `${m.availability} in the snapshot, ${n.availability} in the catalogue`
          : '',
    )
    items('bundle', x.tier_bundles, y.tier_bundles, (m, n) => (m.monthly_minor !== n.monthly_minor ? `${m.monthly_minor} in the snapshot, ${n.monthly_minor} in the catalogue (minor units a month)` : ''))
    if (out.length === before && JSON.stringify(x) !== JSON.stringify(y)) out.push(`${currency}: names, descriptions, features or limits differ`)
  }
  return out
}
