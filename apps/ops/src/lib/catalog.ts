/**
 * The module catalogue Owletly sells (per-module billing: founders B-10, NEW-7, P2-05, P2-14; ADR-0026 §5; alpha-plan P2a)
 * as ops edits it: billing's global setting `catalog` (services/core/internal/modules/billing/catalog.go
 * CatalogSettings). Prices are monthly, tax-inclusive, in minor units per currency. Engineering's prices are a
 * PROPOSAL (`status: proposal`, kb/product/pricing.md) until an operator records the founders' approval (name and
 * date). Every change is an audited settings write (PATCH /ops/v1/modules/billing/settings with the operator's reason).
 *
 * The rule the page applies (kb/architecture/modules/ops.md §9.1, Pricing): a price edit on an approved
 * catalogue makes it a proposal again, unless the same save records the founders' approval of the new prices. Prices
 * the founders never saw can then never read as approved.
 *
 * Pure helpers; the checks mirror CatalogSettings.validate so the page refuses what owletly-core would refuse (the
 * server still decides: its 422 settings_invalid is shown as it came).
 */
import { formatMoney, parseMoneyInput } from '@owletly/ui'

export type ModuleKind = 'core' | 'paid' | 'free'
export type CatalogStatus = 'proposal' | 'approved'

export interface CatalogModule {
  code: string
  name: string
  name_bn?: string
  description?: string
  description_bn?: string
  suite: string
  kind: ModuleKind
  modules: string[]
  requires?: string[]
  prices?: Record<string, number>
  limits?: Record<string, number>
  availability: 'available' | 'coming_soon'
}

export interface CatalogBundle {
  code: string
  name: string
  name_bn?: string
  description?: string
  modules: string[]
  prices: Record<string, number>
}

export interface PilotTerms {
  charging: boolean
  discount_bps: number
  months: number
  note?: string
}

export interface CatalogSettings {
  status: CatalogStatus
  approved_by?: string
  approved_on?: string
  note?: string
  annual_months: number
  offer_legacy_plans: boolean
  modules: CatalogModule[]
  bundles: CatalogBundle[]
  pilot: PilotTerms
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [])
const nums = (v: unknown): Record<string, number> => {
  const out: Record<string, number> = {}
  if (isObj(v)) for (const [k, n] of Object.entries(v)) if (typeof n === 'number') out[k] = n
  return out
}

/** The effective `catalog` setting, or null when per-module billing is not configured (no modules). */
export function parseCatalogSetting(effective: Record<string, unknown> | null | undefined): CatalogSettings | null {
  const c = effective?.catalog
  if (!isObj(c) || !Array.isArray(c.modules) || c.modules.length === 0) return null
  const pilot = isObj(c.pilot) ? c.pilot : {}
  return {
    status: c.status === 'approved' ? 'approved' : 'proposal',
    approved_by: typeof c.approved_by === 'string' ? c.approved_by : undefined,
    approved_on: typeof c.approved_on === 'string' ? c.approved_on : undefined,
    note: typeof c.note === 'string' ? c.note : undefined,
    annual_months: typeof c.annual_months === 'number' ? c.annual_months : 12,
    offer_legacy_plans: c.offer_legacy_plans === true,
    modules: c.modules.filter(isObj).map((m) => ({
      ...(m as unknown as CatalogModule),
      modules: strs(m.modules),
      requires: strs(m.requires),
      prices: nums(m.prices),
      limits: nums(m.limits),
      kind: m.kind === 'core' || m.kind === 'free' ? m.kind : 'paid',
      availability: m.availability === 'coming_soon' ? 'coming_soon' : 'available',
    })),
    bundles: (Array.isArray(c.bundles) ? c.bundles : []).filter(isObj).map((b) => ({ ...(b as unknown as CatalogBundle), modules: strs(b.modules), prices: nums(b.prices) })),
    pilot: {
      charging: pilot.charging === true,
      discount_bps: typeof pilot.discount_bps === 'number' ? pilot.discount_bps : 0,
      months: typeof pilot.months === 'number' ? pilot.months : 0,
      note: typeof pilot.note === 'string' ? pilot.note : undefined,
    },
  }
}

