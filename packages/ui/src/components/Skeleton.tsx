import type { HTMLAttributes } from 'react'
import { cn } from '../lib/cn'

/**
 * Placeholder block. A soft owl-teal sheen sweeps across it (transform only — the gradient is painted once and
 * slid by the compositor). Reduced motion: a still block.
 */
export function Skeleton({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div aria-hidden="true" className={cn('owl-skeleton rounded-sm', className)} {...rest} />
}

/** A few lines of skeleton text. */
export function SkeletonText({ lines = 3, className, label = 'Loading' }: { lines?: number; className?: string; label?: string }) {
  return (
    <div className={cn('flex flex-col gap-2', className)} role="status" aria-busy="true" aria-label={label}>
      {Array.from({ length: lines }, (_, i) => (
        <Skeleton key={i} className={cn('h-3', i === lines - 1 ? 'w-2/3' : 'w-full')} />
      ))}
    </div>
  )
}
