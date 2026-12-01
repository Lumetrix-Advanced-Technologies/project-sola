import type { CSSProperties, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { Wordmark } from '../brand/Wordmark'
import { PRODUCT_ORDER, PRODUCTS } from '../brand/products'
import type { WordmarkProduct } from '../brand/wordmark.generated'

export interface AuthLayoutProps {
  /** Lockup shown on the brand panel and above the form on mobile. */
  product?: WordmarkProduct
  /** One plain sentence under the big mark. */
  statement?: ReactNode
  /** Show the product family under the statement (merchant console). */
  showFamily?: boolean
  /** Brand panel tone: cream (console) or ink (ops). */
  tone?: 'cream' | 'ink'
  children: ReactNode
  /** Small print under the form. */
  footer?: ReactNode
  className?: string
}

/**
 * Sign-in frame. The left panel is the brand moment: the sola dot rising over its horizon
 * (a nod to the original sun mark) — the only orchestrated animation in the product.
 */
export function AuthLayout({ product = 'platform', statement, showFamily = false, tone = 'cream', children, footer, className }: AuthLayoutProps) {
  const dot = PRODUCTS[product === 'platform' ? 'platform' : product].color
  const ink = tone === 'ink'
  return (
    <div className={cn('grid min-h-dvh bg-bg text-fg lg:grid-cols-[minmax(0,5fr)_minmax(0,6fr)]', className)}>
      <aside
        data-theme={ink ? 'dark' : undefined}
        className={cn('relative hidden overflow-hidden border-r border-line lg:flex lg:flex-col', ink ? 'bg-bg text-fg' : 'bg-surface-2')}
        style={{ '--product': dot } as CSSProperties}
      >
        <div className="flex flex-1 flex-col justify-between p-10 xl:p-14">
          <Wordmark product={product} size="md" className="text-fg" />
          <div className="flex flex-col gap-8">
            <Sunrise color={dot} />
            {statement ? <p className="max-w-[26ch] font-display text-[28px] font-medium leading-9 tracking-[-0.015em] text-fg">{statement}</p> : null}
            {showFamily ? (
              <ul className="flex max-w-md flex-wrap gap-x-5 gap-y-2.5" aria-label="Sola products">
                {PRODUCT_ORDER.map((id) => (
                  <li key={id}>
                    <Wordmark product={id} size="xs" className="text-fg" />
                  </li>
                ))}
              </ul>
            ) : null}
          </div>
        </div>
      </aside>
      <main className="flex min-h-dvh flex-col px-5 py-8 sm:px-10">
        <div className="lg:hidden">
          <Wordmark product={product} size="md" />
        </div>
        <div className="mx-auto flex w-full max-w-[380px] flex-1 flex-col justify-center py-10">{children}</div>
        {footer ? <div className="mx-auto w-full max-w-[380px] text-xs text-fg-subtle">{footer}</div> : null}
      </main>
    </div>
  )
}

/** The dot rising over a hairline horizon with three faint rings. Motion respects reduced-motion (global CSS). */
function Sunrise({ color }: { color: string }) {
  return (
    <svg viewBox="0 0 320 132" className="w-full max-w-[360px] overflow-visible" aria-hidden="true">
      <defs>
        <clipPath id="sola-horizon">
          <rect x="-40" y="-60" width="400" height="192" />
        </clipPath>
      </defs>
      <g clipPath="url(#sola-horizon)">
        {[124, 96, 70].map((r, i) => (
          <circle
            key={r}
            cx="160"
            cy="132"
            r={r}
            fill="none"
            stroke={color}
            strokeOpacity={0.14 + i * 0.08}
            className="sola-ring"
            style={{ animationDelay: `${220 + i * 90}ms` }}
          />
        ))}
        <circle cx="160" cy="132" r="44" fill={color} className="sola-sunrise" />
      </g>
      <line x1="0" x2="320" y1="132" y2="132" stroke="var(--color-line-strong)" strokeWidth="1" />
    </svg>
  )
}
