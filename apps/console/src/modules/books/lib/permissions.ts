import { usePermissions as useMePermissions, type Permissions } from '../../../lib/me'

export { NO_PERMISSION } from '../../../lib/me'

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

type BooksPermission = (typeof PERM)[keyof typeof PERM]

/** The signed-in user's books permissions (books never honoured `*.read`, lib/me.ts). */
export function usePermissions(): Omit<Permissions, 'can'> & { can: (permission: BooksPermission) => boolean } {
  return useMePermissions({ anyRead: false })
}
