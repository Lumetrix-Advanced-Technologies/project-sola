import type { ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { identity, identityKeys } from '@owletly/sdk'
import { useAuthStore, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { OwlLoader } from '@owletly/ui'
import { TwoStepEnrol } from '../pages/TwoStepEnrol'

/**
 * Platform admins only (JWT claim `pa`, contract §10); anyone else goes back to sign-in. An operator whose session has
 * no two-step login while owletly-core requires it (GET /v1/identity/me `operator_mfa_required`, A-13) sets it up
 * here first: /ops/v1 would answer 403 mfa_required to everything else.
 */
export function RequireAdmin({ children }: { children: ReactNode }) {
  const session = useSession()
  const location = useLocation()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session?.claims.pa), staleTime: 60_000 })
  if (!session?.claims.pa) {
    return <Navigate to="/login" replace state={{ from: location.pathname + location.search, denied: Boolean(session) }} />
  }
  if (me.isPending && !me.data) return <OwlLoader variant="page" label="Opening Owletly ops…" />
  if (me.data?.operator_mfa_required) {
    return (
      <TwoStepEnrol
        token={session.token}
        onEnabled={(token) => {
          auth.setToken(token)
          qc.clear()
        }}
        onCancel={() => {
          auth.clear()
          qc.clear()
        }}
      />
    )
  }
  return children
}
