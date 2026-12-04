import type { CSSProperties } from 'react'
import { PRODUCTS, type ProductId } from '@owletly/ui'

/**
 * Product accent for a section of the console, theme aware (brand §4.3, §4.5).
 *
 *  --product              the product's owl / mark colour: the master on light, the `-on-dark` variant on ink
 *  --product-ink          text-safe product colour (links, active tabs): `--color-p-<id>-text`, ≥ 4.6:1 everywhere
 *  --color-product(-soft) re-declared here because the theme variables resolve on :root, so setting `--product`
 *                         alone would not reach the `text-product` / `bg-product-soft` utilities
 *
 * The owletly parent and owletly ops use the owl teal.
 */
export function productStyle(id: ProductId): CSSProperties {
  const p = PRODUCTS[id] ?? PRODUCTS.platform
  const fam = p.id
  const mark = fam === 'platform' || fam === 'ops' ? `var(--color-owl, ${p.color})` : `var(--color-p-${fam}-mark, ${p.color})`
  const ink = `var(--color-p-${fam}-text, ${p.text})`
  return {
    '--product': mark,
    '--product-ink': ink,
    '--color-product': mark,
    '--color-product-soft': `color-mix(in oklab, ${mark} 12%, transparent)`,
  } as CSSProperties
}

/**
 * The same as Tailwind arbitrary properties, for components that take a className but no style. Literal strings so
 * Tailwind's scanner generates them.
 */
const PRODUCT_CLASS: Record<string, string> = {
  platform: '[--product:var(--color-owl)] [--product-ink:var(--color-p-platform-text)] [--color-product:var(--color-owl)] [--color-product-soft:color-mix(in_oklab,var(--color-owl)_12%,transparent)]',
  ops: '[--product:var(--color-owl)] [--product-ink:var(--color-p-ops-text)] [--color-product:var(--color-owl)] [--color-product-soft:color-mix(in_oklab,var(--color-owl)_12%,transparent)]',
  erp: '[--product:var(--color-p-erp-mark)] [--product-ink:var(--color-p-erp-text)] [--color-product:var(--color-p-erp-mark)] [--color-product-soft:color-mix(in_oklab,var(--color-p-erp-mark)_12%,transparent)]',
  keeper: '[--product:var(--color-p-keeper-mark)] [--product-ink:var(--color-p-keeper-text)] [--color-product:var(--color-p-keeper-mark)] [--color-product-soft:color-mix(in_oklab,var(--color-p-keeper-mark)_12%,transparent)]',
  live: '[--product:var(--color-p-live-mark)] [--product-ink:var(--color-p-live-text)] [--color-product:var(--color-p-live-mark)] [--color-product-soft:color-mix(in_oklab,var(--color-p-live-mark)_12%,transparent)]',
  edu: '[--product:var(--color-p-edu-mark)] [--product-ink:var(--color-p-edu-text)] [--color-product:var(--color-p-edu-mark)] [--color-product-soft:color-mix(in_oklab,var(--color-p-edu-mark)_12%,transparent)]',
  xr: '[--product:var(--color-p-xr-mark)] [--product-ink:var(--color-p-xr-text)] [--color-product:var(--color-p-xr-mark)] [--color-product-soft:color-mix(in_oklab,var(--color-p-xr-mark)_12%,transparent)]',
}

export function productClass(id: ProductId): string {
  const fam = (PRODUCTS[id] ?? PRODUCTS.platform).id
  return PRODUCT_CLASS[fam] ?? PRODUCT_CLASS.platform!
}
