/**
 * npm run demo:record: records the demo's fixtures (apps/demo/fixtures/<app>.json) from a scratch stack
 * (kb/runbooks/demo.md §5).
 *
 *   1. a throwaway database (owletly_demo_rec) on the dev Postgres, migrated and loaded with the dev seed: the
 *      "Dhaka Threads" shop with orders, conversations, simulator channel connections, billing on a plan and owlEDU;
 *   2. owletly-core on :8099 in simulator mode, with its own Redis index (13), the in-process event bus, random secrets
 *      and an empty knowledge base, first talking to a scratch owletly-brain (:8098) whose only model is the brain's
 *      fake model server (:8097, no model);
 *   3. sample activity through the API and the simulators (lib/scenes.ts): customer conversations charged as an
 *      auto-reply and as AI chats, token packs bought (one declined first) and one refunded; then the scratch brain is
 *      stopped and owletly-core restarted on the heuristic brain; Vite dev servers of the console, ops and checkout;
 *   4. Playwright (its own browser, a fresh context per app) walks every screen of the console as the shop owner and of
 *      ops as the platform operator, then opens the shop's payment links in the checkout; every API answer is captured;
 *   5. the answers are scrubbed (src/scrub.ts) and audited: a fixture with anything private left is not written;
 *   6. the stack is taken down: processes stopped, the database dropped, the Redis index flushed.
 *
 * Needs the dev infrastructure (`make up`), Go (or OWLETLY_DEMO_BIN_DIR with prebuilt owletly + owletly-core),
 * Playwright's Chromium (`npx playwright install chromium` once) and the brain's virtualenv for the AI chat examples
 * (`make -C services/brain venv` once; without it they are skipped). Options:
 *   --only=console,ops,checkout   record these apps only (the other fixture files stay as they are)
 *   --max-pages=N                 screens walked per app (default 500)
 *   --keep                        leave the stack running after recording (Ctrl-C takes it down)
 * Environment: OWLETLY_DEMO_DB (owletly_demo_rec), OWLETLY_DEMO_REDIS_DB (13), OWLETLY_DEMO_CORE_PORT (8099),
 * OWLETLY_DEMO_PORTS (5291,5292,5293), OWLETLY_DEMO_BRAIN_PORTS (8098,8097: the scratch brain, its fake model server),
 * OWLETLY_DEMO_BRAIN_PYTHON (the brain's virtualenv python), OWLETLY_DEMO_BIN_DIR, OWLETLY_DEMO_BROWSER (a
 * Chrome/Chromium executable).
 */
import { mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { hostname, userInfo } from 'node:os'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import { chromium, type Browser, type Page } from 'playwright'
import { DEMO_APPS, countByKind, fixtureKey, type DemoApp, type DemoClaims, type FixtureFile, type RecordedResponse } from '../src/fixtures.ts'
import { Scrubber, audit } from '../src/scrub.ts'
import { Capture, crawl } from './lib/crawl.ts'
import { conversations, tokenPacks } from './lib/scenes.ts'
import { ROOT, Stack, type AppName } from './lib/stack.ts'

const { values: args } = parseArgs({
  options: {
    only: { type: 'string' },
    'max-pages': { type: 'string' },
    keep: { type: 'boolean', default: false },
  },
})

const log = (line: string) => console.log(`[demo:record] ${line}`)
const FIXTURES = join(import.meta.dirname, '../fixtures')
const apps = (args.only ? args.only.split(',').map((s) => s.trim()) : [...DEMO_APPS]) as DemoApp[]
for (const a of apps) if (!DEMO_APPS.includes(a)) throw new Error(`--only: unknown app ${a}`)
// 500: the console's walk reaches every screen the seed and the sample activity give it (400 left owlEDU lessons and
// ledger drill-downs out once the sample conversations and packs were added)
const maxPages = Number(args['max-pages'] ?? 500)
const [cPort, oPort, kPort] = (process.env.OWLETLY_DEMO_PORTS ?? '5291,5292,5293').split(',').map(Number)
const [bPort, mPort] = (process.env.OWLETLY_DEMO_BRAIN_PORTS ?? '8098,8097').split(',').map(Number)

const DEMO_OWNER = 'owner@dhakathreads.test'
const DEMO_OPERATOR = 'ops@owletly.local'

/** Static screens of a route table: `path: '…'` entries without parameters. */
function staticPaths(files: string[]): string[] {
  const out = new Set<string>(['/'])
  for (const f of files) {
    for (const m of readFileSync(f, 'utf8').matchAll(/path:\s*'([^']+)'/g)) {
      const p = m[1]!
      if (p.includes(':') || p.includes('*')) continue
      out.add(p.startsWith('/') ? p : `/${p}`)
    }
  }
  return [...out]
}

