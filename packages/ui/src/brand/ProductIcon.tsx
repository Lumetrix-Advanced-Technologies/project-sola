import type { CSSProperties, HTMLAttributes } from 'react'
import { cn } from '../lib/cn'
import { OwlDot, type OwlDotProps } from './OwlMark'
import { PRODUCTS, type ProductId } from './products'

type AnyProduct = ProductId

export interface ProductIconProps extends HTMLAttributes<HTMLSpanElement> {
  product: AnyProduct
  size?: 'sm' | 'md' | 'lg'
}

const ICON_SIZE = { sm: 'size-6 rounded-sm [&>svg]:size-3.5', md: 'size-8 rounded-md [&>svg]:size-4', lg: 'size-11 rounded-lg [&>svg]:size-5' }

/** Product glyph (lucide) on a soft tile of the product colour. */
export function ProductIcon({ product, size = 'md', className, style, ...rest }: ProductIconProps) {
  const p = PRODUCTS[product]
  const Icon = p.icon
  return (
    <span
      aria-hidden="true"
      className={cn('inline-flex shrink-0 items-center justify-center text-product bg-product-soft', ICON_SIZE[size], className)}
      style={{ '--product': `var(--color-p-${p.id}-text, ${p.text})`, ...style } as CSSProperties}
      {...rest}
    >
      <Icon strokeWidth={1.75} />
    </span>
  )
}

export interface ProductMarkProps extends Omit<OwlDotProps, 'product' | 'color'> {
  product: AnyProduct
  /** Announce the product name (default) or stay decorative when a visible name sits next to it. */
  decorative?: boolean
}

/** The product's owl dot: the owl face in the product colour (owlERP green, owlLIVE blue, …). */
export function ProductMark({ product, decorative = false, size = 14, ...rest }: ProductMarkProps) {
  const p = PRODUCTS[product]
  return <OwlDot product={p.id} size={size} title={decorative ? undefined : p.name} {...rest} />
}

export interface ProductBadgeProps extends HTMLAttributes<HTMLSpanElement> {
  product: AnyProduct
}

/** Pill with the product owl and the product name. Text stays in ink; the owl carries identity. */
export function ProductBadge({ product, className, style, ...rest }: ProductBadgeProps) {
  const p = PRODUCTS[product]
  return (
    <span
      className={cn(
        'inline-flex h-6 items-center gap-1.5 rounded-full border border-line bg-surface pl-1.5 pr-2.5 text-xs font-medium text-fg-muted',
        className,
      )}
      style={{ '--product': p.color, ...style } as CSSProperties}
      {...rest}
    >
      <OwlDot product={p.id} size={14} />
      {p.name}
    </span>
  )
}
