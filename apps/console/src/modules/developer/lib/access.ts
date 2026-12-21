import { identity, identityKeys, type Me, type Role } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { hasPermission } from '../../connect/lib/access'

/**
 * Permissions behind the Developer page (kb/architecture/open-platform.md §2-§3): API keys are identity's, webhook
 * endpoints connect's. Owners and admins manage both; other roles may be allowed to look.
 */
export const DEV_PERM = {
  keyRead: 'identity.api_key.read',
  keyManage: 'identity.api_key.manage',
  hookRead: 'connect.webhook.read',
  hookManage: 'connect.webhook.manage',
  connectRead: 'connect.read',
  salesRead: 'sales.read',
  orderManage: 'sales.order.manage',
} as const

export interface DeveloperAccess {
  /** True until /me answered: render actions disabled (not hidden) so the layout does not jump. */
  loading: boolean
  me: Me | undefined
  roles: Role[]
  isOwner: boolean
  canReadKeys: boolean
  canManageKeys: boolean
  canReadHooks: boolean
  canManageHooks: boolean
  /** The MCP tool list (connect.read). */
  canReadTools: boolean
  /** Assistant orders waiting for a person (NEW-18): read with sales.read, decided with sales.order.manage. */
  canReadConfirmations: boolean
  canDecideConfirmations: boolean
}

export function useDeveloperAccess(): DeveloperAccess {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const perms = me.data?.permissions
  const roles = (me.data?.roles ?? []) as Role[]
  return {
    loading: me.isPending,
    me: me.data,
    roles,
    isOwner: roles.includes('owner'),
    canReadKeys: hasPermission(perms, DEV_PERM.keyRead),
    canManageKeys: hasPermission(perms, DEV_PERM.keyManage),
    canReadHooks: hasPermission(perms, DEV_PERM.hookRead),
    canManageHooks: hasPermission(perms, DEV_PERM.hookManage),
    canReadTools: hasPermission(perms, DEV_PERM.connectRead),
    canReadConfirmations: hasPermission(perms, DEV_PERM.salesRead),
    canDecideConfirmations: hasPermission(perms, DEV_PERM.orderManage),
  }
}

export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner or an admin.'
