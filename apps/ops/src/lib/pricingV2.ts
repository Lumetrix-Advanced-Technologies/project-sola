/**
 * Pricing v2 as ops edits it (ADR-0027, founders D-1121 and D-1124 of 2026-12-11): billing's global setting `pricing`
 * (services/core/internal/modules/billing/pricing.go PricingSettings; default kb/product/pricing-v2.json). Products and
 * their tiers (Free start, Pay as you go, plans, add-ons), the metered actions priced in action tokens, token packs and
 * bundles of plans; prices monthly, tax-inclusive, in minor units per currency. Engineering's prices are a PROPOSAL
 * (`status: proposal`) until an operator records the founders' approval (who and when).
 *
 * Every save is an audited PATCH of the whole `pricing` object with the operator's reason and the version read. The
 * same rule as the v1 catalogue (kb/architecture/modules/ops.md §9.1): a price edit on approved prices makes them a
 * proposal again unless the same save records the founders' approval.
 *
 * owletly-core checks the catalogue where tokens are used, not when it is saved (a mistake would stop packs and tiers
 * with 503 billing_settings_invalid), so `validatePricing` mirrors PricingSettings.validate for what this page edits:
 * every price in every currency, Free start and Pay as you go at no fee, packs priced, bundles never dearer than their
 * plans, an action at least one token, and a plan selling nothing but tokens never dearer per token than the biggest
 * pack. Pure helpers; every other field of the setting is kept as read.
 */
import { formatMoney } from '@owletly/ui'
import { isIsoDate, parsePrice, priceInput, type Approval } from './catalog'

export type PricingStatus = 'proposal' | 'approved'
export type TierKind = 'free' | 'payg' | 'plan' | 'add_on'
export type Prices = Record<string, number>

export interface V2Tier {
  code: string
  kind: TierKind
  name: string
  prices: Prices
  tokens_per_period?: number
  free_start_tokens?: number
  seats?: number | null
  entitlements?: string[]
  features?: string[]
  limits?: Record<string, number>
  recommended?: boolean
  [k: string]: unknown
}

export interface V2Product {
  code: string
  name: string
  availability?: 'available' | 'coming_soon'
  tiers: V2Tier[]
  [k: string]: unknown
}

export interface V2Action {
  code: string
  name: string
  tokens: number
  availability?: 'available' | 'coming_soon'
  country_tokens?: Record<string, number>
  [k: string]: unknown
}

export interface V2Pack {
  code: string
  tokens: number
  prices: Prices
  [k: string]: unknown
}

export interface V2Bundle {
  code: string
  name: string
  tiers: string[]
  prices: Prices
  [k: string]: unknown
}

export interface PricingV2 {
  status: PricingStatus
  approved_by?: string | null
  approved_on?: string | null
  proposed_by?: string
  proposed_on?: string
  note?: string
  currencies: Record<string, unknown>
  annual_months: number
  actions: V2Action[]
  products: V2Product[]
  packs: V2Pack[]
  bundles: V2Bundle[]
  /** The token buckets' rules, kept as read; plan_rollover is stated on the public page (D-1131). */
  buckets?: { plan_rollover?: { enabled?: boolean; cap_months?: number; [k: string]: unknown }; [k: string]: unknown }
  /** The refund rules, kept as read; unused_pack_refund_business_days is stated on the public page (D-1133). */
  refunds?: { unused_pack_refund_business_days?: number; [k: string]: unknown }
  [k: string]: unknown
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)
const nums = (v: unknown): Prices => {
  const out: Prices = {}
  if (isObj(v)) for (const [k, n] of Object.entries(v)) if (typeof n === 'number') out[k] = n
  return out
}
const list = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : [])

