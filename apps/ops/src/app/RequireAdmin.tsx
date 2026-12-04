import type { ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useSession } from '@owletly/sdk/react'

/** Platform admins only (JWT claim `pa`, contract §10). Anyone else goes back to sign-in. */
export function RequireAdmin({ children }: { children: ReactNode }) {
  const session = useSession()
  const location = useLocation()
  if (!session?.claims.pa) {
    return <Navigate to="/login" replace state={{ from: location.pathname + location.search, denied: Boolean(session) }} />
  }
  return children
}
