/**
 * What owletly.com/pricing publishes, next to the prices ops edits (review 2, S3). The site carries no script and reads
 * no price at runtime: it is pre-rendered from the committed snapshot of billing's public catalogue,
 * apps/site/src/pricing/catalog.snapshot.json (apps/site/src/pricing/catalog.ts), when the site is released.
 * deploy/prod/web.Dockerfile builds the site and this app in the same image from the same commit, so the snapshot
 * imported here is exactly the one the live owletly.com was built from.
 *
 * Since 2026-12-11 the page shows pricing v2 (ADR-0027): product tiers, token packs, metered actions and bundles of
 * plans, so the comparison is with billing's `pricing` setting (lib/pricingV2.ts). A price change or the founders'
 * approval recorded in ops reaches the public page only after engineering refreshes the snapshot from production
 * (`npm run pricing:snapshot -w @owletly/site`) and releases the site; until then the page keeps its old prices, its
 * "Proposed prices" note and its noindex. `pricingDrift` lists what differs, so the operator sees that the public page
 * is behind instead of being told it follows (kb/runbooks/web-hosting.md §1).
 *
 * Pure helpers; the comparison mirrors billing's public catalogue view (pricing_quote.go): a tier's monthly price is
 * the catalogue's `prices[currency]`, a pack's price likewise, an action's tokens are its tokens in the view's country.
 */
import { formatMoney } from '@owletly/ui'
import snapshot from '../../../site/src/pricing/catalog.snapshot.json'
import type { PricingStatus, PricingV2 } from './pricingV2'

export interface PublishedTier {
  code: string
  name: string
  product: string
  monthly_minor: number
}

/** One currency of the published page. */
export interface PublishedView {
  currency: string
  country: string
  status: PricingStatus
  annual_months: number
  tiers: PublishedTier[]
  packs: { code: string; tokens: number; price_minor: number }[]
  actions: { code: string; name: string; tokens: number }[]
  bundles: { code: string; name: string; monthly_minor: number }[]
}

export interface PublishedPricing {
  /** When the snapshot was read, and from which API origin. */
  fetched_at: string
  source: string
  /** `proposal` when any currency is: the page then says "Proposed prices" and is not indexed (site page.ts). */
  status: PricingStatus
  views: PublishedView[]
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v : '')
const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)
const objs = (v: unknown): Obj[] => (Array.isArray(v) ? v.filter(isObj) : [])

/** The snapshot as the site reads it ({source, fetched_at, catalogs[]} with the v2 fields), or null when it is not one. */
export function parsePublished(raw: unknown): PublishedPricing | null {
  if (!isObj(raw) || !Array.isArray(raw.catalogs)) return null
  const views: PublishedView[] = raw.catalogs.filter(isObj).map((c) => ({
    currency: str(c.currency),
    country: str(c.country),
    status: c.pricing_status === 'approved' ? 'approved' : 'proposal',
    annual_months: num(c.annual_months) || 12,
    tiers: objs(c.products).flatMap((p) =>
      objs(p.tiers).map((t) => ({ code: str(t.code), name: `${str(p.name)} · ${str(t.name)}`, product: str(p.code), monthly_minor: num(t.monthly_minor) })),
    ),
    packs: objs(c.packs).map((k) => ({ code: str(k.code), tokens: num(k.tokens), price_minor: num(k.price_minor) })),
    actions: objs(c.actions).map((a) => ({ code: str(a.code), name: str(a.name), tokens: num(a.tokens) })),
    bundles: objs(c.tier_bundles).map((b) => ({ code: str(b.code), name: str(b.name), monthly_minor: num(b.monthly_minor) })),
  }))
  if (!views.length || views.some((v) => !v.currency || !v.tiers.length)) return null
  return { fetched_at: str(raw.fetched_at), source: str(raw.source), status: views.some((v) => v.status === 'proposal') ? 'proposal' : 'approved', views }
}

/** The snapshot this release of owletly.com was built from (null if it cannot be read: the page then says so). */
export const PUBLISHED_PRICING: PublishedPricing | null = parsePublished(snapshot)

