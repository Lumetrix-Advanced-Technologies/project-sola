import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { ArrowRight, BellRing, Clock, Plus } from 'lucide-react'
import type { Connection, PlatformView } from '@owletly/sdk/modules/connect'
import { Badge, Button, buttonClass, cn, formatRelative } from '@owletly/ui'
import { channelHealth } from '../lib/health'
import { capabilityWords, connectionName, gateLine, infoOf, type ChannelKey } from '../lib/platforms'
import { NO_PERMISSION } from '../lib/access'
import { HealthPill, ModeBadge, PlatformTile } from './bits'

/** A platform in the "Add a channel" gallery: what it syncs, its mode, its gate in one honest line, and Connect. */
export function PlatformCard({
  platform: p,
  canManage,
  onConnect,
}: {
  platform: PlatformView
  canManage: boolean
  onConnect: (p: PlatformView) => void
}) {
  const info = infoOf(p.platform)
  const words = capabilityWords(p.capabilities)
  const unavailable = !p.available
  return (
    <GalleryCard
      channel={p.platform}
      name={p.name}
      mode={p.mode}
      pitch={info.pitch}
      syncs={words}
      gate={gateLine(p)}
      gateTone={unavailable ? 'warn' : 'muted'}
      connected={p.connections}
      action={
        <Button
          size="sm"
          variant={p.connections ? 'secondary' : 'primary'}
          icon={<Plus />}
          disabled={!canManage || unavailable}
          title={!canManage ? NO_PERMISSION : unavailable ? gateLine(p) : undefined}
          onClick={() => onConnect(p)}
          aria-label={`${p.connections ? 'Connect another' : 'Connect'} ${p.name}`}
        >
          {p.connections ? 'Connect another' : 'Connect'}
        </Button>
      }
    />
  )
}

export interface GalleryCardProps {
  channel: ChannelKey
  name: string
  mode: 'simulator' | 'live'
  pitch: string
  syncs: string[]
  gate: string
  gateTone?: 'muted' | 'warn'
  /** Connected accounts of this kind (a badge). */
  connected?: number
  connectedLabel?: string
  action: ReactNode
  secondary?: ReactNode
}

/** The shared card body for commerce platforms and Meta chat channels. */
export function GalleryCard({ channel, name, mode, pitch, syncs, gate, gateTone = 'muted', connected, connectedLabel, action, secondary }: GalleryCardProps) {
  const id = `card-${channel}`
  return (
    <article aria-labelledby={id} className="flex h-full flex-col gap-3 rounded-xl border border-line bg-surface p-4 shadow-xs">
      <header className="flex items-start gap-3">
        <PlatformTile platform={channel} size={40} />
        <div className="min-w-0 flex-1">
          <h3 id={id} className="line-clamp-2 text-md font-semibold text-fg">
            {name}
          </h3>
          <div className="mt-1 flex flex-wrap items-center gap-1.5">
            <ModeBadge mode={mode} />
            {connected ? <Badge tone="ok">{connectedLabel ?? `${connected} connected`}</Badge> : null}
          </div>
        </div>
      </header>
      <p className="text-sm text-fg-muted">{pitch}</p>
      <ul className="flex flex-wrap gap-1.5" aria-label={`What ${name} syncs`}>
        {syncs.map((w) => (
          <li key={w} className="rounded-md bg-fg/5 px-2 py-0.5 text-xs text-fg">
            {w}
          </li>
        ))}
      </ul>
      <p className={cn('mt-auto text-xs', gateTone === 'warn' ? 'text-degraded' : 'text-fg-subtle')}>{gate}</p>
      <div className="flex flex-wrap items-center gap-2">
        {action}
        {secondary}
      </div>
    </article>
  )
}

/** A connected channel on the home page: health, last sync, open alerts, and the way in. */
export function ConnectionRow({ connection: c }: { connection: Connection }) {
  const h = channelHealth(c)
  const alerts = c.health?.open_alerts ?? 0
  const last = c.health?.last_success_at ?? c.last_success_at
  const scheduled = Object.values(c.settings?.sync ?? {}).some(Boolean)
  return (
    <li>
      <Link
        to={`/apps/connections/${c.id}`}
        className="group flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border border-line bg-surface p-3 outline-none transition-colors duration-150 hover:border-line-strong focus-visible:ring-2 focus-visible:ring-focus sm:flex-nowrap"
      >
        <PlatformTile platform={c.platform} size={36} />
        <div className="min-w-0 flex-1 basis-40">
          <p className="truncate font-medium text-fg">{connectionName(c)}</p>
          <p className="truncate text-xs text-fg-subtle">
            {c.platform_name}
            {c.shop_domain && c.platform !== 'aliexpress' ? ` · ${c.shop_domain}` : ''}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs text-fg-subtle">
          <ModeBadge mode={c.mode} />
          <HealthPill connection={c} />
          <span className="flex items-center gap-1" title={h.detail}>
            <Clock className="size-3.5" aria-hidden="true" />
            {last ? `Synced ${formatRelative(last)}` : scheduled ? 'Not synced yet' : 'Used on demand'}
          </span>
          {alerts > 0 ? (
            <Badge tone="down" icon={<BellRing />}>
              {alerts} {alerts === 1 ? 'alert' : 'alerts'}
            </Badge>
          ) : null}
        </div>
        <ArrowRight className="hidden size-4 shrink-0 text-fg-subtle transition-transform duration-150 group-hover:translate-x-0.5 sm:block" aria-hidden="true" />
        <span className="sr-only">{h.detail}</span>
      </Link>
    </li>
  )
}

/** "Open" link styled as a button. */
export function OpenLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link to={to} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
      {children}
    </Link>
  )
}