function consoleSeeds(): string[] {
  const mods = join(ROOT, 'apps/console/src/modules')
  const files = readdirSync(mods, { withFileTypes: true })
    .filter((d) => d.isDirectory())
    .map((d) => join(mods, d.name, 'routes.tsx'))
    .filter((f) => {
      try {
        readFileSync(f)
        return true
      } catch {
        return false
      }
    })
  return [...staticPaths([join(ROOT, 'apps/console/src/app/router.tsx'), ...files]), '/settings']
}

function opsSeeds(): string[] {
  // the revenue page's reporting-currency switch (AUD by default): every currency it offers
  return [...staticPaths([join(ROOT, 'apps/ops/src/app/router.tsx')]), '/revenue?currency=USD', '/revenue?currency=BDT']
}

interface Login {
  token: string
  claims: DemoClaims
  response: RecordedResponse
}

async function login(core: string, email: string, password: string): Promise<Login> {
  const res = await fetch(`${core}/public/v1/identity/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify({ email, password }),
  })
  const body = (await res.json()) as { access_token?: string; mfa_required?: boolean }
  if (!res.ok || !body.access_token) throw new Error(`sign-in as ${email} failed (${res.status}${body.mfa_required ? ', two-step login' : ''})`)
  const payload = JSON.parse(Buffer.from(body.access_token.split('.')[1]!, 'base64url').toString('utf8')) as DemoClaims & Record<string, unknown>
  const claims: DemoClaims = { sub: payload.sub }
  if (payload.tid) claims.tid = payload.tid
  if (payload.roles) claims.roles = payload.roles
  if (payload.pa) claims.pa = true
  if (payload.name) claims.name = payload.name
  return { token: body.access_token, claims, response: { status: res.status, type: 'application/json', body } }
}

interface PublicLink {
  path: string
  kind?: string
  state?: string
}

/** The shop's public links in the console's recording (checkout links, try-on share links, game links), open ones first. */
function publicLinks(bodies: unknown[], origin: string): PublicLink[] {
  const out = new Map<string, PublicLink>()
  const visit = (v: unknown) => {
    if (Array.isArray(v)) return v.forEach(visit)
    if (!v || typeof v !== 'object') return
    const o = v as Record<string, unknown>
    if (typeof o.url === 'string' && o.url.startsWith(origin)) {
      const path = o.url.slice(origin.length)
      if (/^\/(?:o|try|play)\/[A-Za-z0-9_-]{4,256}$/.test(path) && !out.has(path)) {
        out.set(path, { path, kind: typeof o.kind === 'string' ? o.kind : undefined, state: typeof o.state === 'string' ? o.state : undefined })
      }
    }
    Object.values(o).forEach(visit)
  }
  bodies.forEach(visit)
  const rank = (l: PublicLink) => (l.state === 'open' || l.state === 'active' ? 0 : 1)
  return [...out.values()].sort((a, b) => rank(a) - rank(b))
}

/** Fills in the checkout form as a shopper would and places the order (cash on delivery when offered). */
async function placeOrder(page: Page, cap: Capture, url: string): Promise<void> {
  await page.goto(url, { waitUntil: 'domcontentloaded' })
  await cap.quiet(page, 900, 15_000)
  for (const sel of await page.locator('select[name^="variant-"]').all()) {
    const values = await sel.locator('option').evaluateAll((os) => os.map((o) => (o as HTMLOptionElement).value).filter(Boolean))
    if (values[0]) await sel.selectOption(values[0])
  }
  await page.locator('input[name="name"]').fill('Sadia Rahman')
  await page.locator('input[name="phone"]').fill('01811000000')
  const saved = page.locator('input[name="addressMode"][value="new"], input[name="addressMode"]').last()
  if (await saved.count()) await saved.check({ force: true }).catch(() => undefined)
  const district = page.locator('select[name="district"]')
  if (await district.count()) await district.selectOption({ label: 'Dhaka' })
  await cap.quiet(page, 700, 8000)
  if (await page.locator('input[name="area"]').count()) await page.locator('input[name="area"]').first().fill('Dhanmondi')
  if (await page.locator('textarea[name="line1"]').count()) await page.locator('textarea[name="line1"]').fill('House 12, Road 5')
  await cap.quiet(page, 700, 8000)
  const cod = page.getByRole('radio', { name: /cash on delivery/i })
  if (await cod.count()) await cod.first().check({ force: true }).catch(() => undefined)
  await cap.quiet(page, 700, 8000)
  const before = page.url()
  await page.locator('button[type="submit"]:visible').first().click()
  await page.waitForURL((u) => u.toString() !== before, { timeout: 15_000 }).catch(() => undefined)
  await cap.quiet(page, 900, 15_000)
  // the order's status page opened fresh (a reload, the shopper's link from a chat) asks for more than the hand-over did
  if (page.url() !== before) {
    await page.reload({ waitUntil: 'domcontentloaded' })
    await cap.quiet(page, 900, 15_000)
  }
}

/** One answer per line: a fixture file diffs readably when it is recorded again. */
function serialise(f: FixtureFile): string {
  const { responses, ...head } = f
  const lines = Object.entries(responses).map(([k, v]) => `    ${JSON.stringify(k)}: ${JSON.stringify(v)}`)
  const top = JSON.stringify(head, null, 2).replace(/\n}$/, '')
  return `${top},\n  "responses": {\n${lines.join(',\n')}\n  }\n}\n`
}

async function launch(): Promise<Browser> {
  const executablePath = process.env.OWLETLY_DEMO_BROWSER || undefined
  try {
    return await chromium.launch({ headless: true, executablePath })
  } catch (err) {
    throw new Error(`Playwright could not start Chromium: run \`npx playwright install chromium\` once, or set OWLETLY_DEMO_BROWSER. (${(err as Error).message.split('\n')[0]})`, {
      cause: err,
    })
  }
}

