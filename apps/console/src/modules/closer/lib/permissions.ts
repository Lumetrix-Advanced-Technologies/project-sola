import { identity, identityKeys, type ID } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

export { usePermissions, type Permissions } from '../../../lib/me'

export const PERM = {
  closerRead: 'closer.read',
  conversationManage: 'closer.conversation.manage',
  broadcastManage: 'closer.broadcast.manage',
  closerSettings: 'closer.settings.manage',
  checkoutRead: 'checkout.read',
  linkManage: 'checkout.link.manage',
  /** The checkout settings a workspace owns: the "Powered by owletly" line (D-587). */
  checkoutSettings: 'checkout.settings.manage',
  /** The shop's own shipping outside Bangladesh (flat rate, free-over threshold, pickup; BUG-0490). */
  salesSettings: 'sales.settings.manage',
} as const

export interface TeamMember {
  id: ID
  name: string
  email: string
  roles: string[]
}

/**
 * Workspace users for the assignee picker. owletly-core answers `user_id` where the SDK type says `id`
 * (reported); accept both so the picker works either way.
 */
export function useTeam() {
  const session = useSession()
  return useOwletlyQuery(
    [...identityKeys.users({ limit: 200 })],
    async (c, { signal }) => {
      const page = await identity.listUsers(c, { limit: 200 }, { signal })
      return page.data
        .map((u) => {
          const raw = u as unknown as Record<string, unknown>
          const id = String(raw.id ?? raw.user_id ?? '')
          return { id, name: u.name || u.email, email: u.email, roles: (u.roles ?? []) as string[] }
        })
        .filter((u) => u.id)
    },
    { enabled: Boolean(session), staleTime: 5 * 60_000 },
  )
}
