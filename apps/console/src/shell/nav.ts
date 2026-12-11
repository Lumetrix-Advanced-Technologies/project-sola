import { MODULE_PRODUCT, PRODUCT_ORDER, type ProductId } from '@owletly/ui'
import type { ConsoleModule, ConsoleNavItem } from '../modules/types'

export interface NavEntry extends ConsoleNavItem {
  moduleId: string
}

export interface NavGroup {
  product: ProductId
  items: NavEntry[]
}

/**
 * Group module nav items by owletly product, in the family order (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR; D-662).
 * The owletly parent's modules (payments, billing) are not in a product group: see `platformNavEntries`.
 */
export function buildNavGroups(modules: readonly ConsoleModule[]): NavGroup[] {
  const byProduct = new Map<ProductId, ConsoleModule[]>()
  for (const m of modules) {
    const product = MODULE_PRODUCT[m.id] ?? 'platform'
    const list = byProduct.get(product) ?? []
    list.push(m)
    byProduct.set(product, list)
  }
  const groups: NavGroup[] = []
  for (const product of PRODUCT_ORDER) {
    const mods = byProduct.get(product)
    if (!mods) continue
    const items = [...mods]
      .sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
      .flatMap((m) => m.nav.filter((n) => !n.paletteOnly).map((n) => ({ ...n, moduleId: m.id })))
    if (items.length) groups.push({ product, items })
  }
  return groups
}

/** Every nav target (including palette-only ones) for the command palette. */
export function allNavEntries(modules: readonly ConsoleModule[]): NavEntry[] {
  const order = new Map(PRODUCT_ORDER.map((p, i) => [p, i]))
  return [...modules]
    .sort((a, b) => {
      const pa = order.get(MODULE_PRODUCT[a.id] ?? 'platform') ?? 99
      const pb = order.get(MODULE_PRODUCT[b.id] ?? 'platform') ?? 99
      return pa - pb || (a.order ?? 0) - (b.order ?? 0)
    })
    .flatMap((m) => m.nav.map((n) => ({ ...n, moduleId: m.id })))
}

/** Is `to` the current page or an ancestor of it? ("/books" is active on "/books/journals"). */
export function isActivePath(pathname: string, to: string): boolean {
  if (to === '/') return pathname === '/'
  return pathname === to || pathname.startsWith(to.endsWith('/') ? to : `${to}/`)
}

/**
 * The one entry of a list that is active: the most specific path that matches (on /billing/tokens, "Action tokens", not
 * "Plan & billing" as well), or null.
 */
export function activeOf(pathname: string, tos: readonly string[]): string | null {
  let best: string | null = null
  for (const to of tos) if (isActivePath(pathname, to) && (best === null || to.length > best.length)) best = to
  return best
}

/**
 * Sidebar entries of the owletly parent's modules (payments, then plan & billing): the shell lists them, with workspace settings, in
 * an "owletly" section at the foot of the sidebar. Palette-only entries are left to the command palette.
 */
export function platformNavEntries(modules: readonly ConsoleModule[]): NavEntry[] {
  return modules
    .filter((m) => (MODULE_PRODUCT[m.id] ?? 'platform') === 'platform')
    .sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
    .flatMap((m) => m.nav.filter((n) => !n.paletteOnly).map((n) => ({ ...n, moduleId: m.id })))
}
