import { useQuery, type QueryKey, type UseQueryResult } from '@tanstack/react-query'
import type { OwletlyClient, ProblemError } from '@owletly/sdk'
import { useOwletlyClient, type OwletlyQueryOptions } from '@owletly/sdk/react'

/**
 * Audited reads: a read of one tenant's data (ops.tenant_data.viewed, with the operator's access reason) goes through
 * useAuditedQuery or useAuditedPaged (lib/paged.ts), so that one operator action is one audited read, in dev too.
 *
 * The rule: an audited read happens only when an operator acts — opens the view, changes a filter, a page or the
 * access reason, or presses Refresh (components/RefreshRead.tsx) — never on a timer, on window focus or on reconnect.
 * Every audit row is then something an operator did, and a tab left open writes none. The hooks force it
 * (AUDITED_READ, after the caller's options); their option types leave the automatic refetches out. A read that names
 * no tenant sends no reason and owletly-core does not audit it: with `audited: false` it may poll (`refetchInterval`).
 *
 * Why not useOwletlyQuery: React Query cancels an in-flight fetch whose query function read its AbortSignal when the
 * last component watching it unmounts, and fetches again when one mounts. StrictMode (main.tsx) mounts every component
 * twice in dev (mount, unmount, mount), so an audited read that passed the signal on went out twice: the first one was
 * cancelled in the browser after owletly-core had already served and audited it (seen on the connection drawer's
 * order-links read, twice per open). An audited read never touches the signal: the second mount joins the fetch in
 * flight under the same key, and a read whose last watcher goes away finishes into the cache (it is audited anyway).
 * A new key is a new action and reads again: another filter, page or access reason (so the key carries the reason the
 * read sends: auditedKey).
 *
 * Every ops read that sends the access reason must use one of the two (src/lib/audited.scan.test.ts checks).
 */
export const AUDITED_READ = {
  refetchInterval: false,
  refetchIntervalInBackground: false,
  refetchOnWindowFocus: false,
  refetchOnReconnect: false,
} as const

/** The automatic refetches an audited read never makes (left out of its option types). */
type Automatic = keyof typeof AUDITED_READ

export interface AuditedPolling {
  /**
   * Whether this read is audited: true (the default) when it reads one tenant's data with the access reason. false only
   * for its platform-wide form (no tenant, no reason sent), which owletly-core does not audit.
   */
  audited?: boolean
  /** Polls the read while it is not audited (`audited: false`); ignored for an audited read, which never polls. */
  refetchInterval?: number
}

/** The refetch options of a read under the audited-read rule. */
export function auditedReadOptions({ audited = true, refetchInterval }: AuditedPolling = {}) {
  return audited ? AUDITED_READ : { refetchInterval: refetchInterval ?? (false as const) }
}

export type AuditedQueryOptions<T, TKey extends QueryKey = QueryKey> = Omit<OwletlyQueryOptions<T, TKey>, Automatic> & AuditedPolling

/**
 * The query key of a read that may be audited: `key` plus the access reason the read sends, when it sends one (`reason`
 * undefined: a platform-wide read, which keeps the plain key and shares the cache with other unaudited reads of it).
 * Another reason is then another key, so a new read, audited with the new reason.
 */
export function auditedKey(key: QueryKey, reason: string | undefined): QueryKey {
  return reason === undefined ? key : [...key, { reason }]
}

export function useAuditedQuery<T, TKey extends QueryKey = QueryKey>(
  queryKey: TKey,
  fn: (client: OwletlyClient) => Promise<T>,
  options: AuditedQueryOptions<T, TKey> = {},
): UseQueryResult<T, ProblemError> {
  const client = useOwletlyClient()
  const { audited, refetchInterval, ...rest } = options
  // the query function's context is deliberately not read: reading its `signal` is what makes React Query abort
  return useQuery<T, ProblemError, T, TKey>({ ...rest, ...auditedReadOptions({ audited, refetchInterval }), queryKey, queryFn: () => fn(client) })
}
