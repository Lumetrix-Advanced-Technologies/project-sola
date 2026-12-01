import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import { cn, productOf } from '@sola/ui'

/**
 * Module identity in dense UI (brand §9): an 8 px dot in the owning product's colour plus the name in
 * Inter 500, with the technical id in mono. identity and ops carry the parent orange dot, never ink
 * (which would vanish on the dark theme). The colour never carries meaning on its own.
 */
export function ModuleName({ id, name, to, showId = true, className }: { id: string; name?: string; to?: string; showId?: boolean; className?: string }) {
  const product = productOf(id)
  const body = (
    <>
      <span className="size-2 shrink-0 rounded-full" style={{ background: product.color } as CSSProperties} aria-hidden="true" />
      <span className="truncate font-medium text-fg">{name ?? `sola ${id}`}</span>
      {showId ? <span className="shrink-0 font-mono text-2xs text-fg-subtle">{id}</span> : null}
    </>
  )
  const cls = cn('inline-flex min-w-0 items-center gap-2', className)
  return to ? (
    <Link to={to} className={cn(cls, 'rounded-sm outline-none hover:[&>span:nth-child(2)]:underline focus-visible:ring-2 focus-visible:ring-accent/40')}>
      {body}
    </Link>
  ) : (
    <span className={cls}>{body}</span>
  )
}

/**
 * The module's product colour for accents inside its screens. @sola/ui declares
 * `--color-product: var(--product, …)` on :root, where it is computed once, so setting `--product` alone
 * never reaches bg-product / text-product. Re-declare the derived tokens on the element too.
 */
export function productStyle(id: string): CSSProperties {
  const c = productOf(id).color
  return {
    '--product': c,
    '--color-product': c,
    '--color-product-soft': `color-mix(in oklab, ${c} 12%, transparent)`,
  } as CSSProperties
}
