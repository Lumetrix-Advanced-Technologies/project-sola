import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; the accountant role
 * holds `books.*`. Anything else must match exactly.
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

/** owletly-core books permissions (manifest). */
export const PERM = {
  read: 'books.read',
  reports: 'books.reports.read',
  journal: 'books.journal.post',
  invoice: 'books.invoice.manage',
  payment: 'books.payment.manage',
  settings: 'books.settings.manage',
  lock: 'books.period.lock',
} as const

export type BooksPermission = (typeof PERM)[keyof typeof PERM]

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: BooksPermission) => boolean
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
  }
}

export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
