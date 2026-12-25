/**
 * The register's catalogue on the till (track B4): synced from GET /v1/pos/registers/{id}/catalogue into the store,
 * searched in memory by name, SKU, barcode or live code.
 *
 * Sync: a full sync the first time, when the server says so (a price event since: `full`), once a day, and once any
 * held price has passed its `valid_until` (a festival price that ends, a season that turns); otherwise a delta from
 * the `as_of` of the last complete sync. A delta's unsellable products leave the till; a new variant takes its
 * template's place; products whose stock moved get their availability. A sync that fails half-way keeps what the till
 * held and its `as_of`, so the next one asks again from the same point.
 *
 * What synced sales took is kept apart from the server's figures, in a ledger (`<register>:taken`), rather than
 * written into the items: a sync running while the queue is replayed would otherwise overwrite the figure a sale just
 * lowered (stock overstated) or lower one that already counts the sale (counted twice). The till's availability is the
 * server's figure less the ledger (`loadCatalogue`); a sync drops from the ledger only the sales sent before it began
 * (the server's figures count them), so the till errs on the side of less stock, never more, until the next sync.
 */
import type { OwletlyClient } from '@owletly/sdk'
import { pos, type CatalogueItem, type PricingTerms } from '@owletly/sdk/modules/pos'
import type { PosStore } from './db'
import { formatQty, parseSignedQty } from './pricing'
import { noteMaxOfflineHours } from './signin'

export interface CatalogueMeta {
  registerId: string
  /** The updated_since of the next delta. */
  asOf: string
  /** When the last complete sync ended (the till's clock). */
  syncedAt: string
  /** When the last full sync ended. */
  fullAt: string
  currency: string
  warehouseId: string
  pricing: PricingTerms
  /** The earliest valid_until of a held price: a full sync is due then. */
  minValidUntil: string | null
  /** How long the server takes a sale the till kept offline (pos setting max_offline_hours): the bar warns before. */
  maxOfflineHours?: number
}

/** A synced sale's take of a product, until a sync brings a figure that counts it. */
export interface Take {
  productId: string
  qty: string
  /** When the server recorded it, by the till's clock (the answer came back). */
  at: string
}

export interface SyncResult {
  full: boolean
  changed: number
  meta: CatalogueMeta
}

const DAY = 24 * 60 * 60 * 1000

export const metaKey = (registerId: string) => `${registerId}:catalogue-meta`
export const takenKey = (registerId: string) => `${registerId}:taken`
const itemKey = (registerId: string, productId: string) => `${registerId}:${productId}`

export async function catalogueMeta(store: PosStore, registerId: string): Promise<CatalogueMeta | undefined> {
  return store.get<CatalogueMeta>('kv', metaKey(registerId))
}

/** The register's catalogue as the server last sent it (no take of a synced sale applied). */
async function serverCatalogue(store: PosStore, registerId: string): Promise<CatalogueItem[]> {
  return (await store.list<CatalogueItem>('catalogue', `${registerId}:`)).map(([, v]) => v)
}

/** The till's catalogue: the server's figures less what synced sales took since (the ledger). */
export async function loadCatalogue(store: PosStore, registerId: string): Promise<CatalogueItem[]> {
  const [items, taken] = await Promise.all([serverCatalogue(store, registerId), store.get<Take[]>('kv', takenKey(registerId))])
  if (!taken?.length) return items
  const by = new Map<string, bigint>()
  for (const t of taken) by.set(t.productId, (by.get(t.productId) ?? 0n) + (parseSignedQty(t.qty) ?? 0n))
  return items.map((it) => (by.has(it.product_id) ? { ...it, available: formatQty((parseSignedQty(it.available) ?? 0n) - by.get(it.product_id)!) } : it))
}

/** Whether the next sync must be a full one (no sync yet, a day old, a held price expired). */
export function fullSyncDue(meta: CatalogueMeta | undefined, now: Date): boolean {
  if (!meta) return true
  if (now.getTime() - Date.parse(meta.fullAt) > DAY) return true
  return meta.minValidUntil !== null && now.getTime() >= Date.parse(meta.minValidUntil)
}

function minValidUntil(items: readonly CatalogueItem[]): string | null {
  let min: number | null = null
  for (const it of items) {
    if (!it.valid_until) continue
    const t = Date.parse(it.valid_until)
    if (Number.isFinite(t) && (min === null || t < min)) min = t
  }
  return min === null ? null : new Date(min).toISOString()
}

