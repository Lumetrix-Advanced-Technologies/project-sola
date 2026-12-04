import type { ReactNode } from 'react'
import { TriangleAlert } from 'lucide-react'
import { cn } from '@owletly/ui'
import type { fmtFor } from '../lib/lang'
import type { CheckoutCopy } from './copy'

/** A problem the shopper should read before going on (role=alert). */
export function Notice({ tone, className, children }: { tone: 'warn' | 'error'; className?: string; children: ReactNode }) {
  return (
    <div
      role="alert"
      className={cn(
        'flex items-start gap-2.5 rounded-lg border px-4 py-3 text-sm',
        tone === 'error' ? 'border-down/30 bg-down/6 text-fg' : 'border-degraded/30 bg-degraded/8 text-fg',
        className,
      )}
    >
      <TriangleAlert className={cn('mt-0.5 size-4 shrink-0', tone === 'error' ? 'text-down' : 'text-degraded')} aria-hidden="true" />
      <span>{children}</span>
    </div>
  )
}

/** "This link works until …". */
export function LinkExpiry({ t, f, expiresAt }: { t: CheckoutCopy; f: ReturnType<typeof fmtFor>; expiresAt: string }) {
  return <p className="mt-4 text-xs text-fg-subtle">{t.linkUntil(f.date(expiresAt))}</p>
}
