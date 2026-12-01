import type { CSSProperties, HTMLAttributes } from 'react'
import { cn } from '../lib/cn'
import { PRODUCTS, type ProductId } from './products'

export interface ProductIconProps extends HTMLAttributes<HTMLSpanElement> {
  product: ProductId
  size?: 'sm' | 'md' | 'lg'
}

const ICON_SIZE = { sm: 'size-6 rounded-sm [&>svg]:size-3.5', md: 'size-8 rounded-md [&>svg]:size-4', lg: 'size-11 rounded-lg [&>svg]:size-5' }

/** Product glyph on a soft tile of the product colour. */
export function ProductIcon({ product, size = 'md', className, style, ...rest }: ProductIconProps) {
  const p = PRODUCTS[product]
  const Icon = p.icon
  return (
    <span
      aria-hidden="true"
      className={cn('inline-flex shrink-0 items-center justify-center text-product bg-product-soft', ICON_SIZE[size], className)}
      style={{ '--product': p.color, ...style } as CSSProperties}
      {...rest}
    >
      <Icon strokeWidth={1.75} />
    </span>
  )
}

export interface ProductBadgeProps extends HTMLAttributes<HTMLSpanElement> {
  product: ProductId
}

/** Pill with the product dot and lowercase product name. Text stays in ink; the dot carries identity. */
export function ProductBadge({ product, className, style, ...rest }: ProductBadgeProps) {
  const p = PRODUCTS[product]
  return (
    <span
      className={cn(
        'inline-flex h-6 items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 text-xs font-medium text-fg-muted',
        className,
      )}
      style={{ '--product': p.color, ...style } as CSSProperties}
      {...rest}
    >
      <span className="size-2 rounded-full bg-product" aria-hidden="true" />
      {p.name}
    </span>
  )
}
