/**
 * The console's demo hook (apps/console/src/main.tsx, only when built with VITE_OWLETLY_DEMO=1): the recorded API, the
 * demo shop owner signed in with a fake token (no password anywhere) and the router under /app/.
 */
import type { AuthStore } from '@owletly/sdk'
import fixturesUrl from '../../fixtures/console.json?url&no-inline'
import { rebase, type DataRouter } from './router'
import { startDemo } from './start'

export async function startConsoleDemo({ auth, router }: { auth: AuthStore; router: DataRouter }): Promise<DataRouter> {
  const base = import.meta.env.BASE_URL
  const { token } = await startDemo({ app: 'console', fixturesUrl, base })
  // every visit starts signed in as the demo owner (signing out shows the sign-in page, which signs in again)
  if (token) auth.setToken(token)
  return rebase(router, base)
}
