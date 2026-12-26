import { usePermissions } from '../../../lib/me'
import { useBranchScope } from '../../../shell/branch'

export { NO_PERMISSION, usePermissions } from '../../../lib/me'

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
