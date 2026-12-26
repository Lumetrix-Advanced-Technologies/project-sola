export { NO_PERMISSION, usePermissions } from '../../../lib/me'

/** shield manifest permissions (kb/architecture/modules/shield.md §2). */
export const PERM = {
  read: 'shield.read',
  override: 'shield.override',
  verification: 'shield.verification.manage',
  dispatch: 'shield.dispatch.manage',
  blacklist: 'shield.blacklist.manage',
  settings: 'shield.settings.manage',
  salesRead: 'sales.read',
} as const
