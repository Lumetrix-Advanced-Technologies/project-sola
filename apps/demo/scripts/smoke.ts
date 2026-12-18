/**
 * npm run demo:smoke [-- --url https://owletly-demo.netlify.app] [--shots DIR]: opens every part of the demo in a
 * headless browser and checks that it works (kb/runbooks/demo.md §4.3). Without --url it serves apps/demo/dist itself
 * with Netlify's rules (scripts/serve.ts). Exit code 1 on any failure.
 *
 * Checks: the banner on every part; the console and ops open signed in on real data; the payment link opens at /pay/;
 * an action the demo cannot keep answers 202 with the "done in this tab only" toast; a contact made on the console's
 * Contacts screen is in its list and on its own page, and "Reset demo" takes it away again (the recorded contacts
 * back); a query no recording has is narrowed to its filters (lifecycle and a tag together, q, limit); an unrecorded
 * read answers the not_in_demo problem; no Content Security Policy violation and no uncaught error on any page; the
 * console's policy carries no Meta origin; noindex.
 * The toolbar Netlify injects into every page on its own hosts (/.netlify/scripts/hud) is blocked by our policy: that
 * violation is a warning, not a failure, but only while the page's own HTML (without the injected tag) has no inline
 * script.
 * What the recording must show (kb/runbooks/demo.md §5): the approved prices (no "Proposed prices" on /pricing/, no
 * "Prices under review" in the console) and the site's currency switch; /pricing/ without a table scrolling sideways at
 * 375, 545, 720 and 801 px (N-01: either side of where the packs and the actions turn into cards); the token pages
 * (balance, use, packs, plans);
 * customer conversations charged as an auto-reply and as an AI chat in the inbox and the token statement; Plan & billing
 * with its refunds, tax details and dunning history; ops' pricing approved and without Owletly's own costs; ops'
 * revenue in every reporting currency; none of these screens asking for anything outside the recording.
 */
import { spawn, type ChildProcess } from 'node:child_process'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import { chromium, type Page } from 'playwright'
import { isApiPath } from '../src/fixtures.ts'
import { hostInjected, inspectHtml, type PageHtml } from '../src/hosted.ts'
import { BANNER_TEXT, RESET_LABEL } from '../src/runtime/parts.ts'

const { values: args } = parseArgs({ options: { url: { type: 'string' }, shots: { type: 'string' } } })
const failures: string[] = []
const warnings: string[] = []
const log = (line: string) => console.log(`[demo:smoke] ${line}`)
const check = (ok: boolean, what: string) => {
  log(`${ok ? 'ok  ' : 'FAIL'} ${what}`)
  if (!ok) failures.push(what)
}
const warn = (what: string) => {
  log(`warn ${what}`)
  warnings.push(what)
}

async function serve(port: number): Promise<ChildProcess> {
  const p = spawn(process.execPath, [join(import.meta.dirname, 'serve.ts')], { env: { ...process.env, PORT: String(port) }, stdio: 'ignore' })
  for (let i = 0; i < 50; i++) {
    try {
      if ((await fetch(`http://localhost:${port}/robots.txt`)).ok) return p
    } catch {
      /* not yet */
    }
    await new Promise((r) => setTimeout(r, 100))
  }
  p.kill()
  throw new Error('the local demo server did not start (npm run demo:build first)')
}

