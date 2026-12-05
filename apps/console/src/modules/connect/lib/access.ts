import { identity, identityKeys, type Me } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/** connect manifest permissions (kb/architecture/modules/connect.md §5). Reads: every role. Changes: owner, admin. */
export const CONNECT_PERM = { read: 'connect.read', manage: 'connect.manage' } as const

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide grant may
 * arrive as `connect.*`; `*.read` grants every module's read permission. Anything else matches exactly.
 */
export function hasPermission(perms: readonly string[] | undefined, permission: string): boolean {
  if (!perms || perms.length === 0) return false
  if (perms.includes('*') || perms.includes(permission)) return true
  const parts = permission.split('.')
  for (let i = parts.length - 1; i > 0; i--) {
    if (perms.includes(`${parts.slice(0, i).join('.')}.*`)) return true
  }
  return parts.length === 2 && parts[1] === 'read' && perms.includes('*.read')
}

export interface ConnectAccess {
  /** True until /me answered: render actions disabled (not hidden) so the layout does not jump. */
  loading: boolean
  me: Me | undefined
  canRead: boolean
  /** Connect, disconnect, change settings, link, publish, sync now, privacy, sourcing. */
  canManage: boolean
  currency: string
}

/** The signed-in user's connect rights (cached /me; the console shell already fetches it). */
export function useConnectAccess(): ConnectAccess {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  const perms = me.data?.permissions
  return {
    loading: me.isPending,
    me: me.data,
    canRead: hasPermission(perms, CONNECT_PERM.read),
    canManage: hasPermission(perms, CONNECT_PERM.manage),
    currency: me.data?.tenant?.currency || 'BDT',
  }
}

/** One sentence for a role that may look but not change anything. */
export const READ_ONLY_NOTE = 'You can see every channel here. Only the workspace owner or an admin can connect, change or disconnect them.'

/** Tooltip on a disabled control. */
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner or an admin.'