/** The billing currencies in market order, as the public pricing page's currency switch shows them. */
const MARKET_ORDER = ['BDT', 'USD', 'AUD']

/** Every currency a module or bundle is priced in: BDT, USD, AUD first (the market order), then any other alphabetically. */
export function catalogCurrencies(c: Pick<CatalogSettings, 'modules' | 'bundles'>): string[] {
  const set = new Set<string>()
  for (const m of c.modules) for (const cur of Object.keys(m.prices ?? {})) set.add(cur)
  for (const b of c.bundles) for (const cur of Object.keys(b.prices)) set.add(cur)
  const rank = (cur: string) => (MARKET_ORDER.includes(cur) ? MARKET_ORDER.indexOf(cur) : MARKET_ORDER.length)
  return [...set].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
}

/** A price as the operator types it: major units without the symbol ("1490", "19.50"). */
export function priceInput(minor: number | undefined, currency: string): string {
  if (minor === undefined) return ''
  return formatMoney(minor, { currency, symbol: false, fraction: 'auto', grouping: 'international' }).replace(/,/g, '')
}

/** What the operator typed, in minor units (null: not a price). */
export function parsePrice(input: string, currency: string): number | null {
  const s = input.trim().replace(/,/g, '')
  if (!/^\d+(\.\d{1,2})?$/.test(s)) return null
  const v = parseMoneyInput(s, currency)
  return v === null || v < 0n ? null : Number(v)
}

/** Where a price sits: a module's or a bundle's, in one currency. */
export interface PriceRef {
  kind: 'module' | 'bundle'
  code: string
  currency: string
}

export const priceKey = (r: PriceRef) => `${r.kind}:${r.code}:${r.currency}`

/** Typed prices not saved yet, by priceKey (the operator's text, so a half-typed value stays as typed). */
export type PriceDrafts = Record<string, string>

export interface PriceChange extends PriceRef {
  name: string
  from: number | undefined
  to: number
}

/** The catalogue with the drafts applied (drafts that do not parse are left out; validateCatalog reports them). */
export function applyDrafts(c: CatalogSettings, drafts: PriceDrafts): CatalogSettings {
  const price = (kind: PriceRef['kind'], code: string, prices: Record<string, number>) => {
    const next = { ...prices }
    for (const [key, text] of Object.entries(drafts)) {
      const [k, cd, cur] = key.split(':')
      if (k !== kind || cd !== code || !cur) continue
      const v = parsePrice(text, cur)
      if (v !== null) next[cur] = v
    }
    return next
  }
  return {
    ...c,
    modules: c.modules.map((m) => (m.kind === 'free' ? m : { ...m, prices: price('module', m.code, m.prices ?? {}) })),
    bundles: c.bundles.map((b) => ({ ...b, prices: price('bundle', b.code, b.prices) })),
  }
}

/** Prices that differ between two catalogues (catalogue order, then currency). */
export function priceChanges(before: CatalogSettings, after: CatalogSettings): PriceChange[] {
  const out: PriceChange[] = []
  const curs = catalogCurrencies(after)
  for (const m of after.modules) {
    const was = before.modules.find((x) => x.code === m.code)
    for (const cur of curs) {
      const to = m.prices?.[cur]
      if (to !== undefined && to !== was?.prices?.[cur]) out.push({ kind: 'module', code: m.code, currency: cur, name: m.name, from: was?.prices?.[cur], to })
    }
  }
  for (const b of after.bundles) {
    const was = before.bundles.find((x) => x.code === b.code)
    for (const cur of curs) {
      const to = b.prices[cur]
      if (to !== undefined && to !== was?.prices[cur]) out.push({ kind: 'bundle', code: b.code, currency: cur, name: b.name, from: was?.prices[cur], to })
    }
  }
  return out
}

/** The members' monthly sum of a bundle in one currency (what a bundle price may not exceed). */
export function bundleListPrice(c: Pick<CatalogSettings, 'modules'>, b: Pick<CatalogBundle, 'modules'>, currency: string): number {
  return b.modules.reduce((s, code) => s + (c.modules.find((m) => m.code === code)?.prices?.[currency] ?? 0), 0)
}

