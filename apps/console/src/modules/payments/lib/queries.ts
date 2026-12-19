import { useMemo } from 'react'
import { useInfiniteQuery, useQueryClient, type QueryKey } from '@tanstack/react-query'
import type { Page, ProblemError, OwletlyClient } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentProvider } from '@owletly/sdk/modules/payments'

/** Providers with pack availability, enablement, readiness and mode. */
export function useProviders() {
  return useOwletlyQuery(paymentsKeys.providers(), (c, { signal }) => payments.listProviders(c, { signal }), { staleTime: 60_000 })
}

/** Only what the workspace's country pack offers (the pack default first, as the server orders them). */
export function availableProviders(list: readonly PaymentProvider[] | undefined): PaymentProvider[] {
  return (list ?? []).filter((p) => p.available)
}

/** Providers the country pack offers that Owletly's operations team has paused for this shop (an operator override, BUG-0481). */
export function withheldProviders(list: readonly PaymentProvider[] | undefined): PaymentProvider[] {
  return (list ?? []).filter((p) => !p.available && (p.reason as string | undefined) === 'operator_override')
}

export function usePaymentSettings(enabled = true) {
  return useOwletlyQuery(paymentsKeys.settings(), (c, { signal }) => payments.getSettings(c, { signal }), { staleTime: 60_000, enabled })
}

/** Invalidate everything payments shows after a change (cheap: a handful of queries). */
export function useRefreshPayments() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: paymentsKeys.all })
}

/**
 * Cursor-paginated list with "Load more". Rows of every loaded page are flattened in order.
 */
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
