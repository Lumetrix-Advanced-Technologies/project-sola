import { useMemo } from 'react'
import { useInfiniteQuery, useQueries, type QueryKey } from '@tanstack/react-query'
import { identity, type ID, type Page, type ProblemError, type OwletlyClient } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { sales, salesKeys, type Order } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type SettingsView } from '@owletly/sdk/modules/shield'
import { DEFAULT_THRESHOLDS } from './score'

/** Tenant shield settings (thresholds, couriers). Every role may read them. */
export function useShieldSettings() {
  return useOwletlyQuery(shieldKeys.settings(), (c, { signal }) => shield.getSettings(c, { signal }), { staleTime: 5 * 60_000 })
}

export function useThresholds(settings?: SettingsView): { low: number; high: number } {
  const s = settings?.settings
  return { low: s?.low_threshold ?? DEFAULT_THRESHOLDS.low, high: s?.high_threshold ?? DEFAULT_THRESHOLDS.high }
}

/**
 * Cursor-paginated list with "Load more". The page function gets the cursor of the next page.
 * Rows of every loaded page are flattened in order.
 */
export function useCursorList<T>(
  queryKey: QueryKey,
  fetchPage: (c: OwletlyClient, cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  options: { enabled?: boolean; refetchInterval?: number | false } = {},
) {
  const client = useOwletlyClient()
  const q = useInfiniteQuery<Page<T>, ProblemError, { pages: Page<T>[] }, QueryKey, string | null>({
    queryKey,
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => fetchPage(client, pageParam, signal),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: options.enabled,
    refetchInterval: options.refetchInterval,
  })
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.data), [q.data])
  return { ...q, rows }
}

const ORDER_INDEX_KEY = [...salesKeys.orders({ limit: 200 }), 'shield-index'] as const

/**
 * Orders by id for joining shield rows (which carry only `order_id`) with the order number and customer.
 * One list call covers a typical shop; ids outside it are fetched one by one (capped).
 */
export function useOrderLookup(ids: readonly (ID | null | undefined)[]) {
  const index = useOwletlyQuery(ORDER_INDEX_KEY, (c, { signal }) => sales.listOrders(c, { limit: 200 }, { signal }), {
    staleTime: 60_000,
  })
  const known = useMemo(() => {
    const m = new Map<ID, Order>()
    for (const o of index.data?.data ?? []) m.set(o.id, o)
    return m
  }, [index.data])
  const missing = useMemo(() => {
    if (!index.data) return []
    const seen = new Set<ID>()
    for (const id of ids) if (id && !known.has(id)) seen.add(id)
    return [...seen].slice(0, 30)
  }, [ids, known, index.data])
  const client = useOwletlyClient()
  const extra = useQueries({
    queries: missing.map((id) => ({
      queryKey: salesKeys.order(id),
      queryFn: ({ signal }: { signal: AbortSignal }) => sales.getOrder(client, id, { signal }),
      staleTime: 60_000,
      retry: false,
    })),
    combine: (results) => results.map((r) => r.data).filter((o): o is Order => Boolean(o)),
  })
  const map = useMemo(() => {
    const m = new Map(known)
    for (const o of extra) m.set(o.id, o)
    return m
  }, [known, extra])
  return {
    get: (id: ID | null | undefined) => (id ? map.get(id) : undefined),
    loading: index.isPending,
    error: index.error,
  }
}

/** One order (detail pages). */
export function useOrder(id: ID | null | undefined) {
  return useOwletlyQuery(salesKeys.order(id ?? ''), (c, { signal }) => sales.getOrder(c, id!, { signal }), {
    enabled: Boolean(id),
    retry: false,
  })
}

/** Workspace users by id (names for audit actors). The API answers `user_id`; accept `id` too. */
export function useTeamNames() {
  const q = useOwletlyQuery(
    ['shield', 'team-names'] as const,
    async (c, { signal }) => {
      const page = await identity.listUsers(c, { limit: 200 }, { signal })
      const m = new Map<string, string>()
      for (const u of page.data) {
        const raw = u as unknown as Record<string, unknown>
        const id = String(raw.user_id ?? raw.id ?? '')
        if (id) m.set(id, u.name || u.email)
      }
      return m
    },
    { staleTime: 5 * 60_000, retry: false },
  )
  return q.data
}

/** "user:<id> (Nusrat Jahan)" · "system:seed" · "apikey:<id>" → words. */
export function actorLabel(actor: string | null | undefined, names?: Map<string, string>): string {
  if (!actor) return 'Unknown'
  const m = /^([a-z_]+):(\S+)(?: \((.+)\))?$/.exec(actor)
  if (!m) return actor
  const [, type, id, name] = m
  if (name) return name
  if (type === 'user') return names?.get(id!) ?? 'A teammate'
  if (type === 'system') return id === 'seed' ? 'Demo data' : 'Owletly'
  if (type === 'apikey' || type === 'api_key') return 'An API key'
  return actor
}
