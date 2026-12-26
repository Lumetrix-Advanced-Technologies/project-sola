import type { CountryPackSummary, Me } from '@owletly/sdk'
import { hasPermission, useMe } from '../../../lib/me'

export { NO_PERMISSION } from '../../../lib/me'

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
const BILLING_READ_ROLES = ['owner', 'admin', 'accountant'] as const

export function canReadBilling(roles: readonly string[] | undefined, perms?: readonly string[]): boolean {
  if (!roles?.some((r) => (BILLING_READ_ROLES as readonly string[]).includes(r))) return false
  return perms === undefined || hasPermission(perms, 'billing.read')
}

export function canManageBilling(roles: readonly string[] | undefined, perms?: readonly string[]): boolean {
  if (!roles?.includes('owner')) return false
  return perms === undefined || hasPermission(perms, 'billing.manage')
}

interface Workspace {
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
  const me = useMe()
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
