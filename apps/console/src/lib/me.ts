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
 * Permission check against the effective list from /me. Owners carry `*`; a prefix wildcard (`stock.*`, the warehouse
 * role's `shield.dispatch.*`) grants every permission below it; `*.read` grants every module's read, except where
 * `anyRead` is false (the sales, crm, closer and books screens never honoured it). Anything else matches exactly.
 */
export function hasPermission(perms: readonly string[] | undefined, permission: string, anyRead = true): boolean {
  if (!perms || perms.length === 0) return false
  if (perms.includes('*') || perms.includes(permission)) return true
  const parts = permission.split('.')
  for (let i = parts.length - 1; i > 0; i--) {
    if (perms.includes(`${parts.slice(0, i).join('.')}.*`)) return true
  }
  return anyRead && parts.length === 2 && parts[1] === 'read' && perms.includes('*.read')
}

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
  /** The signed-in user (the session's subject until /me answers). */
  userId: ID | null
  roles: readonly string[]
}

/** The signed-in user's permissions; `anyRead` as for hasPermission. */
export function usePermissions({ anyRead = true }: { anyRead?: boolean } = {}): Permissions {
  const session = useSession()
  const me = useMe()
  const perms = me.data?.permissions
  return {
    loading: me.isPending,
    can: (p) => hasPermission(perms, p, anyRead),
    userId: me.data?.user.id ?? session?.claims.sub ?? null,
    roles: me.data?.roles ?? [],
  }
}

/** Tooltip on an action the role cannot perform (modules with a narrower sentence keep their own). */
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
