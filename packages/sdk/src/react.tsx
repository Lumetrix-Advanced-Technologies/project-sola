import { createContext, useContext, useState, useSyncExternalStore, type ReactNode } from 'react'
import {
  QueryClient,
  QueryClientProvider,
  useMutation,
  useQuery,
  type QueryKey,
  type UseMutationOptions,
  type UseMutationResult,
  type UseQueryOptions,
  type UseQueryResult,
} from '@tanstack/react-query'
import type { AuthStore, Session } from './auth'
import type { OwletlyClient } from './client'
import { ProblemError } from './problem'

interface OwletlyContextValue {
  client: OwletlyClient
  auth: AuthStore | null
}

const OwletlyContext = createContext<OwletlyContextValue | null>(null)

/**
 * Query defaults tuned for an ops/merchant console on variable Bangladeshi connections:
 * no retries for 4xx (they will not fix themselves), up to 2 for network/5xx; 30 s freshness;
 * no refetch storm on window focus.
 */
export function createOwletlyQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 30_000,
        gcTime: 5 * 60_000,
        refetchOnWindowFocus: false,
        retry: (count, error) => {
          if (error instanceof ProblemError && error.status >= 400 && error.status < 500) return false
          return count < 2
        },
      },
      mutations: { retry: false },
    },
  })
}

export interface OwletlyProviderProps {
  client: OwletlyClient
  auth?: AuthStore
  /** Defaults to createOwletlyQueryClient(). Pass one to share it with non-Owletly queries. */
  queryClient?: QueryClient
  children: ReactNode
}

export function OwletlyProvider({ client, auth, queryClient, children }: OwletlyProviderProps) {
  const [ownQueryClient] = useState(() => (queryClient ? null : createOwletlyQueryClient()))
  const qc = queryClient ?? ownQueryClient ?? createOwletlyQueryClient()
  return (
    <OwletlyContext.Provider value={{ client, auth: auth ?? null }}>
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    </OwletlyContext.Provider>
  )
}

export function useOwletlyClient(): OwletlyClient {
  const ctx = useContext(OwletlyContext)
  if (!ctx) throw new Error('useOwletlyClient must be used inside <OwletlyProvider>')
  return ctx.client
}

export function useAuthStore(): AuthStore {
  const ctx = useContext(OwletlyContext)
  if (!ctx?.auth) throw new Error('useAuthStore needs <OwletlyProvider auth={…}>')
  return ctx.auth
}

const noopSubscribe = () => () => {}

/** The current session (re-renders on login, logout, tenant switch and in other tabs). */
export function useSession(): Session | null {
  const ctx = useContext(OwletlyContext)
  const auth = ctx?.auth ?? null
  return useSyncExternalStore(
    auth ? auth.subscribe : noopSubscribe,
    () => auth?.getSession() ?? null,
    () => null,
  )
}

export type OwletlyQueryOptions<T, TKey extends QueryKey = QueryKey> = Omit<UseQueryOptions<T, ProblemError, T, TKey>, 'queryKey' | 'queryFn'>

/**
 * useQuery bound to the Owletly client:
 *   const me = useOwletlyQuery(['identity', 'me'], (c, { signal }) => identity.me(c, { signal }))
 */
export function useOwletlyQuery<T, TKey extends QueryKey = QueryKey>(
  queryKey: TKey,
  fn: (client: OwletlyClient, ctx: { signal: AbortSignal }) => Promise<T>,
  options?: OwletlyQueryOptions<T, TKey>,
): UseQueryResult<T, ProblemError> {
  const client = useOwletlyClient()
  return useQuery<T, ProblemError, T, TKey>({
    ...options,
    queryKey,
    queryFn: ({ signal }) => fn(client, { signal }),
  })
}

export type OwletlyMutationOptions<T, V, C = unknown> = Omit<UseMutationOptions<T, ProblemError, V, C>, 'mutationFn'>

/**
 * useMutation bound to the Owletly client:
 *   const save = useOwletlyMutation((c, v: Input) => ops.putSettings(c, id, v), { onSuccess: () => qc.invalidateQueries(...) })
 */
export function useOwletlyMutation<T, V = void, C = unknown>(
  fn: (client: OwletlyClient, variables: V) => Promise<T>,
  options?: OwletlyMutationOptions<T, V, C>,
): UseMutationResult<T, ProblemError, V, C> {
  const client = useOwletlyClient()
  return useMutation<T, ProblemError, V, C>({ ...options, mutationFn: (v: V) => fn(client, v) })
}
