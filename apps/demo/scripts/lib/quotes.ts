/**
 * The quotes a person can ask for in the demo (kb/runbooks/demo.md §5): a quote is a POST that prices a choice and
 * changes nothing, so the recorder asks for each one the way a person would (by picking the choice on the screen) and
 * keeps every answer under its body (writeKey, src/fixtures.ts). The demo then answers each plan, module, district and
 * payment choice with its own price instead of the first one recorded.
 *
 *  - the console's plan picker (Plan & billing → products): every tier of every product and one or two extra seats,
 *    monthly and yearly, each tried from the shop's own selection;
 *  - the console's module picker: every bundle and module switched on (or off) alone, monthly and yearly;
 *  - the checkout: every delivery district with every payment method the link offers (the demo payment link), the
 *    first six districts with every payment method on two more open links, and one or two more of the first item.
 *
 * Writes are held while choosing (Capture.holding): only the quotes themselves reach owletly-core. core lets one
 * shopper ask for 120 quotes an hour on a link (checkout's quote_requests_per_hour); the demo link alone takes more, so
 * the recorder raises that setting on the scratch stack for the sweep (`setQuoteBudget`), and an answer "too many
 * attempts" (429) is never kept (Capture.put). Token packs have no quote: their price is part of the tokens page, and
 * buying one is a payment (never pressed).
 */
import { randomUUID } from 'node:crypto'
import type { Locator, Page } from 'playwright'
import type { Capture } from './crawl.ts'

/** checkout's per-link, per-shopper quote budget (services/core/internal/modules/checkout/settings.go). */
export const QUOTE_BUDGET_SETTING = 'quote_requests_per_hour'
/** The most that setting takes. */
export const QUOTE_BUDGET_MAX = 10_000

/**
 * Sets the shop's checkout quote budget (QUOTE_BUDGET_SETTING) as the operator, an audited setting; null puts the
 * default back. Only ever on the scratch stack.
 */
export async function setQuoteBudget(core: string, operatorToken: string, tenantId: string, perHour: number | null): Promise<void> {
  const res = await fetch(`${core}/ops/v1/modules/checkout/settings?tenant_id=${encodeURIComponent(tenantId)}`, {
    method: 'PATCH',
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
      Authorization: `Bearer ${operatorToken}`,
      'Idempotency-Key': randomUUID(),
    },
    body: JSON.stringify({
      values: { [QUOTE_BUDGET_SETTING]: perHour },
      reason: perHour === null ? 'Demo recording: quote budget back to the default' : 'Demo recording: every district and payment method quoted once',
    }),
    signal: AbortSignal.timeout(30_000),
  })
  if (!res.ok) throw new Error(`PATCH checkout settings: HTTP ${res.status} ${(await res.text()).slice(0, 200)}`)
}

export interface Choice {
  /** The elements to try, each one in turn. */
  sel: string
  /** radio: picked, then the one picked before again; toggle: pressed twice; step: pressed up to twice, then reopened. */
  kind: 'radio' | 'toggle' | 'step'
}

export interface ChoiceScreen {
  path: string
  /** A choice that frames the others (the billing period): each of its values is a fresh start. */
  frame?: string
  choices: Choice[]
}

/** The console's screens that quote a choice (POST /v1/billing/quote). */
export const CONSOLE_CHOICES: readonly ChoiceScreen[] = [
  {
    path: '/billing/products',
    frame: 'input[type="radio"][name="interval"]',
    choices: [
      { sel: 'input[type="radio"][name$="-tier"]', kind: 'radio' },
      { sel: 'button[aria-label="One seat more"]', kind: 'step' },
    ],
  },
  {
    path: '/billing/modules',
    frame: '[role="radiogroup"][aria-label="Billing period"] [role="radio"]',
    choices: [
      { sel: 'main button[aria-pressed]', kind: 'toggle' },
      { sel: 'main [role="switch"]', kind: 'toggle' },
    ],
  },
]

/** Picks a radio (an sr-only input inside its card: checked directly, else its label is clicked). */
async function pick(el: Locator): Promise<void> {
  const input = (await el.evaluate((e) => e.tagName === 'INPUT').catch(() => false)) ? el : null
  if (input) {
    await input.check({ force: true, timeout: 1500 }).catch(() => input.locator('xpath=ancestor::label[1]').click({ timeout: 1500 }))
  } else {
    await el.click({ timeout: 1500 })
  }
}

async function enabled(el: Locator): Promise<boolean> {
  return el.evaluate((e) => !(e as HTMLInputElement).disabled && e.getAttribute('aria-disabled') !== 'true').catch(() => false)
}

/**
 * The radio of the same group that is picked now, as a locator that keeps pointing at it after another one is picked
 * (inputs: by name and value; role=radio: by its place in the radiogroup).
 */