export interface DriftLine {
  kind: 'status' | 'price' | 'added' | 'removed' | 'tokens' | 'annual'
  text: string
}

/** An action's tokens in a view's country (the catalogue's per-country cost, else its default). */
function actionTokens(a: PricingV2['actions'][number], country: string): number {
  const ct = a.country_tokens
  return ct?.[country] ?? ct?.default ?? a.tokens
}

/** What the public page shows differently from the v2 prices (empty: the page is up to date). */
export function pricingDrift(c: PricingV2, p: PublishedPricing): DriftLine[] {
  const out: DriftLine[] = []
  const money = (minor: number, currency: string) => formatMoney(minor, { currency, fraction: 'auto' })
  if (p.status !== c.status) {
    out.push({
      kind: 'status',
      text:
        c.status === 'approved'
          ? 'Approval: the page still shows the prices as proposed and is not indexed; these prices are approved.'
          : 'Approval: the page shows the prices as final and is indexed; these prices are a proposal again.',
    })
  }
  const tiers = c.products.flatMap((pr) => pr.tiers.map((t) => ({ ...t, label: `${pr.name} · ${t.name}` })))
  const first = p.views[0]
  if (first) {
    for (const t of tiers) if (!first.tiers.some((x) => x.code === t.code)) out.push({ kind: 'added', text: `${t.label} is not on the page yet.` })
    for (const t of first.tiers) if (!tiers.some((x) => x.code === t.code)) out.push({ kind: 'removed', text: `${t.name} is still on the page.` })
    for (const k of c.packs) if (!first.packs.some((x) => x.code === k.code)) out.push({ kind: 'added', text: `The ${k.tokens.toLocaleString('en-US')}-token pack is not on the page yet.` })
    for (const k of first.packs) if (!c.packs.some((x) => x.code === k.code)) out.push({ kind: 'removed', text: `The ${k.tokens.toLocaleString('en-US')}-token pack is still on the page.` })
    if (first.annual_months !== c.annual_months) out.push({ kind: 'annual', text: `A year costs ${first.annual_months} months on the page, ${c.annual_months} here.` })
  }
  for (const v of p.views) {
    for (const t of tiers) {
      const pt = v.tiers.find((x) => x.code === t.code)
      const price = t.prices[v.currency] ?? 0
      if (pt && pt.monthly_minor !== price) out.push({ kind: 'price', text: `${t.label} (${v.currency}): ${money(pt.monthly_minor, v.currency)} on the page, ${money(price, v.currency)} here.` })
    }
    for (const k of c.packs) {
      const pk = v.packs.find((x) => x.code === k.code)
      const price = k.prices[v.currency] ?? 0
      if (pk && pk.price_minor !== price)
        out.push({ kind: 'price', text: `${k.tokens.toLocaleString('en-US')}-token pack (${v.currency}): ${money(pk.price_minor, v.currency)} on the page, ${money(price, v.currency)} here.` })
    }
    for (const b of c.bundles) {
      const pb = v.bundles.find((x) => x.code === b.code)
      const price = b.prices[v.currency]
      if (price === undefined) {
        if (pb) out.push({ kind: 'removed', text: `${pb.name} (${v.currency}) is still on the page.` })
      } else if (!pb) out.push({ kind: 'added', text: `${b.name} (${v.currency}) is not on the page yet.` })
      else if (pb.monthly_minor !== price) out.push({ kind: 'price', text: `${b.name} (${v.currency}): ${money(pb.monthly_minor, v.currency)} on the page, ${money(price, v.currency)} here.` })
    }
    for (const pb of v.bundles) if (!c.bundles.some((b) => b.code === pb.code)) out.push({ kind: 'removed', text: `${pb.name} (${v.currency}) is still on the page.` })
    for (const a of c.actions) {
      const pa = v.actions.find((x) => x.code === a.code)
      const tokens = actionTokens(a, v.country)
      if (pa && pa.tokens !== tokens) out.push({ kind: 'tokens', text: `${a.name} (${v.country || v.currency}): ${pa.tokens} tokens on the page, ${tokens} here.` })
    }
  }
  return out
}
