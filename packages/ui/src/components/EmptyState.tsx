import { useId, type CSSProperties, type ReactNode } from 'react'
import { cn } from '../lib/cn'

export interface EmptyStateProps {
  title: ReactNode
  description?: ReactNode
  /** Primary next step. Empty screens are an invitation to act. */
  action?: ReactNode
  /** Product colour for the dot. Defaults to the section's --product or accent. */
  color?: string
  icon?: ReactNode
  size?: 'sm' | 'md' | 'lg'
  className?: string
  children?: ReactNode
}

/**
 * The sola dot rising over its horizon — a quiet nod to the original sun mark.
 * Rings are hairlines in the dot colour at falling opacity.
 */
export function EmptyState({ title, description, action, color, icon, size = 'md', className, children }: EmptyStateProps) {
  const clipId = `sola-empty-${useId().replace(/:/g, '')}`
  const dot = color ?? 'var(--color-product)'
  const s = { sm: 64, md: 96, lg: 132 }[size]
  return (
    <div className={cn('flex flex-col items-center px-6 text-center', size === 'lg' ? 'py-16' : 'py-10', className)}>
      <div className="relative mb-6" style={{ width: s * 1.9, height: s * 0.95 } as CSSProperties} aria-hidden="true">
        <svg viewBox="0 0 190 95" className="absolute inset-0 size-full overflow-visible">
          <defs>
            {/* Everything below the horizon is hidden: the dot rises, it does not float. */}
            <clipPath id={clipId}>
              <rect x="-20" y="-20" width="230" height="115" />
            </clipPath>
          </defs>
          <g clipPath={`url(#${clipId})`}>
            {[88, 66, 46].map((r, i) => (
              <circle key={r} cx="95" cy="95" r={r} fill="none" stroke={dot} strokeOpacity={0.1 + i * 0.07} strokeWidth="1" />
            ))}
            <circle cx="95" cy="95" r="28" fill={dot} />
          </g>
          <line x1="0" x2="190" y1="95" y2="95" stroke="var(--color-line-strong)" strokeWidth="1" />
        </svg>
        {icon ? (
          <span className="absolute bottom-1.5 left-1/2 flex -translate-x-1/2 items-center text-white [&_svg]:size-5">{icon}</span>
        ) : null}
      </div>
      <h3 className={cn('font-display font-medium text-fg', size === 'sm' ? 'text-md' : 'text-lg')}>{title}</h3>
      {description ? <p className="mt-1.5 max-w-md text-sm text-fg-muted">{description}</p> : null}
      {action ? <div className="mt-5 flex flex-wrap items-center justify-center gap-2">{action}</div> : null}
      {children}
    </div>
  )
}
