import type { ReactNode } from 'react'
import { Link } from 'react-router'
import type { Order } from '@owletly/sdk/modules/sales'
import type { Decision } from '@owletly/sdk/modules/shield'
import { Badge, Skeleton, Tooltip, cn } from '@owletly/ui'
import { DECISION, type Label } from '../lib/labels'
import { hasBengali, readablePhone, shortId } from '../lib/format'
import { decisionForScore } from '../lib/score'

/**
 * Text that may be Bengali (names, addresses, scripts): sets lang="bn" so the Bengali font stack applies, and
 * lifts it to the 14 px floor with 1.6 line height (brand guidelines §5).
 */
export function Bn({ children, className, as: As = 'span' }: { children: string | null | undefined; className?: string; as?: 'span' | 'p' | 'div' | 'li' }) {
  const bn = hasBengali(children)
  return (
    <As lang={bn ? 'bn' : undefined} className={cn(bn && 'font-bengali text-[14px] leading-[1.6]', className)}>
      {children}
    </As>
  )
}

/** Any status label: icon + word, never colour alone. */
export function LabelPill({ label, className, suffix }: { label: Label; className?: string; suffix?: ReactNode }) {
  const Icon = label.icon
  return (
    <Badge tone={label.tone} icon={<Icon aria-hidden="true" />} className={className}>
      {label.label}
      {suffix}
    </Badge>
  )
}

/** The three decisions share one quiet style: the word and its icon carry the meaning. */
export function DecisionBadge({ decision, className }: { decision: Decision | null | undefined; className?: string }) {
  if (!decision) return <span className="text-fg-faint">—</span>
  const d = DECISION[decision]
  if (!d) return <Badge className={className}>{decision}</Badge>
  const Icon = d.icon
  return (
    <Badge tone="neutral" icon={<Icon aria-hidden="true" />} className={cn('text-fg', className)}>
      {d.label}
    </Badge>
  )
}

/** Ordinal fill for a decision band (lightest = least strict). Token mixes; see ShieldPage SHIELD_STYLE. */
export const BAND_FILL: Record<Decision, string> = {
  auto_approve: 'color-mix(in oklab, var(--color-product) 22%, var(--color-surface))',
  voice_confirm: 'color-mix(in oklab, var(--color-product) 48%, var(--color-surface))',
  advance_fee: 'color-mix(in oklab, var(--color-product) 80%, var(--color-surface))',
}

/**
 * Score with a 0–100 track: the three bands as faint segments, the score as a tick. Tooltip-free so it
 * scans in a table; the number is always printed beside it.
 */
export function ScoreChip({ score, low, high, className }: { score: number; low: number; high: number; className?: string }) {
  const decision = decisionForScore(score, low, high)
  const s = Math.max(0, Math.min(100, score))
  return (
    <span className={cn('inline-flex items-center gap-2', className)}>
      <span className="w-7 text-right font-semibold tabular-nums text-fg">{score}</span>
      <span aria-hidden="true" className="relative hidden h-1.5 w-16 overflow-hidden rounded-full sm:block">
        <span className="absolute inset-y-0 left-0" style={{ width: `${low}%`, background: BAND_FILL.auto_approve }} />
        <span className="absolute inset-y-0" style={{ left: `${low}%`, width: `${high - low}%`, background: BAND_FILL.voice_confirm }} />
        <span className="absolute inset-y-0 right-0" style={{ width: `${100 - high}%`, background: BAND_FILL.advance_fee }} />
        <span className="absolute -inset-y-px w-0.5 rounded-full bg-fg ring-2 ring-surface" style={{ left: `calc(${s}% - 1px)` }} />
      </span>
      <span className="sr-only">out of 100, {DECISION[decision].label} band</span>
    </span>
  )
}

/** Order number + customer, linking to the shield order view. */
export function OrderCell({
  orderId,
  order,
  loading,
  link = true,
  sub,
}: {
  orderId: string
  order?: Order
  loading?: boolean
  link?: boolean
  sub?: ReactNode
}) {
  const number = order?.number || `Order ${shortId(orderId)}`
  const name = order?.pii_erased_at ? 'Erased customer' : order?.customer?.name
  return (
    <span className="flex min-w-0 flex-col">
      {link ? (
        <Link
          to={`/shield/orders/${orderId}`}
          onClick={(e) => e.stopPropagation()}
          className="w-fit whitespace-nowrap rounded-xs font-mono text-xs text-fg underline decoration-line-strong underline-offset-4 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
        >
          {number}
        </Link>
      ) : (
        <span className="whitespace-nowrap font-mono text-xs text-fg">{number}</span>
      )}
      {loading && !order ? <Skeleton className="mt-1 h-3 w-24" /> : name ? <Bn className="truncate text-sm text-fg-muted">{name}</Bn> : null}
      {sub}
    </span>
  )
}

export function Phone({ value }: { value: string | null | undefined }) {
  return <span className="font-mono text-xs tabular-nums">{readablePhone(value)}</span>
}

/** Quiet section: a title row and content, no box (pages decide when a card is needed). */
export function Section({
  title,
  description,
  actions,
  children,
  className,
  id,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  children: ReactNode
  className?: string
  id?: string
}) {
  return (
    <section aria-labelledby={id} className={cn('flex min-w-0 flex-col gap-3', className)}>
      <div className="flex flex-wrap items-end justify-between gap-x-4 gap-y-2">
        <div className="min-w-0">
          <h2 id={id} className="font-display text-md font-medium text-fg">
            {title}
          </h2>
          {description ? <p className="mt-0.5 max-w-prose text-sm text-fg-muted">{description}</p> : null}
        </div>
        {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
      {children}
    </section>
  )
}

/** A disabled control with the reason on hover/focus (permission-aware actions). */
export function Gate({ allowed, reason, children }: { allowed: boolean; reason: string; children: ReactNode }) {
  if (allowed) return children
  return (
    <Tooltip content={reason}>
      <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]">
        {children}
      </span>
    </Tooltip>
  )
}

/** Filter row above lists: wraps on phones, one line on desktop. */
export function FilterBar({ children, aside }: { children: ReactNode; aside?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-end justify-between gap-3">
      <div className="flex min-w-0 flex-wrap items-end gap-2.5">{children}</div>
      {aside ? <div className="flex items-center gap-2 text-sm text-fg-subtle">{aside}</div> : null}
    </div>
  )
}

/** Small label + value pair used in dense headers. */
export function Fact({ label, children, className }: { label: ReactNode; children: ReactNode; className?: string }) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-0.5', className)}>
      <span className="text-xs text-fg-subtle">{label}</span>
      <span className="min-w-0 text-sm text-fg">{children}</span>
    </div>
  )
}
