import { useInfiniteQuery, type QueryKey } from '@tanstack/react-query'
import type { Page, ProblemError, SolaClient } from '@sola/sdk'
import { useSolaClient } from '@sola/sdk/react'

/**
 * Cursor pagination ({data, next_cursor}) as one growing list with "Load more". The key must include
 * every filter so a filter change starts again from the first page.
 */
export function usePaged<P extends Page<unknown>>(
  key: QueryKey,
  fn: (client: SolaClient, cursor: string | undefined, signal: AbortSignal) => Promise<P>,
  options?: { enabled?: boolean; refetchInterval?: number | false; staleTime?: number },
) {
  const client = useSolaClient()
  const q = useInfiniteQuery<P, ProblemError, { pages: P[] }, QueryKey, string | undefined>({
    queryKey: [...key, 'paged'],
    queryFn: ({ pageParam, signal }) => fn(client, pageParam, signal),
    initialPageParam: undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: options?.enabled,
    refetchInterval: options?.refetchInterval,
    staleTime: options?.staleTime ?? 15_000,
  })
  const rows: P['data'] = q.data?.pages.flatMap((p) => p.data) ?? []
  return { ...q, rows, firstPage: q.data?.pages[0] }
}
