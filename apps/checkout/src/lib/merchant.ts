import type { CSSProperties } from 'react'
import { initials as dsInitials } from '@owletly/ui'
import { labelOn, parseHex } from './contrast'

/**
 * Shopper pages wear the MERCHANT's brand, never owletly's (D-587, brand §9): the shop's colour becomes the page
 * accent (pay buttons, the selected payment method, the waiting face, progress dots) with a label colour chosen by
 * measured contrast. Without a usable colour the page stays neutral ink on mist — never owl teal.
 */

/** Brand ink and white, the only label colours a merchant fill may carry. */
const INK = '#0E2E32'
const WHITE = '#FFFFFF'

export interface MerchantAccent {
  /** The shop's colour (graphics: dots, rings, the waiting face), or null for the neutral page. */
  color: string | null
  /** Fill for buttons and selected states: the shop's colour when a label reaches AA on it, else ink. */
  fill: string | null
  /** Label colour on `fill`. */
  on: 'ink' | 'white' | null
}

/** The accent a merchant colour allows (AA 4.5:1 for button labels; graphics need only a parseable colour). */
export function merchantAccent(color: string | null | undefined): MerchantAccent {
  if (!color || !parseHex(color)) return { color: null, fill: null, on: null }
  const hex = color.startsWith('#') ? color : `#${color}`
  const label = labelOn(hex)
  return label && label.ratio >= 4.5 ? { color: hex, fill: hex, on: label.on } : { color: hex, fill: null, on: null }
}

/**
 * CSS variables that re-point @owletly/ui's accent tokens at the merchant for a subtree (utilities read
 * `var(--color-accent-fill)` etc., so `bg-accent-fill`, `text-on-accent`, `bg-accent`, `bg-product` follow).
 * Text-coloured accents (`text-accent-strong`, the focus ring) stay on the neutral text colour, which always passes.
 */
export function merchantVars(color: string | null | undefined): CSSProperties {
  const a = merchantAccent(color)
  const accent = a.color ?? 'var(--color-fg)'
  return {
    '--merchant': accent,
    '--product': accent,
    '--color-product': accent,
    '--color-product-soft': `color-mix(in oklab, ${accent} 12%, transparent)`,
    '--color-accent': accent,
    '--color-accent-soft': `color-mix(in oklab, ${accent} 14%, transparent)`,
    '--color-accent-strong': 'var(--color-fg)',
    '--color-accent-fill': a.fill ?? 'var(--color-inverse)',
    '--color-on-accent': a.on === 'ink' ? INK : a.on === 'white' ? WHITE : 'var(--color-on-inverse)',
    '--color-focus': 'var(--color-fg)',
  } as CSSProperties
}

/**
 * Up to two letters, Unicode-aware (Bangla shop names keep their first characters): the design system's initials()
 * (BUG-1050: a private copy split on spaces only, so '"Dhaka" Threads' gave '"T'), with the shopper pages' '•' for a
 * name without letters.
 */
export function initialsOf(name: string): string {
  const i = dsInitials(name)
  return i === '·' ? '•' : i
}

const SAFE = /[^\p{L}\p{N}•]/gu

/**
 * The tab icon for a shop: a rounded tile in the shop's colour (ink when it cannot carry a label) with its initials.
 * A data: URL (CSP img-src allows data:), so nothing is fetched and no owletly mark ever sits in the shopper's tab.
 */
export function merchantFavicon(name: string, initials: string | undefined, color: string | null | undefined): string {
  const a = merchantAccent(color)
  const fill = a.fill ?? INK
  const label = a.on === 'ink' ? INK : WHITE
  const text = (initials || initialsOf(name)).replace(SAFE, '').slice(0, 2) || '•'
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="15" fill="${fill}"/>` +
    `<text x="32" y="42" text-anchor="middle" font-family="Poppins,system-ui,sans-serif" font-size="${text.length > 1 ? 26 : 32}" font-weight="600" fill="${label}">${text}</text></svg>`
  return `data:image/svg+xml,${encodeURIComponent(svg)}`
}

/** Point the page's icon at the shop's tile (once per shop). */
export function applyMerchantFavicon(href: string): void {
  if (typeof document === 'undefined') return
  let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (!link) {
    link = document.createElement('link')
    link.rel = 'icon'
    document.head.appendChild(link)
  }
  if (link.href !== href) {
    link.type = 'image/svg+xml'
    link.href = href
  }
}
