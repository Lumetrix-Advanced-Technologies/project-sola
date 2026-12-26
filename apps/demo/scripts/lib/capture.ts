// The crawl's guards and capture (crawl.ts): which writes the walk may send or press, the guard that holds the others
// back, the capture of every API answer keyed as the mock layer looks it up, and the time boxes.
import { createServer, type AddressInfo, type Socket } from 'node:net'
import type { BrowserContext, Page, Request as PlaywrightRequest } from 'playwright'
import { WRITE_METHODS, bodyHash, fixtureKey, isApiPath, writeKey, type RecordedResponse } from '../../src/fixtures.ts'

/**
 * Writes that change nothing (they price or preview a choice): the console's plan and module quotes, a segment's
 * preview, a broadcast's audience count, a new order's quote, the checkout's quote, the live-comment parser and
 * shield's what-if score. The agent's sandbox is not one of them: it runs a real turn, and every visitor's sandbox
 * body differs. ops' read-type actions are below (OPS_READ_ACTION): their body decides.
 */
const READ_ONLY_WRITES: readonly RegExp[] = [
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
interface SentWrite {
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
interface KeyScrubber {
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

type Settled<T> = { kind: 'done'; value: T } | { kind: 'failed'; error: Error } | { kind: 'timedOut' }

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
