import type { ReactNode } from 'react'
import { RefreshCw, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError } from '@owletly/sdk'
import { Button, Skeleton, cn } from '@owletly/ui'

/** Plain-language headline for a problem+json error from the owletly API (owletly-core). */
function problemHeadline(error: unknown): string {
  if (!(error instanceof ProblemError)) return 'Something went wrong'
  if (error.isNetwork) return 'The Owletly API is not reachable from this browser'
  if (error.status === 400) return error.errors.length ? 'Some values are not valid' : 'The request was refused'
  if (error.status === 401) return 'Your session has ended'
  if (error.status === 403) return error.is('platform_admin_required') ? 'Platform admins only' : 'Not allowed for your operator account'
  if (error.status === 404) return 'Not found'
  if (error.status === 409) return 'Someone else changed this first'
  if (error.status === 422) return 'The change was refused'
  if (error.status === 503) return 'Temporarily unavailable'
  if (error.status >= 500) return 'The Owletly API failed to answer'
  return error.title || 'Request failed'
}

/**
 * A failed request, said plainly: what failed, the server's own detail, the problem code and status,
 * every field error, and a way to try again.
 */
export function ProblemNotice({
  error,
  onRetry,
  retrying,
  className,
  compact = false,
  shownOnFields,
}: {
  error: unknown
  onRetry?: () => void
  retrying?: boolean
  className?: string
  compact?: boolean
  /** Field paths already rendered on their inputs: listed here only when not shown there. */
  shownOnFields?: readonly string[]
}) {
  const p = error instanceof ProblemError ? error : null
  const fieldErrors = p ? p.errors.filter((e) => !shownOnFields?.includes(e.field)) : []
  const onFields = p ? p.errors.length - fieldErrors.length : 0
  const detail = p
    ? onFields && !fieldErrors.length
      ? 'Fix the highlighted fields and try again.'
      : p.detail || (p.title !== problemHeadline(p) ? p.title : '')
    : describeError(error)
  return (
    <div role="alert" className={cn('flex items-start gap-3 rounded-lg border border-down/30 bg-down/6 text-sm', compact ? 'px-3 py-2.5' : 'px-4 py-3.5', className)}>
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{problemHeadline(error)}</p>
        {detail ? <p className="mt-0.5 break-words text-fg-muted">{detail}</p> : null}
        {fieldErrors.length ? (
          <ul className="mt-2 flex flex-col gap-1">
            {fieldErrors.map((e, i) => (
              <li key={`${e.field}-${i}`} className="text-fg-muted">
                <code className="mr-1.5 rounded-xs bg-fg/6 px-1 py-0.5 font-mono text-2xs text-fg">{e.field}</code>
                {e.message}
              </li>
            ))}
          </ul>
        ) : null}
        {p && !p.isNetwork ? (
          <p className="mt-1.5 font-mono text-2xs text-fg-subtle">
            {p.status} {p.code}
          </p>
        ) : null}
      </div>
      {onRetry ? (
        <Button size="sm" variant="secondary" icon={<RefreshCw />} loading={retrying} onClick={onRetry}>
          Try again
        </Button>
      ) : null}
    </div>
  )
}

/** Skeleton rows for a table that is still loading. */
export function TableSkeleton({ rows = 6, className }: { rows?: number; className?: string }) {
  return (
    <div className={cn('flex flex-col gap-2.5 p-4', className)} aria-busy="true" aria-label="Loading">
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} className="h-5" style={{ width: `${92 - ((i * 13) % 30)}%` }} />
      ))}
    </div>
  )
}

/** Skeleton for a page body: a row of tiles, then a block. */
export function PageSkeleton({ tiles = 4 }: { tiles?: number }) {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {Array.from({ length: tiles }, (_, i) => (
          <Skeleton key={i} className="h-[104px] rounded-lg" />
        ))}
      </div>
      <Skeleton className="h-72 rounded-lg" />
    </div>
  )
}

/** Section title used inside pages (h2), with optional trailing controls. */
export function SectionTitle({ id, children, aside, description }: { id?: string; children: ReactNode; aside?: ReactNode; description?: ReactNode }) {
  return (
    <div className="mb-3 flex flex-wrap items-end justify-between gap-x-4 gap-y-2">
      <div className="min-w-0">
        <h2 id={id} className="font-display text-lg font-medium text-fg">
          {children}
        </h2>
        {description ? <p className="mt-0.5 text-sm text-fg-muted">{description}</p> : null}
      </div>
      {aside ? <div className="flex flex-wrap items-center gap-2">{aside}</div> : null}
    </div>
  )
}

/** A page section under its SectionTitle, labelled by it (`anchor` is the section's own id, for links to it). */
export function TitledSection({ id, anchor, className, title, description, aside, children }: { id: string; anchor?: string; className?: string; title: ReactNode; description?: ReactNode; aside?: ReactNode; children?: ReactNode }) {
  return (
    <section aria-labelledby={id} id={anchor} className={className}>
      <SectionTitle id={id} description={description} aside={aside}>
        {title}
      </SectionTitle>
      {children}
    </section>
  )
}
