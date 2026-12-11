/**
 * The demo's mock layer (kb/runbooks/demo.md §2): a Mock Service Worker (msw) in the page answers owletly-core's API
 * from the recording, so the console, ops and checkout run on a static host with no server behind them.
 *
 *  - a recorded request gets its recorded answer (an unrecorded query on a recorded path gets the closest recording;
 *    an unrecorded further page gets an empty last page), with the demo session token and this origin filled in and
 *    every date moved forward by the whole days since the recording;
 *  - a write (POST, PUT, PATCH, DELETE) gets its recorded answer when there is one (signing in), otherwise 202 and a
 *    "Demo: changes are not saved" toast;
 *  - anything else on the API answers a `not_in_demo` problem (404) that the app shows as its error message, with a
 *    toast saying the screen is not in the demo;
 *  - pages, assets and fonts are never touched.
 */
import { http, HttpResponse } from 'msw/http'
import { setupWorker } from 'msw/browser'
import {
  WRITE_METHODS,
  bringToLife,
  daysSince,
  demoWriteAccepted,
  isApiPath,
  lookup,
  notInDemoProblem,
  type DemoApp,
  type FixtureFile,
  type RecordedResponse,
} from '../fixtures'
import { inScopeUrl } from './parts'
import { fakeJwt } from './session'
import { showBanner, toast } from './ui'

export interface StartOptions {
  app: DemoApp
  /** The app's fixture file (a content-hashed asset of the build). */
  fixturesUrl: string
  /** Where the app is served from, with the trailing slash (import.meta.env.BASE_URL: /app/, /ops/, /pay/). */
  base: string
}

export interface DemoRuntime {
  fixtures: FixtureFile
  /** The fake session token (null for the public checkout). */
  token: string | null
}

async function loadFixtures(url: string): Promise<FixtureFile> {
  const res = await fetch(url, { cache: 'no-cache' })
  if (!res.ok) throw new Error(`demo: the recording did not load (${res.status} ${url})`)
  return (await res.json()) as FixtureFile
}

function respond(rec: RecordedResponse, body: unknown): Response {
  if (rec.status === 204 || rec.status === 205 || rec.status === 304 || body === undefined || body === null) {
    return new HttpResponse(null, { status: rec.status })
  }
  const text = rec.type.includes('json') ? JSON.stringify(body) : String(body)
  return new HttpResponse(text, { status: rec.status, headers: { 'Content-Type': rec.type || 'application/json', 'X-Owletly-Demo': '1' } })
}

/** Starts the mock layer, shows the banner and resolves once the app's requests are answered from the recording. */
export async function startDemo(opts: StartOptions): Promise<DemoRuntime> {
  const inScope = inScopeUrl(location, opts.base)
  if (inScope) {
    // /app without its slash is outside the worker's scope: open /app/ and never render this page
    location.replace(inScope)
    return new Promise<never>(() => undefined)
  }
  showBanner(opts.app)
  const fixtures = await loadFixtures(opts.fixturesUrl)
  const token = fixtures.session ? fakeJwt(fixtures.session) : null
  const days = daysSince(fixtures.recordedAt)
  const missed = new Set<string>()

  const worker = setupWorker(
    http.all('*', ({ request }) => {
      const url = new URL(request.url)
      if (url.origin !== location.origin || !isApiPath(url.pathname)) return undefined
      const method = request.method.toUpperCase()
      // live updates (server-sent events): the recording has none; 204 tells EventSource not to reconnect
      if ((request.headers.get('accept') ?? '').includes('text/event-stream')) return new HttpResponse(null, { status: 204 })
      const match = lookup(fixtures.responses, method, url.pathname, url.search)
      let rec: RecordedResponse
      if (match) {
        rec = match.response
      } else if (WRITE_METHODS.has(method)) {
        rec = demoWriteAccepted()
        toast('changes are not saved.', { title: 'Demo:' })
      } else {
        rec = notInDemoProblem(method, url.pathname)
        if (!missed.has(url.pathname)) {
          missed.add(url.pathname)
          toast('this screen uses data the recording does not have.', { title: 'Not in the demo:', tone: 'info' })
        }
      }
      return respond(rec, bringToLife(rec.body, { token: token ?? undefined, origin: location.origin, days }))
    }),
  )

  try {
    await worker.start({
      serviceWorker: { url: `${opts.base}mockServiceWorker.js`, options: { scope: opts.base } },
      quiet: true,
      onUnhandledFrame: 'bypass',
    })
  } catch (err) {
    // no service worker (a private window that blocks them, or plain http on a LAN address): say so on the banner
    toast('this browser did not start the demo’s mock API (service workers are off). Use a normal window over https.', {
      title: 'Demo unavailable:',
    })
    console.error('owletly demo: the mock service worker did not start', err)
  }
  return { fixtures, token }
}
