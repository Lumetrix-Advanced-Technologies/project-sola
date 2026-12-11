/**
 * The public checkout's demo hook (apps/checkout/src/main.tsx, only when built with VITE_OWLETLY_DEMO=1): the recorded
 * API and the demo payment link.
 *
 * The shopper pages live at the origin's root in production (/o/<token>, /try/<token>, /play/<token>, /pay/sim/<token>).
 * The demo serves the app under /pay/ (the scope of its service worker), so: /pay/ opens the demo payment link,
 * /pay/o/<token> (and /pay/try/…, /pay/play/…) are shown at /o/<token> once the page is under the worker's control,
 * and the demo host redirects a fresh visit to /o/<token> back to /pay/o/<token> (apps/demo/scripts/build.ts).
 */
import fixturesUrl from '../../fixtures/checkout.json?url&no-inline'
import { checkoutPath } from './parts'
import { startDemo } from './start'

export async function startCheckoutDemo(): Promise<void> {
  const base = import.meta.env.BASE_URL
  const { fixtures } = await startDemo({ app: 'checkout', fixturesUrl, base })
  const path = checkoutPath(location.pathname, base, fixtures.start)
  if (path && path !== location.pathname) history.replaceState(history.state, '', `${path}${location.search}${location.hash}`)
}
