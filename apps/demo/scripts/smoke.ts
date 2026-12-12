/**
 * npm run demo:smoke [-- --url https://owletly-demo.netlify.app] [--shots DIR]: opens every part of the demo in a
 * headless browser and checks that it works (kb/runbooks/demo.md §4.3). Without --url it serves apps/demo/dist itself
 * with Netlify's rules (scripts/serve.ts). Exit code 1 on any failure.
 *
 * Checks: the banner on every part; the console and ops open signed in on real data; the payment link opens at /pay/;
 * a write answers 202 with the "not saved" toast; an unrecorded read answers the not_in_demo problem; no Content
 * Security Policy violation and no uncaught error on any page; the console's policy carries no Meta origin; noindex.
 * What the recording must show (kb/runbooks/demo.md §5): the approved prices (no "Proposed prices" on /pricing/, no
 * "Prices under review" in the console) and the site's currency switch; the token pages (balance, use, packs, plans);
 * customer conversations charged as an auto-reply and as an AI chat in the inbox and the token statement; Plan & billing
 * with its refunds, tax details and dunning history; ops' pricing approved and without Owletly's own costs; ops'
 * revenue in every reporting currency; none of these screens asking for anything outside the recording.
 */
import { spawn, type ChildProcess } from 'node:child_process'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import { chromium, type Page } from 'playwright'
import { isApiPath } from '../src/fixtures.ts'

const { values: args } = parseArgs({ options: { url: { type: 'string' }, shots: { type: 'string' } } })
const BANNER = 'Owletly demo — sample data, nothing is saved'
const failures: string[] = []
const log = (line: string) => console.log(`[demo:smoke] ${line}`)
const check = (ok: boolean, what: string) => {
  log(`${ok ? 'ok  ' : 'FAIL'} ${what}`)
  if (!ok) failures.push(what)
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
    const watch = (page: Page) => {
      page.on('pageerror', (e) => problems.push(`${page.url()}: ${e.message}`))
      page.on('console', (m) => {
        if (m.type() === 'error' && /Content Security Policy|Refused to/i.test(m.text())) problems.push(`${page.url()}: ${m.text().slice(0, 200)}`)
      })
    }
    const page = await ctx.newPage()
    watch(page)
    const shot = async (name: string) => {
      if (args.shots) await page.screenshot({ path: join(args.shots, `${name}.png`) })
    }
    const bannerOn = async () => (await page.locator('.owl-demo-bar').first().textContent())?.includes(BANNER) ?? false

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
    check(write.status === 202 && write.body.saved === false, 'console: a write is accepted and not saved (202)')
    check(await page.locator('.owl-demo-toast').first().isVisible().catch(() => false), 'console: the "not saved" toast shows')
    const miss = await page.evaluate(async () => {
      const r = await fetch('/v1/demo-smoke/never-recorded')
      return { status: r.status, body: (await r.json()) as { code?: string } }
    })
    check(miss.status === 404 && miss.body.code === 'not_in_demo', 'console: an unrecorded read is the not_in_demo problem')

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

    check(problems.length === 0, `no CSP violation or uncaught error${problems.length ? `:\n    ${problems.slice(0, 8).join('\n    ')}` : ''}`)
  } finally {
    await browser.close()
    server?.kill()
  }
  if (failures.length) {
    log(`${failures.length} check(s) failed`)
    process.exitCode = 1
  } else log(`all checks passed on ${base}`)
}

main().catch((err: Error) => {
  console.error(`[demo:smoke] ${err.message}`)
  process.exitCode = 1
})
