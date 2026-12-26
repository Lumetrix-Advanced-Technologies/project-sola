import { identity, type ID } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { usePermissions as useMePermissions, type Permissions } from '../../../lib/me'

export { NO_PERMISSION } from '../../../lib/me'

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

/** The signed-in user's permissions (the sales and crm screens never honoured `*.read`, lib/me.ts). */
export const usePermissions = (): Permissions => useMePermissions({ anyRead: false })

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
