import { useMemo } from 'react'
import { useInfiniteQuery, useQueryClient, type InfiniteData, type QueryKey, type UseInfiniteQueryOptions } from '@tanstack/react-query'
import type { OwletlyClient, Page, ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'

/**
 * The console's query kit (kb/architecture/compaction.md §8.6): the cursor-paginated reads every module's
 * `lib/queries.ts` wrote out by hand.
 */

/** One page of a cursor-paginated list ({data, next_cursor}); `cursor` is null for the first page. */
export type PageFetcher<T> = (client: OwletlyClient, cursor: string | null, signal: AbortSignal) => Promise<Page<T>>

/** What a page list may set beyond its key and pages (the polling, the freshness, the retries). */
export type PagedOptions<T = unknown, K extends QueryKey = QueryKey> = Pick<
  UseInfiniteQueryOptions<Page<T>, ProblemError, InfiniteData<Page<T>>, K, string | null>,
  'enabled' | 'staleTime' | 'refetchInterval' | 'retry'
>

/** A cursor-paginated list as an infinite query: each next page starts at the cursor the last one gave. */
export function usePagedQuery<T, K extends QueryKey = QueryKey>(queryKey: K, fetchPage: PageFetcher<T>, options: PagedOptions<T, K> = {}) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<T>, ProblemError, InfiniteData<Page<T>>, K, string | null>({
    ...options,
    queryKey,
    queryFn: ({ pageParam, signal }) => fetchPage(client, pageParam, signal),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor || undefined,
  })
}

/** usePagedQuery with the rows of every loaded page flattened in order (`rows`: undefined until the first page). */
export function usePagedRows<T>(queryKey: QueryKey, fetchPage: PageFetcher<T>, options: PagedOptions<T> = {}) {
  const q = usePagedQuery(queryKey, fetchPage, options)
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.data), [q.data])
  return { ...q, rows }
}

export interface CursorList<T> {
  rows: T[] | undefined
  isPending: boolean
  isError: boolean
  error: ProblemError | null
  isFetching: boolean
  hasMore: boolean
  loadingMore: boolean
  loadMore: () => void
  refetch: () => void
}

/**
 * A cursor-paginated list as one growing array: "Load more" fetches the next page. The key gets a "pages" suffix
 * so it never collides with a plain query on the same params, while prefix invalidation (["sales", "orders"]) still
 * reaches it. The stale time is the one given (none: stale at once), not the client's default.
 */
export function useCursorList<T>(key: QueryKey, fetchPage: PageFetcher<T>, options: PagedOptions<T> = {}): CursorList<T> {
  const q = usePagedQuery<T>([...key, 'pages'], fetchPage, { ...options, staleTime: options.staleTime })
  return {
    rows: q.data?.pages.flatMap((p) => p.data ?? []),
    isPending: q.isPending && options.enabled !== false,
    isError: q.isError,
    error: q.error,
    isFetching: q.isFetching,
    hasMore: Boolean(q.hasNextPage),
    loadingMore: q.isFetchingNextPage,
    loadMore: () => void q.fetchNextPage(),
    refetch: () => void q.refetch(),
  }
}

/** A DataTable's "Load more" props from a paged query (usePagedQuery, usePagedRows) or a growing list (useCursorList). */
export function pagingProps(q: { hasNextPage: boolean; isFetchingNextPage: boolean; fetchNextPage: () => Promise<unknown> } | CursorList<unknown>) {
  if ('loadMore' in q) return { hasMore: q.hasMore, loadingMore: q.loadingMore, onLoadMore: q.loadMore }
  return { hasMore: q.hasNextPage, loadingMore: q.isFetchingNextPage, onLoadMore: () => void q.fetchNextPage() }
}

/** A function that marks every query under `key` stale (a prefix match), for after a write. */
export function useInvalidate(key: QueryKey) {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: key })
}
