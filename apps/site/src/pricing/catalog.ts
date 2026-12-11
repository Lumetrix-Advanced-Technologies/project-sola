/**
 * The pricing page's data: owletly-core's public catalogue (GET /public/v1/billing/catalog?currency=, billing module,
 * quote.go CatalogView), one view per billing currency. The site has no script (deploy/web/headers.ts, app `site`), so
 * the catalogue is read at BUILD time: from the API named by OWLETLY_PRICING_API when it is set (a local preview against
 * a running owletly-core), otherwise from the committed snapshot of that endpoint (catalog.snapshot.json).
 *
 * The release builds owletly.com from the committed snapshot (deploy/prod/web.Dockerfile sets no OWLETLY_PRICING_API),
 * and ops → Pricing compares its catalogue with that same snapshot (apps/ops/src/lib/publicPricing.ts). So a price change
 * or the founders' approval recorded in ops reaches the public page only through the refresh flow
 * (kb/runbooks/web-hosting.md §1): `OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:snapshot -w @owletly/site`,
 * commit, release; `npm run pricing:check -w @owletly/site` (pricingDiff) lists what the snapshot shows differently and
 * fails while it does.
 *
 * Prices are monthly, tax-inclusive, in minor units of the view's currency (P2-05). Nothing here is fetched by a visitor.
 */
import { readFileSync } from 'node:fs'

/** The billing currencies the page offers, in the order of the currency switch (Bangladesh first). */
export const PRICING_CURRENCIES = ['BDT', 'USD', 'AUD'] as const
export type PricingCurrency = (typeof PRICING_CURRENCIES)[number]

export const SNAPSHOT_PATH = new URL('./catalog.snapshot.json', import.meta.url)

export type ModuleKind = 'core' | 'paid' | 'free'

export interface PricedModule {
  code: string
  name: string
  description: string
  /** Owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR. */
  suite: string
  kind: ModuleKind
  availability: 'available' | 'coming_soon'
  /** Catalogue codes added with this one (the inbox needs checkout). */
  requires: string[]
  monthly_minor: number
  yearly_minor: number
  limits: Record<string, number>
}

export interface PricedBundle {
  code: string
  name: string
  description: string
  modules: string[]
  monthly_minor: number
  list_minor: number
  saving_minor: number
}

/** One currency's catalogue (CatalogView). */
export interface CatalogView {
  currency: string
  country: string
  /** proposal: prices not approved by the founders yet (shown as proposed, page not indexed). */
  status: 'proposal' | 'approved'
  note: string
  /** A yearly selection costs this many months. */
  annual_months: number
  tax_inclusive: boolean
  tax_label: string
  issuer: string
  modules: PricedModule[]
  bundles: PricedBundle[]
}

