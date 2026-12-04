import type { CSSProperties, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { OwlMark, type OwlState } from '../brand/OwlMark'

export interface EmptyStateProps {
  title: ReactNode
  description?: ReactNode
  /** Primary next step. Empty screens are an invitation to act. */
  action?: ReactNode
  /** Owl colour. Defaults to the section's product colour (--product) or the owl teal. */
  color?: string
  /** A small badge beside the owl naming what is empty (lucide icon). */
  icon?: ReactNode
  size?: 'sm' | 'md' | 'lg'
  /** The owl's mood. Default "sleepy-awake": nothing here yet, but the owl never sleeps. */
  mood?: Extract<OwlState, 'sleepy-awake' | 'idle-blink' | 'look-around' | 'static'>
  className?: string
  children?: ReactNode
}

/**
 * Nothing here yet: the owl perches on its branch, lids drooping… then snapping open. It never sleeps.
 * Calm 5.6 s loop; reduced motion shows the still owl.
 */
export function EmptyState({ title, description, action, color, icon, size = 'md', mood = 'sleepy-awake', className, children }: EmptyStateProps) {
  const owl = { sm: 40, md: 56, lg: 76 }[size]
  const face = color ?? 'var(--product, var(--color-owl))'
  return (
    <div className={cn('flex flex-col items-center px-6 text-center', size === 'lg' ? 'py-16' : 'py-10', className)}>
      <div className="relative mb-5 flex flex-col items-center" aria-hidden="true">
        <OwlMark size={owl} state={mood} color={face} />
        {/* the branch: a hairline with two tiny feet resting on it */}
        <svg viewBox="0 0 120 10" className="-mt-1 overflow-visible" style={{ width: owl * 1.9 } as CSSProperties}>
          <path d="M6 5.5h108" stroke="var(--color-line-strong)" strokeWidth="2.5" strokeLinecap="round" />
          <path d="M52 2.5v3M68 2.5v3" stroke="var(--color-beak, #FCBF5A)" strokeWidth="2.5" strokeLinecap="round" />
        </svg>
        {icon ? (
          <span className="absolute -right-3 top-1 flex size-7 items-center justify-center rounded-full border border-line bg-surface text-fg-muted shadow-xs [&_svg]:size-3.5">
            {icon}
          </span>
        ) : null}
      </div>
      <h3 className={cn('font-display font-medium text-fg', size === 'sm' ? 'text-md' : 'text-lg')}>{title}</h3>
      {description ? <p className="mt-1.5 max-w-md text-sm text-fg-muted">{description}</p> : null}
      {action ? <div className="mt-5 flex flex-wrap items-center justify-center gap-2">{action}</div> : null}
      {children}
    </div>
  )
}
