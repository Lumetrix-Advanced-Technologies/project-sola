import { formatMoney } from '@owletly/ui'
import type { Catalog, CatalogModule, ModuleChange, Quote, Subscription } from '@owletly/sdk/modules/billing'

/**
 * The module configurator's rules (P2b, P2c; billing.md §3.11), kept pure so they are tested without a browser:
 * which modules are picked, what adding or removing one drags along (`requires`), and the "what changes when"
 * sentences built from the server's preview (`POST /v1/billing/quote` → `preview`). Prices always come from the
 * server's quote; nothing here computes a price.
 */

/** Suites in the family order (Owletly base first, then owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR). */
export const SUITE_ORDER = ['Owletly', 'owlERP', 'owlKEEPER', 'owlLIVE', 'owlEDU', 'owlXR'] as const

export interface Selection {
  /** Paid modules picked (core modules are always in; required ones are added). */
  modules: string[]
  /** Free modules switched off (owlEDU). */
  switchOff: string[]
}

/**
 * Where the configurator starts: the workspace's paid modules that renew (active and scheduled; a module ending at
 * the period end is not picked, re-picking it keeps it) and its switched-off free modules. A workspace still on a
 * ladder plan (Starter, Growth…) has no items: it starts from the catalogue modules its plan already gives it (every
 * manifest module of the catalogue module is in the plan's entitlements), so moving to modules keeps what it has. `add`
 * (from a locked page's "Add to my plan", `?add=connect`) picks one more with what it requires.
 */
export function initialSelection(
  catalog: Catalog,
  sub?: (Pick<Subscription, 'items' | 'switched_off'> & { entitlements?: Pick<Subscription['entitlements'], 'modules'> }) | null,
  add?: string | null,
): Selection {
  const byCode = new Map(catalog.modules.map((m) => [m.code, m]))
  let modules: string[]
  if (sub?.items?.length) {
    modules = sub.items.filter((i) => i.status !== 'removing' && byCode.get(i.code)?.kind === 'paid').map((i) => i.code)
  } else {
    modules = catalog.modules.filter((m) => m.kind === 'paid' && m.current && m.status !== 'removing').map((m) => m.code)
    if (!modules.length) modules = catalog.modules.filter((m) => ladderGives(m, sub)).map((m) => m.code)
  }
  const switchOff = [...(catalog.switched_off ?? sub?.switched_off ?? [])]
  let sel: Selection = { modules: unique(modules), switchOff }
  const extra = add ? byCode.get(add) : undefined
  if (extra && extra.kind === 'paid' && extra.availability === 'available' && !sel.modules.includes(extra.code)) {
    sel = toggle(sel, extra.code, catalog).selection
  } else if (extra && extra.kind === 'free' && sel.switchOff.includes(extra.code)) {
    sel = toggle(sel, extra.code, catalog).selection
  }
  return sel
}

/**
 * True when a workspace on a ladder plan (no per-module items) already has this paid catalogue module: every manifest
 * module it switches on is in the plan's entitlements. Used to start the configurator and to mark "In your plan".
 */
export function ladderGives(
  m: Pick<CatalogModule, 'kind' | 'availability' | 'modules'>,
  sub?: (Pick<Subscription, 'items'> & { entitlements?: Pick<Subscription['entitlements'], 'modules'> }) | null,
): boolean {
  if (sub?.items?.length || m.kind !== 'paid' || m.availability !== 'available' || !m.modules.length) return false
  const plan = sub?.entitlements?.modules ?? []
  return m.modules.every((id) => plan.includes(id))
}

/** Codes `code` needs, transitively (closer → checkout; live → closer → checkout). */
export function requiresClosure(code: string, catalog: Pick<Catalog, 'modules'>): string[] {
  const byCode = new Map(catalog.modules.map((m) => [m.code, m]))
  const out: string[] = []
  const walk = (c: string) => {
    for (const r of byCode.get(c)?.requires ?? []) {
      if (!out.includes(r) && r !== code) {
        out.push(r)
        walk(r)
      }
    }
  }
  walk(code)
  return out
}

/** Picked modules that need `code` (directly or through another): removing `code` removes them too. */
export function dependentsOf(code: string, picked: readonly string[], catalog: Pick<Catalog, 'modules'>): string[] {
  return picked.filter((p) => p !== code && requiresClosure(p, catalog).includes(code))
}

export interface ToggleResult {
  selection: Selection
  /** Added because the toggled module needs them. */
  alsoAdded: string[]
  /** Removed because they need the toggled module. */
  alsoRemoved: string[]
}

