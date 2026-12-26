import { existsSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { chromium, type Browser } from 'playwright'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { fixtureKey, writeKey } from '../../src/fixtures.ts'
import { crawl } from './crawl.ts'
import { Capture, outsideBlocker } from './capture'

// The walk's guard and blocker in a real Chromium (Playwright's own, when it is installed: `npx playwright install
// chromium`): a held write never reaches the server and is never recorded, a quote goes through and is kept under its
// body, nothing reaches another host, and the browser cache stays on (nothing is intercepted).
const installed = (() => {
  try {
    return existsSync(chromium.executablePath())
  } catch {
    return false
  }
})()

// A screen with two tabs (the second one's rows only show on it), a button that opens a dialog and saves a draft a
// moment later (a debounced write), and one whose name says it would change something.
const SCREEN = `<!doctype html><title>screen</title><main>
<div role="tablist"><button role="tab" aria-selected="true">Orders</button><button role="tab" aria-selected="false">Returns</button></div>
<table data-panel="Orders"><tr tabindex="0" data-id="o1"><td>o1</td></tr><tr tabindex="0" data-id="o2"><td>o2</td></tr></table>
<table data-panel="Returns" hidden><tr tabindex="0" data-id="r1"><td>r1</td></tr></table>
<button type="button" aria-haspopup="dialog" id="details">Details</button><button type="button" id="archive">Archive all</button>
<dialog id="d"><p>details</p></dialog></main>
<script>
for (const t of document.querySelectorAll('[role=tab]')) t.onclick = () => {
  for (const o of document.querySelectorAll('[role=tab]')) o.setAttribute('aria-selected', String(o === t))
  for (const p of document.querySelectorAll('[data-panel]')) p.hidden = p.dataset.panel !== t.textContent
}
for (const r of document.querySelectorAll('tr')) r.onclick = () => fetch('/v1/rows/' + r.dataset.id)
document.getElementById('details').onclick = () => {
  document.getElementById('d').showModal()
  setTimeout(() => fetch('/v1/notes/draft', { method: 'POST', body: '{}' }), 2500)
}
document.getElementById('archive').onclick = () => fetch('/v1/orders/archive', { method: 'POST', body: '{}' })
</script>`

describe.skipIf(!installed)('the walk in a browser', () => {
  const hits: string[] = []
  let server: Server
  let origin = ''
  let browser: Browser

  beforeAll(async () => {
    server = createServer((req, res) => {
      hits.push(`${req.method} ${req.url}`)
      let body = ''
      req.on('data', (c: Buffer) => (body += c.toString('utf8')))
      req.on('end', () => {
        if (req.url === '/app.js') {
          res.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': 'max-age=3600' })
          return res.end('window.loaded = true')
        }
        if (req.url === '/screen') {
          res.writeHead(200, { 'content-type': 'text/html', 'cache-control': 'no-cache' })
          return res.end(SCREEN)
        }
        if (req.url?.startsWith('/v1/')) {
          res.writeHead(200, { 'content-type': 'application/json' })
          return res.end(JSON.stringify({ path: req.url, body }))
        }
        res.writeHead(200, { 'content-type': 'text/html', 'cache-control': 'no-cache' })
        res.end('<!doctype html><title>walk</title><script src="/app.js"></script><main>screen</main>')
      })
    })
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()))
    origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
    browser = await chromium.launch({ headless: true })
  }, 60_000)

  afterAll(async () => {
    await browser?.close()
    await new Promise<void>((resolve) => server?.close(() => resolve()))
  })

  it('holds writes while holding, lets quotes through, keeps everything on this machine and the cache on', async () => {
    const blocker = await outsideBlocker()
    const ctx = await browser.newContext({ proxy: blocker.proxy })
    try {
      const cap = new Capture(origin)
      await cap.attach(ctx)
      const page = await ctx.newPage()
      const post = (path: string, body: unknown) =>
        page.evaluate(
          async ([p, b]) => {
            const res = await fetch(p, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(b) })
            return { status: res.status, held: res.headers.get('x-owletly-walk-held') }
          },
          [path, body] as const,
        )

      await cap.navigate(page, `${origin}/`, false)
      expect(cap.holding).toBe(false)
      // a screen's own write passes and is recorded, as a visit makes it
      expect(await post('/v1/edu/lessons/abc/start', { from: 'visit' })).toEqual({ status: 200, held: null })
      await cap.quiet(page, 200, 3000)
      expect(cap.responses.has(fixtureKey('POST', '/v1/edu/lessons/abc/start'))).toBe(true)

      // pressing: the same write is held in the page, never sent, never recorded
      cap.holding = true
      const before = hits.length
      expect(await post('/v1/crm/contacts/1/archive', {})).toEqual({ status: 202, held: '1' })
      // a quote only reads: it goes through and is kept under its body
      expect(await post('/v1/billing/quote', { tiers: ['erp'], interval: 'year' })).toEqual({ status: 200, held: null })
      await cap.quiet(page, 200, 3000)
      expect(hits.slice(before)).toEqual(['POST /v1/billing/quote'])
      expect(cap.responses.has(fixtureKey('POST', '/v1/crm/contacts/1/archive'))).toBe(false)
      expect(cap.held.get('POST /v1/crm/contacts/1/archive')).toBe(1)
      expect(cap.responses.has(writeKey('POST', '/v1/billing/quote', '', '{"interval":"year","tiers":["erp"]}'))).toBe(true)

      // another host: refused by the blocker, never reached
      const outside = await page.evaluate(() =>
        fetch('http://cdn.example.test/sdk.js', { mode: 'no-cors' }).then(
          () => 'answered',
          () => 'failed',
        ),
      )
      expect(['answered', 'failed']).toContain(outside)
      expect(blocker.refused.get('cdn.example.test')).toBe(1)

      // the next screen: the cached script is not asked for again (routing would have switched the cache off)
      await cap.navigate(page, `${origin}/?again=1`, false)
      expect(hits.filter((h) => h === 'GET /app.js')).toHaveLength(1)
      expect(await page.evaluate(() => (window as unknown as { loaded?: boolean }).loaded)).toBe(true)
    } finally {
      await ctx.close()
      await blocker.close()
    }
  }, 60_000)

  it('looks around every tab of a screen with writes held, also after it moved on', async () => {
    const blocker = await outsideBlocker()
    const ctx = await browser.newContext({ proxy: blocker.proxy })
    try {
      const cap = new Capture(origin)
      await cap.attach(ctx)
      const before = hits.length
      const walk = await crawl(await ctx.newPage(), cap, {
        origin,
        seeds: ['/screen'],
        skip: [],
        maxPages: 1,
        perShape: 1,
        tabs: 4,
        exploreMs: 3000,
        log: () => undefined,
      })
      expect(walk.visited).toEqual(['/screen'])
      // the rows of both tabs, the second one's only reachable on its own tab
      const asked = hits.slice(before)
      for (const row of ['o1', 'o2', 'r1']) expect(asked).toContain(`GET /v1/rows/${row}`)
      expect(cap.responses.has(fixtureKey('GET', '/v1/rows/r1'))).toBe(true)
      expect(walk.explored.rows).toBeGreaterThanOrEqual(3)
      expect(walk.explored.opened).toBeGreaterThanOrEqual(1)
      // the draft saved after the dialog: held, even when it comes after the walk moved on; "Archive all" never pressed
      await new Promise((r) => setTimeout(r, 3000))
      expect(cap.holding).toBe(true)
      expect(cap.held.get('POST /v1/notes/draft')).toBeGreaterThanOrEqual(1)
      expect(hits.slice(before).filter((h) => h.startsWith('POST'))).toEqual([])
      expect(cap.held.has('POST /v1/orders/archive')).toBe(false)
    } finally {
      await ctx.close()
      await blocker.close()
    }
  }, 60_000)
})
