/**
 * What a selection costs on the pricing page: the same rule as owletly-core's quote (billing catalog.go `quote`), for a
 * monthly or yearly selection without a workspace: every core module, the picked paid modules and what they require,
 * the free modules at no cost, and the ONE bundle with the largest saving whose modules are all in (ties: the first in
 * catalogue order). A yearly selection costs annual_months months. Prices are tax-inclusive, so the total is what the
 * merchant pays (P2-05). src/pricing/quote.test.ts checks it against the pricing proposal's worked examples.
 */
import type { CatalogView, PricedModule } from './catalog.js'

/** Paid modules a visitor may pick (core is always in; free costs nothing; coming-soon is not sold). */
export function pickable(c: Pick<CatalogView, 'modules'>): PricedModule[] {
  return c.modules.filter((m) => m.kind === 'paid' && m.availability === 'available')
}

/** The picked codes plus everything they require (transitively). */
export function closure(c: Pick<CatalogView, 'modules'>, picked: Iterable<string>): Set<string> {
  const byCode = new Map(c.modules.map((m) => [m.code, m]))
  const out = new Set<string>()
  const add = (code: string) => {
    if (out.has(code)) return
    out.add(code)
    for (const r of byCode.get(code)?.requires ?? []) add(r)
  }
  for (const code of picked) add(code)
  return out
}

/** Codes that bring `code` with them, `code` included (the modules whose pick switches it on). */
export function bringers(c: Pick<CatalogView, 'modules'>, code: string): string[] {
  return pickable(c)
    .filter((m) => closure(c, [m.code]).has(code))
    .map((m) => m.code)
}

export interface SelectionPrice {
  /** The paid modules in the selection (closed under requires), in catalogue order. */
  modules: string[]
  /** Monthly list price of core + paid modules. */
  list_minor: number
  bundle: { code: string; name: string; saving_minor: number } | null
  /** Monthly total after the bundle (tax-inclusive). */
  monthly_minor: number
  /** A year: annual_months × the monthly total. */
  yearly_minor: number
}

/** Prices a selection of pickable codes (unknown or unpickable codes are ignored). */
export function priceSelection(c: CatalogView, picked: Iterable<string>): SelectionPrice {
  const sellable = new Set(pickable(c).map((m) => m.code))
  const selected = closure(c, [...picked].filter((code) => sellable.has(code)))
  const have = new Set([...c.modules.filter((m) => m.kind === 'core').map((m) => m.code), ...selected])
  const byCode = new Map(c.modules.map((m) => [m.code, m]))
  let list = 0
  for (const m of c.modules) if (have.has(m.code) && m.kind !== 'free') list += m.monthly_minor
  let best: SelectionPrice['bundle'] = null
  for (const b of c.bundles) {
    if (!b.modules.every((code) => have.has(code))) continue
    const sum = b.modules.reduce((s, code) => s + (byCode.get(code)?.monthly_minor ?? 0), 0)
    const saving = sum - b.monthly_minor
    if (saving > (best?.saving_minor ?? 0)) best = { code: b.code, name: b.name, saving_minor: saving }
  }
  const monthly = list - (best?.saving_minor ?? 0)
  return {
    modules: c.modules.filter((m) => selected.has(m.code)).map((m) => m.code),
    list_minor: list,
    bundle: best,
    monthly_minor: monthly,
    yearly_minor: monthly * c.annual_months,
  }
}

/**
 * Every distinct selection a visitor can make, as closed sets of pickable codes (a pick and what it requires), each once.
 * Picking the inbox without checkout and with it is the same selection. `limit` stops the enumeration (the page then
 * shows no running total rather than an exponential page).
 */
export function closedSelections(c: Pick<CatalogView, 'modules'>, limit = 512): string[][] | null {
  const codes = pickable(c).map((m) => m.code)
  if (codes.length > 16) return null
  const seen = new Map<string, string[]>()
  for (let mask = 0; mask < 1 << codes.length; mask++) {
    const picked = codes.filter((_, i) => mask & (1 << i))
    const set = closure(c, picked)
    const key = codes.filter((code) => set.has(code))
    const k = key.join(',')
    if (!seen.has(k)) {
      seen.set(k, key)
      if (seen.size > limit) return null
    }
  }
  return [...seen.values()]
}

/** The members of a closed selection no other member requires (picking exactly these makes the selection). */
export function maximal(c: Pick<CatalogView, 'modules'>, selection: readonly string[]): string[] {
  return selection.filter((code) => !selection.some((other) => other !== code && closure(c, [other]).has(code)))
}

const SYMBOL: Record<string, string> = { BDT: 'Tk ', USD: 'US$', AUD: 'A$' }

/** "Tk 6,280", "US$118", "A$29.50": whole amounts without decimals, the market's own grouping for taka (1,49,000). */
export function formatPrice(minor: number, currency: string): string {
  const whole = Math.trunc(minor / 100)
  const cents = Math.abs(minor % 100)
  const digits = String(Math.abs(whole))
  const grouped = currency === 'BDT' ? groupIndian(digits) : digits.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  const sym = SYMBOL[currency] ?? `${currency} `
  return `${minor < 0 ? '-' : ''}${sym}${grouped}${cents ? `.${String(cents).padStart(2, '0')}` : ''}`
}

function groupIndian(d: string): string {
  if (d.length <= 3) return d
  const head = d.slice(0, -3).replace(/\B(?=(\d{2})+(?!\d))/g, ',')
  return `${head},${d.slice(-3)}`
}