/** The effective `pricing` setting, or null when the v2 catalogue is not configured (no products and no actions). */
export function parsePricingSetting(effective: Record<string, unknown> | null | undefined): PricingV2 | null {
  const p = effective?.pricing
  if (!isObj(p)) return null
  const products = list(p.products)
  const actions = list(p.actions)
  if (!products.length && !actions.length) return null
  return {
    ...p,
    status: p.status === 'approved' ? 'approved' : 'proposal',
    currencies: isObj(p.currencies) ? p.currencies : {},
    annual_months: typeof p.annual_months === 'number' ? p.annual_months : 12,
    actions: actions.map((a) => ({ ...a, code: String(a.code ?? ''), name: String(a.name ?? a.code ?? ''), tokens: typeof a.tokens === 'number' ? a.tokens : 0 })),
    products: products.map((pr) => ({
      ...pr,
      code: String(pr.code ?? ''),
      name: String(pr.name ?? pr.code ?? ''),
      tiers: list(pr.tiers).map((t) => ({
        ...t,
        code: String(t.code ?? ''),
        name: String(t.name ?? t.code ?? ''),
        kind: (['free', 'payg', 'plan', 'add_on'].includes(String(t.kind)) ? t.kind : 'plan') as TierKind,
        prices: nums(t.prices),
      })),
    })),
    packs: list(p.packs).map((k) => ({ ...k, code: String(k.code ?? ''), tokens: typeof k.tokens === 'number' ? k.tokens : 0, prices: nums(k.prices) })),
    bundles: list(p.bundles).map((b) => ({
      ...b,
      code: String(b.code ?? ''),
      name: String(b.name ?? b.code ?? ''),
      tiers: Array.isArray(b.tiers) ? b.tiers.filter((x): x is string => typeof x === 'string') : [],
      prices: nums(b.prices),
    })),
  } as PricingV2
}

const MARKET_ORDER = ['BDT', 'USD', 'AUD']

/** The catalogue's currencies in market order (BDT, USD, AUD first). */
export function v2Currencies(p: Pick<PricingV2, 'currencies'>): string[] {
  const rank = (c: string) => (MARKET_ORDER.includes(c) ? MARKET_ORDER.indexOf(c) : MARKET_ORDER.length)
  return Object.keys(p.currencies).sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
}

/** Where an edited value sits: a tier's, a pack's or a bundle's price in one currency, or an action's or plan's tokens. */
export type V2Ref = { kind: 'tier' | 'pack' | 'bundle'; code: string; currency: string } | { kind: 'action' | 'plan_tokens'; code: string; currency?: undefined }

export const v2Key = (r: V2Ref) => (r.currency ? `${r.kind}:${r.code}:${r.currency}` : `${r.kind}:${r.code}`)

/** What the operator typed, by v2Key (half-typed values stay as typed). */
export type V2Drafts = Record<string, string>

/** A whole number of tokens as typed (null: not one). */
export function parseTokens(input: string): number | null {
  const s = input.trim().replace(/,/g, '')
  if (!/^\d+$/.test(s)) return null
  const n = Number(s)
  return Number.isSafeInteger(n) ? n : null
}

/** The value shown in an input for a ref. */
export function v2Input(p: PricingV2, r: V2Ref): string {
  switch (r.kind) {
    case 'tier':
      return priceInput(tierByCode(p, r.code)?.prices[r.currency], r.currency)
    case 'pack':
      return priceInput(p.packs.find((k) => k.code === r.code)?.prices[r.currency], r.currency)
    case 'bundle':
      return priceInput(p.bundles.find((b) => b.code === r.code)?.prices[r.currency], r.currency)
    case 'action':
      return String(p.actions.find((a) => a.code === r.code)?.tokens ?? '')
    case 'plan_tokens':
      return String(tierByCode(p, r.code)?.tokens_per_period ?? 0)
  }
}

export function tierByCode(p: Pick<PricingV2, 'products'>, code: string): V2Tier | undefined {
  for (const pr of p.products) for (const t of pr.tiers) if (t.code === code) return t
  return undefined
}

