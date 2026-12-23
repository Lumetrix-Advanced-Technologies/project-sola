import { useMemo } from 'react'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { stock, stockKeys, type Product, type StockLevel } from '@owletly/sdk/modules/stock'
import { useCatalogIndex } from './queries'
import { qtyToScaled, scaledToNumber } from './qty'

/** Products without a reorder rule alert below this available quantity (stock setting `low_stock_threshold`). */
export const LOW_STOCK_DEFAULT = 5

export interface StockTotals {
  onHand: number
  reserved: number
  available: number
  incoming: number
  /** Per warehouse code. */
  byWarehouse: Map<string, { onHand: number; reserved: number; available: number; incoming: number }>
}

export function totalsOf(levels: StockLevel[] | null | undefined): StockTotals {
  const by = new Map<string, { onHand: number; reserved: number; available: number; incoming: number }>()
  let oh = 0
  let rs = 0
  let av = 0
  let inc = 0
  for (const l of levels ?? []) {
    const cur = by.get(l.warehouse_code) ?? { onHand: 0, reserved: 0, available: 0, incoming: 0 }
    cur.onHand += qtyToScaled(l.on_hand)
    cur.reserved += qtyToScaled(l.reserved)
    cur.available += qtyToScaled(l.available)
    cur.incoming += qtyToScaled(l.incoming)
    by.set(l.warehouse_code, cur)
    oh += qtyToScaled(l.on_hand)
    rs += qtyToScaled(l.reserved)
    av += qtyToScaled(l.available)
    inc += qtyToScaled(l.incoming)
  }
  for (const [k, v] of by)
    by.set(k, { onHand: scaledToNumber(v.onHand), reserved: scaledToNumber(v.reserved), available: scaledToNumber(v.available), incoming: scaledToNumber(v.incoming) })
  return { onHand: scaledToNumber(oh), reserved: scaledToNumber(rs), available: scaledToNumber(av), incoming: scaledToNumber(inc), byWarehouse: by }
}

/**
 * Stock totals for a page of products. `GET /stock-levels` answers [] for templates (only leaves hold stock), so a
 * template's total is the sum of its variants, resolved through the catalog index.
 */
export function useStockTotals(products: Product[]) {
  const { index, isPending: indexPending } = useCatalogIndex()
  const leafOf = useMemo(() => {
    const m = new Map<string, string[]>()
    for (const p of products) {
      const variants = index.variantsOf.get(p.id)
      m.set(p.id, variants && variants.length ? variants.map((v) => v.id) : [p.id])
    }
    return m
  }, [products, index])
  const ids = useMemo(() => [...new Set([...leafOf.values()].flat())].sort(), [leafOf])
  const q = useOwletlyQuery(
    stockKeys.stockLevels(ids),
    async (c, { signal }) => {
      const out: Record<string, StockLevel[]> = {}
      for (let i = 0; i < ids.length; i += 200) {
        const res = await stock.stockLevels(c, ids.slice(i, i + 200), { signal })
        Object.assign(out, res.data)
      }
      return out
    },
    { enabled: ids.length > 0 && !indexPending, staleTime: 20_000 },
  )
  const totals = useMemo(() => {
    const m = new Map<string, StockTotals>()
    if (!q.data) return m
    for (const [pid, leaves] of leafOf) m.set(pid, totalsOf(leaves.flatMap((l) => q.data![l] ?? [])))
    return m
  }, [q.data, leafOf])
  return { totals, isPending: q.isPending || indexPending, error: q.error }
}

/** The live quote of one product (price now, or at a Dhaka date). */
export function useQuote(productId: string | undefined, at?: string, enabled = true) {
  return useOwletlyQuery(stockKeys.quote(productId ?? '', at), (c, { signal }) => stock.quote(c, productId!, at, { signal }), {
    enabled: Boolean(productId) && enabled,
    staleTime: 30_000,
  })
}

/**
 * The workspace's country (/me tenant.country; the console shell already fetches /me, so this is a cache hit), '' until
 * it has answered. Tax follows the country (books §3.9), so the product form names its tax field by it (BUG-1067).
 */
export function useWorkspaceCountry(): string {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  return (me.data?.tenant?.country ?? '').toUpperCase()
}
