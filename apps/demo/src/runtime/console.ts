/**
 * The console's demo hook (apps/console/src/main.tsx, only when built with VITE_OWLETLY_DEMO=1): the recorded API and the
 * demo shop owner signed in with a fake token (no password anywhere). The router under /app/ is the app's own: it
 * follows the build's base path (apps/console/src/app/basename.ts, hosting-topology.md WEB-7), and the app creates it
 * after this hook, once the recorded API answers.
 */
import type { AuthStore } from '@owletly/sdk'
import fixturesUrl from '../../fixtures/console.json?url&no-inline'
import { startDemo } from './start'

export async function startConsoleDemo({ auth }: { auth: AuthStore }): Promise<void> {
  const { token } = await startDemo({ app: 'console', fixturesUrl, base: import.meta.env.BASE_URL })
  // every visit starts signed in as the demo owner (signing out shows the sign-in page, which signs in again)
  if (token) auth.setToken(token)
}
