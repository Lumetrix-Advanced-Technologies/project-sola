/**
 * The ops console's demo hook (apps/ops/src/main.tsx, only when built with VITE_OWLETLY_DEMO=1): the recorded API, the
 * demo platform operator signed in with a fake token (no password, no two-step login) and the router under /ops/.
 */
import type { AuthStore } from '@owletly/sdk'
import fixturesUrl from '../../fixtures/ops.json?url&no-inline'
import { rebase, type DataRouter } from './router'
import { startDemo } from './start'

export async function startOpsDemo({ auth, router }: { auth: AuthStore; router: DataRouter }): Promise<DataRouter> {
  const base = import.meta.env.BASE_URL
  const { token } = await startDemo({ app: 'ops', fixturesUrl, base })
  if (token) auth.setToken(token)
  return rebase(router, base)
}
