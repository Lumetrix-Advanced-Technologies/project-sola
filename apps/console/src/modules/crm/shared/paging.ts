import { useInfiniteQuery, type QueryKey } from '@tanstack/react-query'
import type { Page, ProblemError, OwletlyClient } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'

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
 * A cursor-paginated list ({data, next_cursor}) as one growing array: "Load more" fetches the next page.
 * The key gets a "pages" suffix so it never collides with a plain (non-infinite) query on the same params,
 * while prefix invalidation (["sales", "orders"]) still reaches it.
 */
export function useCursorList<T>(
  key: QueryKey,
  fetchPage: (client: OwletlyClient, cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  options?: { enabled?: boolean; staleTime?: number; refetchInterval?: number },
): CursorList<T> {
  const client = useOwletlyClient()
  const q = useInfiniteQuery<Page<T>, ProblemError, { pages: Page<T>[] }, QueryKey, string | null>({
    queryKey: [...key, 'pages'],
    queryFn: ({ pageParam, signal }) => fetchPage(client, pageParam, signal),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled: options?.enabled,
    staleTime: options?.staleTime,
    refetchInterval: options?.refetchInterval,
  })
  return {
    rows: q.data?.pages.flatMap((p) => p.data),
    isPending: q.isPending && options?.enabled !== false,
    isError: q.isError,
    error: q.error,
    isFetching: q.isFetching,
    hasMore: Boolean(q.hasNextPage),
    loadingMore: q.isFetchingNextPage,
    loadMore: () => void q.fetchNextPage(),
    refetch: () => void q.refetch(),
  }
}