async function main(): Promise<void> {
  const stack = new Stack({
    db: process.env.OWLETLY_DEMO_DB ?? 'owletly_demo_rec',
    redisDb: Number(process.env.OWLETLY_DEMO_REDIS_DB ?? 13),
    corePort: Number(process.env.OWLETLY_DEMO_CORE_PORT ?? 8099),
    ports: { console: cPort ?? 5291, ops: oPort ?? 5292, checkout: kPort ?? 5293 },
    brainPorts: { brain: bPort ?? 8098, model: mPort ?? 8097 },
    binDir: process.env.OWLETLY_DEMO_BIN_DIR || undefined,
    log,
  })
  let stopping: Promise<void> | null = null
  const stop = () => (stopping ??= stack.stop())
  const onSignal = () => {
    log('interrupted: taking the scratch stack down …')
    void stop().finally(() => process.exit(130))
  }
  process.once('SIGINT', onSignal)
  process.once('SIGTERM', onSignal)

  let browser: Browser | undefined
  try {
    await stack.preflight()
    mkdirSync(join(stack.tmp, 'kb'), { recursive: true })
    writeFileSync(
      join(stack.tmp, 'kb', 'README.md'),
      '# Owletly knowledge base\n\nThe team’s knowledge base (architecture, decisions, runbooks) is not part of the demo.\n',
    )
    stack.binaries()
    stack.database()
    const ai = await stack.startBrain()
    await stack.startCore()
    const owner = await login(stack.coreUrl, DEMO_OWNER, stack.secrets.seedPassword)
    const operator = await login(stack.coreUrl, DEMO_OPERATOR, stack.secrets.seedPassword)
    // sample activity the seed does not have (lib/scenes.ts), through the API and the simulators
    const scene = { core: stack.coreUrl, owner: owner.token, operator: operator.token, tenantId: owner.claims.tid ?? '', ai, log }
    log('adding sample conversations (auto-reply, AI chat) …')
    for (const line of await conversations(scene)) log(`  ${line}`)
    log('buying token packs on the payment simulator …')
    for (const line of await tokenPacks(scene)) log(`  ${line}`)
    if (stack.brainRunning) {
      // the walk runs on the heuristic brain, as before: ops never shows the scratch brain or its fake model as the brain
      await stack.stopBrain()
      await stack.restartCore()
    }
    // the owner's public links, in the order the console lists them: they number the demo's link tokens (demo-link-1, …),
    // so a recording of some apps only keeps the numbers the others use
    const lists = await Promise.all(
      ['/v1/checkout/links?limit=100', '/v1/try/share-links?limit=50'].map((p) =>
        fetch(`${stack.coreUrl}${p}`, { headers: { Authorization: `Bearer ${owner.token}`, Accept: 'application/json' } })
          .then((r) => (r.ok ? (r.json() as Promise<unknown>) : null))
          .catch(() => null),
      ),
    )
    const needed: AppName[] = [...apps]
    for (const a of needed) await stack.startVite(a)

    browser = await launch()
    const raw = new Map<DemoApp, Map<string, RecordedResponse>>()
    const loginKey = fixtureKey('POST', '/public/v1/identity/auth/login')

    for (const app of ['console', 'ops'] as const) {
      if (!needed.includes(app)) continue
      const who = app === 'console' ? owner : operator
      const origin = stack.appUrl(app)
      const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'en-US', timezoneId: 'Asia/Dhaka' })
      await ctx.addInitScript(
        ([key, token]) => {
          try {
            localStorage.setItem(key, token)
            // ops: the reason audited reads of a workspace carry (apps/ops/src/lib/access.tsx), stated once per session
            sessionStorage.setItem('owletly.ops.access-reason', 'Demo walk-through')
          } catch {
            /* ignore */
          }
        },
        [app === 'console' ? 'owletly.console.session' : 'owletly.ops.session', who.token] as const,
      )
      const cap = new Capture(origin)
      cap.attach(ctx)
      cap.put(loginKey, who.response)
      const page = await ctx.newPage()
      log(`walking the ${app} as ${app === 'console' ? 'the shop owner' : 'the platform operator'} …`)
      const seeds = app === 'console' ? consoleSeeds() : opsSeeds()
      const visited = await crawl(page, cap, {
        origin,
        seeds,
        skip: [/^\/login\b/, /^\/logout\b/, /^\/oauth\//, /^\/signup\b/],
        maxPages,
        perShape: app === 'console' ? 16 : 10,
        tabs: 8,
        log,
      })
      log(`${app}: ${visited.length} screens, ${cap.responses.size} answers`)
      raw.set(app, cap.responses)
      await ctx.close()
    }

    // the public checkout: the shop's own payment, try-on and game links, as a shopper opens them from a chat
    let checkoutStart: string | undefined
    if (apps.includes('checkout')) {
      const origin = stack.appUrl('checkout')
      // straight from the API (the owner's lists), so recording the checkout alone needs no walk of the console
      const links = publicLinks([...lists, ...[...(raw.get('console')?.values() ?? [])].map((r) => r.body)], origin)
      const carts = links.filter((l) => l.path.startsWith('/o/') && l.kind === 'cart' && l.state === 'open')
      const orders = links.filter((l) => l.path.startsWith('/o/') && !carts.includes(l))
      const picked = [...carts.slice(0, 3), ...orders.slice(0, 6), ...links.filter((l) => !l.path.startsWith('/o/')).slice(0, 4)]
      checkoutStart = (carts[0] ?? orders[0])?.path
      if (!checkoutStart) log('! no payment link found in the console’s recording: the checkout demo opens on its “no link” page')
      const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, locale: 'en-US', timezoneId: 'Asia/Dhaka', isMobile: true, hasTouch: true })
      const cap = new Capture(origin)
      cap.attach(ctx)
      const page = await ctx.newPage()
      log(`opening ${picked.length} public links in the checkout …`)
      for (const l of picked) {
        try {
          await page.goto(`${origin}${l.path}`, { waitUntil: 'domcontentloaded' })
          await cap.quiet(page, 900, 15_000)
        } catch (err) {
          log(`  ! ${l.path}: ${(err as Error).message.split('\n')[0]}`)
        }
      }
      // the demo payment link end to end: the shopper fills in the form and places the order (quote, submit, status)
      if (carts[0]) {
        try {
          await placeOrder(page, cap, `${origin}${carts[0].path}`)
          log(`  placed the demo order on ${carts[0].path.slice(0, 12)}… → ${new URL(page.url()).pathname.slice(0, 12)}…`)
          if (process.env.OWLETLY_DEMO_DEBUG_DIR) await page.screenshot({ path: join(process.env.OWLETLY_DEMO_DEBUG_DIR, 'checkout-placed.png'), fullPage: true })
        } catch (err) {
          log(`  ! placing the demo order: ${(err as Error).message.split('\n')[0]}`)
        }
      }
      log(`checkout: ${picked.length} links, ${cap.responses.size} answers`)
      raw.set('checkout', cap.responses)
      await ctx.close()
    }
    await browser.close()
    browser = undefined

    // scrub with one scrubber, so a link token gets the same demo token in the console's list and on the checkout
    const scrubber = new Scrubber({ origins: stack.origins, secrets: Object.values(stack.secrets) })
    scrubber.collectLinkTokens(lists)
    // a token the lists do not have takes its name from the API path it was asked on first (the order placed on the
    // checkout is demo-order-1), so it never takes a number another recording gives a different link
    for (const m of raw.values()) scrubber.collectLinkTokens([...m.keys()])
    for (const m of raw.values()) for (const [k, r] of m) scrubber.collectLinkTokens([k, r.body])
    if (checkoutStart) scrubber.collectLinkTokens(`${stack.appUrl('checkout')}${checkoutStart}`)
    const recordedAt = new Date().toISOString()
    const forbidden = [userInfo().username, hostname()].filter((w) => w && w.length >= 3)
    const out: [DemoApp, string][] = []
    for (const app of apps) {
      const m = raw.get(app)
      if (!m) continue
      const responses: Record<string, RecordedResponse> = {}
      for (const [k, r] of m) responses[scrubber.string(k)] = { status: r.status, type: r.type, body: scrubber.value(r.body) }
      const session = app === 'console' ? owner.claims : app === 'ops' ? operator.claims : undefined
      const file: FixtureFile = {
        version: 1,
        app,
        recordedAt,
        ...(session ? { session: scrubber.value(session) as DemoClaims } : {}),
        ...(app === 'checkout' && checkoutStart ? { start: scrubber.string(`${stack.appUrl('checkout')}${checkoutStart}`).replace(/^__DEMO_ORIGIN__/, '') } : {}),
        ...(app !== 'checkout' ? { start: '/' } : {}),
        responses,
      }
      const text = serialise(file)
      const findings = audit(text, { secrets: Object.values(stack.secrets), forbidden })
      if (findings.length) throw new Error(`the ${app} recording still holds something private; nothing was written:\n  ${findings.join('\n  ')}`)
      out.push([app, text])
      const c = countByKind(responses)
      log(`${app}: ${c.total} answers (${c.writes} writes, ${c.errors} errors), ${(text.length / 1024).toFixed(0)} KiB`)
    }
    mkdirSync(FIXTURES, { recursive: true })
    for (const [app, text] of out) writeFileSync(join(FIXTURES, `${app}.json`), text)
    log(`fixtures written to apps/demo/fixtures (${out.map(([a]) => a).join(', ')}); ${scrubber.linkTokenCount} link tokens replaced`)

    if (args.keep) {
      log(`--keep: the stack stays up (console ${stack.appUrl('console')}, ops ${stack.appUrl('ops')}, core ${stack.coreUrl}); Ctrl-C takes it down`)
      log(`sign in as ${DEMO_OWNER} or ${DEMO_OPERATOR} with this run’s password: ${stack.secrets.seedPassword}`)
      await new Promise(() => undefined)
    }
  } finally {
    if (browser) await browser.close().catch(() => undefined)
    if (!args.keep) {
      await stop()
      log('scratch stack taken down (processes stopped, database dropped, Redis index flushed)')
    }
  }
}

main().catch(async (err: Error) => {
  console.error(`[demo:record] ${err.message}`)
  process.exitCode = 1
})