export interface PricingData {
  /** Where the catalogue came from: the API origin, or the snapshot's origin. */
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

function int(o: Obj, k: string, where: string): number {
  const v = o[k]
  if (typeof v === 'number' && Number.isSafeInteger(v) && v >= 0) return v
  throw new Error(`pricing: ${where}.${k} must be a whole number of minor units`)
}

function strings(o: Obj, k: string, where: string): string[] {
  const v = o[k] ?? []
  if (Array.isArray(v) && v.every((x) => typeof x === 'string')) return v as string[]
  throw new Error(`pricing: ${where}.${k} must be a list of codes`)
}

function parseModule(raw: unknown, where: string): PricedModule {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  const kind = str(raw, 'kind', where)
  if (kind !== 'core' && kind !== 'paid' && kind !== 'free') throw new Error(`pricing: ${where}.kind "${kind}" is not core, paid or free`)
  const availability = str(raw, 'availability', where)
  if (availability !== 'available' && availability !== 'coming_soon') throw new Error(`pricing: ${where}.availability "${availability}"`)
  const limits: Record<string, number> = {}
  if (isObj(raw.limits)) for (const [k, v] of Object.entries(raw.limits)) if (typeof v === 'number') limits[k] = v
  return {
    code: str(raw, 'code', where),
    name: str(raw, 'name', where),
    description: str(raw, 'description', where, false),
    suite: str(raw, 'suite', where),
    kind,
    availability,
    requires: strings(raw, 'requires', where),
    monthly_minor: int(raw, 'monthly_minor', where),
    yearly_minor: int(raw, 'yearly_minor', where),
    limits,
  }
}

function parseBundle(raw: unknown, where: string): PricedBundle {
  if (!isObj(raw)) throw new Error(`pricing: ${where} is not an object`)
  return {
    code: str(raw, 'code', where),
    name: str(raw, 'name', where),
    description: str(raw, 'description', where, false),
    modules: strings(raw, 'modules', where),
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
  const status = str(raw, 'status', where)
  if (status !== 'proposal' && status !== 'approved') throw new Error(`pricing: ${where}.status "${status}"`)
  if (!Array.isArray(raw.modules) || !Array.isArray(raw.bundles)) throw new Error(`pricing: ${where} has no modules or bundles`)
  const modules = raw.modules.map((m, i) => parseModule(m, `${where}.modules[${i}]`))
  const codes = new Set(modules.map((m) => m.code))
  for (const m of modules)
    for (const r of m.requires) if (!codes.has(r)) throw new Error(`pricing: ${where}: ${m.code} requires unknown module ${r}`)
  if (!modules.some((m) => m.kind === 'core')) throw new Error(`pricing: ${where} has no core module`)
  const annual = raw.annual_months
  return {
    currency,
    country: str(raw, 'country', where),
    status,
    note: str(raw, 'note', where, false),
    annual_months: typeof annual === 'number' && annual >= 1 && annual <= 12 ? annual : 12,
    tax_inclusive: raw.tax_inclusive === true,
    tax_label: str(raw, 'tax_label', where, false),
    issuer: str(raw, 'issuer', where),
    modules,
    bundles: raw.bundles.map((b, i) => parseBundle(b, `${where}.bundles[${i}]`)),
  }
}

/** The page's data: every currency of PRICING_CURRENCIES present once, with the same modules in the same order. */
export function parsePricing(raw: unknown): PricingData {
  if (!isObj(raw) || !Array.isArray(raw.catalogs)) throw new Error('pricing: expected {source, fetched_at, catalogs[]}')
  const catalogs = raw.catalogs.map(parseCatalog)
  const order = PRICING_CURRENCIES.filter((c) => catalogs.some((v) => v.currency === c))
  if (order.length === 0) throw new Error(`pricing: none of ${PRICING_CURRENCIES.join(', ')} is in the catalogue`)
  const sorted = order.map((c) => catalogs.find((v) => v.currency === c)!)
  const codes = sorted[0]!.modules.map((m) => m.code).join(',')
  for (const v of sorted)
    if (v.modules.map((m) => m.code).join(',') !== codes) throw new Error(`pricing: the ${v.currency} catalogue lists other modules than ${sorted[0]!.currency}`)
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
      const url = `${origin}/public/v1/billing/catalog?currency=${currency}`
      const res = await fetchFn(url, { headers: { accept: 'application/json' } })
      if (!res.ok) throw new Error(`pricing: ${url} answered ${res.status}`)
      return (await res.json()) as unknown
    }),
  )
  return parsePricing({ source: origin, fetched_at: now.toISOString(), catalogs })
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
    if (x.status !== y.status) out.push(`${currency}: status ${x.status} in the snapshot, ${y.status} in the catalogue`)
    if (x.annual_months !== y.annual_months) out.push(`${currency}: a year costs ${x.annual_months} months in the snapshot, ${y.annual_months} in the catalogue`)
    if (x.tax_label !== y.tax_label || x.tax_inclusive !== y.tax_inclusive) out.push(`${currency}: tax "${x.tax_label}" in the snapshot, "${y.tax_label}" in the catalogue`)
    if (x.issuer !== y.issuer) out.push(`${currency}: issuer "${x.issuer}" in the snapshot, "${y.issuer}" in the catalogue`)
    const items = (kind: string, xs: Array<{ code: string; monthly_minor: number }>, ys: Array<{ code: string; monthly_minor: number }>, extra = (_c: string) => '') => {
      for (const m of xs) {
        const n = ys.find((o) => o.code === m.code)
        if (!n) out.push(`${currency} ${kind}${m.code}: in the snapshot, not in the catalogue`)
        else if (n.monthly_minor !== m.monthly_minor) out.push(`${currency} ${kind}${m.code}: ${m.monthly_minor} in the snapshot, ${n.monthly_minor} in the catalogue (minor units a month)`)
        else {
          const e = extra(m.code)
          if (e) out.push(`${currency} ${kind}${m.code}: ${e}`)
        }
      }
      for (const n of ys) if (!xs.some((m) => m.code === n.code)) out.push(`${currency} ${kind}${n.code}: in the catalogue, not in the snapshot`)
    }
    items('', x.modules, y.modules, (code) => {
      const m = x.modules.find((o) => o.code === code)!
      const n = y.modules.find((o) => o.code === code)!
      return m.availability !== n.availability ? `${m.availability} in the snapshot, ${n.availability} in the catalogue` : ''
    })
    items('bundle ', x.bundles, y.bundles)
    if (out.length === before && JSON.stringify(x) !== JSON.stringify(y)) out.push(`${currency}: names, descriptions, requirements or limits differ`)
  }
  return out
}