/** Pick or unpick a paid module (with what it needs / what needs it), or switch a free module on or off. */
export function toggle(sel: Selection, code: string, catalog: Pick<Catalog, 'modules'>): ToggleResult {
  const m = catalog.modules.find((x) => x.code === code)
  if (!m || m.kind === 'core') return { selection: sel, alsoAdded: [], alsoRemoved: [] }
  if (m.kind === 'free') {
    const off = sel.switchOff.includes(code)
    return { selection: { ...sel, switchOff: off ? sel.switchOff.filter((c) => c !== code) : [...sel.switchOff, code] }, alsoAdded: [], alsoRemoved: [] }
  }
  if (sel.modules.includes(code)) {
    const alsoRemoved = dependentsOf(code, sel.modules, catalog)
    return { selection: { ...sel, modules: sel.modules.filter((c) => c !== code && !alsoRemoved.includes(c)) }, alsoAdded: [], alsoRemoved }
  }
  if (m.availability !== 'available') return { selection: sel, alsoAdded: [], alsoRemoved: [] }
  const alsoAdded = requiresClosure(code, catalog).filter((r) => !sel.modules.includes(r))
  return { selection: { ...sel, modules: unique([...sel.modules, ...alsoAdded, code]) }, alsoAdded, alsoRemoved: [] }
}

/** The selection a bundle stands for (its modules; free switches kept). */
export function bundleSelection(sel: Selection, modules: readonly string[]): Selection {
  return { ...sel, modules: unique([...modules]) }
}

/** Same modules and switches, ignoring order: has the owner changed anything? */
export function sameSelection(a: Selection, b: Selection): boolean {
  const eq = (x: readonly string[], y: readonly string[]) => x.length === y.length && [...x].sort().join() === [...y].sort().join()
  return eq(a.modules, b.modules) && eq(a.switchOff, b.switchOff)
}

/** Is this module in the configurator's view right now (core always; free unless off; paid when picked)? */
export function isOn(m: Pick<CatalogModule, 'code' | 'kind'>, sel: Selection): boolean {
  if (m.kind === 'core') return true
  if (m.kind === 'free') return !sel.switchOff.includes(m.code)
  return sel.modules.includes(m.code)
}

export interface SuiteGroup {
  suite: string
  modules: CatalogModule[]
}

/** The catalogue grouped by suite in the family order (unknown suites last, in catalogue order). */
export function groupBySuite(modules: readonly CatalogModule[]): SuiteGroup[] {
  const groups = new Map<string, CatalogModule[]>()
  for (const m of modules) {
    const list = groups.get(m.suite) ?? []
    list.push(m)
    groups.set(m.suite, list)
  }
  const rank = (s: string) => {
    const i = (SUITE_ORDER as readonly string[]).indexOf(s)
    return i < 0 ? SUITE_ORDER.length : i
  }
  return [...groups.entries()].sort((a, b) => rank(a[0]) - rank(b[0])).map(([suite, mods]) => ({ suite, modules: mods }))
}

