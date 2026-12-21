/**
 * The demo's mock layer (kb/runbooks/demo.md §2): a Mock Service Worker (msw) in the page answers owletly-core's API
 * from the recording, so the console, ops and checkout run on a static host with no server behind them.
 *
 *  - a recorded request gets its recorded answer (an unrecorded query on a recorded path gets the closest recording,
 *    narrowed to the simple filters that recording did not carry, by the rules the recording shows owletly-core
 *    applies them with; an unrecorded further page gets an empty last page), with the demo session token and this
 *    origin filled in and every date moved forward by the whole days since the recording;
 *  - a write (POST, PUT, PATCH, DELETE) is kept in this browser tab when it makes, edits, archives or deletes a record
 *    the recording knows the shape of (overlay.ts), and every later answer shows it; otherwise it gets its recorded
 *    answer (the very body first: a plan's or a cart's quote, an ops list) or 202 and a "Demo: done in this tab only —
 *    nothing is sent." toast;
 *  - anything else on the API answers a `not_in_demo` problem (404) that the app shows as its error message, with a
 *    toast saying the screen is not in the demo;
 *  - pages, assets and fonts are never touched.
 */
import { http, HttpResponse } from 'msw/http'
import { setupWorker } from 'msw/browser'
import {
  DEMO_DONE_TEXT,
  WRITE_METHODS,
  bringToLife,
  daysSince,
  demoWriteAccepted,
  filterRules,
  isApiPath,
  keyParts,
  lookup,
  narrowList,
  notInDemoProblem,
  type DemoApp,
  type FixtureFile,
  type RecordedResponse,
} from '../fixtures'
import { Overlay, type StorageLike } from './overlay'
import { inScopeUrl } from './parts'
import { fakeJwt } from './session'
import { markChanged, showBanner, toast } from './ui'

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

/** This tab's sessionStorage, or null when the browser refuses it (the tab's changes then last until a reload). */
function tabStore(): StorageLike | null {
  try {
    const s = window.sessionStorage
    const probe = 'owl-demo-probe'
    s.setItem(probe, '1')
    s.removeItem(probe)
    return s
  } catch {
    return null
  }
}

/** The text of a write's body ('' for none, or when it cannot be read). */
async function bodyOf(request: Request): Promise<string> {
  try {
    return await request.clone().text()
  } catch {
    return ''
  }
}

/** Starts the mock layer, shows the banner and resolves once the app's requests are answered from the recording. */
export async function startDemo(opts: StartOptions): Promise<DemoRuntime> {
  const inScope = inScopeUrl(location, opts.base)
  if (inScope) {
    // /app without its slash is outside the worker's scope: open /app/ and never render this page
    location.replace(inScope)
    return new Promise<never>(() => undefined)
  }
  const store = tabStore()
  let overlay: Overlay | null = null
  showBanner(opts.app, {
    onReset: () => {
      // every part's changes go (they share this tab's storage); the reload drops what the app holds in memory
      if (overlay) overlay.reset()
      else Overlay.clearAll(store)
      location.reload()
    },
  })
  const fixtures = await loadFixtures(opts.fixturesUrl)
  const token = fixtures.session ? fakeJwt(fixtures.session) : null
  const days = daysSince(fixtures.recordedAt)
  const live = (body: unknown) => bringToLife(body, { token: token ?? undefined, origin: location.origin, days })
  const rules = filterRules(fixtures.responses)
  overlay = new Overlay({ app: opts.app, responses: fixtures.responses, recordedAt: fixtures.recordedAt, rules, live, store })
  const tab = overlay
  // Reset demo forgets every part's changes, so it shows changes made in the console on ops' banner too
  markChanged(tab.changed || Overlay.storedChanges(store))
  const missed = new Set<string>()
  let toldKept = false

  const worker = setupWorker(
    http.all('*', async ({ request }) => {
      const url = new URL(request.url)
      if (url.origin !== location.origin || !isApiPath(url.pathname)) return undefined
      const method = request.method.toUpperCase()
      // live updates (server-sent events): the recording has none; 204 tells EventSource not to reconnect
      if ((request.headers.get('accept') ?? '').includes('text/event-stream')) return new HttpResponse(null, { status: 204 })

      if (WRITE_METHODS.has(method)) {
        const bodyText = await bodyOf(request)
        const match = lookup(fixtures.responses, method, url.pathname, url.search, bodyText)
        const recorded = match?.kind === 'body' ? { ...match.response, body: live(match.response.body) } : undefined
        const kept = tab.write(method, url.pathname, bodyText, { idempotencyKey: request.headers.get('idempotency-key'), recorded })
        if (kept) {
          markChanged(true)
          if (!toldKept) {
            toldKept = true
            toast('kept in this tab only. “Reset demo” on the banner brings the sample data back.', { title: 'Demo:', tone: 'info' })
          }
          return respond(kept, kept.body)
        }
        if (match) return respond(match.response, recorded ? recorded.body : live(match.response.body))
        const accepted = demoWriteAccepted()
        toast(DEMO_DONE_TEXT.replace(/^Demo:\s*/, ''), { title: 'Demo:' })
        return respond(accepted, accepted.body)
      }

      // this tab's own records answer for themselves (made here, deleted here, something under or asked about one)
      const own = tab.read(url.pathname, url.search)
      if (own) return respond(own, own.body)
      const match = lookup(fixtures.responses, method, url.pathname, url.search)
      if (!match) {
        const rec = notInDemoProblem(method, url.pathname)
        if (!missed.has(url.pathname)) {
          missed.add(url.pathname)
          toast('this screen uses data the recording does not have.', { title: 'Not in the demo:', tone: 'info' })
        }
        return respond(rec, rec.body)
      }
      const recorded = live(match.response.body)
      let body = recorded
      if (match.response.status < 300) {
        try {
          // the recording of another query: only what this one asks for (its status, its search, its size) and that
          // recording did not already carry, by the rules owletly-core applies them with
          if (match.kind === 'similar') body = narrowList(body, url.search, { rules: rules.get(url.pathname), recorded: keyParts(match.key).query })
          body = tab.after(url.pathname, url.search, body)
        } catch {
          body = recorded
        }
      }
      return respond(match.response, body)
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
