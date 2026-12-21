/**
 * The recorder's browser half (kb/runbooks/demo.md §5): Playwright walks an app the way a person would (every screen in
 * its route table, then every in-app link it finds, up to a per-screen-shape limit, and each tab on a screen) while
 * every owletly-core API answer the page receives is captured, keyed as the mock layer looks it up (fixtureKey; a
 * write also under its body, writeKey, taken again of the scrubbed body when the fixture is written: `keyFor`).
 *
 * On the first screen of each shape the walk also looks around (`explore`), on its default tab and on up to three of
 * its other tabs: it opens the menus, dialogs and drawers behind the screen's buttons and closes them again with
 * Escape, tries the filters (selects, chips, radios) and opens rows of its tables (one of each kind first), so the
 * requests those make are recorded too. While it presses, and until the next screen is opened, a guard in the page holds
 * back every write but the ones that change nothing (a quote, a preview, ops' list actions: `readOnlyWrite`): a held
 * write never leaves the page (the app gets a 202) and is never recorded. A screen the walk found by pressing is
 * visited with the guard on too. Buttons whose name says they would save, send, pay, delete or leave (`risky`) are
 * never pressed at all. Nothing is intercepted (Playwright's routing would switch the browser cache off): the guard
 * wraps the page's fetch, and the browser context sends everything but the local stack's requests to a proxy that
 * refuses them (`outsideBlocker`).
 *
 * Every step is time-boxed: a screen that does not settle, or a page that hangs, is given up with a warning and the
 * walk goes on in a fresh tab; the whole walk can have a deadline.
 */
import { createServer, type AddressInfo, type Socket } from 'node:net'
import type { BrowserContext, Locator, Page, Request as PlaywrightRequest } from 'playwright'
import { WRITE_METHODS, bodyHash, fixtureKey, isApiPath, writeKey, type RecordedResponse } from '../../src/fixtures.ts'

/**
 * Writes that change nothing (they price or preview a choice): the console's plan and module quotes, a segment's
 * preview, a broadcast's audience count, a new order's quote, the checkout's quote, the live-comment parser and
 * shield's what-if score. The agent's sandbox is not one of them: it runs a real turn, and every visitor's sandbox
 * body differs. ops' read-type actions are below (OPS_READ_ACTION): their body decides.
 */
export const READ_ONLY_WRITES: readonly RegExp[] = [
  /^\/v1\/billing\/quote$/,
  /^\/public\/v1\/billing\/quote$/,
  /^\/public\/v1\/checkout\/links\/[^/]+\/quote$/,
  /^\/v1\/sales\/quote$/,
  /^\/v1\/crm\/segments\/preview$/,
  /^\/v1\/closer\/broadcasts\/audience-preview$/,
  /^\/v1\/live\/parse$/,
  /^\/v1\/shield\/simulate$/,
]

const OPS_ACTION = /^\/ops\/v1\/modules\/[a-z_]+\/actions\/([a-z_]+\.[a-z_]+)$/
/** ops' read-type actions (lists, queues, statements, boards), run through the audited action runner. */
const OPS_READ_ACTION = /^[a-z_]+\.(?:list_[a-z_]+|[a-z_]+_(?:list|queue|clusters|statement|clients|changes))$/

/**
 * Whether a write only reads (READ_ONLY_WRITES, or one of ops' read-type actions whose body asks for nothing to be
 * done): the walk may send it while it presses buttons. An ops action's body must be readable and must not ask to run
 * anything (`input.run`: books.tax_rate_changes runs the tax-rate switch with it) or carry a confirmation.
 */
export function readOnlyWrite(method: string, pathname: string, body?: string | null): boolean {
  if (method.toUpperCase() !== 'POST') return false
  if (READ_ONLY_WRITES.some((re) => re.test(pathname))) return true
  const action = OPS_ACTION.exec(pathname)?.[1]
  if (!action || !OPS_READ_ACTION.test(action) || !body) return false
  try {
    const b = JSON.parse(body) as { input?: unknown; confirm?: unknown }
    if (!b || typeof b !== 'object' || b.confirm) return false
    const input = b.input as { run?: unknown } | null | undefined
    return !(input && typeof input === 'object' && input.run)
  } catch {
    return false
  }
}

/**
 * Button names the walk never presses: anything that would save, send, pay, delete, change a setting, leave the app or
 * throw away what the screen holds. The guard would hold the write back anyway; this keeps the screen as it was.
 */