/** The catalogue with the drafts applied (unparsable drafts are left out; validatePricing reports them). */
export function applyV2Drafts(p: PricingV2, drafts: V2Drafts): PricingV2 {
  const priceOf = (kind: string, code: string, prices: Prices) => {
    const next = { ...prices }
    for (const [key, text] of Object.entries(drafts)) {
      const [k, cd, cur] = key.split(':')
      if (k !== kind || cd !== code || !cur) continue
      const v = parsePrice(text, cur)
      if (v !== null) next[cur] = v
    }
    return next
  }
  const tokensOf = (kind: string, code: string, current: number) => {
    const text = drafts[`${kind}:${code}`]
    if (text === undefined) return current
    const v = parseTokens(text)
    return v === null ? current : v
  }
  return {
    ...p,
    products: p.products.map((pr) => ({
      ...pr,
      tiers: pr.tiers.map((t) => ({
        ...t,
        prices: t.kind === 'free' || t.kind === 'payg' ? t.prices : priceOf('tier', t.code, t.prices),
        ...(t.kind === 'plan' ? { tokens_per_period: tokensOf('plan_tokens', t.code, t.tokens_per_period ?? 0) } : {}),
      })),
    })),
    packs: p.packs.map((k) => ({ ...k, prices: priceOf('pack', k.code, k.prices) })),
    bundles: p.bundles.map((b) => ({ ...b, prices: priceOf('bundle', b.code, b.prices) })),
    actions: p.actions.map((a) => ({ ...a, tokens: tokensOf('action', a.code, a.tokens) })),
  }
}

export interface V2Change {
  key: string
  name: string
  unit: string
  from: number | undefined
  to: number
  currency?: string
}

/** What differs between two catalogues, in page order (tiers, packs, bundles, actions). */
export function v2Changes(before: PricingV2, after: PricingV2): V2Change[] {
  const out: V2Change[] = []
  const curs = v2Currencies(after)
  for (const pr of after.products)
    for (const t of pr.tiers) {
      const was = tierByCode(before, t.code)
      for (const cur of curs) {
        const to = t.prices[cur]
        if (to !== undefined && to !== was?.prices[cur]) out.push({ key: v2Key({ kind: 'tier', code: t.code, currency: cur }), name: `${pr.name} · ${t.name}`, unit: 'price', currency: cur, from: was?.prices[cur], to })
      }
      if (t.kind === 'plan' && (t.tokens_per_period ?? 0) !== (was?.tokens_per_period ?? 0))
        out.push({ key: v2Key({ kind: 'plan_tokens', code: t.code }), name: `${pr.name} · ${t.name}`, unit: 'tokens a month', from: was?.tokens_per_period, to: t.tokens_per_period ?? 0 })
    }
  for (const k of after.packs) {
    const was = before.packs.find((x) => x.code === k.code)
    for (const cur of curs) {
      const to = k.prices[cur]
      if (to !== undefined && to !== was?.prices[cur]) out.push({ key: v2Key({ kind: 'pack', code: k.code, currency: cur }), name: packName(k), unit: 'price', currency: cur, from: was?.prices[cur], to })
    }
  }
  for (const b of after.bundles) {
    const was = before.bundles.find((x) => x.code === b.code)
    for (const cur of curs) {
      const to = b.prices[cur]
      if (to !== undefined && to !== was?.prices[cur]) out.push({ key: v2Key({ kind: 'bundle', code: b.code, currency: cur }), name: b.name, unit: 'price', currency: cur, from: was?.prices[cur], to })
    }
  }
  for (const a of after.actions) {
    const was = before.actions.find((x) => x.code === a.code)
    if (a.tokens !== was?.tokens) out.push({ key: v2Key({ kind: 'action', code: a.code }), name: a.name, unit: 'tokens', from: was?.tokens, to: a.tokens })
  }
  return out
}

export const packName = (k: Pick<V2Pack, 'tokens'>) => `${k.tokens.toLocaleString('en-US')}-token pack`

/** A bundle's plans summed in one currency (what its price may not exceed). */
export function bundleListV2(p: Pick<PricingV2, 'products'>, b: Pick<V2Bundle, 'tiers'>, currency: string): number {
  return b.tiers.reduce((s, code) => s + (tierByCode(p, code)?.prices[currency] ?? 0), 0)
}