/**
 * What owletly-core would refuse (CatalogSettings.validate), by priceKey or field: unparsable drafts, a negative or
 * missing price on a sold module, a free module with a price, a bundle price above its members' sum or not above 0,
 * an approval without who and when.
 */
export function validateCatalog(c: CatalogSettings, drafts: PriceDrafts = {}): Record<string, string> {
  const errs: Record<string, string> = {}
  for (const [key, text] of Object.entries(drafts)) {
    const cur = key.split(':')[2] ?? ''
    if (parsePrice(text, cur) === null) errs[key] = text.trim() ? 'Type an amount like 1490 or 19.50.' : 'A sold module needs a price in every currency.'
  }
  const curs = catalogCurrencies(c)
  for (const m of c.modules) {
    if (m.kind === 'free') {
      for (const [cur, p] of Object.entries(m.prices ?? {})) if (p !== 0) errs[priceKey({ kind: 'module', code: m.code, currency: cur })] = 'A free module costs nothing.'
      continue
    }
    if (m.availability === 'coming_soon') continue
    for (const cur of curs) {
      const key = priceKey({ kind: 'module', code: m.code, currency: cur })
      if (errs[key]) continue
      if (m.prices?.[cur] === undefined) errs[key] = `Every sold module needs a ${cur} price.`
    }
  }
  for (const b of c.bundles) {
    for (const [cur, p] of Object.entries(b.prices)) {
      const key = priceKey({ kind: 'bundle', code: b.code, currency: cur })
      if (errs[key]) continue
      const sum = bundleListPrice(c, b, cur)
      if (p <= 0) errs[key] = 'A bundle costs more than nothing.'
      else if (p > sum) errs[key] = `At most its modules’ sum (${formatMoney(sum, { currency: cur, fraction: 'auto' })}).`
    }
  }
  if (c.status === 'approved' && (!c.approved_by?.trim() || !c.approved_on?.trim())) errs.status = 'An approved catalogue names who approved it and when.'
  return errs
}

export interface Approval {
  by: string
  on: string
  note?: string
}

/**
 * The catalogue to save: the edited prices, and the status the edit leaves. New prices on an approved catalogue make
 * it a proposal again (approval cleared) unless `approval` records the founders' approval in the same save.
 */
export function nextCatalog(before: CatalogSettings, edited: CatalogSettings, approval: Approval | null): CatalogSettings {
  if (approval) return { ...edited, status: 'approved', approved_by: approval.by.trim(), approved_on: approval.on, note: approval.note?.trim() || edited.note }
  if (before.status === 'approved' && priceChanges(before, edited).length > 0) return { ...edited, status: 'proposal', approved_by: '', approved_on: '' }
  return edited
}

/** The settings PATCH body: the whole catalogue (its arrays replace the stored ones). */
export function catalogPatch(c: CatalogSettings): Record<string, unknown> {
  return { catalog: c }
}

/** An ISO date (YYYY-MM-DD) as the founders' approval needs it. */
export function isIsoDate(s: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(s) && !Number.isNaN(Date.parse(`${s}T00:00:00Z`))
}

/** "two months free" from annual_months (10 → 2). */
export function annualFreeMonths(annualMonths: number): number {
  return Math.max(0, 12 - annualMonths)
}

/** A monthly total for display: every sold module (core + paid) at list, and the best bundle saving (catalog.go quote). */
export function everythingPrice(c: CatalogSettings, currency: string): { list: number; bundle: string | null; total: number } {
  const sold = c.modules.filter((m) => m.kind !== 'free' && m.availability === 'available')
  const have = new Set(sold.map((m) => m.code))
  const list = sold.reduce((s, m) => s + (m.prices?.[currency] ?? 0), 0)
  let best: { code: string; saving: number } | null = null
  for (const b of c.bundles) {
    const p = b.prices[currency]
    if (p === undefined || !b.modules.every((code) => have.has(code))) continue
    const saving = bundleListPrice(c, b, currency) - p
    if (saving > (best?.saving ?? 0)) best = { code: b.code, saving }
  }
  return { list, bundle: best?.code ?? null, total: list - (best?.saving ?? 0) }
}