const RISKY = new RegExp(
  `\\b(?:${[
    'delete', 'remove', 'send', 'pay', 'paid', 'submit', 'save', 'confirm', 'approve', 'reject', 'refund', 'cancel', 'archive',
    'publish', 'unpublish', 'sync', 'retry', 'disconnect', 'revoke', 'rotate', 'sign ?out', 'log ?out', 'sign ?in', 'buy',
    'purchase', 'place', 'charge', 'void', 'issue', 'mark', 'resolve', 'reopen', 'merge', 'import', 'export', 'download',
    'csv', 'print', 'release', 'restart', 'apply', 'dismiss', 'not now', 'accept', 'decline', 'verify', 'generate', 'upload',
    'duplicate', 'reply', 'post', 'block', 'unblock', 'ban', 'suspend', 'grant', 'transfer', 'ship', 'dispatch', 'deliver',
    'reset', 'clear', 'run', 'stop', 'pause', 'resume', 'enable', 'disable', 'activate', 'deactivate', 'connect',
    'reconnect', 'start', 'finish', 'complete', 'claim', 'redeem', 'spin', 'scratch', 'go live', 'end', 'close', 'lock',
    'unlock', 'record', 'reconcile', 'allocate', 'book', 'reserve', 'receive', 'adjust', 'return', 'escalate', 'hand ?off',
    'take over', 'assign', 'snooze', 'invite', 'test', 'try', 'simulate', 'refresh', 'reload', 'regenerate', 'recompute',
    'copy', 'share', 'open in', 'switch', 'upgrade', 'downgrade', 'subscribe', 'unsubscribe', 'top ?up', 'withdraw',
    'request', 'report', 'flag', 'undo', 'restore', 'discard', 'leave', 'join', 'call', 'email', 'sms', 'whatsapp',
    'fetch', 'push', 'install', 'move', 'reorder',
  ].join('|')})\\b`,
  'i',
)

/** Whether a button's name says pressing it would change something or leave the screen (RISKY). */
export function risky(name: string): boolean {
  return RISKY.test(name)
}

