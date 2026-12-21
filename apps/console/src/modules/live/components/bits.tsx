import type { ReactNode } from 'react'
import { Badge, cn } from '@owletly/ui'
import type { LiveSessionStatus } from '@owletly/sdk/modules/live'
import { SESSION_STATUS, type StateMeta } from '../lib/labels'
import { hasBengali } from '../lib/format'

/** Status with icon + word, never colour alone. The hint is a native tooltip (the word already says it). */
export function StateBadge({ meta, className, title }: { meta: StateMeta; className?: string; title?: string }) {
  const Icon = meta.icon
  return (
    <Badge tone={meta.tone} icon={<Icon aria-hidden="true" />} className={className} title={title ?? meta.hint}>
      {meta.label}
    </Badge>
  )
}

/** The pulsing live dot (static under reduced motion: the global rule stops the animation). */
export function LiveDot({ className, still }: { className?: string; still?: boolean }) {
  return (
    <span className={cn('relative inline-flex size-2.5 shrink-0', className)} aria-hidden="true">
      {!still ? <span className="absolute inset-0 animate-ping rounded-full bg-[var(--live-mark)] opacity-60 motion-reduce:hidden" /> : null}
      <span className="relative inline-flex size-2.5 rounded-full bg-[var(--live-mark)]" />
    </span>
  )
}

/** Session status. "Live" gets the product dot instead of a status colour (live is not an alarm). */
export function SessionStatusBadge({ status, className }: { status: LiveSessionStatus; className?: string }) {
  const meta = SESSION_STATUS[status] ?? SESSION_STATUS.scheduled
  if (status === 'live') {
    return (
      <span
        title={meta.hint}
        className={cn(
          'inline-flex h-5 shrink-0 items-center gap-1.5 rounded-sm bg-product-soft px-1.5 text-2xs font-semibold text-[var(--live-ink)]',
          className,
        )}
      >
        <LiveDot className="size-2! [&>span]:size-2!" />
        Live
      </span>
    )
  }
  return <StateBadge meta={meta} className={className} />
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

/** A comment code / SKU: monospace, copyable, Latin digits always. */
export function Code({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn('font-mono text-[12px] font-medium tracking-tight text-fg', className)}>{children}</span>
}

/**
 * Hold timer ring: the arc drains as the hold runs out. Turns to the degraded colour in the last fifth and
 * carries the time as text, so the state never rests on colour alone.
 */
export function HoldRing({ fraction, size = 34, label }: { fraction: number; size?: number; label: string }) {
  const r = size / 2 - 3
  const c = 2 * Math.PI * r
  const f = Math.max(0, Math.min(1, fraction))
  const urgent = f <= 0.2
  return (
    <span className="relative inline-flex shrink-0 items-center justify-center" style={{ width: size, height: size }}>
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} className="-rotate-90" aria-hidden="true">
        <circle cx={size / 2} cy={size / 2} r={r} fill="none" stroke="var(--color-line)" strokeWidth="3" />
        <circle
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          stroke={urgent ? 'var(--color-degraded)' : 'var(--live-mark)'}
          strokeWidth="3"
          strokeLinecap="round"
          strokeDasharray={c}
          strokeDashoffset={c * (1 - f)}
          className="transition-[stroke-dashoffset] duration-1000 ease-linear"
        />
      </svg>
      <span className="sr-only">{label}</span>
    </span>
  )
}

/** Thin stacked meter: available vs held of what is on hand. */
export function StockMeter({ available, reserved, onHand, className }: { available: number; reserved: number; onHand: number; className?: string }) {
  const total = Math.max(onHand, available + reserved, 1)
  const a = Math.max(0, available) / total
  const h = Math.max(0, reserved) / total
  return (
    <div className={cn('flex h-1.5 w-full overflow-hidden rounded-full bg-line', className)} aria-hidden="true">
      {a > 0 ? <span className="h-full bg-fg-muted" style={{ width: `${a * 100}%` }} /> : null}
      {h > 0 ? <span className="ml-0.5 h-full bg-[var(--live-mark)]" style={{ width: `${h * 100}%` }} /> : null}
    </div>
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
