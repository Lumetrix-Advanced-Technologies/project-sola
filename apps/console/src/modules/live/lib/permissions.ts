import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide grant
 * may arrive as `live.*`. `*.read` grants every module's read permission.
 */
export function hasPermission(perms: readonly string[] | undefined, permission: string): boolean {
  if (!perms || perms.length === 0) return false
  if (perms.includes('*') || perms.includes(permission)) return true
  const parts = permission.split('.')
  for (let i = parts.length - 1; i > 0; i--) {
    if (perms.includes(`${parts.slice(0, i).join('.')}.*`)) return true
  }
  if (parts.length === 2 && parts[1] === 'read' && perms.includes('*.read')) return true
  return false
}

/** live manifest permissions (kb/architecture/modules/live.md §2) plus the stock read the console uses. */
export const PERM = {
  read: 'live.read',
  manage: 'live.session.manage',
  stockRead: 'stock.read',
} as const

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
}

/** The signed-in user's permissions (cached /me; the console shell already fetches it). */
export function usePermissions(): Permissions {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  const perms = me.data?.permissions
  return { loading: me.isPending, can: (p) => hasPermission(perms, p) }
}

/** Tooltip for an action the role cannot perform. */
export const NO_PERMISSION = 'Your role cannot run live sessions. Ask the workspace owner for the sales role.'