/** Syncs the register's catalogue into the store (pages of up to `limit`). */
export async function syncCatalogue(
  client: OwletlyClient,
  store: PosStore,
  registerId: string,
  opts: { force?: boolean; now?: () => Date; limit?: number; signal?: AbortSignal } = {},
): Promise<SyncResult> {
  const now = opts.now ?? (() => new Date())
  const startedAt = now().getTime() // every sale the server answered before this counts in the figures it sends
  const meta = await catalogueMeta(store, registerId)
  const askFull = opts.force || fullSyncDue(meta, now())
  let cursor: string | undefined
  let first: Awaited<ReturnType<typeof pos.catalogue>> | undefined
  const fresh = new Map<string, CatalogueItem>()
  const upserts: [string, CatalogueItem][] = []
  const removals: string[] = []
  const stock: { product_id: string; available: string }[] = []
  for (;;) {
    const page = await pos.catalogue(
      client,
      registerId,
      { updated_since: askFull ? undefined : meta?.asOf, cursor, limit: opts.limit ?? 500 },
      { signal: opts.signal },
    )
    first ??= page
    for (const it of page.data) {
      if (first.full) {
        if (it.sellable) fresh.set(it.product_id, it)
        continue
      }
      if (it.sellable) upserts.push([itemKey(registerId, it.product_id), it])
      else removals.push(itemKey(registerId, it.product_id))
      if (it.parent_id) removals.push(itemKey(registerId, it.parent_id)) // a template that now has variants
    }
    if (!first.full) stock.push(...page.stock)
    if (!page.next_cursor) break
    cursor = page.next_cursor
  }
  if (first.full) {
    await store.clear('catalogue', `${registerId}:`)
    await store.putMany('catalogue', [...fresh.values()].map((it) => [itemKey(registerId, it.product_id), it] as [string, CatalogueItem]))
  } else {
    for (const k of removals) if (!upserts.some(([u]) => u === k)) await store.delete('catalogue', k)
    await store.putMany('catalogue', upserts)
    for (const s of stock) {
      const k = itemKey(registerId, s.product_id)
      const it = await store.get<CatalogueItem>('catalogue', k)
      if (it) await store.put('catalogue', k, { ...it, available: s.available })
    }
  }
  await store.update<Take[]>('kv', takenKey(registerId), (cur) => (cur ?? []).filter((t) => Date.parse(t.at) >= startedAt))
  const held = await serverCatalogue(store, registerId)
  const at = now().toISOString()
  const next: CatalogueMeta = {
    registerId,
    asOf: first.as_of,
    syncedAt: at,
    fullAt: first.full ? at : (meta?.fullAt ?? at),
    currency: first.currency,
    warehouseId: first.warehouse_id,
    pricing: first.pricing,
    minValidUntil: minValidUntil(held),
    maxOfflineHours: first.max_offline_hours || undefined,
  }
  await store.put('kv', metaKey(registerId), next)
  noteMaxOfflineHours(next.maxOfflineHours)
  return { full: first.full, changed: first.full ? fresh.size : upserts.length + removals.length + stock.length, meta: next }
}

/** Notes what a synced sale took (the ledger, atomically), until a sync begun after it brings the server's figure. */
export async function takeStock(store: PosStore, registerId: string, lines: readonly { product_id: string; qty: string | number }[], at: Date = new Date()) {
  const takes = lines.map((l) => ({ productId: l.product_id, qty: String(l.qty), at: at.toISOString() }))
  if (takes.length) await store.update<Take[]>('kv', takenKey(registerId), (cur) => [...(cur ?? []), ...takes])
}

/** a − b of two decimal quantities (a may be negative: stock sold past zero). */
export function subQty(a: string, b: string | number): string {
  return formatQty((parseSignedQty(a) ?? 0n) - (parseSignedQty(b) ?? 0n))
}

const norm = (s: string) => s.normalize('NFKC').toLowerCase().trim()

/** The product a scanned or typed code names: its barcode, its SKU or one of its live codes (exact, any case). */
export function findByCode(items: readonly CatalogueItem[], code: string): CatalogueItem | undefined {
  const c = norm(code).replace(/^#/, '')
  if (!c) return undefined
  return (
    items.find((it) => it.barcode && norm(it.barcode) === c) ??
    items.find((it) => norm(it.sku) === c) ??
    items.find((it) => it.codes.some((x) => norm(x) === c))
  )
}

/** Searches by name (English or Bangla), SKU, barcode or code: exact codes first, then names that start with the query. */
export function searchCatalogue(items: readonly CatalogueItem[], query: string, limit = 20): CatalogueItem[] {
  const q = norm(query)
  if (!q) return []
  const exact = findByCode(items, q)
  const words = q.split(/\s+/).filter(Boolean)
  const scored: { it: CatalogueItem; score: number }[] = []
  for (const it of items) {
    if (it === exact) continue
    const hay = norm(`${it.name} ${it.name_bn} ${it.sku} ${it.barcode} ${it.codes.join(' ')} ${Object.values(it.attributes).join(' ')}`)
    if (!words.every((w) => hay.includes(w))) continue
    const name = norm(it.name)
    const score = name.startsWith(q) ? 3 : norm(it.sku).startsWith(q) ? 2 : norm(it.name_bn).startsWith(q) ? 2 : 1
    scored.push({ it, score })
  }
  scored.sort((a, b) => b.score - a.score || a.it.name.localeCompare(b.it.name))
  return [...(exact ? [exact] : []), ...scored.map((s) => s.it)].slice(0, limit)
}
