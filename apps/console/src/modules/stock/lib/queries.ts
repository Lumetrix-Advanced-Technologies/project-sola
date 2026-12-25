import { useMemo } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Branch, type Category, type Location, type Product, type Warehouse } from '@owletly/sdk/modules/stock'

/** Catalog snapshot cap for lookups and pickers (the demo tenant has 78 rows; v0.1 catalogs are 10²–10⁴). */
export const CATALOG_INDEX_CAP = 1000

/**
 * The workspace's branches (public beta, track B1), the default first. Shared by every branch filter and column
 * outside stock too (orders, profit, the P&L), so it never retries: a user without `stock.read` simply sees no
 * branch filter. `live` leaves the archived ones out; `multi` is true once the workspace has a second live branch
 * (single-outlet workspaces keep their screens as they were).
 */
export function useBranches(opts: { includeArchived?: boolean; enabled?: boolean } = {}) {
  const q = useOwletlyQuery(
    [...stockKeys.branches(), opts.includeArchived ? 'all' : 'live'],
    (c, { signal }) => stock.listBranches(c, opts.includeArchived ? { include_archived: true } : undefined, { signal }),
    { staleTime: 60_000, retry: false, enabled: opts.enabled ?? true },
  )
  const list = useMemo(() => q.data?.data ?? [], [q.data])
  const live = useMemo(() => list.filter((b) => !b.archived_at), [list])
  const byId = useMemo(() => new Map(list.map((b) => [b.id, b])), [list])
  const defaultBranch: Branch | undefined = live.find((b) => b.is_default) ?? live[0]
  return { ...q, list, live, byId, defaultBranch, multi: live.length > 1 }
}

/**
 * Branch prices (stock B7, flag `stock.branch_pricing`). `on` is false while the flag is off (the server answers 403
 * feature_disabled, which is not retried), so screens hide their branch-price controls instead of showing an error.
 */
export function useBranchPrices(params: { product_id?: string; branch_id?: string } = {}, opts: { enabled?: boolean } = {}) {
  const q = useOwletlyQuery(
    stockKeys.branchPrices(params),
    (c, { signal }) => stock.listBranchPrices(c, params, { signal }),
    { staleTime: 30_000, retry: false, enabled: opts.enabled ?? true },
  )
  const list = useMemo(() => q.data?.data ?? [], [q.data])
  const off = q.error?.code === 'feature_disabled'
  return { ...q, list, on: q.isSuccess, off }
}

export function useWarehouses(opts: { includeArchived?: boolean } = {}) {
  const q = useOwletlyQuery(
    [...stockKeys.warehouses(), opts.includeArchived ? 'all' : 'live'],
    (c, { signal }) => stock.listWarehouses(c, opts.includeArchived ? { include_archived: true } : undefined, { signal }),
    { staleTime: 60_000 },
  )
  const list = useMemo(() => q.data?.data ?? [], [q.data])
  const byId = useMemo(() => new Map(list.map((w) => [w.id, w])), [list])
  const defaultWarehouse = list.find((w) => w.is_default && !w.archived_at) ?? list.find((w) => !w.archived_at)
  return { ...q, list, byId, defaultWarehouse }
}

export function useLocations() {
  const q = useOwletlyQuery(stockKeys.locations(), (c, { signal }) => stock.listLocations(c, undefined, { signal }), { staleTime: 60_000 })
  const list = useMemo(() => q.data?.data ?? [], [q.data])
  const byId = useMemo(() => new Map(list.map((l) => [l.id, l])), [list])
  return { ...q, list, byId }
}

export function useCategories() {
  const q = useOwletlyQuery(stockKeys.categories(), (c, { signal }) => stock.listCategories(c, undefined, { signal }), { staleTime: 60_000 })
  const list = useMemo(() => q.data?.data ?? [], [q.data])
  const byId = useMemo(() => new Map(list.map((x) => [x.id, x])), [list])
  return { ...q, list, byId }
}

export interface CatalogIndex {
  all: Product[]
  byId: Map<string, Product>
  /** Products that can hold stock: not services, not templates with variants. */
  leaves: Product[]
  /** Template id → its variants. */
  variantsOf: Map<string, Product[]>
  truncated: boolean
}

/**
 * Every product incl. variants (capped), for id → name/SKU lookups (holds and reorder rules only carry ids) and for
 * the product pickers. Archived products are included so history rows still resolve.
 */
export function useCatalogIndex() {
  const q = useOwletlyQuery(
    ['stock', 'catalog-index'],
    async (c, { signal }) => {
      const out: Product[] = []
      for await (const p of c.paginate<Product>('/v1/stock/products', { include_variants: true, include_archived: true, limit: 200 }, { signal })) {
        out.push(p)
        if (out.length >= CATALOG_INDEX_CAP) break
      }
      return out
    },
    { staleTime: 60_000 },
  )
  const index = useMemo<CatalogIndex>(() => {
    const all = q.data ?? []
    const byId = new Map(all.map((p) => [p.id, p]))
    const variantsOf = new Map<string, Product[]>()
    for (const p of all) {
      if (!p.parent_id) continue
      const list = variantsOf.get(p.parent_id) ?? []
      list.push(p)
      variantsOf.set(p.parent_id, list)
    }
    const leaves = all.filter((p) => p.type !== 'service' && p.variant_count === 0 && !p.archived_at)
    return { all, byId, leaves, variantsOf, truncated: all.length >= CATALOG_INDEX_CAP }
  }, [q.data])
  return { ...q, index }
}

/** Drop every cached stock read after a write (stock numbers ripple across screens). */
export function useInvalidateStock() {
  const qc = useQueryClient()
  return (...keys: ReadonlyArray<readonly unknown[]>) => {
    if (keys.length === 0) return qc.invalidateQueries({ queryKey: stockKeys.all })
    return Promise.all(keys.map((k) => qc.invalidateQueries({ queryKey: k })))
  }
}

export function warehouseLabel(w: Warehouse | undefined, fallback = '—'): string {
  return w ? `${w.name}` : fallback
}

export function locationLabel(l: Location | undefined, fallback = '—'): string {
  return l ? l.code : fallback
}

export function categoryPath(cat: Category | undefined, byId: Map<string, Category>): string {
  if (!cat) return ''
  const parts: string[] = [cat.name]
  let p = cat.parent_id ? byId.get(cat.parent_id) : undefined
  let guard = 0
  while (p && guard++ < 6) {
    parts.unshift(p.name)
    p = p.parent_id ? byId.get(p.parent_id) : undefined
  }
  return parts.join(' / ')
}

/** "Hoodie (M, Black)" style display name for a variant if the API name lacks attributes. */
export function productLabel(p: Product | undefined): string {
  if (!p) return 'Unknown product'
  return p.name
}

export function attributeText(attrs: Record<string, string> | null | undefined): string {
  if (!attrs) return ''
  // size first, then colour, then anything else: "M / Black"
  const rank = (k: string) => (k === 'size' ? 0 : k === 'color' || k === 'colour' ? 1 : 2)
  return Object.entries(attrs)
    .sort((a, b) => rank(a[0]) - rank(b[0]) || a[0].localeCompare(b[0]))
    .map(([, v]) => v)
    .join(' / ')
}
