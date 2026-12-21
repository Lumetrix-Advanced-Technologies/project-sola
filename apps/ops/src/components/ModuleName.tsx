import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import { OwlDot, cn, markColor, productOf } from '@owletly/ui'

/**
 * Module identity in dense UI (brand §3, §10): the owning product's owl face (owlERP's green owl, owlKEEPER's teal
 * owl, …) plus the name in Inter 500, with the technical id in mono. The parent's modules (identity, payments,
 * billing) and ops wear the owl teal. The colour never carries meaning on its own: the name always sits beside it.
 */
export function ModuleName({ id, name, to, showId = true, className }: { id: string; name?: string; to?: string; showId?: boolean; className?: string }) {
  const product = productOf(id)
  const body = (
    <>
      <OwlDot size={12} color={markColor(product.id)} className="shrink-0" />
      <span className="truncate font-medium text-fg">{name ?? moduleLabel(id)}</span>
      {showId ? <span className="shrink-0 font-mono text-2xs text-fg-subtle">{id}</span> : null}
    </>
  )
  const cls = cn('inline-flex min-w-0 items-center gap-2', className)
  return to ? (
    <Link to={to} className={cn(cls, 'rounded-sm outline-none hover:[&>span:nth-child(2)]:underline focus-visible:ring-2 focus-visible:ring-focus')}>
      {body}
    </Link>
  ) : (
    <span className={cls}>{body}</span>
  )
}

/** "owlERP books", "owletly identity", "owletly ops": the product's name and the module id, when no manifest name is at hand. */
export function moduleLabel(id: string): string {
  const p = productOf(id)
  return p.id === 'ops' ? p.name : `${p.name} ${id}`
}

/**
 * The module's product colour for accents inside its screens (theme aware: the master on light, the on-dark variant on
 * ink). @owletly/ui declares `--color-product: var(--product, …)` on :root, where it is computed once, so setting
 * `--product` alone never reaches bg-product / text-product. Re-declare the derived tokens on the element too.
 */
export function productStyle(id: string): CSSProperties {
  const c = markColor(productOf(id).id)
  return {
    '--product': c,
    '--color-product': c,
    '--color-product-soft': `color-mix(in oklab, ${c} 12%, transparent)`,
  } as CSSProperties
}
