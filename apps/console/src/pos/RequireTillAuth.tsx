import { useEffect, type ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useAuthStore, useSession } from '@owletly/sdk/react'
import { setSignOutReason } from '../app/signout'
import { useOnline } from './lib/online'
import { markTillSession, tillSignInLapsed } from './lib/signin'

/**
 * The POS app's sign-in gate (RequireAuth for a till, BUG-1333): with a session the till runs (and remembers when that
 * session runs out); without one, a till whose sign-in ran out while it was offline keeps selling into its queue until
 * it is back online; otherwise — online, signed out, or lapsed too long ago — the sign-in page, which says why when the
 * sign-in ran out, and brings the cashier back to the till.
 */
export function RequireTillAuth({ children }: { children: ReactNode }) {
  const auth = useAuthStore()
  const session = useSession()
  const online = useOnline()
  const location = useLocation()
  useEffect(() => markTillSession(auth, session), [auth, session])
  if (session) return children
  const lapsed = tillSignInLapsed()
  if (lapsed && !online) return children
  if (lapsed) setSignOutReason('till_session_expired')
  return <Navigate to="/login" replace state={{ from: location.pathname + location.search + location.hash }} />
}
