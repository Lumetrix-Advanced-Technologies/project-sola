import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

export interface PageHeaderProps {
  title: ReactNode
  description?: ReactNode
  /** Primary + secondary actions, right-aligned. */
  actions?: ReactNode
  /** Breadcrumb / back link above the title. */
  crumbs?: ReactNode
  /** Badges or facts under the title. */
  meta?: ReactNode
  /** Tabs or filters attached to the bottom edge. */
  children?: ReactNode
  className?: string
}

export function PageHeader({ title, description, actions, crumbs, meta, children, className }: PageHeaderProps) {
  return (
    <header className={cn('flex flex-col gap-4 pb-6', className)}>
      {crumbs ? <div className="flex items-center gap-1.5 text-sm text-fg-subtle">{crumbs}</div> : null}
      <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <div className="min-w-0 max-w-3xl">
          <h1 className="font-display text-2xl font-semibold text-fg">{title}</h1>
          {description ? <p className="mt-1.5 text-base text-fg-muted">{description}</p> : null}
          {meta ? <div className="mt-3 flex flex-wrap items-center gap-2">{meta}</div> : null}
        </div>
        {/* Capped at the row's width (never shrink-0): on a narrow screen the actions take their own line and wrap
            there instead of pushing the page sideways (BUG-0244). */}
        {actions ? <div className="flex min-w-0 max-w-full flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
      {children}
    </header>
  )
}

/** Standard page gutter + max width. */
export function PageContainer({ children, className, width = 'default' }: { children: ReactNode; className?: string; width?: 'default' | 'wide' | 'narrow' }) {
  return (
    <div
      className={cn(
        'mx-auto w-full px-4 py-6 sm:px-6 lg:px-8 lg:py-8',
        width === 'default' && 'max-w-[1280px]',
        width === 'wide' && 'max-w-[1600px]',
        width === 'narrow' && 'max-w-[760px]',
        className,
      )}
    >
      {children}
    </div>
  )
}
