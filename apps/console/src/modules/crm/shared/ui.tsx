import type { ReactNode, SVGProps } from 'react'
import { Link, useLocation } from 'react-router'
import { Globe, PenLine, Radio, ShieldAlert, ShieldCheck, ShieldQuestion, Store, type LucideIcon } from 'lucide-react'
import { Badge, Tooltip, cn } from '@sola/ui'
import { channelLabel, LIFECYCLE, RISK_DECISION, riskBand, type LifecycleId } from './labels'
import { hasBengali, tagLabel } from './format'

/**
 * Text that may be Bengali (names, addresses, notes): sets lang="bn" so the Bengali font stack applies,
 * and lifts it to the 14 px floor for conjuncts (brand guidelines §5).
 */
export function Bn({ children, className, as: As = 'span' }: { children: string | null | undefined; className?: string; as?: 'span' | 'p' | 'div' }) {
  const bn = hasBengali(children)
  return (
    <As lang={bn ? 'bn' : undefined} className={cn(bn && 'text-[14px] leading-[1.6]', className)}>
      {children}
    </As>
  )
}

const LUCIDE_CHANNEL: Record<string, LucideIcon> = { live_stream: Radio, web: Globe, pos: Store, manual: PenLine }

/**
 * Monochrome channel marks in the lucide grid (24 px, 1.75 stroke, currentColor). Deliberately not the
 * platforms' brand colours: one product accent per screen.
 */
export function ChannelGlyph({ channel, className, ...rest }: { channel: string } & SVGProps<SVGSVGElement>) {
  const cls = cn('size-4 shrink-0', className)
  const Lucide = LUCIDE_CHANNEL[channel]
  if (Lucide) return <Lucide className={cls} strokeWidth={1.75} aria-hidden="true" />
  const common = {
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.75,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    className: cls,
    'aria-hidden': true,
    ...rest,
  }
  if (channel === 'instagram')
    return (
      <svg {...common}>
        <rect x="3.5" y="3.5" width="17" height="17" rx="5" />
        <circle cx="12" cy="12" r="3.75" />
        <circle cx="17" cy="7" r="0.6" fill="currentColor" stroke="none" />
      </svg>
    )
  if (channel === 'whatsapp')
    return (
      <svg {...common}>
        <path d="M4.2 19.8l1.1-3.9A8.5 8.5 0 1 1 8.4 19l-4.2.8z" />
        <path d="M9.2 8.6c.2-.4.5-.5.8-.5h.4c.2 0 .4.1.5.4l.6 1.4c.1.2 0 .5-.1.6l-.5.6c.6 1.1 1.5 2 2.6 2.6l.6-.5c.2-.2.4-.2.6-.1l1.4.6c.3.1.4.3.4.5v.4c0 .3-.2.6-.5.8-.6.4-1.4.5-2.1.2a8.4 8.4 0 0 1-4.4-4.4c-.3-.7-.2-1.5.2-2.1z" />
      </svg>
    )
  return (
    <svg {...common}>
      <path d="M12 3.5c-4.8 0-8.5 3.5-8.5 8 0 2.4 1 4.5 2.8 5.9v3.1l2.9-1.6c.9.3 1.8.4 2.8.4 4.8 0 8.5-3.5 8.5-8s-3.7-7.8-8.5-7.8z" />
      <path d="M7.5 13.6l3-3.2 2 1.8 3.9-2.6-3 3.3-2-1.8z" />
    </svg>
  )
}

/** Glyph + channel name (filters, detail headers); glyph-only with a tooltip when `compact`. */
export function ChannelName({ channel, compact, className }: { channel: string | null | undefined; compact?: boolean; className?: string }) {
  if (!channel) return <span className="text-fg-faint">—</span>
  const label = channelLabel(channel)
  if (compact)
    return (
      <Tooltip content={label}>
        <span tabIndex={0} aria-label={label} className={cn('inline-flex rounded-sm text-fg-muted outline-none focus-visible:ring-2 focus-visible:ring-accent/40', className)}>
          <ChannelGlyph channel={channel} />
        </span>
      </Tooltip>
    )
  return (
    <span className={cn('inline-flex items-center gap-1.5 text-fg-muted', className)}>
      <ChannelGlyph channel={channel} />
      <span>{label}</span>
    </span>
  )
}

export function LifecycleBadge({ lifecycle }: { lifecycle: string }) {
  const l = LIFECYCLE[lifecycle as LifecycleId]
  if (!l) return <Badge>{lifecycle}</Badge>
  return (
    <Badge tone={l.tone} title={l.hint}>
      {l.label}
    </Badge>
  )
}

