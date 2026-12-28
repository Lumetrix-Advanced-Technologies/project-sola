/**
 * The ops console's demo hook (apps/ops/src/main.tsx, only when built with VITE_OWLETLY_DEMO=1): the recorded API and the
 * demo platform operator signed in with a fake token (no password, no two-step login). The router under /ops/ is the
 * app's own: it follows the build's base path (apps/ops/src/app/basename.ts, hosting-topology.md WEB-7), and the app
 * creates it after this hook, once the recorded API answers.
 */
import type { AuthStore } from '@owletly/sdk'
import fixturesUrl from '../../fixtures/ops.json?url&no-inline'
import { startDemo } from './start'

export async function startOpsDemo({ auth }: { auth: AuthStore }): Promise<void> {
  const { token } = await startDemo({ app: 'ops', fixturesUrl, base: import.meta.env.BASE_URL })
  if (token) auth.setToken(token)
}
