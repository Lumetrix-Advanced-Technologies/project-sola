import type { ReactNode } from 'react'
import { FlaskConical, Radio } from 'lucide-react'
import { Badge, Tooltip, cn } from '@owletly/ui'
import type { PaymentMode } from '@owletly/sdk/modules/payments'
import { DISPUTE_STATUS, REFUND_STATUS, modeLook, paymentStatusLook, type StatusLook } from '../lib/labels'

function Pill({ look, className }: { look: StatusLook; className?: string }) {
  const Icon = look.icon
  return (
    <Badge tone={look.tone} icon={<Icon aria-hidden="true" />} className={className}>
      {look.label}
    </Badge>
  )
}

export function PaymentStatusPill({ status, className }: { status: string; className?: string }) {
  return <Pill look={paymentStatusLook(status)} className={className} />
}

export function RefundStatusPill({ status }: { status: string }) {
  return <Pill look={REFUND_STATUS[status as keyof typeof REFUND_STATUS] ?? paymentStatusLook(status)} />
}

export function DisputeStatusPill({ status }: { status: string }) {
  return <Pill look={DISPUTE_STATUS[status as keyof typeof DISPUTE_STATUS] ?? paymentStatusLook(status)} />
}

/**
 * Simulator / test / live. Test modes are deliberately loud (dashed outline + flask) so nobody mistakes a
 * simulated payment for money in the bank.
 */
export function ModeBadge({ mode, className, withHint }: { mode: PaymentMode | string | undefined; className?: string; withHint?: boolean }) {
  const look = modeLook(mode)
  const badge = look.test ? (
    <Badge tone="degraded" icon={<FlaskConical aria-hidden="true" />} className={cn('border border-dashed border-degraded/50', className)}>
      {look.label}
      <span className="sr-only">: {look.hint}</span>
    </Badge>
  ) : (
    <Badge tone="ok" icon={<Radio aria-hidden="true" />} className={className}>
      {look.label}
    </Badge>
  )
  if (!withHint) return badge
  return (
    <Tooltip content={look.hint}>
      <span tabIndex={0} className="inline-flex rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-focus">
        {badge}
      </span>
    </Tooltip>
  )
}

/** A label/value line used in summaries where KeyValue's two columns are too wide (phones, side panels). */
export function Fact({ label, children, className }: { label: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn('flex min-w-0 items-baseline justify-between gap-4 py-2 text-sm', className)}>
      <dt className="shrink-0 text-fg-subtle">{label}</dt>
      <dd className="min-w-0 text-right text-fg">{children}</dd>
    </div>
  )
}

/** Mono provider identifiers (acct_…, simpay_…, invoice numbers) that wrap instead of widening the page. */
export function Mono({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn('break-all font-mono text-xs text-fg-muted', className)}>{children}</span>
}
