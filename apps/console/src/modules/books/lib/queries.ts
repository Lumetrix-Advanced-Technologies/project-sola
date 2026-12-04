import { useInfiniteQuery, useQueryClient, type QueryKey } from '@tanstack/react-query'
import type { Page, ProblemError, OwletlyClient } from '@owletly/sdk'
import { books, booksKeys, type AccountView } from '@owletly/sdk/modules/books'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'

/** Company, fiscal year and lock dates (rarely changes). */
export function useCompany() {
  return useOwletlyQuery(booksKeys.company(), (c, { signal }) => books.getCompany(c, { signal }), { staleTime: 5 * 60_000 })
}

/** The whole chart (active accounts), with current balances. Shared by pickers, the tree and the overview. */
export function useAccounts(opts?: { archived?: boolean }) {
  const params = opts?.archived ? { archived: true } : undefined
  return useOwletlyQuery(booksKeys.accounts(params), (c, { signal }) => books.listAccounts(c, params, { signal }).then((r) => r.data), {
    staleTime: 60_000,
  })
}

/** code → account lookup over the active chart. */
export function useAccountIndex(): {
  byId: Map<string, AccountView>
  byCode: Map<string, AccountView>
  isPending: boolean
} {
  const q = useAccounts()
  const byId = new Map<string, AccountView>()
  const byCode = new Map<string, AccountView>()
  for (const a of q.data ?? []) {
    byId.set(a.id, a)
    byCode.set(a.code, a)
  }
  return { byId, byCode, isPending: q.isPending }
}

export function useJournals() {
  return useOwletlyQuery(booksKeys.journals(), (c, { signal }) => books.listJournals(c, { signal }).then((r) => r.data), { staleTime: 10 * 60_000 })
}

export function useTaxes() {
  return useOwletlyQuery(booksKeys.taxes(), (c, { signal }) => books.listTaxes(c, { archived: true }, { signal }).then((r) => r.data), {
    staleTime: 5 * 60_000,
  })
}

/** After any books write: everything under ["books"] is stale (balances, reports, lists all move together). */
export function useBooksWritten() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: booksKeys.all })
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
 * A cursor-paginated list ({data, next_cursor}) as one growing array: "Load more" fetches the next page.
 * The key gets a "pages" suffix so it never collides with a plain query on the same params, while prefix
 * invalidation (["books"]) still reaches it.
 */
export function useCursorList<T>(
  key: QueryKey,
  fetchPage: (client: OwletlyClient, cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  options?: { enabled?: boolean; staleTime?: number },
): CursorList<T> {
  const client = useOwletlyClient()
  const q = useInfiniteQuery<Page<T>, ProblemError, { pages: Page<T>[] }, QueryKey, string | null>({
    queryKey: [...key, 'pages'],
    queryFn: ({ pageParam, signal }) => fetchPage(client, pageParam, signal),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled: options?.enabled,
    staleTime: options?.staleTime ?? 30_000,
  })
  return {
    rows: q.data?.pages.flatMap((p) => p.data ?? []),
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

/** The workspace's country-locked tax regime, registration and code states (GET /v1/books/tax-regime). */
export const taxRegimeKey = [...booksKeys.all, 'tax-regime'] as const
export function useTaxRegime() {
  return useOwletlyQuery(taxRegimeKey, (c, { signal }) => books.getTaxRegime(c, { signal }), { staleTime: 5 * 60_000 })
}
