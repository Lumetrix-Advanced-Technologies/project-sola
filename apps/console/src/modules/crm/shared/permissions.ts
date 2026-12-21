import { identity, identityKeys, type ID } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide
 * grant may arrive as `crm.*`. Anything else must match exactly.
 */
export function hasPermission(perms: readonly string[] | undefined, permission: string): boolean {
  if (!perms || perms.length === 0) return false
  if (perms.includes('*') || perms.includes(permission)) return true
  const parts = permission.split('.')
  for (let i = parts.length - 1; i > 0; i--) {
    if (perms.includes(`${parts.slice(0, i).join('.')}.*`)) return true
  }
  return false
}

/** Permission keys used by the sales and CRM screens (owletly-core manifests). */
export const PERM = {
  salesRead: 'sales.read',
  orderManage: 'sales.order.manage',
  orderTransition: 'sales.order.transition',
  returnManage: 'sales.return.manage',
  crmRead: 'crm.read',
  contactManage: 'crm.contact.manage',
  dealManage: 'crm.deal.manage',
  activityManage: 'crm.activity.manage',
  segmentManage: 'crm.segment.manage',
} as const

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
  userId: ID | null
}

/** The signed-in user's permissions (cached /me; the console shell already fetches it). */
export function usePermissions(): Permissions {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  const perms = me.data?.permissions
  return {
    loading: me.isPending,
    can: (p) => hasPermission(perms, p),
    userId: me.data?.user.id ?? session?.claims.sub ?? null,
  }
}

/** Tooltip text for a disabled action the role cannot perform. */
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'

export interface TeamMember {
  id: ID
  name: string
  email: string
}

/**
 * Workspace users (owners of deals, assignees of tasks). owletly-core answers `user_id` where the SDK type
 * says `id` (reported); accept both so names resolve either way.
 */
export function useTeam() {
  const session = useSession()
  return useOwletlyQuery(
    // Own key: closer caches a different shape under identityKeys.users().
    ['crm', 'team'] as const,
    async (c, { signal }) => {
      const page = await identity.listUsers(c, { limit: 200 }, { signal })
      return page.data
        .map((u) => {
          const raw = u as unknown as Record<string, unknown>
          const id = String(raw.id ?? raw.user_id ?? '')
          return { id, name: u.name || u.email, email: u.email }
        })
        .filter((u) => u.id)
    },
    { enabled: Boolean(session), staleTime: 5 * 60_000, retry: false },
  )
}

/** id → display name lookup over the team list ("Unassigned" for null, a short id when unknown). */
export function useUserName(): (id: ID | null | undefined) => string {
  const team = useTeam()
  return (id) => {
    if (!id) return 'Unassigned'
    const u = team.data?.find((m) => m.id === id)
    return u ? u.name : 'Former teammate'
  }
}
