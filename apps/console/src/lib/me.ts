import { identity, identityKeys, type ID } from '@owletly/sdk'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'

/**
 * The signed-in user and workspace (/v1/identity/me), read while there is a session. The console shell already
 * fetches it, so this is a cache hit (kb/architecture/compaction.md §8.6).
 */
export function useMe() {
  const session = useSession()
  return useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
}

/**
 * The server's rule, rbac.Match (services/core/internal/platform/rbac/rbac.go): `*` and the key itself match; a pattern
 * ending in `*` matches every key it prefixes (`stock.*`, the warehouse role's `shield.dispatch.*`); a leading `*.`
 * matches every key ending in the rest (`*.read` grants `books.reports.read` as well as `crm.read`, `*.settings.manage`
 * every module's settings). The cases are shared with the Go test (rbac/testdata/match.json, BUG-1545).
 */
export function matchPermission(pattern: string, key: string): boolean {
  if (pattern === '*' || pattern === key) return true
  if (pattern.endsWith('*')) return key.startsWith(pattern.slice(0, -1))
  if (pattern.startsWith('*.')) return key.endsWith(pattern.slice(1))
  return false
}

/** Permission check against the effective list from /me (owners carry `*`), by the server's rule (matchPermission). */
export function hasPermission(perms: readonly string[] | undefined, permission: string): boolean {
  return perms?.some((p) => matchPermission(p, permission)) ?? false
}

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
  /** The signed-in user (the session's subject until /me answers). */
  userId: ID | null
  roles: readonly string[]
}

/** The signed-in user's permissions (hasPermission). */
export function usePermissions(): Permissions {
  const session = useSession()
  const me = useMe()
  const perms = me.data?.permissions
  return {
    loading: me.isPending,
    can: (p) => hasPermission(perms, p),
    userId: me.data?.user.id ?? session?.claims.sub ?? null,
    roles: me.data?.roles ?? [],
  }
}

/** Tooltip on an action the role cannot perform (modules with a narrower sentence keep their own). */
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