/**
 * An action's tokens in a country, as billing applies them: the country's own cost, else the catalogue's `default`
 * country cost, else its tokens ('' is the default country).
 */
export function actionCost(a: Pick<V2Action, 'tokens' | 'country_tokens'>, country: string): number {
  const ct = a.country_tokens
  if (ct && Object.keys(ct).length) {
    const own = ct[country.toUpperCase()]
    if (typeof own === 'number') return own
    if (typeof ct.default === 'number') return ct.default
  }
  return a.tokens
}

/** The biggest pack (most tokens). */
export function biggestPack(p: Pick<PricingV2, 'packs'>): V2Pack | undefined {
  return [...p.packs].sort((a, b) => b.tokens - a.tokens)[0]
}

/** Price per 1,000 tokens (minor units, rounded down), or null. */
export function per1000(price: number | undefined, tokens: number | undefined): number | null {
  if (!price || !tokens) return null
  return Math.floor((price * 1000) / tokens)
}

const money = (minor: number, currency: string) => formatMoney(minor, { currency, fraction: 'auto' })

/**
 * What owletly-core would refuse (PricingSettings.validate) for what this page edits, by v2Key or field. `warnings`
 * are what it only warns about: a plan whose tokens cost more than the biggest pack's while it also sells features.
 */
