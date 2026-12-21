import { useInfiniteQuery, useQueryClient, type InfiniteData, type QueryKey, type QueryFunction } from '@tanstack/react-query'
import type { Page, ProblemError, OwletlyClient } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { auditedReadOptions, type AuditedPolling } from './audited'

type PagedOptions = { enabled?: boolean; refetchInterval?: number | false; staleTime?: number }
type RefetchOptions = { refetchIntervalInBackground?: boolean; refetchOnWindowFocus?: boolean; refetchOnReconnect?: boolean }

function usePagedQuery<P extends Page<unknown>>(key: QueryKey, queryFn: QueryFunction<P, QueryKey, string | undefined>, options?: PagedOptions & RefetchOptions) {
  const queryKey = [...key, 'paged']
  const qc = useQueryClient()
  const q = useInfiniteQuery<P, ProblemError, { pages: P[] }, QueryKey, string | undefined>({
    ...options,
    queryKey,
    queryFn,
    initialPageParam: undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: options?.staleTime ?? 15_000,
  })
  /**
   * Reads the first page again (the newest rows) and drops the pages loaded after it: one request, so one audited
   * read for an audited list (refetch would read every loaded page again).
   */
  const refresh = () => {
    qc.setQueryData<InfiniteData<P, string | undefined>>(queryKey, (d) => (d ? { pages: d.pages.slice(0, 1), pageParams: d.pageParams.slice(0, 1) } : d))
    return q.refetch()
  }
  const rows: P['data'] = q.data?.pages.flatMap((p) => p.data) ?? []
  return { ...q, rows, firstPage: q.data?.pages[0], refresh }
}

/**
 * Cursor pagination ({data, next_cursor}) as one growing list with "Load more". The key must include
 * every filter so a filter change starts again from the first page.
 */
export function usePaged<P extends Page<unknown>>(
  key: QueryKey,
  fn: (client: OwletlyClient, cursor: string | undefined, signal: AbortSignal) => Promise<P>,
  options?: PagedOptions,
) {
  const client = useOwletlyClient()
  return usePagedQuery<P>(key, ({ pageParam, signal }) => fn(client, pageParam, signal), options)
}

/**
 * usePaged for an audited read (ops.tenant_data.viewed), under the audited-read rule of lib/audited.ts: no polling, no
 * refetch on focus or reconnect (a read happens on an operator action; `refresh` for a Refresh button), and the page
 * function gets no AbortSignal, so StrictMode's remount joins the page fetch in flight instead of cancelling it and
 * reading (and auditing) again. `audited: false` (no tenant, no reason sent) may poll.
 */
export function useAuditedPaged<P extends Page<unknown>>(
  key: QueryKey,
  fn: (client: OwletlyClient, cursor: string | undefined) => Promise<P>,
  options: Omit<PagedOptions, 'refetchInterval'> & AuditedPolling = {},
) {
  const client = useOwletlyClient()
  const { audited, refetchInterval, ...rest } = options
  // only pageParam is read from the context: reading its `signal` is what makes React Query abort
  return usePagedQuery<P>(key, ({ pageParam }) => fn(client, pageParam), { ...rest, ...auditedReadOptions({ audited, refetchInterval }) })
}
