import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide grant
 * may arrive as `shield.*` and the warehouse role holds `shield.dispatch.*`. Anything else matches exactly.
 */
export function hasPermission(perms: readonly string[] | undefined, permission: string): boolean {
  if (!perms || perms.length === 0) return false
  if (perms.includes('*') || perms.includes(permission)) return true
  const parts = permission.split('.')
  for (let i = parts.length - 1; i > 0; i--) {
    if (perms.includes(`${parts.slice(0, i).join('.')}.*`)) return true
  }
  // `*.read` grants every module's read permission
  if (parts.length === 2 && parts[1] === 'read' && perms.includes('*.read')) return true
  return false
}

/** shield manifest permissions (kb/architecture/modules/shield.md §2). */
export const PERM = {
  read: 'shield.read',
  override: 'shield.override',
  verification: 'shield.verification.manage',
  dispatch: 'shield.dispatch.manage',
  blacklist: 'shield.blacklist.manage',
  settings: 'shield.settings.manage',
  salesRead: 'sales.read',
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
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
