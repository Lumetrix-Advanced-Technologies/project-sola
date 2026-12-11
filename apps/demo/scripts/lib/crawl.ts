/**
 * The recorder's browser half (kb/runbooks/demo.md §4): Playwright walks an app the way a person would (every screen in
 * its route table, then every in-app link it finds, up to a per-screen-shape limit, and each tab on a screen) while
 * every owletly-core API answer the page receives is captured, keyed as the mock layer looks it up (fixtureKey).
 * Navigation only: the walk never submits a form or presses a button other than a tab.
 */
import type { BrowserContext, Page, Request } from 'playwright'
import { WRITE_METHODS, fixtureKey, isApiPath, type RecordedResponse } from '../../src/fixtures.ts'

export class Capture {
  readonly responses = new Map<string, RecordedResponse>()
  private inflight = 0
  private lastActivity = Date.now()
  private readonly origin: string
  private readonly skip: (pathname: string) => boolean

  constructor(origin: string, skip: (pathname: string) => boolean = () => false) {
    this.origin = origin
    this.skip = skip
  }

  private api(req: Request): URL | null {
    const u = new URL(req.url())
    return u.origin === this.origin && isApiPath(u.pathname) && !this.skip(u.pathname) ? u : null
  }

  attach(ctx: BrowserContext): void {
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
        const type = (res.headers()['content-type'] ?? '').split(';')[0]!.trim().toLowerCase()
        if (res.status() === 304 || type.includes('event-stream')) return
        let body: unknown
        if (res.status() === 204) body = null
        else {
          const buf = await res.body()
          const text = buf.toString('utf8')
          if (type.includes('json')) body = text ? (JSON.parse(text) as unknown) : null
          else if (type.startsWith('text/') || type === '') body = text
          else return // binary downloads (PDF, CSV exports, images) stay out of the demo
        }
        this.put(fixtureKey(req.method(), u.pathname, u.search), { status: res.status(), type: type || 'application/json', body })
      } catch {
        /* the page navigated away before the body was read */
      } finally {
        this.inflight = Math.max(0, this.inflight - 1)
        this.lastActivity = Date.now()
      }
    })
  }

  /**
   * A read keeps its first answer (the screen as it first appeared), a write its last one (the checkout's last quote
   * is the one with the delivery district in it); a success always replaces an error for the same key.
   */
  put(key: string, rec: RecordedResponse): void {
    const had = this.responses.get(key)
    const write = WRITE_METHODS.has(key.slice(0, key.indexOf(' ')))
    if (!had || (had.status >= 400 && rec.status < 400) || (write && rec.status < 400)) this.responses.set(key, rec)
  }

  /** Resolves once no API request has been in flight for `idleMs` (or after `maxMs`). */
  async quiet(page: Page, idleMs = 700, maxMs = 12_000): Promise<void> {
    const until = Date.now() + maxMs
    await page.waitForTimeout(150)
    while (Date.now() < until) {
      if (this.inflight === 0 && Date.now() - this.lastActivity >= idleMs) return
      await page.waitForTimeout(100)
    }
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

export interface CrawlOptions {
  /** The app's origin (the Vite dev server). */
  origin: string
  /** Paths to visit first (the route table's static screens). */
  seeds: string[]
  /** Never visit these (sign-in, sign-out, consent). */
  skip: RegExp[]
  maxPages: number
  /** Most screens of one shape (detail pages: how many orders, contacts, … are walked). */
  perShape: number
  /** Most tabs clicked per screen. */
  tabs: number
  log: (line: string) => void
}

/** Same-origin in-app links of the current page, as path + query. */
async function linksOf(page: Page, origin: string): Promise<string[]> {
  const hrefs = await page.$$eval('a[href]:not([download]):not([target="_blank"])', (as) => as.map((a) => (a as HTMLAnchorElement).href))
  const out: string[] = []
  for (const h of hrefs) {
    try {
      const u = new URL(h)
      if (u.origin !== origin || isApiPath(u.pathname) || /\.[a-z0-9]{2,4}$/i.test(u.pathname)) continue
      out.push(`${u.pathname}${u.search}`)
    } catch {
      /* not a URL */
    }
  }
  return out
}

/** Walks the app breadth first and returns the screens visited. */
export async function crawl(page: Page, cap: Capture, opts: CrawlOptions): Promise<string[]> {
  const queue = [...new Set(opts.seeds)]
  const seen = new Set<string>(queue)
  const visited: string[] = []
  const shapes = new Map<string, number>()
  let errors = 0
  page.on('pageerror', () => {
    errors++
  })
  while (queue.length && visited.length < opts.maxPages) {
    const path = queue.shift()!
    if (opts.skip.some((re) => re.test(path))) continue
    const shape = shapeOf(path)
    const n = shapes.get(shape) ?? 0
    if (n >= opts.perShape) continue
    shapes.set(shape, n + 1)
    try {
      // a link on the current screen navigates in the app (as a person would); anything else is a fresh load
      const link = page.locator(`a[href="${path.replace(/"/g, '\\"')}"]`).first()
      if (visited.length && (await link.count()) && (await link.isVisible().catch(() => false))) {
        await link.click({ timeout: 3000 }).catch(() => page.goto(`${opts.origin}${path}`, { waitUntil: 'domcontentloaded' }))
      } else {
        await page.goto(`${opts.origin}${path}`, { waitUntil: 'domcontentloaded' })
      }
      await cap.quiet(page)
      visited.push(path)
      for (const tab of (await page.locator('[role="tab"][aria-selected="false"]:visible').all()).slice(0, opts.tabs)) {
        await tab.click({ timeout: 2000 }).catch(() => undefined)
        await cap.quiet(page, 500, 6000)
      }
      for (const l of await linksOf(page, opts.origin)) {
        if (!seen.has(l)) {
          seen.add(l)
          queue.push(l)
        }
      }
      if (visited.length % 25 === 0) opts.log(`  … ${visited.length} screens, ${cap.responses.size} answers`)
    } catch (err) {
      opts.log(`  ! ${path}: ${(err as Error).message.split('\n')[0]}`)
    }
  }
  if (errors) opts.log(`  (${errors} page errors seen while walking)`)
  return visited
}
