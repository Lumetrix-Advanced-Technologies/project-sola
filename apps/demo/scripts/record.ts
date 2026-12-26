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
 *      auto-reply and as AI chats, token packs bought (one declined first) and one refunded, two feedback reports and
 *      a read-only API key, each scene time-boxed (one that fails is stopped, reported and skipped; Gemma's AI chats
 *      that fail are played again on the fake model); then the scratch brain is stopped and owletly-core restarted on
 *      the heuristic brain; Vite dev servers of the console, ops and checkout;
 *   4. Playwright (its own browser, a fresh context per app, every request but the local stack's refused) walks every
 *      screen of the console as the shop owner and of ops as the platform operator, looking around the first screen of
 *      each kind (menus, dialogs, drawers, filters, rows; lib/crawl.ts) with every write but quotes and previews held
 *      back, asks for the console's plan and module quotes (lib/quotes.ts), then opens the shop's payment links in the
 *      checkout with their district and payment quotes (core's quote budget raised for it) and places the demo order;
 *      every API answer is captured, a write also under its body;
 *   5. the answers are scrubbed (src/scrub.ts), a write's body key taken of its scrubbed body, and audited: a fixture
 *      with anything private left is not written; an app whose recording was cut short (its walk broke or ran out of
 *      time, the demo order was not placed) is written as fixtures/<app>.partial.json and the run fails, unless
 *      --accept-partial;
 *   6. the stack is taken down: processes stopped, the database dropped, the Redis index flushed (also when a step
 *      fails, on Ctrl-C, SIGTERM or SIGHUP and on an uncaught error; a second Ctrl-C leaves at once).
 *
 * Needs the dev infrastructure (`make up`), Go (or OWLETLY_DEMO_BIN_DIR with prebuilt owletly + owletly-core),
 * Playwright's Chromium (`npx playwright install chromium` once) and the brain's virtualenv for the AI chat examples
 * (`make -C services/brain venv` once; without it they are skipped). Options:
 *   --only=console,ops,checkout   record these apps only (the other fixture files stay as they are)
 *   --max-pages=N                 screens walked per app (default 500)
 *   --explore=S                   seconds of looking around per new kind of screen (default 12; 0: links and tabs only)
 *   --minutes=N                   the most one app's walk may take (default 150); a walk cut short is a partial one
 *   --accept-partial              write a recording cut short as the app's fixture anyway (and end without failing)
 *   --keep                        leave the stack running after recording (Ctrl-C takes it down)
 * Environment: OWLETLY_DEMO_DB (owletly_demo_rec), OWLETLY_DEMO_REDIS_DB (13), OWLETLY_DEMO_CORE_PORT (8099),
 * OWLETLY_DEMO_PORTS (5291,5292,5293), OWLETLY_DEMO_BRAIN_PORTS (8098,8097: the scratch brain, its model server),
 * OWLETLY_DEMO_BRAIN_PYTHON (the brain's virtualenv python), OWLETLY_DEMO_LLM (gemma: a local Gemma phrases the AI
 * chat examples; unset: the fake model server), OWLETLY_DEMO_LLAMA_SERVER (a llama-server binary), OWLETLY_DEMO_LLM_THREADS,
 * OWLETLY_MODELS_DIR, OWLETLY_LLM_IMAGE, OWLETLY_DEMO_BIN_DIR, OWLETLY_DEMO_BROWSER (a Chrome/Chromium executable),
 * OWLETLY_DEMO_DEBUG_DIR (a screenshot of the placed order).
 */
import { mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { hostname, userInfo } from 'node:os'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import { chromium, type Browser, type BrowserContext, type BrowserContextOptions, type Page } from 'playwright'
import { DEMO_APPS, countByKind, fixtureKey, type DemoApp, type DemoClaims, type FixtureFile, type RecordedResponse } from '../src/fixtures.ts'
import { Scrubber, audit } from '../src/scrub.ts'
import { crawl } from './lib/crawl.ts'
import { Capture, firstLine, keyFor, outsideBlocker, settled, timeboxed } from './lib/capture'
import { CONSOLE_CHOICES, QUOTE_BUDGET_MAX, checkoutQuotes, setQuoteBudget, tryChoices } from './lib/quotes.ts'
import { AI_CHATS, AI_CHATS_AGAIN, playScenes } from './lib/scenes.ts'
import { ROOT, Stack, demoLlm, type AppName } from './lib/stack.ts'

const { values: args } = parseArgs({
  options: {
    only: { type: 'string' },
    'max-pages': { type: 'string' },
    explore: { type: 'string' },
    minutes: { type: 'string' },
    'accept-partial': { type: 'boolean', default: false },
    keep: { type: 'boolean', default: false },
  },
})

const log = (line: string) => console.log(`[demo:record] ${line}`)
// what went wrong without stopping the recording: printed again at the end
const warnings: string[] = []
const warn = (line: string) => {
  warnings.push(line)
  log(`! ${line}`)
}
const minutes = (ms: number) => `${(ms / 60_000).toFixed(1)} min`
const FIXTURES = join(import.meta.dirname, '../fixtures')
const apps = (args.only ? args.only.split(',').map((s) => s.trim()) : [...DEMO_APPS]) as DemoApp[]
for (const a of apps) if (!DEMO_APPS.includes(a)) throw new Error(`--only: unknown app ${a}`)
// 500: the console's walk reaches every screen the seed and the sample activity give it (400 left owlEDU lessons and
// ledger drill-downs out once the sample conversations and packs were added)
const maxPages = Number(args['max-pages'] ?? 500)
const exploreMs = Number(args.explore ?? 12) * 1000
const walkMinutes = Number(args.minutes ?? 150)
const llm = demoLlm(process.env.OWLETLY_DEMO_LLM)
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
  // a shopper's visit: the order itself must go through
  await cap.navigate(page, url, false)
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

/** A fresh tab for the checkout's steps (the one before it closed: work given up on it stops there). */
async function openTab(ctx: BrowserContext, old?: Page): Promise<Page> {
  if (old) await timeboxed(5000, old.close({ runBeforeUnload: false }).catch(() => undefined))
  const page = await ctx.newPage()
  page.setDefaultTimeout(10_000)
  page.on('dialog', (d) => void (d.type() === 'beforeunload' ? d.accept() : d.dismiss()).catch(() => undefined))
  return page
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
  // a run that ends early (a signal, an uncaught error) writes nothing more: the stack goes down and the process ends
  let ended = ''
  const end = (why: string, code: number) => {
    if (ended) {
      if (code === 130) {
        // a second Ctrl-C while the stack goes down: leave now, and say what may be left behind
        log('interrupted again: leaving before the clean-up is done; clean up by hand (kb/runbooks/demo.md §5)')
        process.exit(code)
      }
      return
    }
    ended = why
    log(`${why}: taking the scratch stack down …`)
    void stop()
      .catch((err: Error) => console.error(`[demo:record] ${err.message}`))
      .finally(() => process.exit(code))
  }
  const endedEarly = () => {
    if (ended) throw new Error(`the run ended early (${ended}): no fixture was written`)
  }
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP'] as const) process.on(sig, () => end(`interrupted (${sig})`, 130))
  process.on('uncaughtException', (err) => {
    console.error(`[demo:record] uncaught: ${err.stack ?? String(err)}`)
    end('an uncaught error', 1)
  })
  // a promise nobody waits for (work on a page that was given up) changes nothing captured: reported, the run goes on
  process.on('unhandledRejection', (err) => warn(`a promise nobody waited for failed: ${err instanceof Error ? firstLine(err) : String(err)}`))
  const started = Date.now()

  let browser: Browser | undefined
  let blocker: Awaited<ReturnType<typeof outsideBlocker>> | undefined
  try {
    await stack.preflight()
    mkdirSync(join(stack.tmp, 'kb'), { recursive: true })
    writeFileSync(
      join(stack.tmp, 'kb', 'README.md'),
      '# Owletly knowledge base\n\nThe team’s knowledge base (architecture, decisions, runbooks) is not part of the demo.\n',
    )
    stack.binaries()
    stack.database()
    let ai = false
    try {
      ai = await stack.startBrain(llm)
    } catch (err) {
      // the AI chat examples need it; everything else is recorded without it
      warn(`the scratch brain did not start (${(err as Error).message.split('\n')[0]}): the AI chat examples are skipped`)
      await stack.stopBrain()
    }
    await stack.startCore()
    const owner = await login(stack.coreUrl, DEMO_OWNER, stack.secrets.seedPassword)
    const operator = await login(stack.coreUrl, DEMO_OPERATOR, stack.secrets.seedPassword)
    // sample activity the seed does not have (lib/scenes.ts), through the API and the simulators
    const scene = {
      core: stack.coreUrl,
      owner: owner.token,
      operator: operator.token,
      tenantId: owner.claims.tid ?? '',
      ai,
      replyMs: stack.llm === 'gemma' ? 180_000 : 90_000,
      log,
    }
    log('adding sample activity …')
    const played = await playScenes(scene)
    for (const f of played.failed) warnings.push(`sample activity: ${f}`)
    if (stack.llm === 'gemma' && played.failed.some((f) => f.startsWith(`${AI_CHATS}:`))) {
      // the inbox's "AI chat" labels matter more than who phrased them: once more on the fake model
      log('Gemma’s AI chats failed: playing them again on the fake model server, with two other customers …')
      const fake = await stack.useFakeModel().catch((err: Error) => {
        warn(`the fake model server did not start (${firstLine(err)})`)
        return false
      })
      if (fake) for (const f of (await playScenes(scene, [AI_CHATS_AGAIN])).failed) warnings.push(`sample activity: ${f}`)
    }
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
    // every request but the local stack's goes to a proxy that refuses it: nothing leaves the machine, nothing is
    // intercepted (lib/crawl.ts)
    blocker = await outsideBlocker()
    const contextOptions: BrowserContextOptions = { locale: 'en-US', timezoneId: 'Asia/Dhaka', serviceWorkers: 'block', proxy: blocker.proxy }
    const captures = new Map<DemoApp, Capture>()
    // why an app's recording was cut short: written as <app>.partial.json, unless --accept-partial
    const partial = new Map<DemoApp, string[]>()
    const incomplete = (app: DemoApp, why: string, warned = false) => {
      partial.set(app, [...(partial.get(app) ?? []), why])
      if (!warned) warn(`${app}: ${why}`)
    }
    const loginKey = fixtureKey('POST', '/public/v1/identity/auth/login')

    for (const app of ['console', 'ops'] as const) {
      if (!needed.includes(app) || ended) continue
      const who = app === 'console' ? owner : operator
      const origin = stack.appUrl(app)
      const ctx = await browser.newContext({ ...contextOptions, viewport: { width: 1440, height: 900 } })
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
      await cap.attach(ctx)
      cap.put(loginKey, who.response)
      // whatever happens on the walk, the answers captured so far are kept (a walk cut short is reported, not lost)
      captures.set(app, cap)
      const t0 = Date.now()
      try {
        let page = await ctx.newPage()
        log(`walking the ${app} as ${app === 'console' ? 'the shop owner' : 'the platform operator'} …`)
        const seeds = app === 'console' ? consoleSeeds() : opsSeeds()
        const walk = await crawl(page, cap, {
          origin,
          seeds,
          skip: [/^\/login\b/, /^\/logout\b/, /^\/oauth\//, /^\/signup\b/],
          maxPages,
          perShape: app === 'console' ? 16 : 10,
          tabs: 8,
          exploreMs,
          deadline: Date.now() + walkMinutes * 60_000,
          log,
        })
        page = walk.page
        for (const w of walk.warnings) warnings.push(`${app}: ${w}`)
        // (the walk has said so already)
        if (walk.ranOut) incomplete(app, `the walk’s time (--minutes=${walkMinutes}) ran out`, true)
        const e = walk.explored
        log(`${app}: ${walk.visited.length} screens (${e.screens} looked around: ${e.pressed} pressed, ${e.opened} menus or dialogs, ${e.rows} rows), ${cap.responses.size} answers`)
        if (app === 'console') {
          // the plan and module pickers' quotes, each choice tried from the shop's own selection (lib/quotes.ts); one
          // screen that fails costs its own quotes only
          const until = Date.now() + 8 * 60_000
          let tried = 0
          for (const screen of CONSOLE_CHOICES) {
            const r = await settled(Math.max(0, until - Date.now()) + 5000, tryChoices(page, cap, (p) => `${origin}${p}`, screen, until))
            if (r.kind === 'done') tried += r.value
            else {
              warn(`console: the quotes of ${screen.path} ${r.kind === 'timedOut' ? 'took too long' : `stopped (${firstLine(r.error)})`}; the ones asked so far are kept`)
              page = await openTab(ctx, page)
            }
          }
          log(`console: ${tried} plan and module choices quoted (${cap.bodyKeyed} answers kept per body)`)
        }
      } catch (err) {
        incomplete(app, `the walk stopped early (${firstLine(err as Error)}); the ${cap.responses.size} answers captured so far are kept`)
      } finally {
        await timeboxed(15_000, ctx.close().catch(() => undefined))
        const held = [...cap.held.values()].reduce((a, b) => a + b, 0)
        if (held) log(`${app}: ${held} writes held back (${[...cap.held.keys()].slice(0, 6).join(', ')}${cap.held.size > 6 ? ', …' : ''})`)
        if (cap.dropped.size) warn(`${app}: ${cap.dropped.size} answers not kept (a rate limit, or a server error for one body): ${[...cap.dropped.keys()].slice(0, 3).join(', ')}`)
        log(`${app}: walked in ${minutes(Date.now() - t0)}`)
      }
    }

    // the public checkout: the shop's own payment, try-on and game links, as a shopper opens them from a chat
    let checkoutStart: string | undefined
    if (apps.includes('checkout') && !ended) {
      const origin = stack.appUrl('checkout')
      // straight from the API (the owner's lists), so recording the checkout alone needs no walk of the console
      const links = publicLinks([...lists, ...[...(captures.get('console')?.responses.values() ?? [])].map((r) => r.body)], origin)
      const carts = links.filter((l) => l.path.startsWith('/o/') && l.kind === 'cart' && l.state === 'open')
      const orders = links.filter((l) => l.path.startsWith('/o/') && !carts.includes(l))
      // every link the console lists (a link opened from its list must not say "Not in the demo"), within reason
      const picked = [...carts, ...orders].slice(0, 40).concat(links.filter((l) => !l.path.startsWith('/o/')).slice(0, 10))
      checkoutStart = (carts[0] ?? orders[0])?.path
      if (!checkoutStart) warn('no payment link found in the console’s recording: the checkout demo opens on its “no link” page')
      const ctx = await browser.newContext({ ...contextOptions, viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
      const cap = new Capture(origin)
      await cap.attach(ctx)
      captures.set('checkout', cap)
      const t0 = Date.now()
      let budgetRaised = false
      try {
        let page = await openTab(ctx)
        log(`opening ${picked.length} public links in the checkout …`)
        for (const l of picked) {
          const r = await settled(
            45_000,
            (async () => {
              await cap.navigate(page, `${origin}${l.path}`, false)
              await cap.quiet(page, 900, 15_000)
            })(),
          )
          if (r.kind === 'done') continue
          warn(`checkout: ${l.path.slice(0, 12)}… ${r.kind === 'timedOut' ? 'did not settle within 45 s' : `did not open (${firstLine(r.error)})`}`)
          if (r.kind === 'timedOut') page = await openTab(ctx, page)
        }
        // what a shopper can ask before ordering: every district and payment method on the demo payment link, six
        // districts with each method on the next two open carts, one and two more of an item (lib/quotes.ts); core's
        // quote budget per link (120 an hour) raised for it; before the order is placed, which closes that link
        if (carts.length) {
          try {
            await setQuoteBudget(stack.coreUrl, operator.token, owner.claims.tid ?? '', QUOTE_BUDGET_MAX)
            budgetRaised = true
          } catch (err) {
            warn(`checkout: the quote budget stays at core’s default (${firstLine(err as Error)}): the demo link’s later quotes may be missing`)
          }
        }
        const until = Date.now() + 12 * 60_000
        let quoted = 0
        for (const [i, c] of carts.slice(0, 3).entries()) {
          const r = await settled(Math.max(0, until - Date.now()) + 5000, checkoutQuotes(page, cap, `${origin}${c.path}`, i === 0 ? 100 : 6, until))
          if (r.kind === 'done') quoted += r.value
          else {
            warn(`checkout: the quotes of ${c.path.slice(0, 12)}… ${r.kind === 'timedOut' ? 'took too long' : `stopped (${firstLine(r.error)})`}; the ones asked so far are kept`)
            page = await openTab(ctx, page)
          }
        }
        log(`  ${quoted} delivery and payment choices quoted (${cap.bodyKeyed} answers kept per body)`)
        // the demo payment link end to end, whatever happened to the quotes: the shopper fills in the form and places
        // the order (quote, submit, status)
        if (carts[0]) {
          const r = await settled(120_000, placeOrder(page, cap, `${origin}${carts[0].path}`))
          if (r.kind === 'done') {
            log(`  placed the demo order on ${carts[0].path.slice(0, 12)}… → ${new URL(page.url()).pathname.slice(0, 12)}…`)
            if (process.env.OWLETLY_DEMO_DEBUG_DIR) await page.screenshot({ path: join(process.env.OWLETLY_DEMO_DEBUG_DIR, 'checkout-placed.png'), fullPage: true })
          } else {
            incomplete('checkout', `the demo order was not placed (${r.kind === 'timedOut' ? 'no end within 2 min' : firstLine(r.error)})`)
          }
        } else {
          incomplete('checkout', 'no open payment link to place the demo order on')
        }
        log(`checkout: ${picked.length} links, ${cap.responses.size} answers`)
      } catch (err) {
        incomplete('checkout', `stopped early (${firstLine(err as Error)}); the ${cap.responses.size} answers captured so far are kept`)
      } finally {
        if (budgetRaised) {
          await setQuoteBudget(stack.coreUrl, operator.token, owner.claims.tid ?? '', null).catch((err: Error) => warn(`checkout: the quote budget was not put back (${firstLine(err)})`))
        }
        await timeboxed(15_000, ctx.close().catch(() => undefined))
        if (cap.dropped.size) warn(`checkout: ${cap.dropped.size} answers not kept (a rate limit, or a server error for one body): ${[...cap.dropped.keys()].slice(0, 3).join(', ')}`)
        log(`checkout: recorded in ${minutes(Date.now() - t0)}`)
      }
    }
    await timeboxed(30_000, browser.close().catch(() => undefined))
    browser = undefined
    if (blocker.refused.size) {
      const hosts = [...blocker.refused].sort((a, b) => b[1] - a[1])
      log(`requests to other hosts refused: ${hosts.slice(0, 8).map(([h, n]) => `${h} (${n})`).join(', ')}${hosts.length > 8 ? ', …' : ''}`)
    }

    endedEarly()
    // scrub with one scrubber, so a link token gets the same demo token in the console's list and on the checkout
    const scrubber = new Scrubber({ origins: stack.origins, secrets: Object.values(stack.secrets) })
    scrubber.collectLinkTokens(lists)
    // a token the lists do not have takes its name from the API path it was asked on first (the order placed on the
    // checkout is demo-order-1), so it never takes a number another recording gives a different link
    for (const c of captures.values()) scrubber.collectLinkTokens([...c.responses.keys()])
    for (const c of captures.values()) for (const [k, r] of c.responses) scrubber.collectLinkTokens([k, r.body])
    for (const c of captures.values()) for (const sent of c.sent.values()) scrubber.collectLinkTokens(sent.body)
    if (checkoutStart) scrubber.collectLinkTokens(`${stack.appUrl('checkout')}${checkoutStart}`)
    const recordedAt = new Date().toISOString()
    const forbidden = [userInfo().username, hostname()].filter((w) => w && w.length >= 3)
    const out: [DemoApp, string][] = []
    for (const app of apps) {
      const cap = captures.get(app)
      if (!cap) continue
      const responses: Record<string, RecordedResponse> = {}
      for (const [k, r] of cap.responses) {
        // a write's body key is taken again of its scrubbed body: the body the demo's page sends (lib/capture.ts keyFor)
        const key = keyFor(k, cap.sent.get(k), scrubber)
        const rec: RecordedResponse = { status: r.status, type: r.type, body: scrubber.value(r.body) }
        const had = responses[key]
        if (!had || (had.status >= 400 && rec.status < 400)) responses[key] = rec
      }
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
    endedEarly()
    mkdirSync(FIXTURES, { recursive: true })
    // a recording cut short never replaces the fixture it is meant to refresh, unless asked to
    const accept = args['accept-partial']
    const names = out.map(([app]) => (partial.has(app) && !accept ? `${app}.partial.json` : `${app}.json`))
    for (const [i, [app, text]] of out.entries()) {
      writeFileSync(join(FIXTURES, names[i]!), text)
      if (names[i] === `${app}.json`) rmSync(join(FIXTURES, `${app}.partial.json`), { force: true })
    }
    log(`written to apps/demo/fixtures: ${names.join(', ')}; ${scrubber.linkTokenCount} link tokens replaced; recorded in ${minutes(Date.now() - started)}`)
    if (warnings.length) {
      log(`${warnings.length} warning${warnings.length === 1 ? '' : 's'} (the fixtures hold everything else; compare with git diff --stat apps/demo/fixtures):`)
      for (const w of warnings) log(`  ! ${w}`)
    }
    if (partial.size && !accept) {
      const cut = [...partial.keys()]
      log(`cut short, so written beside the fixture it would replace (never commit one): ${cut.map((a) => `${a}.partial.json (${partial.get(a)!.join('; ')})`).join(', ')}`)
      log('Record again (--accept-partial writes a cut-short recording as the fixture); to try this one, move it over the fixture: git checkout apps/demo/fixtures puts the old one back.')
      process.exitCode = 1
    }

    if (args.keep) {
      log(`--keep: the stack stays up (console ${stack.appUrl('console')}, ops ${stack.appUrl('ops')}, core ${stack.coreUrl}); Ctrl-C takes it down`)
      log(`sign in as ${DEMO_OWNER} or ${DEMO_OPERATOR} with this run’s password: ${stack.secrets.seedPassword}`)
      await new Promise(() => undefined)
    }
  } finally {
    if (browser) await timeboxed(30_000, browser.close().catch(() => undefined))
    if (blocker) await blocker.close()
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