/** Whether the walk may open a path: never one a half-built link made ("/contacts/undefined", "?id=null"). */
export function walkable(path: string): boolean {
  return !/\/(?:undefined|null|NaN)(?=[/?#]|$)|[?&][^=&#]+=(?:undefined|null|NaN)(?=[&#]|$)/.test(path)
}

/** What a request's answer is recorded as, or null for a body the demo never serves (downloads, images). */
export function recordedAs(status: number, contentType: string, text: string): RecordedResponse | null {
  const type = contentType.split(';')[0]!.trim().toLowerCase()
  if (status === 304 || type.includes('event-stream')) return null
  if (status === 204) return { status, type: type || 'application/json', body: null }
  if (type.includes('json')) return { status, type, body: text ? (JSON.parse(text) as unknown) : null }
  if (type.startsWith('text/') || type === '') return { status, type: type || 'application/json', body: text }
  return null // binary downloads (PDF, CSV exports, images) stay out of the demo
}

/** The page's question to the recorder before it sends a write (Capture.attach). */
export const HOLD_BINDING = '__owletlyWalkHold'
/** The header of the answer a held write gets in the page (never on the network, never recorded). */
export const HELD_HEADER = 'x-owletly-walk-held'

/**
 * The write guard, installed in every page before its own scripts (addInitScript, so it is written for the browser
 * and uses nothing outside itself): every write the app sends with fetch first asks the recorder (`binding`) whether to
 * hold it; a held one is answered 202 in the page and never leaves it. A question that fails (the page is going away)
 * holds the write. The apps send every API request with fetch (no XMLHttpRequest or sendBeacon: a test checks).
 */
export function installWalkGuard(binding: string): void {
  const g = globalThis as unknown as Record<string, unknown> & { fetch?: typeof fetch; location?: { href: string } }
  const send = g.fetch?.bind(globalThis)
  if (!send) return
  const writes = new Set(['POST', 'PUT', 'PATCH', 'DELETE'])
  g.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const isRequest = typeof Request !== 'undefined' && input instanceof Request
    const method = (init?.method ?? (isRequest ? (input as Request).method : 'GET')).toUpperCase()
    const ask = g[binding] as ((method: string, url: string, body: string | null) => Promise<boolean>) | undefined
    if (writes.has(method) && typeof ask === 'function') {
      const url = new URL(isRequest ? (input as Request).url : String(input), g.location?.href).href
      const body = typeof init?.body === 'string' ? init.body : null
      if (await ask(method, url, body).catch(() => true)) {
        return new Response(JSON.stringify({ demo: true, saved: false, status: 'accepted' }), {
          status: 202,
          headers: { 'content-type': 'application/json', 'x-owletly-walk-held': '1' },
        })
      }
    }
    return send(input, init)
  }
}

/** A write's request as sent, kept to name its answer by the scrubbed body when the fixture is written (keyFor). */
export interface SentWrite {
  method: string
  pathname: string
  search: string
  body: string
}

export class Capture {
  readonly responses = new Map<string, RecordedResponse>()
  /** The request behind each key that names a body (writeKey). */
  readonly sent = new Map<string, SentWrite>()
  /**
   * Whether writes are held: on while the walk presses buttons and until the next screen opens (a debounced save
   * fires after the last press), on while a screen found by pressing is visited. Reads always pass.
   */
  holding = false
  /** Writes the guard held back ("POST /v1/…"): never sent, never recorded. */
  readonly held = new Map<string, number>()
  /** Answers not kept: a rate limit anywhere, a server error under a body's key (key → status). */
  readonly dropped = new Map<string, number>()
  private inflight = 0
  private lastActivity = Date.now()
  private readonly origin: string
  private readonly skip: (pathname: string) => boolean

  constructor(origin: string, skip: (pathname: string) => boolean = () => false) {
    this.origin = origin
    this.skip = skip
  }

  private apiUrl(url: string): URL | null {
    try {
      const u = new URL(url)
      return u.origin === this.origin && isApiPath(u.pathname) && !this.skip(u.pathname) ? u : null
    } catch {
      return null
    }
  }

  private api(req: PlaywrightRequest): URL | null {
    return this.apiUrl(req.url())
  }

  /** Captures the context's API answers and puts the write guard in its pages (installWalkGuard). */
  async attach(ctx: BrowserContext): Promise<void> {
    await ctx.exposeBinding(HOLD_BINDING, (_source, method: string, url: string, body: string | null) => this.shouldHold(method, url, body))
    await ctx.addInitScript(installWalkGuard, HOLD_BINDING)
    ctx.on('request', (req) => {
      if (!this.api(req)) return
      this.inflight++
      this.lastActivity = Date.now()
    })
    ctx.on('requestfailed', (req) => {
      if (!this.api(req)) return
      this.inflight = Math.max(0, this.inflight - 1)
      this.lastActivity = Date.now()
    })
    ctx.on('requestfinished', async (req) => {
      const u = this.api(req)
      if (!u) return
      try {
        const res = await req.response()
        if (!res) return
        const rec = recordedAs(res.status(), res.headers()['content-type'] ?? '', res.status() === 204 ? '' : (await res.body()).toString('utf8'))
        if (rec) this.record(req.method(), u.pathname, u.search, req.postData(), rec)
      } catch {
        /* the page navigated away before the body was read */
      } finally {
        this.inflight = Math.max(0, this.inflight - 1)
        this.lastActivity = Date.now()
      }
    })
  }

  /** The guard's answer for one write the page is about to send (true: hold it); held writes are counted. */
  shouldHold(method: string, url: string, body: string | null): boolean {
    const m = method.toUpperCase()
    const u = this.apiUrl(url)
    if (!u || !WRITE_METHODS.has(m) || !this.holding || readOnlyWrite(m, u.pathname, body)) return false
    const name = `${m} ${u.pathname}`
    this.held.set(name, (this.held.get(name) ?? 0) + 1)
    return true
  }

  /**
   * Opens a URL in the tab as the next screen: writes are held from the moment it is asked for (the screen being left
   * may still save something on its way out) until the new document is there, then held or not as `hold` says.
   */
  async navigate(page: Page, url: string, hold: boolean): Promise<void> {
    this.holding = true
    await page.goto(url, { waitUntil: 'commit' })
    this.holding = hold
    await page.waitForLoadState('domcontentloaded')
  }

  /** Keeps an answer under the key the mock layer looks it up by; a write also under its body (writeKey). */
  record(method: string, pathname: string, search: string, body: string | null, rec: RecordedResponse): void {
    const plain = fixtureKey(method, pathname, search)
    if (rec.status === 429) {
      this.dropped.set(plain, rec.status)
      return
    }
    if (WRITE_METHODS.has(method.toUpperCase())) {
      const k = writeKey(method, pathname, search, body ?? '')
      if (this.put(k, rec) && !this.sent.has(k)) this.sent.set(k, { method: method.toUpperCase(), pathname, search, body: body ?? '' })
    }
    this.put(plain, rec)
  }

  /**
   * A read and a write's plain key keep their first answer (the screen as it first appeared; the write's fallback for
   * a body nobody recorded), a write's body key its last one; a success always replaces an error for the same key. A
   * rate limit (429) is about the recorder's own pace and a server error about one moment of the scratch stack: neither
   * is ever one body's answer, and a 429 is kept nowhere (`dropped`, reported). Returns whether the answer was kept.
   */
  put(key: string, rec: RecordedResponse): boolean {
    const byBody = key.includes(' #')
    if (rec.status === 429 || (byBody && rec.status >= 500)) {
      this.dropped.set(key, rec.status)
      return false
    }
    const had = this.responses.get(key)
    if (had && !(had.status >= 400 && rec.status < 400) && !(byBody && rec.status < 400)) return false
    this.responses.set(key, rec)
    return true
  }

  /** How many answers are kept per body (quotes and previews). */
  get bodyKeyed(): number {
    return this.sent.size
  }

  /** Resolves once no API request has been in flight for `idleMs` since it was called (or after `maxMs`). */
  async quiet(page: Page, idleMs = 700, maxMs = 12_000): Promise<void> {
    const start = Date.now()
    const until = start + maxMs
    await page.waitForTimeout(150)
    while (Date.now() < until) {
      if (this.inflight === 0 && Date.now() - Math.max(this.lastActivity, start) >= idleMs) return
      await page.waitForTimeout(100)
    }
  }
}

/** The scrubber as keyFor uses it (src/scrub.ts's Scrubber). */
export interface KeyScrubber {
  string(text: string): string
  value(v: unknown): unknown
}

/**
 * A captured key as it goes into the fixture, scrubbed like the bodies (link tokens, origins). A write's body hash is
 * taken again of its body scrubbed by the same scrubber: the demo's page sends what it was shown, which is the
 * scrubbed recording (a shield what-if carries the order's phone number as the fixture has it), so that is the body the
 * demo looks up. A body key without its request (`sent`) keeps its hash as it is.
 */
export function keyFor(key: string, sent: SentWrite | undefined, scrubber: KeyScrubber): string {
  if (!sent) return scrubKey(key, (t) => scrubber.string(t))
  let body = sent.body
  if (body.trim()) {
    try {
      body = JSON.stringify(scrubber.value(JSON.parse(body)))
    } catch {
      body = scrubber.string(body)
    }
  }
  return `${scrubber.string(fixtureKey(sent.method, sent.pathname, sent.search))} #${bodyHash(body)}`
}

/**
 * A fixture key scrubbed like the bodies (`scrub`: link tokens, origins); the body hash of a write's key (" #…",
 * writeKey) names the recorded body, it is not data, and is kept exactly as it is.
 */
export function scrubKey(key: string, scrub: (text: string) => string): string {
  const i = key.indexOf(' #')
  return i < 0 ? scrub(key) : `${scrub(key.slice(0, i))}${key.slice(i)}`
}

/** The hosts the walk's browser reaches directly: the local stack and its dev servers. */
const LOCAL_HOSTS = '127.0.0.1,localhost,[::1]'

/**
 * A proxy that refuses every request (403) on a free loopback port. A browser context given `proxy` sends everything
 * but the local stack's requests (LOCAL_HOSTS go direct) to it, so no font, SDK or provider call leaves the machine and
 * nothing is intercepted. `refused` counts what it turned away, by host.
 */
export async function outsideBlocker(): Promise<{ proxy: { server: string; bypass: string }; refused: Map<string, number>; close: () => Promise<void> }> {
  const refused = new Map<string, number>()
  const sockets = new Set<Socket>()
  const server = createServer((socket) => {
    sockets.add(socket)
    socket.on('close', () => sockets.delete(socket))
    socket.on('error', () => undefined)
    socket.once('data', (chunk) => {
      // "GET http://host/path HTTP/1.1" or "CONNECT host:443 HTTP/1.1"
      const target = chunk.toString('latin1').split('\r\n')[0]?.split(' ')[1] ?? ''
      let host = target
      try {
        if (/^[a-z]+:\/\//i.test(target)) host = new URL(target).host
      } catch {
        /* keep the target as it came */
      }
      refused.set(host, (refused.get(host) ?? 0) + 1)
      socket.end('HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n')
    })
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  const { port } = server.address() as AddressInfo
  return {
    proxy: { server: `http://127.0.0.1:${port}`, bypass: LOCAL_HOSTS },
    refused,
    close: () =>
      new Promise<void>((resolve) => {
        for (const s of sockets) s.destroy()
        server.close(() => resolve())
      }),
  }
}

/** The shape of a screen's path: ids become :id, query values are dropped ("/sales/orders/:id", "/crm?tab"). */
export function shapeOf(pathAndQuery: string): string {
  const u = new URL(pathAndQuery, 'http://x')
  const segs = u.pathname.split('/').map((s) =>
    /^[0-9a-f]{8}-[0-9a-f]{4}-/i.test(s) || /^\d+$/.test(s) || (/\d/.test(s) && /^[A-Za-z0-9_.-]{12,}$/.test(s)) ? ':id' : s,
  )
  const names = [...new Set([...u.searchParams.keys()])].sort()
  return `${segs.join('/')}${names.length ? `?${names.join('&')}` : ''}`
}

/**
 * How many screens of one shape the walk takes: `first` of any kind, then up to `more` further ones whose row showed a
 * status (a badge) none of the walked ones had (a refunded order after sixteen paid ones), each once.
 */
export class ShapeBudget {
  private readonly counts = new Map<string, number>()
  private readonly variants = new Map<string, Set<string>>()
  private readonly first: number
  private readonly more: number

  constructor(first: number, more: number) {
    this.first = first
    this.more = more
  }

  /** Whether a screen of this shape (and row status, '' when none) is taken; counts it when it is. */
  admit(shape: string, variant = ''): boolean {
    const n = this.counts.get(shape) ?? 0
    const seen = this.variants.get(shape) ?? new Set<string>()
    if (n >= this.first && (!variant || seen.has(variant) || n >= this.first + this.more)) return false
    this.counts.set(shape, n + 1)
    if (variant) seen.add(variant)
    this.variants.set(shape, seen)
    return true
  }
}

/** A promise given `ms` at most: its value, or `timedOut` (the work goes on unobserved; its failure is swallowed). */
export async function timeboxed<T>(ms: number, work: Promise<T>): Promise<{ timedOut: false; value: T } | { timedOut: true }> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const guarded = work.then((value) => ({ timedOut: false as const, value }))
  guarded.catch(() => undefined)
  try {
    return await Promise.race([guarded, new Promise<{ timedOut: true }>((resolve) => (timer = setTimeout(() => resolve({ timedOut: true }), ms)))])
  } finally {
    clearTimeout(timer)
  }
}

export type Settled<T> = { kind: 'done'; value: T } | { kind: 'failed'; error: Error } | { kind: 'timedOut' }

/** How a piece of work ended within `ms`: its value, its error or no end in time (timeboxed, failures included). */
export async function settled<T>(ms: number, work: Promise<T>): Promise<Settled<T>> {
  const r = await timeboxed(
    ms,
    work.then(
      (value): Settled<T> => ({ kind: 'done', value }),
      (error: unknown): Settled<T> => ({ kind: 'failed', error: error instanceof Error ? error : new Error(String(error)) }),
    ),
  )
  return r.timedOut ? { kind: 'timedOut' } : r.value
}

/** The first line of an error's message (for a one-line warning). */
export function firstLine(err: Error): string {
  return err.message.split('\n')[0] ?? ''
}

export interface CrawlOptions {
  /** The app's origin (the Vite dev server). */
  origin: string
  /** The path the app is served under ('' on its dev server; '/app' for the console on the demo site). */
  base?: string
  /** Paths to visit first (the route table's static screens). */
  seeds: string[]
  /** Never visit these (sign-in, sign-out, consent). */
  skip: RegExp[]
  maxPages: number
  /** Most screens of one shape (detail pages: how many orders, contacts, … are walked). */
  perShape: number
  /** Further screens of a shape beyond perShape, one per row status not seen yet (ShapeBudget). Default 8. */
  variantsPerShape?: number
  /** Most tabs clicked per screen. */
  tabs: number
  /**
   * Time to look around one screen's default tab (explore: its rows, then as long again for the rest), half of it for
   * each further tab; 0 walks links and tabs only. Default 0.
   */
  exploreMs?: number
  /** Time for one screen to open and settle before it is given up (ms). Default 45 s. */
  stepMs?: number
  /** The walk stops at this time (ms since the epoch), with a warning. */
  deadline?: number
  log: (line: string) => void
}

export interface CrawlResult {
  visited: string[]
  /** What went wrong on the way (screens given up, the deadline), one line each. */
  warnings: string[]
  /** Whether the deadline stopped the walk with screens still queued. */
  ranOut: boolean
  /** Things pressed, dialogs or menus opened, rows opened while exploring. */
  explored: { screens: number; pressed: number; opened: number; rows: number }
  /** The tab the walk ends in (a fresh one when a page hung). */
  page: Page
}

interface QueuedLink {
  path: string
  /** The badges of the row the link sat in ('' when none). */
  variant: string
  /** Found by pressing something (a row, a menu item): visited with writes held. */
  pressed?: boolean
}

/** Where the app lives: its origin and the path it is served under. */
interface AppAt {
  origin: string
  base: string
}

/** The app's own path + query of a URL (without the base), or null for a URL outside the app. */
export function pathOf(url: string, app: AppAt): string | null {
  try {
    const u = new URL(url)
    if (u.origin !== app.origin) return null
    if (!app.base) return `${u.pathname}${u.search}`
    if (u.pathname !== app.base && !u.pathname.startsWith(`${app.base}/`)) return null
    return `${u.pathname.slice(app.base.length) || '/'}${u.search}`
  } catch {
    return null
  }
}

/** Same-origin in-app links of the current page, as path + query, with the statuses shown in the link's row. */
async function linksOf(page: Page, app: AppAt): Promise<QueuedLink[]> {
  const found = await page.$$eval('a[href]:not([download]):not([target="_blank"])', (as) =>
    as.map((a) => {
      const row = a.closest('tr, li, [role="row"], article')
      const badges = row ? [...row.querySelectorAll('span.rounded-sm.h-5, [data-status], [data-tone]')].map((e) => (e.textContent ?? '').trim()) : []
      return { href: (a as HTMLAnchorElement).href, variant: badges.filter(Boolean).join('|').slice(0, 80) }
    }),
  )
  const out: QueuedLink[] = []
  for (const { href, variant } of found) {
    const path = pathOf(href, app)
    if (!path || isApiPath(new URL(href).pathname) || /\.[a-z0-9]{2,4}$/i.test(path.split('?')[0]!)) continue
    out.push({ path, variant })
  }
  return out
}

const OVERLAY = 'dialog[open], [role="dialog"][aria-modal="true"]:visible, [role="menu"]:visible, [role="listbox"]:visible'

async function overlayOpen(page: Page): Promise<boolean> {
  return (await page.locator(OVERLAY).count().catch(() => 0)) > 0
}

/** Closes what a press opened: Escape (as a person would), then the dialog's own Close button. */
async function closeOverlays(page: Page): Promise<void> {
  for (let i = 0; i < 3 && (await overlayOpen(page)); i++) {
    await page.keyboard.press('Escape').catch(() => undefined)
    await page.waitForTimeout(120)
  }
  if (await overlayOpen(page)) {
    await page
      .locator('dialog[open] button[aria-label="Close"]')
      .first()
      .click({ timeout: 1000 })
      .catch(() => undefined)
  }
}

async function nameOf(loc: Locator): Promise<string> {
  const label = (await loc.getAttribute('aria-label').catch(() => null)) || (await loc.innerText().catch(() => '')) || (await loc.getAttribute('title').catch(() => '')) || ''
  return label.replace(/\s+/g, ' ').trim().slice(0, 80)
}

/**
 * Whether pressing it could submit its form: a submit button, or any button (or field, for a select) of a form that has
 * one. A radio or a label never submits: `buttonsOnly` asks about buttons alone.
 */
async function submits(loc: Locator, buttonsOnly = false): Promise<boolean> {
  return loc
    .evaluate((e, onlyButtons) => {
      if (onlyButtons && e.tagName !== 'BUTTON') return false
      const b = e as HTMLButtonElement
      if (b.type === 'submit' && b.form) return true
      return Boolean(b.closest('form')?.querySelector('[type="submit"]') && !b.getAttribute('aria-haspopup') && b.type !== 'button')
    }, buttonsOnly)
    .catch(() => true)
}

interface ExploreContext {
  page: Page
  cap: Capture
  app: AppAt
  /** The screen (and tab, when its tab puts itself in the URL) being explored. */
  path: string
  /** The tab being explored (its name), null for the screen's default one. */
  tab: string | null
  end: number
  /** A screen the exploring led to (a row that opens a detail page). */
  found: (path: string) => void
  counts: CrawlResult['explored']
}

function tabNamed(page: Page, name: string): Locator {
  return page.getByRole('tab', { name, exact: true }).first()
}

/** The screen being explored opened afresh (writes held), on the tab being explored. */
async function reopen(x: ExploreContext): Promise<void> {
  await x.cap.navigate(x.page, `${x.app.origin}${x.app.base}${x.path}`, true)
  await x.cap.quiet(x.page, 400, 8000)
  if (x.tab && (await tabNamed(x.page, x.tab).getAttribute('aria-selected', { timeout: 1000 }).catch(() => null)) === 'false') {
    await tabNamed(x.page, x.tab).click({ timeout: 2000 }).catch(() => undefined)
    await x.cap.quiet(x.page, 400, 6000)
  }
}

/**
 * Back on the screen and tab being explored, with nothing open: a press that navigated, switched the tab or opened a
 * dialog that will not close is undone by opening the screen again.
 */
async function back(x: ExploreContext): Promise<void> {
  await closeOverlays(x.page)
  const now = pathOf(x.page.url(), x.app)
  const onTab = !x.tab || (await tabNamed(x.page, x.tab).getAttribute('aria-selected', { timeout: 1000 }).catch(() => null)) !== 'false'
  if (now === x.path && onTab && !(await overlayOpen(x.page))) return
  if (now && now !== x.path) x.found(now)
  await reopen(x)
}

const left = (x: ExploreContext) => Date.now() < x.end

/** The screen's filters: up to six other options of each of its first four selects, then back to the first choice. */
async function tryFilters(x: ExploreContext, scope: Locator): Promise<void> {
  for (const sel of (await scope.locator('select:visible').all()).slice(0, 4)) {
    if (!left(x) || (await submits(sel))) continue
    const orig = await sel.inputValue().catch(() => '')
    const values = await sel.locator('option:not([disabled])').evaluateAll((os) => os.map((o) => (o as HTMLOptionElement).value)).catch(() => [] as string[])
    for (const v of values.filter((v) => v !== orig).slice(0, 6)) {
      if (!left(x)) break
      await sel.selectOption(v, { timeout: 1500 }).catch(() => undefined)
      await x.cap.quiet(x.page, 350, 5000)
      x.counts.pressed++
    }
    await sel.selectOption(orig, { timeout: 1500 }).catch(() => undefined)
    await back(x)
  }
}

/** Chips, segmented filters and radios: each one pressed once (what it shows is recorded), then back. */
async function tryChips(x: ExploreContext, scope: Locator): Promise<void> {
  const chips = await scope.locator('button[aria-pressed]:visible, [role="radio"]:visible, label:has(input[type="radio"]):visible').all()
  for (const chip of chips.slice(0, 12)) {
    if (!left(x)) break
    const name = await nameOf(chip)
    if (!name || risky(name) || (await submits(chip, true))) continue
    await chip.click({ timeout: 1500 }).catch(() => undefined)
    await x.cap.quiet(x.page, 350, 5000)
    x.counts.pressed++
    await back(x)
  }
}

/**
 * The screen's buttons that open something (menus, dialogs, drawers; buttons that say they open a popup first):
 * pressed, a menu's harmless items tried one level deep, then closed with Escape.
 */
async function tryPopups(x: ExploreContext, scope: Locator): Promise<void> {
  const all = await scope
    .locator('button:visible:not([disabled]):not([role="tab"]):not([aria-pressed]):not([role="switch"]):not([role="radio"]), summary:visible')
    .all()
  const first: Locator[] = []
  const rest: Locator[] = []
  for (const b of all) ((await b.getAttribute('aria-haspopup').catch(() => null)) || (await b.getAttribute('aria-controls').catch(() => null)) ? first : rest).push(b)
  const done = new Set<string>()
  for (const b of [...first, ...rest]) {
    if (!left(x) || done.size >= 14) break
    const name = await nameOf(b)
    if (!name || done.has(name) || risky(name) || (await submits(b))) continue
    done.add(name)
    if (!(await b.isVisible().catch(() => false))) continue
    await b.click({ timeout: 1500 }).catch(() => undefined)
    await x.cap.quiet(x.page, 350, 5000)
    x.counts.pressed++
    if (pathOf(x.page.url(), x.app) !== x.path) {
      await back(x)
      continue
    }
    if (!(await overlayOpen(x.page))) continue
    x.counts.opened++
    const items = await x.page.locator('[role="menu"]:visible [role="menuitem"]:visible').all()
    for (const [i, item] of items.slice(0, 6).entries()) {
      if (!left(x)) break
      const itemName = await nameOf(item)
      if (!itemName || risky(itemName) || (await submits(item, true))) continue
      if (i > 0 || !(await item.isVisible().catch(() => false))) {
        // the menu closed after the previous item: open it again
        await closeOverlays(x.page)
        await b.click({ timeout: 1500 }).catch(() => undefined)
        await x.cap.quiet(x.page, 250, 3000)
      }
      await item.click({ timeout: 1500 }).catch(() => undefined)
      await x.cap.quiet(x.page, 350, 5000)
      x.counts.pressed++
      if (await overlayOpen(x.page)) x.counts.opened++
      await back(x)
    }
    await back(x)
  }
}

/**
 * Rows of the screen's clickable tables, one of each kind first (by the statuses they show), up to twelve: each opens a
 * drawer or a detail page whose own request the demo needs for that very row.
 */
async function tryRows(x: ExploreContext, scope: Locator): Promise<void> {
  const kinds = new Set<string>()
  const first: Locator[] = []
  const rest: Locator[] = []
  for (const row of (await scope.locator('tr[tabindex="0"]:visible, [role="row"][tabindex="0"]:visible').all()).slice(0, 60)) {
    const kind = await row
      .evaluate((r) => [...r.querySelectorAll('span.rounded-sm.h-5, [data-status], [data-tone]')].map((e) => (e.textContent ?? '').trim()).join('|'))
      .catch(() => null)
    if (kind === null) continue
    if (kinds.has(kind)) rest.push(row)
    else {
      kinds.add(kind)
      first.push(row)
    }
  }
  for (const row of [...first, ...rest].slice(0, 12)) {
    if (!left(x)) break
    await row.click({ timeout: 1500 }).catch(() => undefined)
    await x.cap.quiet(x.page, 350, 5000)
    x.counts.rows++
    await back(x)
  }
}

/**
 * Looks around one tab of a screen (`tab`, or its default one when null) with writes held: the screen is opened afresh
 * on that tab, then its rows get `budgetMs` and its filters, chips and popups another `budgetMs`. Writes stay held when
 * it returns (until the next screen opens). Screens it led to are handed to `found`.
 */
export async function explore(
  page: Page,
  cap: Capture,
  app: AppAt,
  path: string,
  tab: string | null,
  budgetMs: number,
  found: (path: string) => void,
  counts: CrawlResult['explored'],
): Promise<void> {
  const x: ExploreContext = { page, cap, app, path, tab, end: Date.now() + budgetMs, found, counts }
  cap.holding = true
  try {
    await reopen(x)
    // a tab that puts itself in the URL (?tab=parcels) is reopened by that URL; one that leads to another screen is that
    // screen's to explore (a screen that redirects, "/" to its home, is explored where it lands)
    const now = pathOf(page.url(), app)
    if (!now || (tab && now.split('?')[0] !== path.split('?')[0])) return
    x.path = now
    const main = page.locator('main').first()
    const scope = (await main.count()) ? main : page.locator('body')
    // rows first: a row's drawer is data the demo has for no other row
    await tryRows(x, scope)
    x.end = Date.now() + budgetMs
    await tryFilters(x, scope)
    await tryChips(x, scope)
    await tryPopups(x, scope)
    counts.screens++
  } finally {
    await closeOverlays(page).catch(() => undefined)
  }
}

/** How many of a screen's other tabs are explored besides its default one. */
const EXPLORED_TABS = 3

/** Walks the app breadth first (links, tabs and, on each new shape of screen, `explore`) and returns what it did. */
export async function crawl(page: Page, cap: Capture, opts: CrawlOptions): Promise<CrawlResult> {
  const ctx = page.context()
  const app: AppAt = { origin: opts.origin, base: opts.base ?? '' }
  const queue: QueuedLink[] = [...new Set(opts.seeds)].map((path) => ({ path, variant: '' }))
  const seen = new Set<string>(queue.map((q) => q.path))
  const visited: string[] = []
  const warnings: string[] = []
  const budget = new ShapeBudget(opts.perShape, opts.variantsPerShape ?? 8)
  const exploreBudget = new ShapeBudget(1, 2)
  const explored: CrawlResult['explored'] = { screens: 0, pressed: 0, opened: 0, rows: 0 }
  const stepMs = opts.stepMs ?? 45_000
  const exploreMs = opts.exploreMs ?? 0
  let ranOut = false
  let errors = 0
  const watch = (p: Page) => {
    p.setDefaultTimeout(5000)
    p.setDefaultNavigationTimeout(20_000)
    p.on('pageerror', () => {
      errors++
    })
    // a confirm() is answered no (nothing it asks for happens); "leave the page?" is answered yes, or the next screen
    // would never open (a form the walk touched asks it)
    p.on('dialog', (d) => void (d.type() === 'beforeunload' ? d.accept() : d.dismiss()).catch(() => undefined))
  }
  watch(page)
  // a press that opens a new tab (a payment page, a preview): closed at once, the walk stays in its own tab
  const strays = (p: Page) => {
    if (p !== page) void p.close().catch(() => undefined)
  }
  ctx.on('page', strays)
  const enqueue = (l: QueuedLink) => {
    if (seen.has(l.path) || !walkable(l.path) || opts.skip.some((re) => re.test(l.path))) return
    seen.add(l.path)
    queue.push(l)
  }

  const step = async (item: QueuedLink, doExplore: boolean) => {
    const { path } = item
    const href = `${app.base}${path}`
    const link = page.locator(`a[href="${href.replace(/"/g, '\\"')}"]`).first()
    // a link on the current screen navigates in the app (as a person would), unless writes are still held (the last
    // screen was explored) or this screen was found by pressing; anything else is a fresh load
    if (!cap.holding && !item.pressed && visited.length && (await link.count()) && (await link.isVisible().catch(() => false))) {
      await link.click({ timeout: 3000 }).catch(() => cap.navigate(page, `${app.origin}${href}`, false))
    } else {
      await cap.navigate(page, `${app.origin}${href}`, Boolean(item.pressed))
    }
    await cap.quiet(page)
    visited.push(path)
    const tabs: string[] = []
    for (const tab of (await page.locator('[role="tab"][aria-selected="false"]:visible').all()).slice(0, opts.tabs)) {
      const name = await nameOf(tab)
      await tab.click({ timeout: 2000 }).catch(() => undefined)
      await cap.quiet(page, 500, 6000)
      if (name) tabs.push(name)
    }
    for (const l of await linksOf(page, app)) enqueue(l)
    if (doExplore) {
      // the default tab, then a few of the others, each from a fresh load of the screen
      const pressedOn = (p: string) => enqueue({ path: p, variant: '', pressed: true })
      await explore(page, cap, app, path, null, exploreMs, pressedOn, explored)
      for (const tab of tabs.slice(0, EXPLORED_TABS)) await explore(page, cap, app, path, tab, exploreMs / 2, pressedOn, explored)
      for (const l of await linksOf(page, app)) enqueue(l)
    }
  }

  // a tab that hangs (a script in a loop, a screen that never settles) or stops navigating is closed and the walk goes on
  // in a fresh one
  const freshTab = async () => {
    cap.holding = true
    ctx.off('page', strays)
    await timeboxed(5000, page.close({ runBeforeUnload: false }).catch(() => undefined))
    page = await ctx.newPage()
    watch(page)
    ctx.on('page', strays)
  }
  let failures = 0
  let logged = 0
  while (queue.length && visited.length < opts.maxPages) {
    if (opts.deadline && Date.now() > opts.deadline) {
      ranOut = true
      warnings.push(`the walk’s time ran out after ${visited.length} screens; ${queue.length} more were queued`)
      opts.log(`  ! ${warnings.at(-1)}`)
      break
    }
    const item = queue.shift()!
    const { path, variant } = item
    if (opts.skip.some((re) => re.test(path))) continue
    const shape = shapeOf(path)
    if (!budget.admit(shape, variant)) continue
    const doExplore = exploreMs > 0 && exploreBudget.admit(shape, variant)
    // the default tab's two parts, half as long for each further tab, and the reloads between them
    const ms = stepMs + (doExplore ? (2 + EXPLORED_TABS) * exploreMs + 30_000 : 0)
    const r = await settled(ms, step(item, doExplore))
    const problem = r.kind === 'timedOut' ? `no answer within ${Math.round(ms / 1000)} s, given up` : r.kind === 'failed' ? firstLine(r.error) : ''
    if (problem) {
      warnings.push(`${path}: ${problem}`)
      opts.log(`  ! ${path}: ${problem}`)
      failures++
      if (r.kind === 'timedOut' || failures >= 3) {
        await freshTab()
        failures = 0
      }
    } else {
      failures = 0
    }
    if (visited.length % 25 === 0 && visited.length > logged) {
      logged = visited.length
      opts.log(`  … ${visited.length} screens, ${cap.responses.size} answers`)
    }
  }
  ctx.off('page', strays)
  if (errors) opts.log(`  (${errors} page errors seen while walking)`)
  return { visited, warnings, ranOut, explored, page }
}
