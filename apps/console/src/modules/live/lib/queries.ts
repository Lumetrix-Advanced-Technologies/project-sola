import { useInfiniteQuery, useQueries, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import type { Page, ProblemError } from '@owletly/sdk'
import {
  live,
  liveKeys,
  type LiveClaim,
  type LiveClaimListParams,
  type LiveCommentListParams,
  type LiveFeatured,
  type LiveSession,
  type LiveSessionListParams,
} from '@owletly/sdk/modules/live'
import { stock, type StockLevel } from '@owletly/sdk/modules/stock'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { qtyNumber } from './format'

export function useSessions(params: LiveSessionListParams) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<LiveSession>, ProblemError, InfiniteData<Page<LiveSession>>, ReturnType<typeof liveKeys.sessions>, string | null>({
    queryKey: liveKeys.sessions(params),
    queryFn: ({ pageParam, signal }) => live.listSessions(client, { limit: 30, ...params, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
  })
}

export function useSession(id: string | undefined) {
  return useOwletlyQuery(liveKeys.session(id ?? ''), (c, { signal }) => live.getSession(c, id!, { signal }), { enabled: Boolean(id) })
}

export function useOverview() {
  return useOwletlyQuery(liveKeys.overview(), (c, { signal }) => live.overview(c, undefined, { signal }), { staleTime: 60_000 })
}

export function useClaims(params: LiveClaimListParams) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<LiveClaim>, ProblemError, InfiniteData<Page<LiveClaim>>, ReturnType<typeof liveKeys.claims>, string | null>({
    queryKey: liveKeys.claims(params),
    queryFn: ({ pageParam, signal }) => live.listClaims(client, { limit: 50, ...params, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 10_000,
  })
}

export function useOlderComments(sessionId: string, params: LiveCommentListParams) {
  return useOwletlyQuery(
    [...liveKeys.comments(sessionId, params)],
    (c, { signal }) => live.listComments(c, sessionId, params, { signal }),
    { enabled: Boolean(params.cursor) },
  )
}

export interface FeaturedStock {
  /** Sellable now across warehouses (on hand − held). */
  available: number
  onHand: number
  reserved: number
  /** Per warehouse, for the tooltip. */
  levels: StockLevel[]
}

function sumLevels(levels: StockLevel[] | null | undefined): FeaturedStock {
  const list = levels ?? []
  return {
    available: list.reduce((s, l) => s + qtyNumber(l.available), 0),
    onHand: list.reduce((s, l) => s + qtyNumber(l.on_hand), 0),
    reserved: list.reduce((s, l) => s + qtyNumber(l.reserved), 0),
    levels: list,
  }
}

export const featuredStockKey = (productId: string) => ['live', 'stock', productId] as const

/**
 * Stock left for each featured product (Stock: template products aggregate their variants). Needs
 * `stock.read`; without it the column says so instead of failing the page.
 */
export function useFeaturedStock(featured: Pick<LiveFeatured, 'product_id'>[], enabled: boolean, refetchMs: number | false = 30_000) {
  const client = useOwletlyClient()
  return useQueries({
    queries: featured.map((f) => ({
      queryKey: featuredStockKey(f.product_id),
      queryFn: ({ signal }: { signal: AbortSignal }) => stock.productStock(client, f.product_id, { signal }).then((r) => sumLevels(r.stock)),
      enabled,
      staleTime: 5_000,
      refetchInterval: refetchMs,
    })),
  })
}

/** Invalidate every live list after a change (sessions, claims, overview). */
export function useInvalidateLive() {
  const qc = useQueryClient()
  return (sessionId?: string) => {
    void qc.invalidateQueries({ queryKey: ['live', 'sessions'] })
    void qc.invalidateQueries({ queryKey: ['live', 'claims'] })
    void qc.invalidateQueries({ queryKey: liveKeys.overview() })
    if (sessionId) void qc.invalidateQueries({ queryKey: liveKeys.session(sessionId) })
  }
}
