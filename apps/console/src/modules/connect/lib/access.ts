import type { Me } from '@owletly/sdk'
import { hasPermission, useMe } from '../../../lib/me'

/** connect manifest permissions (kb/architecture/modules/connect.md §5). Reads: every role. Changes: owner, admin. */
const CONNECT_PERM = { read: 'connect.read', manage: 'connect.manage' } as const

interface ConnectAccess {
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
  const me = useMe()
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
