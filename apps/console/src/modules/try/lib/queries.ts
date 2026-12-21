import { useMemo } from 'react'
import { keepPreviousData, useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Product } from '@owletly/sdk/modules/stock'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { tryOn, tryKeys, type ListAssetsParams, type ListShareLinksParams, type ShareLink } from '@owletly/sdk/modules/try'
import type { DayRange } from '../../pulse/lib/range'

export function useTryMeta() {
  return useOwletlyQuery(tryKeys.meta(), (c, { signal }) => tryOn.meta(c, { signal }), { staleTime: 5 * 60_000 })
}

/**
 * Every asset of the workspace (one page of 200 is far above `max_assets_per_product` × a normal try catalogue).
 * Assets that are still being checked poll every 4 s until the check lands.
 */
export function useAssets(params: ListAssetsParams = {}) {
  const p: ListAssetsParams = { limit: 200, ...params }
  return useOwletlyQuery(tryKeys.assets(p), (c, { signal }) => tryOn.listAssets(c, p, { signal }), {
    refetchInterval: (q) => (q.state.data?.data.some((a) => a.status === 'processing') ? 4000 : false),
  })
}

export function useShareLinks(params: Omit<ListShareLinksParams, 'cursor'> = {}) {
  const client = useOwletlyClient()
  const p = { limit: 50, ...params }
  return useInfiniteQuery<Awaited<ReturnType<typeof tryOn.listShareLinks>>, ProblemError>({
    queryKey: tryKeys.shareLinks(p),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => tryOn.listShareLinks(client, { ...p, cursor: (pageParam as string | null) ?? undefined }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  })
}

/** Analytics for an inclusive Dhaka-day range (the server accepts YYYY-MM-DD with `to` inclusive). */
export function useAnalytics(r: DayRange, productId?: string, limit = 100) {
  const p = { from: r.from, to: r.to, limit, ...(productId ? { product_id: productId } : {}) }
  return useOwletlyQuery(tryKeys.analytics(p), (c, { signal }) => tryOn.analytics(c, p, { signal }), { placeholderData: keepPreviousData })
}

export function useVisits(productId: string | undefined) {
  const p = { product_id: productId, limit: 20 }
  return useOwletlyQuery(tryKeys.visits(p), (c, { signal }) => tryOn.listVisits(c, p, { signal }), { enabled: Boolean(productId) })
}

/** Invalidate every try read after a write (assets, links and analytics feed each other). */
export function useInvalidateTry() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: tryKeys.all })
}

const CATALOG_CAP = 1000

export interface Catalog {
  byId: Map<string, Product>
  /** Sellable, not archived, top-level products (variants are tried on through their template). */
  list: Product[]
  truncated: boolean
}

/**
 * Product names for ids (try rows only carry `product_id`). Templates and standalone products, archived included so
 * old rows still resolve; capped so a huge catalogue cannot stall the page.
 */
export function useCatalog() {
  const q = useOwletlyQuery(
    ['try', 'catalog'],
    async (c, { signal }) => {
      const out: Product[] = []
      for await (const p of c.paginate<Product>('/v1/stock/products', { include_archived: true, limit: 200 }, { signal })) {
        out.push(p)
        if (out.length >= CATALOG_CAP) break
      }
      return out
    },
    { staleTime: 5 * 60_000 },
  )
  const catalog = useMemo<Catalog>(() => {
    const all = q.data ?? []
    return {
      byId: new Map(all.map((p) => [p.id, p])),
      list: all.filter((p) => !p.archived_at && p.type !== 'service').sort((a, b) => a.name.localeCompare(b.name)),
      truncated: all.length >= CATALOG_CAP,
    }
  }, [q.data])
  return { ...q, catalog }
}

/** One product (the detail page), even when it is not in the capped catalogue. */
export function useProduct(id: string | undefined) {
  return useOwletlyQuery(stockKeys.product(id ?? ''), (c, { signal }) => stock.getProduct(c, id!, { signal }), { enabled: Boolean(id), staleTime: 60_000 })
}

/** Customer search for the share-link dialog (phone digits, name or email). */
export function useContactSearch(q: string) {
  const term = q.trim()
  return useOwletlyQuery(crmKeys.contacts({ q: term, limit: 8 }), (c, { signal }) => crm.listContacts(c, { q: term, limit: 8 }, { signal }), {
    enabled: term.length >= 2,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })
}

/** A contact's name for a link row. */
export function useContactName(id: string | null | undefined) {
  const q = useOwletlyQuery(crmKeys.contact(id ?? ''), (c, { signal }) => crm.getContact(c, id!, { signal }), { enabled: Boolean(id), staleTime: 5 * 60_000, retry: false })
  return q.data?.name || (q.data?.phone ?? null)
}

export type { ShareLink }