/** "Owletly connect, owlLIVE and owlKEEPER Checkout". */
export function listNames(codes: readonly string[], nameOf: (code: string) => string): string {
  const names = codes.map(nameOf)
  if (names.length <= 1) return names.join('')
  return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`
}

export interface ChangeLine {
  /** `now`: happens when the owner confirms (or pays); `later`: at the period end / renewal; `money`: what is charged. */
  when: 'now' | 'later' | 'money' | 'none'
  text: string
}

export interface ChangeCopy {
  lines: ChangeLine[]
  /** The commit button's label. */
  action: string
  /** The owner leaves for a payment page after confirming. */
  pays: boolean
  /** Nothing would change: the button stays disabled. */
  nothing: boolean
}

export type QuoteTax = Pick<Quote['tax'], 'status' | 'inclusive' | 'code' | 'rate_bps' | 'label'>

/**
 * How an amount of the quote stands on tax, for "You pay Tk 4,970 now, <this>" (review 2: the configurator said "tax
 * included" even when the quote carried no tax). The server sends no tax code when nothing is charged (an issuer not
 * registered for VAT, an unconfigured regime: tax.go TaxNotRegistered / TaxUnconfigured); a zero rate keeps its label
 * ("GST-free export"). `total`: the quote's total, which carries the tax whatever the price basis; a price-based amount
 * (the renewal, the prorated difference) carries it only on a tax-inclusive price list (P2-05, the default).
 */
export function taxAside(tax: QuoteTax, opts: { total?: boolean } = {}): string {
  const label = tax.label?.trim() ?? ''
  const untaxed = tax.status === 'not_registered' || tax.status === 'unconfigured' || (!tax.code && !label && tax.rate_bps === 0)
  if (untaxed) return 'no tax charged'
  if (tax.rate_bps === 0) return label || 'no tax charged'
  return tax.inclusive || opts.total ? 'tax included' : label || 'tax added'
}

/**
 * The catalogue's tax line above the modules: "Every price includes VAT 5%.", "VAT 15% is added to every price." (a
 * tax-exclusive price list: the server's label is "plus VAT 15%"), a zero-rated label, or no tax at all.
 */
export function catalogTaxLine(catalog: Pick<Catalog, 'tax_label'>): string {
  const label = catalog.tax_label?.trim() ?? ''
  if (!label) return 'No tax is charged on these prices.'
  if (/^includes\s/i.test(label)) return `Every price ${label}.`
  const plus = /^plus\s+(.+)$/i.exec(label)
  if (plus) return `${plus[1]} is added to every price.`
  return `${label}: no tax is added to these prices.`
}

/**
 * The plain "what changes when" of a preview (P2c: upgrades now with the prorated amount, removals at the period
 * end, free modules at once). `fmtDate` formats a timestamp as a workspace date; money is the quote's currency, and
 * every amount says how it stands on tax from the quote's own tax (taxAside).
 */
export function changeCopy(
  preview: ModuleChange,
  quote: Pick<Quote, 'currency' | 'interval' | 'total_minor'> & { tax: QuoteTax },
  nameOf: (code: string) => string,
  fmtDate: (iso: string) => string,
  periodEnd?: string,
): ChangeCopy {
  const money = (minor: number) => formatMoney(minor, { currency: quote.currency, fraction: 'auto' })
  const onTotal = taxAside(quote.tax, { total: true })
  const onPrice = taxAside(quote.tax)
  const per = quote.interval === 'year' ? 'a year' : 'a month'
  const lines: ChangeLine[] = []
  const until = preview.remove_at ?? periodEnd
  const end = until ? fmtDate(until) : 'the end of this billing period'
  const plural = (codes: readonly string[]) => (codes.length === 1 ? 'starts' : 'start')
  let action = 'Confirm changes'
  let pays = false

  switch (preview.kind) {
    case 'purchase':
      lines.push({ when: 'money', text: `You pay ${money(quote.total_minor)} now, ${onTotal}, with the wallet or card you choose.` })
      lines.push({ when: 'now', text: 'Your modules start as soon as the payment is confirmed.' })
      lines.push({ when: 'later', text: `Then ${money(preview.renewal_minor || quote.total_minor)} ${per} until you change it.` })
      action = `Pay ${money(quote.total_minor)} and start`
      pays = true
      break
    case 'upgrade':
      if (preview.added.length) lines.push({ when: 'now', text: `${listNames(preview.added, nameOf)} ${plural(preview.added)} as soon as you pay.` })
      lines.push({
        when: 'money',
        text: `You pay ${money(preview.prorated_minor)} today, ${onPrice}: the difference for the rest of this period, until ${end}.`,
      })
      action = `Pay ${money(preview.prorated_minor)} now`
      pays = true
      break
    case 'immediate':
      if (preview.added.length) lines.push({ when: 'now', text: `${listNames(preview.added, nameOf)} ${plural(preview.added)} now. Nothing to pay today.` })
      break
    case 'scheduled':
      lines.push({
        when: 'later',
        text: `Your modules start ${preview.starts_at ? `on ${fmtDate(preview.starts_at)}` : 'at your next renewal'}, when your current plan renews. Nothing is charged now.`,
      })
      action = 'Schedule the change'
      break
    case 'none':
      break
  }
  if (preview.removed.length) {
    lines.push({
      when: 'later',
      text: `${listNames(preview.removed, nameOf)} ${preview.removed.length === 1 ? 'keeps' : 'keep'} working until ${end}, then ${preview.removed.length === 1 ? 'ends' : 'end'}. It is not renewed; the rest of this period is not refunded.`,
    })
  }
  if (preview.restored.length) lines.push({ when: 'now', text: `${listNames(preview.restored, nameOf)} will no longer end: ${preview.restored.length === 1 ? 'it renews' : 'they renew'} as before.` })
  if (preview.switched_on.length) lines.push({ when: 'now', text: `${listNames(preview.switched_on, nameOf)} switches on now. It is free.` })
  if (preview.switched_off.length) lines.push({ when: 'now', text: `${listNames(preview.switched_off, nameOf)} switches off now for everyone in the workspace. It is free; switch it on again any time.` })
  if (preview.kind !== 'purchase' && preview.kind !== 'none' && (preview.added.length || preview.removed.length || preview.kind === 'scheduled')) {
    lines.push({ when: 'later', text: `From ${preview.kind === 'scheduled' && preview.starts_at ? fmtDate(preview.starts_at) : end}: ${money(preview.renewal_minor)} ${per}, ${onPrice}.` })
  }
  const nothing = lines.length === 0
  if (nothing) lines.push({ when: 'none', text: 'Nothing changes: this is what you have now.' })
  return { lines, action, pays, nothing }
}

/** "Tk 1,490" for a module's list price per interval (yearly = the yearly price). */
export function modulePrice(m: Pick<CatalogModule, 'monthly_minor' | 'yearly_minor' | 'kind'>, currency: string, interval: 'month' | 'year'): string {
  if (m.kind === 'free') return 'Free'
  return formatMoney(interval === 'year' ? m.yearly_minor : m.monthly_minor, { currency, fraction: 'auto' })
}

function unique(xs: readonly string[]): string[] {
  return [...new Set(xs)]
}