/**
 * sola shield's verdict: decision word + score, icon by band. Never colour alone; never "fraud".
 * `score` null → "Not assessed".
 */
export function RiskBadge({
  score,
  decision,
  compact,
  className,
}: {
  score: number | null | undefined
  decision?: string | null
  /** Tables: "Voice confirm 52" (the full sentence stays in the tooltip). */
  compact?: boolean
  className?: string
}) {
  if (score === null || score === undefined) {
    return (
      <Badge className={className} icon={<ShieldQuestion aria-hidden="true" />}>
        Not assessed
      </Badge>
    )
  }
  const band = riskBand(score)
  const d = decision ? RISK_DECISION[decision] : undefined
  const Icon = band.tone === 'ok' ? ShieldCheck : band.tone === 'down' ? ShieldAlert : ShieldQuestion
  return (
    <Badge tone={d?.tone ?? band.tone} className={className} icon={<Icon aria-hidden="true" />} title={`sola shield risk score ${score} of 100 (${band.label.toLowerCase()})`}>
      {d ? (compact ? `${d.label} ${score}` : `${d.label}, score ${score}`) : `Risk ${score}`}
    </Badge>
  )
}

/** A contact tag; `risk:*` system tags get the warning tone. */
export function TagChip({ tag, onRemove, className }: { tag: string; onRemove?: () => void; className?: string }) {
  const system = tag.startsWith('risk:')
  return (
    <span
      className={cn(
        'inline-flex h-6 max-w-full items-center gap-1 rounded-sm border px-1.5 text-xs',
        system ? 'border-down/30 bg-down/8 text-down' : 'border-line bg-surface-2 text-fg-muted',
        className,
      )}
    >
      <Bn className="truncate">{tagLabel(tag)}</Bn>
      {onRemove ? (
        <button
          type="button"
          onClick={onRemove}
          aria-label={`Remove tag ${tag}`}
          className="-mr-0.5 inline-flex size-4 items-center justify-center rounded-xs text-fg-subtle outline-none hover:bg-fg/8 hover:text-fg focus-visible:ring-2 focus-visible:ring-accent/40"
        >
          <svg viewBox="0 0 16 16" className="size-3" aria-hidden="true">
            <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" />
          </svg>
        </button>
      ) : null}
    </span>
  )
}

export interface AreaNavItem {
  to: string
  label: string
  icon: LucideIcon
  /** Active when the path matches; default: exact or a sub-path. */
  match?: (pathname: string) => boolean
}

/** An area's own tab navigation (the sidebar lists one entry per area). Underline in the product colour. */
export function AreaNav({ items, label, aside, className }: { items: AreaNavItem[]; label: string; aside?: ReactNode; className?: string }) {
  const { pathname } = useLocation()
  return (
    <div className={cn('mb-6 flex min-w-0 items-center justify-between gap-3 border-b border-line', className)}>
      <nav aria-label={label} className="sola-scroll -mb-px flex min-w-0 gap-5 overflow-x-auto">
        {items.map((it) => {
          const Icon = it.icon
          const active = it.match ? it.match(pathname) : pathname === it.to || pathname.startsWith(`${it.to}/`)
          return (
            <Link
              key={it.to}
              to={it.to}
              aria-current={active ? 'page' : undefined}
              className={cn(
                'flex h-11 shrink-0 items-center gap-1.5 border-b-2 text-sm outline-none transition-colors duration-150 focus-visible:text-fg',
                active ? 'border-product font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
              )}
            >
              <Icon className="size-4" aria-hidden="true" />
              {it.label}
            </Link>
          )
        })}
      </nav>
      {aside ? <div className="flex shrink-0 items-center gap-2 pb-1">{aside}</div> : null}
    </div>
  )
}

/** Section heading inside a card or column: sentence case, no eyebrow. */
export function SectionTitle({ children, aside, className }: { children: ReactNode; aside?: ReactNode; className?: string }) {
  return (
    <div className={cn('flex items-center justify-between gap-3', className)}>
      <h2 className="font-display text-md font-medium text-fg">{children}</h2>
      {aside}
    </div>
  )
}

/**
 * Wrap a long row of PageHeader actions. PageHeader's action box is `shrink-0` (max-content wide), so on a
 * phone four buttons overflow sideways; capping this wrapper to the viewport lets them wrap instead.
 */
export function HeaderActions({ children }: { children: ReactNode }) {
  return <div className="flex max-w-[calc(100vw-2.5rem)] flex-wrap items-center gap-2 md:max-w-none">{children}</div>
}
