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
import type { SolaClient } from './client'
import { ProblemError } from './problem'

interface SolaContextValue {
  client: SolaClient
  auth: AuthStore | null
}

const SolaContext = createContext<SolaContextValue | null>(null)

/**
 * Query defaults tuned for an ops/merchant console on variable Bangladeshi connections:
 * no retries for 4xx (they will not fix themselves), up to 2 for network/5xx; 30 s freshness;
 * no refetch storm on window focus.
 */
export function createSolaQueryClient(): QueryClient {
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

export interface SolaProviderProps {
  client: SolaClient
  auth?: AuthStore
  /** Defaults to createSolaQueryClient(). Pass one to share it with non-Sola queries. */
  queryClient?: QueryClient
  children: ReactNode
}

export function SolaProvider({ client, auth, queryClient, children }: SolaProviderProps) {
  const [ownQueryClient] = useState(() => (queryClient ? null : createSolaQueryClient()))
  const qc = queryClient ?? ownQueryClient ?? createSolaQueryClient()
  return (
    <SolaContext.Provider value={{ client, auth: auth ?? null }}>
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    </SolaContext.Provider>
  )
}

export function useSolaClient(): SolaClient {
  const ctx = useContext(SolaContext)
  if (!ctx) throw new Error('useSolaClient must be used inside <SolaProvider>')
  return ctx.client
}

export function useAuthStore(): AuthStore {
  const ctx = useContext(SolaContext)
  if (!ctx?.auth) throw new Error('useAuthStore needs <SolaProvider auth={…}>')
  return ctx.auth
}

const noopSubscribe = () => () => {}

/** The current session (re-renders on login, logout, tenant switch and in other tabs). */
export function useSession(): Session | null {
  const ctx = useContext(SolaContext)
  const auth = ctx?.auth ?? null
  return useSyncExternalStore(
    auth ? auth.subscribe : noopSubscribe,
    () => auth?.getSession() ?? null,
    () => null,
  )
}

export type SolaQueryOptions<T, TKey extends QueryKey = QueryKey> = Omit<UseQueryOptions<T, ProblemError, T, TKey>, 'queryKey' | 'queryFn'>

/**
 * useQuery bound to the Sola client:
 *   const me = useSolaQuery(['identity', 'me'], (c, { signal }) => identity.me(c, { signal }))
 */
export function useSolaQuery<T, TKey extends QueryKey = QueryKey>(
  queryKey: TKey,
  fn: (client: SolaClient, ctx: { signal: AbortSignal }) => Promise<T>,
  options?: SolaQueryOptions<T, TKey>,
): UseQueryResult<T, ProblemError> {
  const client = useSolaClient()
  return useQuery<T, ProblemError, T, TKey>({
    ...options,
    queryKey,
    queryFn: ({ signal }) => fn(client, { signal }),
  })
}

export type SolaMutationOptions<T, V, C = unknown> = Omit<UseMutationOptions<T, ProblemError, V, C>, 'mutationFn'>

/**
 * useMutation bound to the Sola client:
 *   const save = useSolaMutation((c, v: Input) => ops.putSettings(c, id, v), { onSuccess: () => qc.invalidateQueries(...) })
 */
export function useSolaMutation<T, V = void, C = unknown>(
  fn: (client: SolaClient, variables: V) => Promise<T>,
  options?: SolaMutationOptions<T, V, C>,
): UseMutationResult<T, ProblemError, V, C> {
  const client = useSolaClient()
  return useMutation<T, ProblemError, V, C>({ ...options, mutationFn: (v: V) => fn(client, v) })
}
