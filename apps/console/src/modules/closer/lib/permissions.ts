import { identity, identityKeys, type ID } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide
 * grant may arrive as `closer.*`. Anything else must match exactly.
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
