import { useCallback, useSyncExternalStore } from 'react'
import { useSearchParams } from 'react-router'
import { branchScopeOf, identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'

/**
 * The active branch of the console (public beta, track B2). One selection, shared by the shell's branch switcher
 * and the branch filter of every branch-aware page (orders, moves, order economics, the profit and loss): '' is
 * "every branch I can see". It is remembered per workspace in this browser; a page's `?branch=` in the URL wins
 * while it is there, so a shared link still opens on its branch.
 *
 * A branch-scoped member (a cashier, a branch manager) sees only their branches: the server lists those and refuses
 * the rest, so the switcher offers them and '' means "all of mine".
 */
const KEY_PREFIX = 'owletly.console.branch:'
const listeners = new Set<() => void>()
let active = ''
let loadedFor: string | null = null

function storageKey(tenantId: string | null) {
  return KEY_PREFIX + (tenantId ?? '')
}

function load(tenantId: string | null) {
  if (loadedFor === tenantId) return
  loadedFor = tenantId
  try {
    active = globalThis.localStorage?.getItem(storageKey(tenantId)) ?? ''
  } catch {
    active = ''
  }
}

/** Sets the active branch ('' = every branch) and remembers it for the workspace. */
export function setActiveBranch(tenantId: string | null, id: string) {
  load(tenantId)
  if (active === id) return
  active = id
  try {
    if (id) globalThis.localStorage?.setItem(storageKey(tenantId), id)
    else globalThis.localStorage?.removeItem(storageKey(tenantId))
  } catch {
    // private mode or a full store: the selection lives for this page load only
  }
  for (const l of listeners) l()
}

/** Forgets every selection, remembered ones included (tests). */
export function resetActiveBranch() {
  active = ''
  loadedFor = null
  try {
    const store = globalThis.localStorage
    for (let i = (store?.length ?? 0) - 1; i >= 0; i--) {
      const k = store!.key(i)
      if (k?.startsWith(KEY_PREFIX)) store!.removeItem(k)
    }
  } catch {
    // nothing remembered
  }
  for (const l of listeners) l()
}

function subscribe(l: () => void) {
  listeners.add(l)
  return () => {
    listeners.delete(l)
  }
}

/** The active branch id ('' = every branch) and its setter, for the current workspace. */
export function useActiveBranch(): [string, (id: string) => void] {
  const session = useSession()
  const tenantId = session?.claims.tid ?? null
  load(tenantId)
  const value = useSyncExternalStore(subscribe, () => active, () => '')
  const set = useCallback((id: string) => setActiveBranch(tenantId, id), [tenantId])
  return [value, set]
}

/**
 * The branches this session is narrowed to, from /me: null while unknown or when it reaches every branch (owners,
 * admins and members without branches), else the ids.
 */
export function useBranchScope(): { ids: string[] | null; scoped: boolean; loading: boolean } {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const ids = branchScopeOf(me.data)
  return { ids, scoped: ids !== null, loading: me.isPending }
}

/**
 * A page's branch filter: the URL's `?<param>=` while present, else the shell's active branch. Choosing a branch on
 * the page writes both, so the switcher and the page never disagree; '' clears both.
 */
export function useBranchFilter(param = 'branch'): [string, (id: string) => void] {
  const [params, setParams] = useSearchParams()
  const [active, setActive] = useActiveBranch()
  const fromUrl = params.get(param)
  const value = fromUrl ?? active
  const set = useCallback(
    (id: string) => {
      setActive(id)
      setParams(
        (prev) => {
          const p = new URLSearchParams(prev)
          if (id) p.set(param, id)
          else p.delete(param)
          return p
        },
        { replace: true },
      )
    },
    [param, setActive, setParams],
  )
  return [value, set]
}
