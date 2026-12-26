export { usePermissions } from '../../../lib/me'

/** live manifest permissions (kb/architecture/modules/live.md §2) plus the stock read the console uses. */
export const PERM = {
  read: 'live.read',
  manage: 'live.session.manage',
  stockRead: 'stock.read',
} as const

/** Tooltip for an action the role cannot perform. */
export const NO_PERMISSION = 'Your role cannot run live sessions. Ask the workspace owner for the sales role.'
