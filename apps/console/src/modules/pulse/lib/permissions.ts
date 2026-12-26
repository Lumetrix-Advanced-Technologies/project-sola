export { NO_PERMISSION, usePermissions } from '../../../lib/me'

/** Manifest permissions of the areas this team owns (kb pulse §2, try §2). */
export const PERM = {
  pulseRead: 'pulse.read',
  pulseManage: 'pulse.settings.manage',
  tryRead: 'try.read',
  tryAssets: 'try.asset.manage',
  tryLinks: 'try.link.manage',
} as const
