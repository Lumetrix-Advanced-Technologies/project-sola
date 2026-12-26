export { usePermissions } from '../../../lib/me'

/** play manifest permissions (kb/architecture/modules/play.md §2). */
export const PERM = {
  read: 'play.read',
  manage: 'play.campaign.manage',
} as const

export const NO_PERMISSION = 'Your role cannot change games. Ask the workspace owner for the marketer role.'
