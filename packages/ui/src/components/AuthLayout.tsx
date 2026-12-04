import { useState, type CSSProperties, type FocusEvent, type ReactNode } from 'react'
import { cn } from '../lib/cn'
import { Wordmark, type WordmarkProduct } from '../brand/Wordmark'
import { OwlMark } from '../brand/OwlMark'
import { PRODUCT_ORDER, PRODUCTS } from '../brand/products'

export interface AuthLayoutProps {
  /** Mark shown on the brand panel and above the form on mobile. */
  product?: WordmarkProduct
  /** One plain sentence beside the owl. */
  statement?: ReactNode
  /** Show the product family under the statement (merchant console). */
  showFamily?: boolean
  /** Brand panel tone: mist (console) or ink (ops). */
  tone?: 'cream' | 'mist' | 'ink'
  children: ReactNode
  /** Small print under the form. */
  footer?: ReactNode
  className?: string
}

function isPassword(t: EventTarget | null): boolean {
  return typeof HTMLInputElement !== 'undefined' && t instanceof HTMLInputElement && t.type === 'password'
}

/**
 * Sign-in frame. The left panel is the brand moment: the owl perched on its branch, its eyes following your
 * pointer — and politely shut while you type a password. Reduced motion: a still owl.
 */
export function AuthLayout({ product = 'platform', statement, showFamily = false, tone = 'mist', children, footer, className }: AuthLayoutProps) {
  const ink = tone === 'ink'
  const [shy, setShy] = useState(false)
  const info = PRODUCTS[product] ?? PRODUCTS.platform
  const onFocus = (e: FocusEvent) => setShy(isPassword(e.target))
  const onBlur = (e: FocusEvent) => {
    if (!isPassword(e.relatedTarget)) setShy(false)
  }
  return (
    <div className={cn('grid min-h-dvh bg-bg text-fg lg:grid-cols-[minmax(0,5fr)_minmax(0,6fr)]', className)}>
      <aside
        data-theme={ink ? 'dark' : undefined}
        className={cn('relative hidden overflow-hidden border-r border-line lg:flex lg:flex-col', ink ? 'bg-bg text-fg' : 'bg-surface-2')}
        style={{ '--product': info.color } as CSSProperties}
      >
        <div className="flex flex-1 flex-col justify-between p-10 xl:p-14">
          <Wordmark product={product} size="md" className="text-fg" />
          <div className="flex flex-col gap-8">
            <div className="flex flex-col items-start" aria-hidden="true">
              <OwlMark size={148} state={shy ? 'shy' : 'follow-pointer'} product={product} />
              <svg viewBox="0 0 240 12" className="-mt-1.5 w-[260px] overflow-visible">
                <path d="M4 6.5h232" stroke="var(--color-line-strong)" strokeWidth="3" strokeLinecap="round" />
                <path d="M49 2.5v4M71 2.5v4" stroke="var(--color-beak, #FCBF5A)" strokeWidth="3.5" strokeLinecap="round" />
              </svg>
            </div>
            {statement ? <p className="max-w-[26ch] font-display text-[28px] font-medium leading-9 tracking-[-0.015em] text-fg">{statement}</p> : null}
            {showFamily ? (
              <ul className="flex max-w-md flex-wrap gap-x-5 gap-y-2.5" aria-label="owletly products">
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
      <main className="flex min-h-dvh flex-col px-5 py-8 sm:px-10" onFocus={onFocus} onBlur={onBlur}>
        <div className="owl-hover-wink lg:hidden">
          <Wordmark product={product} size="md" owl={shy ? 'shy' : 'idle-blink'} />
        </div>
        <div className="mx-auto flex w-full max-w-[380px] flex-1 flex-col justify-center py-10">{children}</div>
        {footer ? <div className="mx-auto w-full max-w-[380px] text-xs text-fg-subtle">{footer}</div> : null}
      </main>
    </div>
  )
}