export function validatePricing(p: PricingV2, drafts: V2Drafts = {}): { errors: Record<string, string>; warnings: Record<string, string> } {
  const errors: Record<string, string> = {}
  const warnings: Record<string, string> = {}
  for (const [key, text] of Object.entries(drafts)) {
    const [kind, , cur] = key.split(':')
    if (kind === 'action' || kind === 'plan_tokens') {
      const v = parseTokens(text)
      if (v === null) errors[key] = 'Type a whole number of tokens.'
      else if (kind === 'action' && v < 1) errors[key] = 'An action costs at least one token.'
    } else if (parsePrice(text, cur ?? '') === null) errors[key] = text.trim() ? 'Type an amount like 1290 or 19.50.' : 'Every currency needs a price.'
  }
  const curs = v2Currencies(p)
  const big = biggestPack(p)
  for (const pr of p.products) {
    const base = pr.tiers.find((t) => t.kind === 'payg') ?? pr.tiers.find((t) => t.kind === 'free')
    for (const t of pr.tiers) {
      for (const cur of curs) {
        const key = v2Key({ kind: 'tier', code: t.code, currency: cur })
        if (errors[key]) continue
        const v = t.prices[cur]
        if (v === undefined) errors[key] = `Every tier needs a ${cur} price.`
        else if ((t.kind === 'free' || t.kind === 'payg') && v !== 0) errors[key] = `A ${t.kind === 'free' ? 'Free start' : 'Pay as you go'} tier has no fee.`
        else if (v < 0) errors[key] = 'A price is never negative.'
      }
      if (t.kind !== 'plan' || !big || !(t.tokens_per_period ?? 0)) continue
      for (const cur of curs) {
        const plan = t.prices[cur] ?? 0
        const pack = big.prices[cur] ?? 0
        if (plan <= 0 || pack <= 0 || plan * big.tokens <= pack * (t.tokens_per_period ?? 0)) continue
        const key = v2Key({ kind: 'tier', code: t.code, currency: cur })
        const onlyTokens =
          base !== undefined &&
          (t.entitlements ?? []).every((e) => (base.entitlements ?? []).includes(e)) &&
          (t.features ?? []).every((f) => (base.features ?? []).includes(f)) &&
          (t.seats ?? 0) <= (base.seats ?? 0)
        const msg = `Its tokens cost ${money(per1000(plan, t.tokens_per_period) ?? 0, cur)} per 1,000, more than the biggest pack’s ${money(per1000(pack, big.tokens) ?? 0, cur)}`
        if (onlyTokens) errors[key] ??= `${msg}, and the plan adds nothing else.`
        else warnings[key] = `${msg}; its fee also pays for features.`
      }
    }
  }
  for (const k of p.packs)
    for (const cur of curs) {
      const key = v2Key({ kind: 'pack', code: k.code, currency: cur })
      if (errors[key]) continue
      const v = k.prices[cur]
      if (v === undefined) errors[key] = `Every pack needs a ${cur} price.`
      else if (v <= 0) errors[key] = 'A pack has a price.'
    }
  for (const b of p.bundles)
    for (const cur of curs) {
      const key = v2Key({ kind: 'bundle', code: b.code, currency: cur })
      if (errors[key]) continue
      const v = b.prices[cur]
      const sum = bundleListV2(p, b, cur)
      if (v === undefined) errors[key] = `Every bundle needs a ${cur} price.`
      else if (v > sum) errors[key] = `At most its plans’ sum (${money(sum, cur)}).`
      else if (v <= 0) errors[key] = 'A bundle costs more than nothing.'
    }
  for (const a of p.actions) {
    const key = v2Key({ kind: 'action', code: a.code })
    if (!errors[key] && a.tokens < 1) errors[key] = 'An action costs at least one token.'
  }
  // A customer conversation's pair (founders, 2026-12-12: ai_chat supersedes auto_reply): a conversation pays the higher
  // of the two, never both, and an upgrade charges the difference, so the cheaper action never costs more than the one
  // that supersedes it in any country (billing refuses the setting otherwise).
  for (const a of p.actions) {
    const lower = typeof a.supersedes === 'string' && a.supersedes ? p.actions.find((x) => x.code === a.supersedes) : undefined
    if (!lower) continue
    const countries = new Set(['', ...Object.keys(a.country_tokens ?? {}), ...Object.keys(lower.country_tokens ?? {})])
    for (const cc of countries) {
      const lo = actionCost(lower, cc)
      const hi = actionCost(a, cc)
      if (lo <= hi) continue
      const msg = `${lower.name} (${lo}) may not cost more than ${a.name} (${hi})${cc && cc !== 'default' ? ` in ${cc}` : ''}: a conversation pays the higher of the two, never both.`
      errors[v2Key({ kind: 'action', code: a.code })] ??= msg
      errors[v2Key({ kind: 'action', code: lower.code })] ??= msg
      break
    }
  }
  // The founders' rule for the branded SMS (2026-12-12): never cheaper than a plain SMS (billing only warns).
  const sms = p.actions.find((x) => x.code === 'sms')
  const branded = p.actions.find((x) => x.code === 'sms_branded')
  if (sms && branded) {
    const countries = new Set(['', ...Object.keys(sms.country_tokens ?? {}), ...Object.keys(branded.country_tokens ?? {})])
    for (const cc of countries) {
      if (actionCost(branded, cc) >= actionCost(sms, cc)) continue
      warnings[v2Key({ kind: 'action', code: 'sms_branded' })] = `Cheaper than an SMS (${actionCost(branded, cc)} against ${actionCost(sms, cc)}${cc && cc !== 'default' ? ` in ${cc}` : ''}): a branded SMS is never cheaper.`
      break
    }
  }
  if (p.status === 'approved' && (!String(p.approved_by ?? '').trim() || !String(p.approved_on ?? '').trim())) errors.status = 'Approved prices name who approved them and when.'
  return { errors, warnings }
}

/**
 * The catalogue to save: the edits, and the status they leave. New prices or token counts on approved prices make them
 * a proposal again (approval cleared) unless `approval` records the founders' approval in the same save.
 */
export function nextPricing(before: PricingV2, edited: PricingV2, approval: Approval | null): PricingV2 {
  if (approval) return { ...edited, status: 'approved', approved_by: approval.by.trim(), approved_on: approval.on, note: approval.note?.trim() || edited.note }
  if (before.status === 'approved' && v2Changes(before, edited).length > 0) return { ...edited, status: 'proposal', approved_by: '', approved_on: '' }
  return edited
}

/** The settings PATCH body: the whole v2 catalogue (its arrays replace the stored ones). */
export function pricingPatch(p: PricingV2): Record<string, unknown> {
  return { pricing: p }
}

export { isIsoDate }
