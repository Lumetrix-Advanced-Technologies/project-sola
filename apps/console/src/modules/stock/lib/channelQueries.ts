import { useCallback, useEffect } from 'react'
import { useQueries, useQueryClient } from '@tanstack/react-query'
import type { ID } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type Connection, type Link } from '@owletly/sdk/modules/connect'
import { developer, developerKeys, listingJobFinished } from '@owletly/sdk/modules/developer'
import { linksOf } from './channels'

/** Active, paused and errored connections (the same cache as Apps & channels). */
export function useConnectionsForProduct(enabled = true) {
  return useOwletlyQuery(connectKeys.connections(false), (c, { signal }) => connect.listConnections(c, undefined, { signal }), { staleTime: 15_000, enabled })
}

export function usePlatformList(enabled = true) {
  return useOwletlyQuery(connectKeys.platforms(), (c, { signal }) => connect.listPlatforms(c, { signal }), { staleTime: 60_000, enabled })
}

/**
 * This product's listings on every catalog channel. The API lists links per connection (up to 500 each), so one
 * request per catalog connection is made and filtered to the product and its variants (shared with Apps & channels).
 */
export function useProductLinks(connections: readonly Connection[], productIds: ReadonlySet<string>) {
  const client = useOwletlyClient()
  const catalog = connections.filter((c) => c.capabilities.includes('catalog.read') || c.capabilities.includes('catalog.write'))
  const results = useQueries({
    queries: catalog.map((c) => ({
      queryKey: connectKeys.links(c.id),
      queryFn: ({ signal }: { signal: AbortSignal }) => connect.listLinks(client, c.id, undefined, { signal }),
      staleTime: 10_000,
    })),
  })
  // cheap (a few connections): recomputed each render, so no stale memo over the query results
  const byConnection = new Map<ID, { links: Link[]; pending: boolean; error: unknown }>()
  catalog.forEach((c, i) => {
    const r = results[i]
    byConnection.set(c.id, { links: r?.data ? linksOf(r.data.data, productIds) : [], pending: Boolean(r?.isPending), error: r?.error ?? null })
  })
  return { byConnection, pending: results.some((r) => r.isPending), refetch: () => results.forEach((r) => void r.refetch()) }
}

/** The product's listing drafts (every connection and language). */
export function useDrafts(productId: ID, enabled = true) {
  const filter = { product_id: productId }
  return useOwletlyQuery(developerKeys.drafts(filter), (c, { signal }) => developer.listDrafts(c, filter, { signal }), { staleTime: 10_000, enabled })
}

/** Every listing draft for one connection (every product and language): Apps & channels' Listings tab and publish dialog. */
export function useConnectionDrafts(connectionId: ID, enabled = true) {
  const filter = { connection_id: connectionId }
  return useOwletlyQuery(developerKeys.drafts(filter), (c, { signal }) => developer.listDrafts(c, filter, { signal }), { staleTime: 10_000, enabled })
}

/**
 * Re-read every drafts query (by product and by connection): `developerKeys.drafts()` ends in `{}`, which matches every
 * filter object as a query-key prefix.
 */
export function useRefreshDrafts() {
  const qc = useQueryClient()
  return useCallback(() => qc.invalidateQueries({ queryKey: developerKeys.drafts() }), [qc])
}

/** A listing job, polled every 1.5 s until it finishes; then the drafts are re-read once. */
export function useListingJob(jobId: ID | null) {
  const refresh = useRefreshDrafts()
  const q = useOwletlyQuery(developerKeys.listingJob(jobId ?? ''), (c, { signal }) => developer.getListingJob(c, jobId!, { signal }), {
    enabled: Boolean(jobId),
    refetchInterval: (query) => (query.state.data && listingJobFinished(query.state.data) ? false : 1_500),
  })
  const finished = q.data ? listingJobFinished(q.data) : false
  useEffect(() => {
    if (finished) void refresh()
  }, [finished, refresh])
  return q
}
