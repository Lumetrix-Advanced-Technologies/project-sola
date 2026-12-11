/**
 * What owletly.com/pricing publishes, next to the catalogue ops edits (review 2, S3). The site carries no script and
 * reads no price at runtime: it is pre-rendered from the committed snapshot of billing's public catalogue,
 * apps/site/src/pricing/catalog.snapshot.json (apps/site/src/pricing/catalog.ts), when the site is released.
 * deploy/prod/web.Dockerfile builds the site and this app in the same image from the same commit, so the snapshot
 * imported here is exactly the one the live owletly.com was built from.
 *
 * A price change or the founders' approval recorded in ops therefore reaches the public page only after engineering
 * refreshes the snapshot from production (`npm run pricing:snapshot -w @owletly/site`) and releases the site; until then
 * the page keeps its old prices, its "Proposed prices" note and its noindex. `pricingDrift` lists what differs, so the
 * operator sees that the public page is behind instead of being told it follows (kb/runbooks/web-hosting.md §1).
 *
 * Pure helpers; the comparison mirrors billing's catalogView (quote.go): a view's module price is the catalogue's
 * `prices[currency]`, a bundle is listed in a currency it is priced in, and status / annual months are the catalogue's.
 */
import { formatMoney } from '@owletly/ui'
import snapshot from '../../../site/src/pricing/catalog.snapshot.json'
import type { CatalogSettings, CatalogStatus } from './catalog'

export interface PublishedModule {
  code: string
  name: string
  availability: 'available' | 'coming_soon'
  monthly_minor: number
}

export interface PublishedBundle {
  code: string
  name: string
  monthly_minor: number
}

/** One currency of the published page. */
export interface PublishedView {
  currency: string
  status: CatalogStatus
  annual_months: number
  modules: PublishedModule[]
  bundles: PublishedBundle[]
}

export interface PublishedPricing {
  /** When the snapshot was read, and from which API origin. */
  fetched_at: string
  source: string
  /** `proposal` when any currency is: the page then says "Proposed prices" and is not indexed (site page.ts). */
  status: CatalogStatus
  views: PublishedView[]
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v : '')
const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

/** The snapshot as the site reads it ({source, fetched_at, catalogs[]}), or null when it is not one. */
export function parsePublished(raw: unknown): PublishedPricing | null {
  if (!isObj(raw) || !Array.isArray(raw.catalogs)) return null
  const views: PublishedView[] = raw.catalogs.filter(isObj).map((c) => ({
    currency: str(c.currency),
    status: c.status === 'approved' ? 'approved' : 'proposal',
    annual_months: num(c.annual_months) || 12,
    modules: (Array.isArray(c.modules) ? c.modules : []).filter(isObj).map((m) => ({
      code: str(m.code),
      name: str(m.name),
      availability: m.availability === 'coming_soon' ? 'coming_soon' : 'available',
      monthly_minor: num(m.monthly_minor),
    })),
    bundles: (Array.isArray(c.bundles) ? c.bundles : []).filter(isObj).map((b) => ({ code: str(b.code), name: str(b.name), monthly_minor: num(b.monthly_minor) })),
  }))
  if (!views.length || views.some((v) => !v.currency)) return null
  return { fetched_at: str(raw.fetched_at), source: str(raw.source), status: views.some((v) => v.status === 'proposal') ? 'proposal' : 'approved', views }
}

/** The snapshot this release of owletly.com was built from (null if it cannot be read: the page then says so). */
export const PUBLISHED_PRICING: PublishedPricing | null = parsePublished(snapshot)

export interface DriftLine {
  kind: 'status' | 'price' | 'added' | 'removed' | 'availability' | 'annual'
  text: string
}

/** What the public page shows differently from the catalogue (empty: the page is up to date). */
export function pricingDrift(c: CatalogSettings, p: PublishedPricing): DriftLine[] {
  const out: DriftLine[] = []
  const money = (minor: number, currency: string) => formatMoney(minor, { currency, fraction: 'auto' })
  if (p.status !== c.status) {
    out.push({
      kind: 'status',
      text:
        c.status === 'approved'
          ? 'Approval: the page still shows the prices as proposed and is not indexed; this catalogue is approved.'
          : 'Approval: the page shows the prices as final and is indexed; this catalogue is a proposal again.',
    })
  }
  const first = p.views[0]
  if (first) {
    const onPage = new Set(first.modules.map((m) => m.code))
    const inCatalogue = new Set(c.modules.map((m) => m.code))
    for (const m of c.modules) if (!onPage.has(m.code)) out.push({ kind: 'added', text: `${m.name} is not on the page yet.` })
    for (const m of first.modules) if (!inCatalogue.has(m.code)) out.push({ kind: 'removed', text: `${m.name} is still on the page.` })
    for (const m of c.modules) {
      const pm = first.modules.find((x) => x.code === m.code)
      if (pm && pm.availability !== m.availability)
        out.push({ kind: 'availability', text: `${m.name}: ${pm.availability === 'coming_soon' ? 'coming soon' : 'on sale'} on the page, ${m.availability === 'coming_soon' ? 'coming soon' : 'on sale'} here.` })
    }
    if (first.annual_months !== c.annual_months) out.push({ kind: 'annual', text: `A year costs ${first.annual_months} months on the page, ${c.annual_months} here.` })
  }
  for (const v of p.views) {
    for (const m of c.modules) {
      const pm = v.modules.find((x) => x.code === m.code)
      const price = m.prices?.[v.currency] ?? 0
      if (pm && pm.monthly_minor !== price)
        out.push({ kind: 'price', text: `${m.name} (${v.currency}): ${money(pm.monthly_minor, v.currency)} on the page, ${money(price, v.currency)} here.` })
    }
    for (const b of c.bundles) {
      const price = b.prices[v.currency]
      const pb = v.bundles.find((x) => x.code === b.code)
      if (price === undefined) {
        if (pb) out.push({ kind: 'removed', text: `${pb.name} (${v.currency}) is still on the page.` })
      } else if (!pb) out.push({ kind: 'added', text: `${b.name} (${v.currency}) is not on the page yet.` })
      else if (pb.monthly_minor !== price) out.push({ kind: 'price', text: `${b.name} (${v.currency}): ${money(pb.monthly_minor, v.currency)} on the page, ${money(price, v.currency)} here.` })
    }
    for (const pb of v.bundles) if (!c.bundles.some((b) => b.code === pb.code)) out.push({ kind: 'removed', text: `${pb.name} (${v.currency}) is still on the page.` })
  }
  return out
}