async function pickedOf(page: Page, el: Locator): Promise<Locator | null> {
  const name = await el.getAttribute('name').catch(() => null)
  if (name) {
    const value = await page
      .locator(`input[type="radio"][name="${name}"]:checked`)
      .first()
      .getAttribute('value', { timeout: 1000 })
      .catch(() => null)
    return value === null ? null : page.locator(`input[type="radio"][name="${name}"][value="${value.replace(/"/g, '\\"')}"]`).first()
  }
  const group = el.locator('xpath=ancestor::*[@role="radiogroup"][1]')
  const index = await group
    .locator('[role="radio"]')
    .evaluateAll((rs) => rs.findIndex((r) => r.getAttribute('aria-checked') === 'true'))
    .catch(() => -1)
  return index < 0 ? null : group.locator('[role="radio"]').nth(index)
}

/** Tries every choice of one screen (ChoiceScreen) and returns how many were tried. */
export async function tryChoices(page: Page, cap: Capture, at: (path: string) => string, screen: ChoiceScreen, deadline: number): Promise<number> {
  let tried = 0
  const open = async () => {
    await cap.navigate(page, at(screen.path), true)
    await cap.quiet(page, 900, 15_000)
  }
  await open()
  const frames = screen.frame ? await page.locator(screen.frame).count() : 1
  for (let f = 0; f < Math.max(1, frames); f++) {
    if (f > 0) await open()
    if (screen.frame && frames > 0) {
      const fr = page.locator(screen.frame).nth(f)
      if (!(await enabled(fr))) continue
      await pick(fr).catch(() => undefined)
      await cap.quiet(page, 700, 8000)
    }
    for (const c of screen.choices) {
      const n = await page.locator(c.sel).count()
      for (let i = 0; i < Math.min(n, 40) && Date.now() < deadline; i++) {
        const el = page.locator(c.sel).nth(i)
        if (!(await el.isVisible().catch(() => false)) && c.kind !== 'radio') continue
        if (!(await enabled(el))) continue
        if (c.kind === 'radio') {
          const before = await pickedOf(page, el)
          if ((await el.isChecked().catch(() => false)) || (await el.getAttribute('aria-checked').catch(() => null)) === 'true') continue
          await pick(el).catch(() => undefined)
          await cap.quiet(page, 700, 8000)
          if (before) await pick(before).catch(() => undefined)
          await cap.quiet(page, 400, 4000)
        } else if (c.kind === 'toggle') {
          await el.click({ timeout: 1500 }).catch(() => undefined)
          await cap.quiet(page, 700, 8000)
          await el.click({ timeout: 1500 }).catch(() => undefined)
          await cap.quiet(page, 400, 4000)
        } else {
          for (let k = 0; k < 2; k++) {
            await el.click({ timeout: 1500 }).catch(() => undefined)
            await cap.quiet(page, 700, 8000)
          }
        }
        tried++
      }
      // a step leaves the screen changed: start the next choice from the shop's own selection again
      if (c.kind === 'step') await open()
    }
  }
  return tried
}

/**
 * The checkout's quotes on one payment link: each payment method the link offers with each delivery district (all of
 * them, or the first `districts`), then one and two more of the first item. Returns how many choices were made.
 */
export async function checkoutQuotes(page: Page, cap: Capture, url: string, districts: number, deadline: number): Promise<number> {
  let tried = 0
  await cap.navigate(page, url, true)
  await cap.quiet(page, 900, 15_000)
  // a new address shows the district picker (a returning shopper's saved address hides it)
  const fresh = page.locator('input[name="addressMode"]').last()
  if (await fresh.count()) await fresh.check({ force: true }).catch(() => undefined)
  const district = page.locator('select[name="district"]').first()
  if (!(await district.count())) return 0
  const values = (await district.locator('option').evaluateAll((os) => os.map((o) => (o as HTMLOptionElement).value))).filter(Boolean)
  const first = await district.inputValue().catch(() => '')
  const payments = page.locator('input[type="radio"][name="payment"]')
  const methods = Math.max(1, await payments.count())
  for (let m = 0; m < methods && Date.now() < deadline; m++) {
    if (await payments.count()) {
      await payments
        .nth(m)
        .check({ force: true })
        .catch(() => undefined)
      await cap.quiet(page, 700, 8000)
    }
    // the shopper's own district first, then the others in the picker's order
    const order = [first, ...values.filter((v) => v !== first)].filter(Boolean).slice(0, districts)
    for (const v of order) {
      if (Date.now() >= deadline) break
      await district.selectOption(v, { timeout: 1500 }).catch(() => undefined)
      // the form asks for its quote 350 ms after the last change
      await cap.quiet(page, 700, 8000)
      tried++
    }
    if (first) await district.selectOption(first, { timeout: 1500 }).catch(() => undefined)
    await cap.quiet(page, 500, 5000)
  }
  // more of the first item (its "add one" button is the last of its quantity group), with the first method
  if (await payments.count())
    await payments
      .first()
      .check({ force: true })
      .catch(() => undefined)
  const more = page.locator('li [role="group"]').first().locator('button').last()
  for (let k = 0; k < 2 && (await more.count()); k++) {
    if (!(await enabled(more))) break
    await more.click({ timeout: 1500 }).catch(() => undefined)
    await cap.quiet(page, 700, 8000)
    tried++
  }
  return tried
}
