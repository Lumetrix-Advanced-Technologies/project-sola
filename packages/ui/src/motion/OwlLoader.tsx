import type { ReactNode } from 'react'
import { cn } from '../lib/cn'
import { OwlMark } from '../brand/OwlMark'
import type { ProductId } from '../brand/products'

export interface OwlLoaderProps {
  /**
   * page   fills the viewport (app boot, a lazy route) — the owl sits centred with its label under it
   * block  centred in its container with generous padding (a panel or card that is loading)
   * inline a small owl beside a label, inside text or a toolbar
   * Default block.
   */
  variant?: 'page' | 'block' | 'inline'
  /** What is loading, in words. Always announced; shown under the owl (page/block) or beside it (inline). */
  label?: ReactNode
  /** Hide the label visually (still announced). */
  hideLabel?: boolean
  /** Owl colour for the section ("keeper", "erp", …). Default the owl teal. */
  product?: ProductId
  /** "look-around" (default) for waiting on data; "thinking" while the AI composes. */
  mood?: 'look-around' | 'thinking'
  /** Wait this long before appearing, so fast loads never flash an owl. ms, default 150. */
  delay?: number
  className?: string
}

/**
 * The owletly loader: the owl glances around and bobs gently over its soft shadow (a calm 1.8 s loop).
 * role="status" + aria-busy, and it fades in after `delay` (CSS only). Reduced motion: a still owl and the label.
 */
export function OwlLoader({ variant = 'block', label = 'Loading…', hideLabel = false, product, mood = 'look-around', delay = 150, className }: OwlLoaderProps) {
  const size = variant === 'page' ? 72 : variant === 'block' ? 48 : 18
  const inline = variant === 'inline'
  return (
    <div
      role="status"
      aria-live="polite"
      aria-busy="true"
      className={cn(
        'owl-loader',
        inline ? 'inline-flex items-center gap-2 align-middle text-sm text-fg-muted' : 'flex flex-col items-center justify-center gap-3 text-center',
        variant === 'page' && 'fixed inset-0 z-[90] bg-bg',
        variant === 'block' && 'w-full px-6 py-12',
        className,
      )}
      style={{ animationDelay: `${delay}ms` }}
    >
      <span className={cn('owl-loader-figure relative inline-flex flex-col items-center', !inline && 'pb-1.5')}>
        <OwlMark size={size} state={mood} product={product} ears={!inline} className="owl-bob" />
        {inline ? null : <span aria-hidden="true" className="owl-loader-shadow" style={{ width: size * 0.62 }} />}
      </span>
      <span className={cn(hideLabel ? 'sr-only' : inline ? '' : 'text-sm text-fg-muted')}>{label}</span>
    </div>
  )
}
