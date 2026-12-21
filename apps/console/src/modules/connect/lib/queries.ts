import { useMemo } from 'react'
import { useInfiniteQuery, useQueryClient, type QueryKey } from '@tanstack/react-query'
import type { OwletlyClient, Page, ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type Connection, type LinkStatus } from '@owletly/sdk/modules/connect'
import { connectMeta, connectMetaKeys } from '@owletly/sdk/modules/connectMeta'
import { stock, type Product } from '@owletly/sdk/modules/stock'

/** Every platform with its capabilities, mode, gate and whether it can be connected now. */
export function usePlatforms() {
  return useOwletlyQuery(connectKeys.platforms(), (c, { signal }) => connect.listPlatforms(c, { signal }), { staleTime: 60_000 })
}

/** Active, paused and errored connections with health (disconnected ones are left out). */
export function useConnections(options: { refetchInterval?: number | false } = {}) {
  return useOwletlyQuery(connectKeys.connections(false), (c, { signal }) => connect.listConnections(c, undefined, { signal }), {
    staleTime: 15_000,
    refetchInterval: options.refetchInterval,
  })
}

/** Disconnected connections: their orders, payouts and privacy requests stay readable. */
export function useDisconnected() {
  const q = useOwletlyQuery(connectKeys.connections(true), (c, { signal }) => connect.listConnections(c, { include_disconnected: true }, { signal }), { staleTime: 60_000 })
  return { ...q, rows: (q.data?.data ?? []).filter((c) => c.status === 'disconnected') }
}

export function useConnection(id: string | undefined) {
  return useOwletlyQuery(connectKeys.connection(id ?? ''), (c, { signal }) => connect.getConnection(c, id!, { signal }), {
    enabled: Boolean(id),
    staleTime: 10_000,
  })
}

export function useLinks(id: string, status?: LinkStatus) {
  return useOwletlyQuery(connectKeys.links(id, status), (c, { signal }) => connect.listLinks(c, id, status, { signal }), { staleTime: 10_000 })
}

export function useAlerts(status?: 'open' | 'resolved') {
  return useOwletlyQuery(connectKeys.alerts(status), (c, { signal }) => connect.listAlerts(c, status, { signal }), { staleTime: 15_000 })
}

/** Meta logins and assets (pages, Instagram accounts, WhatsApp numbers). */
export function useMetaStatus(enabled = true) {
  return useOwletlyQuery(connectMetaKeys.status(), (c, { signal }) => connectMeta.status(c, { signal }), { staleTime: 30_000, enabled, retry: false })
}

/**
 * The workspace's products with their variants, for linking and publishing. One request of up to 100 rows (the API maximum): enough for
 * a small business; the pickers search inside it and say so when the catalog is larger.
 */
export function useCatalog(enabled = true) {
  const q = useOwletlyQuery(
    ['connect', 'catalog-products'],
    (c, { signal }) => stock.listProducts(c, { include_variants: true, limit: 100 }, { signal }),
    { staleTime: 60_000, enabled },
  )
  const byId = useMemo(() => {
    const m = new Map<string, Product>()
    for (const p of q.data?.data ?? []) m.set(p.id, p)
    return m
  }, [q.data])
  return { ...q, products: q.data?.data ?? [], byId, truncated: Boolean(q.data?.next_cursor) }
}

/** Invalidate everything connect shows (cheap: a handful of queries). */
export function useRefreshConnect() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: connectKeys.all })
}

/** Patch one connection in the cached list and detail after a change (no flicker before the refetch lands). */
export function usePutConnection() {
  const qc = useQueryClient()
  return (c: Connection) => {
    qc.setQueryData(connectKeys.connection(c.id), (old: Connection | undefined) => (old ? { ...old, ...c, health: c.health ?? old.health } : c))
    void qc.invalidateQueries({ queryKey: connectKeys.all })
  }
}

/** A product's label for tables: "Name (M) · SKU". */
export function productLabel(p: Pick<Product, 'name' | 'sku'> | undefined): string {
  return p ? `${p.name} · ${p.sku}` : 'Unknown product'
}

/** Cursor-paginated list with "Load more". Rows of every loaded page are flattened in order. */
export function useCursorList<T>(
  queryKey: QueryKey,
  fetchPage: (c: OwletlyClient, cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  options: { enabled?: boolean } = {},
) {
  const client = useOwletlyClient()
  const q = useInfiniteQuery<Page<T>, ProblemError, { pages: Page<T>[] }, QueryKey, string | null>({
    queryKey,
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => fetchPage(client, pageParam, signal),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: options.enabled,
  })
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.data), [q.data])
  return { ...q, rows }
}
