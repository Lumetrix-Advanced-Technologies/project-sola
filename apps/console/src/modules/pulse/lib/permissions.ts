import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; module grants may arrive
 * as `pulse.*`; `*.read` grants every module's read. Anything else must match exactly.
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

/** Manifest permissions of the areas this team owns (kb pulse §2, try §2). */
export const PERM = {
  pulseRead: 'pulse.read',
  pulseManage: 'pulse.settings.manage',
  tryRead: 'try.read',
  tryAssets: 'try.asset.manage',
  tryLinks: 'try.link.manage',
} as const

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
  roles: readonly string[]
}

/** The signed-in user's permissions (the shell already caches /me). */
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
    roles: me.data?.roles ?? [],
  }
}

export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
