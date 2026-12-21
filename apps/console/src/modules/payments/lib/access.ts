import { identity, identityKeys, type CountryPackSummary, type Me } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; a module-wide grant may
 * arrive as `payments.*`; `*.read` grants every module's read permission. Anything else matches exactly.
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

/** payments manifest permissions (kb/architecture/modules/payments.md §2). */
export const PAYMENTS_PERM = {
  read: 'payments.read',
  manage: 'payments.manage',
  refund: 'payments.refund',
} as const

/**
 * Defence in depth that mirrors the RBAC map (services/core/internal/platform/rbac/rbac.go, since BUG-0439; billing.md
 * §10): billing.read is granted to the owner, admin and accountant roles, billing.manage to the OWNER only. The role
 * check repeats it so a stale permission list never shows billing to another role.
 */
export const BILLING_READ_ROLES = ['owner', 'admin', 'accountant'] as const

export function canReadBilling(roles: readonly string[] | undefined, perms?: readonly string[]): boolean {
  if (!roles?.some((r) => (BILLING_READ_ROLES as readonly string[]).includes(r))) return false
  return perms === undefined || hasPermission(perms, 'billing.read')
}

export function canManageBilling(roles: readonly string[] | undefined, perms?: readonly string[]): boolean {
  if (!roles?.includes('owner')) return false
  return perms === undefined || hasPermission(perms, 'billing.manage')
}

export interface Workspace {
  /** True until /me answered: render actions disabled (not hidden) so the layout does not jump. */
  loading: boolean
  me: Me | undefined
  pack: CountryPackSummary | undefined
  /** IANA zone of the workspace (Asia/Dhaka, Australia/Sydney); dates on these screens use it. */
  timeZone: string
  currency: string
  can: (permission: string) => boolean
  roles: readonly string[]
}

/** The signed-in user and workspace (cached /me; the console shell already fetches it). */
export function useWorkspace(): Workspace {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  const perms = me.data?.permissions
  return {
    loading: me.isPending,
    me: me.data,
    pack: me.data?.tenant?.pack,
    timeZone: me.data?.tenant?.timezone || 'Asia/Dhaka',
    currency: me.data?.tenant?.currency || 'BDT',
    can: (p) => hasPermission(perms, p),
    roles: me.data?.roles ?? [],
  }
}

/** Tooltip for an action the role cannot perform. */
export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'
