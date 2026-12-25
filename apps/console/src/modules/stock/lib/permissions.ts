import { identity, identityKeys } from '@owletly/sdk'
import { useSession, useOwletlyQuery } from '@owletly/sdk/react'
import { useBranchScope } from '../../../shell/branch'

/**
 * Permission check against the effective list from /v1/identity/me. Owners carry `*`; the warehouse role holds
 * `stock.*`. A prefix wildcard (`stock.*`) grants every permission below it; `*.read` grants every module's read.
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

/** stock manifest permissions (kb/architecture/modules/stock.md §2). */
export const PERM = {
  read: 'stock.read',
  product: 'stock.product.manage',
  pricing: 'stock.pricing.manage',
  move: 'stock.move.manage',
  purchase: 'stock.purchase.manage',
  /** A product's price at a branch (B7; a branch manager holds it for their branches). */
  branchPrice: 'stock.branch_price.manage',
  crmRead: 'crm.read',
} as const

export interface Permissions {
  /** True until /me has answered: render actions disabled, not hidden, so the layout does not jump. */
  loading: boolean
  can: (permission: string) => boolean
}

/** The signed-in user's permissions (the console shell already fetches /me, so this is a cache hit). */
export function usePermissions(): Permissions {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), {
    enabled: Boolean(session),
    staleTime: 5 * 60_000,
  })
  const perms = me.data?.permissions
  return { loading: me.isPending, can: (p) => hasPermission(perms, p) }
}

export const NO_PERMISSION = 'Your role cannot do this. Ask the workspace owner for access.'

export const WORKSPACE_PRICES =
  'Prices in the catalogue are every branch\'s and the online shop\'s: an owner or admin sets them. Set your branch\'s price under Branch prices.'

/**
 * Whether the caller sets the workspace's prices through the catalogue (B7 review fix): a product's list price, season
 * rules, off-season price and category, and so a new product (its list price is required). They are the price at every
 * branch and online, so the server wants stock.pricing.manage (rbac denies it a branch manager) and a member who sees
 * every branch, as for a workspace-wide price event; anything else on the product stays stock.product.manage.
 */
export function useCatalogPricing(): { allowed: boolean; loading: boolean } {
  const perms = usePermissions()
  const scope = useBranchScope()
  return { allowed: perms.can(PERM.pricing) && !scope.scoped, loading: perms.loading || scope.loading }
}
