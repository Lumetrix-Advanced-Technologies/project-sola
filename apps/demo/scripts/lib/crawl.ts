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
import type { Locator, Page } from 'playwright'
import { isApiPath } from '../../src/fixtures.ts'
import {
  type Capture,
  ShapeBudget,
  firstLine,
  risky,
  settled,
  shapeOf,
  timeboxed,
  walkable,
} from './capture'

interface CrawlOptions {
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

interface CrawlResult {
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
async function explore(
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
