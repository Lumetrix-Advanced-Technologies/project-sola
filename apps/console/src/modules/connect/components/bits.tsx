import type { CSSProperties, ReactNode } from 'react'
import { FlaskConical, Radio } from 'lucide-react'
import { Badge, PageContainer, PageHeader, StatusPill, cn } from '@owletly/ui'
import type { Connection } from '@owletly/sdk/modules/connect'
import { productStyle } from '../../../shell/productStyle'
import { channelHealth } from '../lib/health'
import { infoOf } from '../lib/platforms'

/**
 * connect belongs to the owletly parent (brand §8.4: platform screens use the parent accent; `productOf('connect')` is
 * `platform`). `--product` is set so `*-product` utilities and the empty-state dot follow it.
 */
export const CONNECT_STYLE = { ...productStyle('platform') } as CSSProperties

export interface ConnectPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  width?: 'default' | 'wide' | 'narrow'
  /** Under the header (tabs). */
  header?: ReactNode
  children: ReactNode
}

/** Page frame for every Apps & channels screen (DataTable's own scroller keeps sr-only table text clipped on phones). */
export function ConnectPage({ title, description, actions, crumbs, meta, width = 'default', header, children }: ConnectPageProps) {
  return (
    <div style={CONNECT_STYLE} className="min-h-full">
      <PageContainer width={width}>
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} className="pb-4">
          {header}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}

/** The platform's monogram tile (letters on a colour, never the platform's logo). Decorative: the name is beside it. */
export function PlatformTile({ platform, size = 40, className }: { platform: string; size?: number; className?: string }) {
  const info = infoOf(platform)
  return (
    <span
      aria-hidden="true"
      className={cn('inline-flex shrink-0 select-none items-center justify-center rounded-lg font-semibold tracking-tight', className)}
      style={{ width: size, height: size, background: info.bg, color: info.fg, fontSize: Math.round(size * 0.38) }}
    >
      {info.monogram}
    </span>
  )
}

/** TEST (simulator) or Live, always visible next to a platform. */
export function ModeBadge({ mode, className }: { mode: 'simulator' | 'live'; className?: string }) {
  return mode === 'simulator' ? (
    <Badge tone="degraded" icon={<FlaskConical />} className={className} title="Test mode: a simulated account. Nothing real is touched.">
      TEST
    </Badge>
  ) : (
    <Badge tone="ok" icon={<Radio />} className={className}>
      Live
    </Badge>
  )
}

/** Healthy / Lagging / Error / Rate-limited / Paused, with the reason on hover and for screen readers. */
export function HealthPill({ connection, className }: { connection: Connection; className?: string }) {
  const h = channelHealth(connection)
  return <StatusPill status={h.pill} label={h.label} title={h.detail} className={className} />
}

/** A labelled number for the summary rows. */
export function Stat({ label, value, hint, tone }: { label: ReactNode; value: ReactNode; hint?: ReactNode; tone?: 'down' | 'degraded' | 'ok' }) {
  return (
    <div className="min-w-0 rounded-lg border border-line bg-surface px-3 py-2.5">
      <dt className="truncate text-xs text-fg-subtle">{label}</dt>
      <dd className={cn('mt-0.5 text-lg font-semibold tabular-nums', tone === 'down' && 'text-down', tone === 'degraded' && 'text-degraded', tone === 'ok' && 'text-ok')}>
        {value}
      </dd>
      {hint ? <dd className="truncate text-xs text-fg-subtle">{hint}</dd> : null}
    </div>
  )
}

/** A calm one-paragraph notice (info / warning). */
export function Notice({ tone = 'info', icon, title, children, className, action }: { tone?: 'info' | 'warn'; icon?: ReactNode; title?: ReactNode; children?: ReactNode; className?: string; action?: ReactNode }) {
  return (
    <div
      className={cn(
        'flex flex-wrap items-start gap-3 rounded-lg border px-4 py-3 text-sm',
        tone === 'warn' ? 'border-degraded/30 bg-degraded/8' : 'border-line bg-surface-2',
        className,
      )}
    >
      {icon ? <span className={cn('mt-0.5 shrink-0 [&_svg]:size-4', tone === 'warn' ? 'text-degraded' : 'text-fg-subtle')}>{icon}</span> : null}
      <div className="min-w-0 flex-1 basis-60">
        {title ? <p className="font-medium text-fg">{title}</p> : null}
        {children ? <div className={cn('text-fg-muted', title ? 'mt-0.5' : '')}>{children}</div> : null}
      </div>
      {action ? <div className="flex shrink-0 gap-2">{action}</div> : null}
    </div>
  )
}