async function main(): Promise<void> {
  const server = args.url ? null : await serve(8799)
  const base = (args.url ?? 'http://localhost:8799').replace(/\/+$/, '')
  const browser = await chromium.launch({ headless: true, executablePath: process.env.OWLETLY_DEMO_BROWSER || undefined })
  try {
    const ctx = await browser.newContext({ viewport: { width: 1366, height: 900 } })
    const problems: string[] = []
    // CSP violations are judged at the end, against the HTML of the page they happened on (hostInjected)
    const violations: { url: string; text: string; html: Promise<PageHtml | null> }[] = []
    const pageHtml = new WeakMap<Page, Promise<PageHtml | null>>()
    const fetchHtml = (url: string): Promise<PageHtml | null> =>
      fetch(url)
        .then((r) => r.text())
        .then(inspectHtml)
        .catch(() => null)
    const watch = (page: Page) => {
      page.on('pageerror', (e) => problems.push(`${page.url()}: ${e.message}`))
      page.on('response', (r) => {
        if (r.frame() !== page.mainFrame() || !r.request().isNavigationRequest() || !(r.headers()['content-type'] ?? '').includes('text/html')) return
        // the HTML the browser got (the host's injected tag included); fetched again when the browser cannot say
        const url = r.url()
        pageHtml.set(
          page,
          r
            .text()
            .then(inspectHtml)
            .catch(() => fetchHtml(url)),
        )
      })
      page.on('console', (m) => {
        if (m.type() !== 'error' || !/Content Security Policy|Refused to/i.test(m.text())) return
        const url = page.url()
        violations.push({ url, text: m.text(), html: pageHtml.get(page) ?? fetchHtml(url) })
      })
    }
    const page = await ctx.newPage()
    watch(page)
    const shot = async (name: string) => {
      if (args.shots) await page.screenshot({ path: join(args.shots, `${name}.png`) })
    }
    const bannerOn = async () => (await page.locator('.owl-demo-bar').first().textContent())?.includes(BANNER_TEXT) ?? false

    // the site
    const site = await page.goto(`${base}/`, { waitUntil: 'load' })
    check((await bannerOn()) && (await page.locator('a[href="/app/"]').count()) > 0, 'site: banner and a link to the console')
    check(/default-src 'none'/.test(site?.headers()['content-security-policy'] ?? ''), 'site: its own script-free policy')
    check((site?.headers()['x-robots-tag'] ?? '').includes('noindex'), 'site: noindex')
    await shot('site')
    await page.goto(`${base}/pricing/`, { waitUntil: 'load' })
    check(await bannerOn(), 'site: /pricing/ is served')
    const pricing = await page.content()
    check(!/Proposed prices/i.test(pricing), 'site: /pricing/ shows the approved prices (no “Proposed prices”)')
    const currencies = await page.locator('input[name="currency"]').evaluateAll((els) => els.map((e) => (e as HTMLInputElement).value))
    check(['BDT', 'USD', 'AUD'].every((c) => currencies.includes(c)), `site: /pricing/ switches currency (${currencies.join(', ')})`)
    // N-01: no table scrolls sideways: on a phone the actions and packs tables are cards, and each turns back into a
    // table only where it fits (site.css: packs above 34rem, actions above 50rem); 720 px is where the first fix scrolled
    const fits = async (p: Page, width: number) => {
      const fit = await p.evaluate(() => ({
        page: document.documentElement.scrollWidth,
        wraps: [...document.querySelectorAll('.table-wrap')].map((w) => w.scrollWidth - w.clientWidth),
      }))
      check(fit.page <= width && fit.wraps.length >= 2 && fit.wraps.every((d) => d <= 1), `site: /pricing/ at ${width} px scrolls no table sideways (page ${fit.page} px, tables ${fit.wraps.join(', ')} px over)`)
    }
    const phone = await browser.newContext({ viewport: { width: 375, height: 812 }, isMobile: true, hasTouch: true })
    const narrow = await phone.newPage()
    watch(narrow)
    await narrow.goto(`${base}/pricing/`, { waitUntil: 'load' })
    await fits(narrow, 375)
    if (args.shots) await narrow.screenshot({ path: join(args.shots, 'site-pricing-phone.png'), fullPage: true })
    await phone.close()
    for (const width of [545, 720, 801]) {
      await page.setViewportSize({ width, height: 900 })
      await fits(page, width)
    }
    await page.setViewportSize({ width: 1366, height: 900 })

    // the console
    const app = await page.goto(`${base}/app/`, { waitUntil: 'load' })
    const csp = app?.headers()['content-security-policy'] ?? ''
    check(csp.includes("default-src 'self'") && !/facebook/i.test(csp), 'console: its production policy, without Meta')
    await page.locator('nav').first().waitFor({ timeout: 20_000 }).catch(() => undefined)
    await page.waitForTimeout(1500)
    check(await bannerOn(), 'console: banner')
    check((await page.getByText('Dhaka Threads').count()) > 0, 'console: signed in to Dhaka Threads')
    await shot('console-home')
    await page.goto(`${base}/app/sales/orders`, { waitUntil: 'load' })
    await page.waitForTimeout(2500)
    check((await page.getByText(/SO-\d{4}-\d+/).count()) > 0, 'console: deep link /app/sales/orders lists orders')
    await shot('console-orders')
    const write = await page.evaluate(async () => {
      const r = await fetch('/v1/sales/orders/demo-smoke/cancel', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' })
      return { status: r.status, body: (await r.json()) as { saved?: boolean } }
    })
    check(write.status === 202 && write.body.saved === false, 'console: an action the demo cannot keep is accepted (202), nothing kept')
    const told = await page.locator('.owl-demo-toast', { hasText: 'done in this tab only' }).first().isVisible().catch(() => false)
    check(told, 'console: the "done in this tab only — nothing is sent" toast shows')
    const miss = await page.evaluate(async () => {
      const r = await fetch('/v1/demo-smoke/never-recorded')
      return { status: r.status, body: (await r.json()) as { code?: string } }
    })
    check(miss.status === 404 && miss.body.code === 'not_in_demo', 'console: an unrecorded read is the not_in_demo problem')

    // an unrecorded query on a recorded list: the closest recording, narrowed to what the query asks for. `smoke=1` is
    // in no recording, so every query below is answered by another one ("similar"); the walk records one filter of the
    // Contacts screen at a time, so two filters together are always the demo's own narrowing, whichever one answers
    const narrowed = await page.evaluate(async () => {
      type C = { name?: string; lifecycle?: string; tags?: string[] }
      const list = async (q: string) => ((await (await fetch(`/v1/crm/contacts?${q}&smoke=1`)).json()) as { data?: C[] }).data ?? []
      const all = await list('limit=50')
      const customers = all.filter((c) => c.lifecycle === 'customer')
      // a tag some customers have and some do not
      const counts = new Map<string, number>()
      for (const c of customers) for (const t of c.tags ?? []) counts.set(t, (counts.get(t) ?? 0) + 1)
      const tag = [...counts].filter(([, n]) => n < customers.length).sort((a, b) => b[1] - a[1])[0]?.[0] ?? ''
      const both = tag ? await list(`limit=50&lifecycle=customer&tags=${encodeURIComponent(tag)}`) : []
      const word = (all.find((c) => (c.name ?? '').length > 3)?.name ?? '').split(' ')[0] ?? ''
      const found = await list(`limit=50&q=${encodeURIComponent(word.toLowerCase())}`)
      const two = await list('limit=2&lifecycle=customer')
      return {
        all: all.length,
        first: all[0]?.name ?? '',
        customers: customers.length,
        tag,
        both: both.length,
        onlyBoth: both.every((c) => c.lifecycle === 'customer' && (c.tags ?? []).includes(tag)),
        word,
        found: found.length,
        onlyFound: found.every((c) => JSON.stringify(c).toLowerCase().includes(word.toLowerCase())),
        two: two.length,
        onlyTwo: two.every((c) => c.lifecycle === 'customer'),
      }
    })
    check(
      narrowed.tag !== '' && narrowed.both > 0 && narrowed.both < narrowed.customers && narrowed.onlyBoth,
      `console: unrecorded filters narrow the list (lifecycle=customer and tags=${narrowed.tag}: ${narrowed.both} of ${narrowed.customers} customers, ${narrowed.all} contacts)`,
    )
    check(narrowed.word !== '' && narrowed.found > 0 && narrowed.found < narrowed.all && narrowed.onlyFound, `console: an unrecorded search narrows the list (q=${narrowed.word}: ${narrowed.found})`)
    check(narrowed.two === Math.min(2, narrowed.customers) && narrowed.onlyTwo, `console: limit cuts a narrowed list (${narrowed.two})`)

    // the tab's own changes: a contact made on the Contacts screen is listed and opens; Reset demo takes it away
    const newName = 'Smoke Test Contact'
    await page.goto(`${base}/app/crm`, { waitUntil: 'load' })
    await page.getByRole('button', { name: 'New contact' }).first().click({ timeout: 20_000 }).catch(() => undefined)
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('Name', { exact: true }).fill(newName, { timeout: 10_000 }).catch(() => undefined)
    await dialog.getByRole('button', { name: 'Add contact' }).click({ timeout: 10_000 }).catch(() => undefined)
    await page.waitForURL(/\/app\/crm\/contacts\/[^/]+$/, { timeout: 10_000 }).catch(() => undefined)
    await page.getByText(newName).first().waitFor({ timeout: 10_000 }).catch(() => undefined)
    const opened = /\/app\/crm\/contacts\/[^/]+$/.test(new URL(page.url()).pathname) && (await page.getByText(newName).count()) > 0
    check(opened, `console: a new contact opens on its own page (${new URL(page.url()).pathname})`)
    await shot('console-contact-new')
    await page.goto(`${base}/app/crm`, { waitUntil: 'load' })
    await page.getByText(newName).first().waitFor({ timeout: 15_000 }).catch(() => undefined)
    const listed = (await page.getByText(newName).count()) > 0
    check(listed, 'console: the new contact is in the Contacts list (kept in this tab)')
    const reset = page.locator('.owl-demo-bar').getByRole('button', { name: RESET_LABEL })
    if (opened && listed) {
      check((await reset.count()) === 1 && (await reset.getAttribute('data-changed')) !== null, 'console: the banner’s “Reset demo” shows the tab holds changes')
      await Promise.all([page.waitForEvent('load', { timeout: 15_000 }).catch(() => undefined), reset.click().catch(() => undefined)])
      // the list rendered again (a recorded contact shows) and the new one is not in it
      const recorded = narrowed.first ? page.getByText(narrowed.first).first() : null
      await recorded?.waitFor({ timeout: 15_000 }).catch(() => undefined)
      await page.waitForTimeout(1000)
      const back = recorded !== null && (await page.getByText(narrowed.first).count()) > 0
      check(back && (await page.getByText(newName).count()) === 0, `console: “Reset demo” brings the sample data back (${narrowed.first || 'no recorded contact'} listed, the new contact gone)`)
      check((await reset.getAttribute('data-changed')) === null, 'console: after “Reset demo” the banner shows no changes')
    } else warn('console: “Reset demo” not checked (no contact was made in this tab)')

    // a part opened without its trailing slash (Netlify answers /app with /app/index.html, outside the worker's scope)
    await page.goto(`${base}/app`, { waitUntil: 'load' })
    await page.waitForURL(/\/app\/$/, { timeout: 10_000 }).catch(() => undefined)
    await page.waitForTimeout(1500)
    check(
      new URL(page.url()).pathname === '/app/' && (await page.getByText('Dhaka Threads').count()) > 0,
      `console: /app (no slash) opens /app/ signed in (${new URL(page.url()).pathname})`,
    )

    // what the recording must show: every screen below answered from the recording (no not_in_demo answer)
    // (a recorded 404 is an answer like any other: only the mock's not_in_demo problem means "outside the recording")
    let outside: Promise<string | null>[] = []
    let answered = 0
    page.on('response', (r) => {
      const u = new URL(r.url())
      if (!isApiPath(u.pathname)) return
      answered++
      if (r.status() !== 404) return
      outside.push(
        r
          .json()
          .then((b: { code?: string }) => (b?.code === 'not_in_demo' ? u.pathname : null))
          .catch(() => null),
      )
    })
    const screen = async (path: string, ready: RegExp | string, name: string): Promise<string[]> => {
      outside = []
      await page.goto(`${base}${path}`, { waitUntil: 'load' })
      await page.getByText(ready).first().waitFor({ timeout: 20_000 }).catch(() => undefined)
      await page.waitForTimeout(2000)
      await shot(name)
      return (await Promise.all(outside)).filter((p): p is string => p !== null)
    }
    let gaps = await screen('/app/closer', /Tanvir Hasan|Imran Chowdhury/, 'console-inbox')
    check(answered > 0, `smoke: the mock API's answers are observed (${answered})`)
    const autoReply = await page.locator('span[title^="Charged as an auto-reply"]').count()
    const aiChat = await page.locator('span[title^="Charged as an AI chat"]').count()
    check(autoReply > 0 && aiChat > 0, `console: the inbox labels conversations “Auto-reply” (${autoReply}) and “AI chat” (${aiChat})`)
    const inboxText = (await page.locator('main').first().textContent()) ?? ''
    // a preview cut inside the recording stack's origin; the demo's own origin (localhost when served locally) is fine
    check(!/https?:\/\/(?:127(?:\.\d*){0,3}|localh?o?s?t?)(?::\d*)?…/.test(inboxText.split(base).join('')), 'console: no cut recording-stack URL in the inbox (“http://127…”)')
    check(gaps.length === 0, `console: the inbox is in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)
    gaps = await screen('/app/billing/tokens', /What used tokens/, 'console-tokens')
    const tokensText = (await page.locator('main').first().textContent()) ?? ''
    const billedAuto = await page.locator('[title^="Customer conversation charged as an auto-reply"]').count()
    const billedAi = await page.locator('[title^="Customer conversation charged as an AI chat"]').count()
    check(billedAuto > 0 && billedAi > 0, `console: the token statement labels conversations “Auto-reply” (${billedAuto}) and “AI chat” (${billedAi})`)
    check(/per 1,000/.test(tokensText), 'console: the token packs on sale')
    check(!/Prices under review/.test(tokensText), 'console: action tokens at the approved prices (no “Prices under review”)')
    check(gaps.length === 0, `console: the token pages are in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)
    gaps = await screen('/app/billing/products', /Monthly/, 'console-plans')
    const plansText = (await page.locator('main').first().textContent()) ?? ''
    check(/Yearly/.test(plansText) && !/Plans are not available yet/.test(plansText), 'console: the plans to compare')
    check(!/Prices under review/.test(plansText), 'console: the plans at the approved prices (no “Prices under review”)')
    check(gaps.length === 0, `console: the plans are in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)
    gaps = await screen('/app/billing', /Tax details/, 'console-billing')
    const billingText = (await page.locator('main').first().textContent()) ?? ''
    check(/Refunds/.test(billingText), 'console: Plan & billing lists the refunds')
    check(/Tax details/.test(billingText), 'console: Plan & billing shows the tax details')
    check(/A payment attempt failed/.test(billingText), 'console: Plan & billing shows the dunning history')
    check(gaps.length === 0, `console: Plan & billing is in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)

    // ops
    await page.goto(`${base}/ops/`, { waitUntil: 'load' })
    await page.waitForTimeout(2500)
    check((await bannerOn()) && (await page.getByText('Platform admin').count()) > 0, 'ops: banner, signed in as the operator')
    await shot('ops-overview')
    await page.goto(`${base}/ops/modules`, { waitUntil: 'load' })
    await page.waitForTimeout(2000)
    check((await page.getByText(/closer|Closer|books|Books/).count()) > 0, 'ops: deep link /ops/modules lists modules')
    gaps = await screen('/ops/pricing', /Approved by the founders/, 'ops-pricing')
    const opsPricing = (await page.locator('main').first().textContent()) ?? ''
    check(/Approved by the founders/.test(opsPricing), 'ops: the pricing page shows the founders’ approval')
    check(!/Owletly pays|costs Owletly|Owletly['’]s (?:own )?costs?\b/i.test(opsPricing), 'ops: the pricing page shows none of Owletly’s own costs')
    check(gaps.length === 0, `ops: the pricing page is in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)
    for (const cur of ['AUD', 'USD', 'BDT']) {
      gaps = await screen(`/ops/revenue?currency=${cur}`, /Revenue/, `ops-revenue-${cur.toLowerCase()}`)
      check(gaps.length === 0, `ops: revenue in ${cur} is in the recording${gaps.length ? ` (not: ${gaps.join(', ')})` : ''}`)
    }

    // the checkout
    const mobile = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })
    const pay = await mobile.newPage()
    watch(pay)
    await pay.goto(`${base}/pay/`, { waitUntil: 'load' })
    await pay.waitForTimeout(2500)
    check(/\/o\/demo-link-\d+$/.test(new URL(pay.url()).pathname), `checkout: /pay/ opens the demo payment link (${new URL(pay.url()).pathname})`)
    check((await pay.locator('input[name="name"]').count()) > 0, 'checkout: the shopper’s form')
    if (args.shots) await pay.screenshot({ path: join(args.shots, 'checkout.png'), fullPage: true })
    const direct = await fetch(`${base}/o/demo-link-1`, { redirect: 'manual' })
    check(direct.status === 302 && (direct.headers.get('location') ?? '').includes('/pay/o/demo-link-1'), 'checkout: /o/<token> redirects into /pay/')
    const api = await fetch(`${base}/v1/identity/me`)
    check(api.status === 404, 'host: an API request that reaches the host is a 404')

    for (const v of violations) {
      const line = `${v.url}: ${v.text.slice(0, 200)}`
      if (hostInjected(v.text, await v.html, v.url)) warn(`the host's own toolbar, blocked by our policy (not ours): ${line}`)
      else problems.push(line)
    }
    check(problems.length === 0, `no CSP violation or uncaught error${problems.length ? `:\n    ${problems.slice(0, 8).join('\n    ')}` : ''}`)
  } finally {
    await browser.close()
    server?.kill()
  }
  if (failures.length) {
    log(`${failures.length} check(s) failed`)
    process.exitCode = 1
  } else log(`all checks passed on ${base}${warnings.length ? ` (${warnings.length} warning(s))` : ''}`)
}

main().catch((err: Error) => {
  console.error(`[demo:smoke] ${err.message}`)
  process.exitCode = 1
})
