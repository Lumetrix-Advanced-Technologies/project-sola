// @vitest-environment node
import { existsSync, readFileSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright'
import ts from 'typescript'
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import type * as Db from './db'

// The till's durable store (indexedDbStore) in a real Chromium, Playwright's own when it is installed (`npx playwright
// install chromium`), like the demo's walk test: jsdom has no IndexedDB, and the memory store's update is atomic by
// construction, so only a browser shows that the provisional sequence, the device tag and the taken-stock ledger
// (all through update) never lose a write or repeat a value, within a tab and across the tabs of one till.
const installed = (() => {
  try {
    return existsSync(chromium.executablePath())
  } catch {
    return false
  }
})()

/** db.ts as the browser runs it (it imports nothing, so transpiling is all the bundling it needs). */
const DB_JS = ts.transpileModule(readFileSync(new URL('./db.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText

const PAGE = `<!doctype html><meta charset="utf-8"><title>pos db</title>
<script type="module">import * as db from '/db.js'; window.posDb = db; window.ready = true</script>`

type Win = { posDb: typeof Db }

describe.skipIf(!installed)('the till store in IndexedDB (B4, D-1680)', () => {
  let server: Server
  let origin = ''
  let browser: Browser
  let context: BrowserContext

  beforeAll(async () => {
    server = createServer((req, res) => {
      if (req.url === '/db.js') {
        res.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': 'no-store' })
        return res.end(DB_JS)
      }
      res.writeHead(200, { 'content-type': 'text/html', 'cache-control': 'no-store' })
      res.end(PAGE)
    })
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()))
    origin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`
    browser = await chromium.launch({ headless: true })
  }, 60_000)

  afterAll(async () => {
    await browser?.close()
    await new Promise<void>((resolve) => server?.close(() => resolve()))
  })

  // a fresh profile per test: nothing one test stored is seen by the next
  beforeEach(async () => {
    await context?.close()
    context = await browser.newContext()
  })

  async function tab(): Promise<Page> {
    const page = await context.newPage()
    await page.goto(`${origin}/`)
    await page.waitForFunction(() => (window as unknown as { ready?: boolean }).ready === true)
    return page
  }

  it('keeps the tables: get, put, putMany, list and clear by prefix in key order, delete, values cloned, and across a reload', async () => {
    const page = await tab()
    const got = await page.evaluate(async () => {
      const { indexedDbStore, queueKey } = (window as unknown as Win).posDb
      const s = await indexedDbStore('owletly-pos-test')
      const reg = { id: 'r1', code: 'MIR-1' }
      await s.put('kv', 'r1:register', reg)
      reg.code = 'changed after the put'
      await s.putMany('catalogue', [
        ['r1:pnj', { name: 'Eid Panjabi' }],
        ['r1:cap', { name: 'Tupi cap' }],
        ['r10:cap', { name: 'another register' }],
        ['r2:cap', { name: 'another register' }],
      ])
      // sequence 10 before 9: the zero-padded key keeps replay order
      await s.put('queue', queueKey('r1', 10), { seq: 10 })
      await s.put('queue', queueKey('r1', 9), { seq: 9 })
      const out = {
        durable: s.durable,
        register: await s.get('kv', 'r1:register'),
        missing: await s.get('kv', 'r1:nothing'),
        catalogue: (await s.list<{ name: string }>('catalogue', 'r1:')).map(([k]) => k),
        queue: (await s.list<{ seq: number }>('queue', 'r1:')).map(([, v]) => v.seq),
        afterDelete: [] as string[],
        afterClear: [] as string[],
      }
      await s.delete('catalogue', 'r1:cap')
      out.afterDelete = (await s.list('catalogue', 'r1')).map(([k]) => k)
      await s.clear('catalogue', 'r1:')
      out.afterClear = (await s.list('catalogue', '')).map(([k]) => k)
      return out
    })
    expect(got).toEqual({
      durable: true,
      register: { id: 'r1', code: 'MIR-1' },
      missing: undefined,
      catalogue: ['r1:cap', 'r1:pnj'], // r1: only, not r10:
      queue: [9, 10],
      afterDelete: ['r10:cap', 'r1:pnj'], // a bare 'r1' prefix takes r10 too, in code-unit order
      afterClear: ['r10:cap', 'r2:cap'],
    })

    await page.reload()
    await page.waitForFunction(() => (window as unknown as { ready?: boolean }).ready === true)
    const kept = await page.evaluate(async () => {
      const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
      return [await s.get('kv', 'r1:register'), (await s.list('queue', 'r1:')).length]
    })
    expect(kept).toEqual([{ id: 'r1', code: 'MIR-1' }, 2])
  })

  it('update is one read-modify-write: concurrent updates in one tab and in two tabs never lose a write or repeat a value', async () => {
    const [a, b] = [await tab(), await tab()]
    const bump = (page: Page) =>
      page.evaluate(async () => {
        const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
        // what enqueue does for each sale: the next provisional sequence number of the register
        return Promise.all(Array.from({ length: 30 }, () => s.update<number>('kv', 'r1:seq', (cur) => (cur ?? 0) + 1)))
      })
    const [fromA, fromB] = await Promise.all([bump(a), bump(b)])
    expect([...fromA, ...fromB].sort((x, y) => x - y)).toEqual(Array.from({ length: 60 }, (_, i) => i + 1))
    // and the ledger: appends from both tabs all land
    const ledger = (page: Page, tag: string) =>
      page.evaluate(async (tag) => {
        const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
        await Promise.all(Array.from({ length: 20 }, (_, i) => s.update<string[]>('kv', 'r1:taken', (cur) => [...(cur ?? []), `${tag}${i}`])))
        return s.get<string[]>('kv', 'r1:taken')
      }, tag)
    await Promise.all([ledger(a, 'a'), ledger(b, 'b')])
    const final = await a.evaluate(async () => {
      const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
      return [await s.get<number>('kv', 'r1:seq'), (await s.get<string[]>('kv', 'r1:taken'))!.length]
    })
    expect(final).toEqual([60, 40])

    // the same increments as a get and then a put (what update replaces) lose writes: the test can tell the two apart
    const naive = await a.evaluate(async () => {
      const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
      await Promise.all(
        Array.from({ length: 30 }, async () => {
          const cur = (await s.get<number>('kv', 'r1:naive')) ?? 0
          await s.put('kv', 'r1:naive', cur + 1)
        }),
      )
      return s.get<number>('kv', 'r1:naive')
    })
    expect(naive).toBeLessThan(30)
  })

  it('an update whose change throws writes nothing and leaves the store usable', async () => {
    const page = await tab()
    const got = await page.evaluate(async () => {
      const s = await (window as unknown as Win).posDb.indexedDbStore('owletly-pos-test')
      await s.put('kv', 'r1:seq', 7)
      let error = ''
      try {
        await s.update<number>('kv', 'r1:seq', () => {
          throw new Error('no number for this sale')
        })
      } catch (err) {
        error = (err as Error).message
      }
      const after = await s.get<number>('kv', 'r1:seq')
      const next = await s.update<number>('kv', 'r1:seq', (cur) => (cur ?? 0) + 1)
      return { error, after, next }
    })
    expect(got).toEqual({ error: 'no number for this sale', after: 7, next: 8 })
  })
})
