import type { ReactNode } from 'react'
import { Badge, cn } from '@owletly/ui'
import type { CampaignPhase, PrizeType, VoucherStatus } from '@owletly/sdk/modules/play'
import { PHASE, PRIZE_TYPE, VOUCHER_STATUS, type StateMeta } from '../lib/labels'
import { hasBengali } from '../lib/format'

export function StateBadge({ meta, className }: { meta: StateMeta; className?: string }) {
  const Icon = meta.icon
  return (
    <Badge tone={meta.tone} icon={<Icon aria-hidden="true" />} className={className} title={meta.hint}>
      {meta.label}
    </Badge>
  )
}

/** Campaign phase. "Running" gets the product wash and text-safe gold, not a status colour. */
export function PhaseBadge({ phase, className }: { phase: CampaignPhase; className?: string }) {
  const meta = PHASE[phase] ?? PHASE.draft
  if (phase === 'live') {
    const Icon = meta.icon
    return (
      <span
        title={meta.hint}
        className={cn('inline-flex h-5 shrink-0 items-center gap-1 rounded-sm bg-product-soft px-1.5 text-2xs font-semibold text-[var(--play-ink)] [&_svg]:size-3', className)}
      >
        <Icon aria-hidden="true" />
        {meta.label}
      </span>
    )
  }
  return <StateBadge meta={meta} className={className} />
}

export function VoucherBadge({ status, className }: { status: VoucherStatus; className?: string }) {
  return <StateBadge meta={VOUCHER_STATUS[status] ?? VOUCHER_STATUS.active} className={className} />
}

/** Prize type as icon + word (muted). */
export function PrizeTypeLabel({ type, className }: { type: PrizeType; className?: string }) {
  const t = PRIZE_TYPE[type] ?? PRIZE_TYPE.nothing
  const Icon = t.icon
  return (
    <span className={cn('inline-flex items-center gap-1 whitespace-nowrap text-xs text-fg-muted', className)}>
      <Icon className="size-3.5 shrink-0" aria-hidden="true" strokeWidth={1.75} />
      {t.label}
    </span>
  )
}

/** A swatch for a prize's segment colour (decorative: the label always carries the identity). */
export function Swatch({ color, className }: { color: string; className?: string }) {
  return <span aria-hidden="true" className={cn('inline-block size-3 shrink-0 rounded-full ring-1 ring-fg/15', className)} style={{ background: color || 'var(--color-fg-faint)' }} />
}

/** Bengali-aware text: lang="bn" (Hind Siliguri), ≥ 14 px, line height 1.6, no tracking. */
export function Bn({ children, className, as: As = 'span' }: { children: string | null | undefined; className?: string; as?: 'span' | 'p' | 'div' }) {
  if (!children) return null
  const bn = hasBengali(children)
  return (
    <As lang={bn ? 'bn' : undefined} className={cn(bn && 'text-[14px] leading-[1.6] tracking-normal', className)}>
      {children}
    </As>
  )
}

/** Small "label / value" pair for dense headers. */
export function Fact({ label, children, className }: { label: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn('flex min-w-0 flex-col', className)}>
      <span className="text-xs text-fg-subtle">{label}</span>
      <span className="truncate text-sm text-fg">{children}</span>
    </div>
  )
}

/** A thin meter (0..1) in text-safe gold, with an optional marker (e.g. the configured share). */
export function Meter({ value, className, label }: { value: number; className?: string; label: string }) {
  const v = Math.max(0, Math.min(1, value))
  return (
    <div role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(v * 100)} className={cn('h-1.5 w-full overflow-hidden rounded-full bg-line', className)}>
      <div className="h-full rounded-full bg-[var(--play-ink)]" style={{ width: `${v * 100}%` }} />
    </div>
  )
}
