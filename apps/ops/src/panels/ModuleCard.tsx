import { Link } from 'react-router'
import { Lock, OctagonX } from 'lucide-react'
import type { ModuleSummary } from '@owletly/sdk/modules/ops'
import { Badge, OwlDot, StatusPill, cn, markColor, productOf, type HealthStatus } from '@owletly/ui'
import { productStyle } from '../components/ModuleName'
import { featureName } from '../lib/family'
import { plural } from '../lib/format'

export interface ModuleCardProps {
  module: ModuleSummary
  /** Link target (usually /modules/{id}). Omit for a static card. */
  to?: string
  className?: string
}

const TIER_LABEL: Record<string, string> = { platform: 'Platform', core: 'Core', suite: 'Suite', extension: 'Extension' }

/**
 * One module at a glance: its owl in the product's colour and its feature name (the product itself heads the
 * group on the Modules page), technical id, tier, version, health and how many tenants have it on. A global kill
 * switch overrides everything else visually — it is the one state an operator must never miss.
 */
export function ModuleCard({ module, to, className }: ModuleCardProps) {
  const { manifest: m, health, enablement, kill_switches } = module
  const total = enablement.enabled + enablement.disabled
  const share = total ? enablement.enabled / total : 0
  const globalKill = kill_switches.find((k) => k.tenant_id === null)
  const tenantKills = kill_switches.filter((k) => k.tenant_id !== null).length
  const status: HealthStatus = globalKill ? 'down' : health.status
  const product = productOf(m.id)

  const body = (
    <>
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 items-start gap-2.5">
          {/* the product's owl; it winks once when the card is hovered (fine pointers only, owl-hover-wink) */}
          <OwlDot size={22} color={markColor(product.id)} className="mt-0.5" title={product.name} />
          <div className="min-w-0">
            <p className="truncate font-display text-md font-medium leading-6 text-fg">{featureName(m.name)}</p>
            <p className="font-mono text-xs text-fg-subtle">
              {m.id} <span className="text-fg-faint">v{m.version}</span>
            </p>
          </div>
        </div>
        <StatusPill status={status} label={globalKill ? 'Killed' : undefined} />
      </div>
      <p className="mt-3 line-clamp-2 min-h-10 text-sm text-fg-muted">{m.tagline}</p>
      <div className="mt-4 flex flex-col gap-1.5">
        <div className="flex items-baseline justify-between text-xs">
          <span className="text-fg-subtle">Enabled for</span>
          <span className="tabular-nums text-fg">
            {enablement.enabled} of {plural(total, 'tenant')}
          </span>
        </div>
        <div className="h-1 overflow-hidden rounded-full bg-sunken" role="img" aria-label={`${Math.round(share * 100)}% of tenants`}>
          {/* scaleX, not width: the bar grows on the compositor when the numbers change */}
          <div className="h-full origin-left rounded-full bg-product transition-transform duration-300 ease-out" style={{ transform: `scaleX(${share})` }} />
        </div>
      </div>
      <div className="mt-4 flex flex-wrap items-center gap-1.5">
        <Badge>{TIER_LABEL[m.tier] ?? m.tier}</Badge>
        {m.flags.length ? <Badge>{plural(m.flags.length, 'flag')}</Badge> : null}
        {m.actions.length ? <Badge>{plural(m.actions.length, 'action')}</Badge> : null}
        {module.settings_overrides ? <Badge>{plural(module.settings_overrides, 'tenant override')}</Badge> : null}
        {module.protected ? (
          <Badge icon={<Lock />} title="Platform module: cannot be killed or disabled">
            Protected
          </Badge>
        ) : null}
        {tenantKills ? (
          <Badge tone="degraded" icon={<OctagonX />}>
            Killed for {tenantKills} {tenantKills === 1 ? 'tenant' : 'tenants'}
          </Badge>
        ) : null}
      </div>
      {globalKill ? <p className="mt-3 border-t border-down/25 pt-3 text-xs text-down">Kill switch engaged: {globalKill.reason}</p> : null}
    </>
  )

  const cls = cn(
    'group block rounded-lg border bg-surface p-4 outline-none',
    globalKill ? 'border-down/40' : 'border-line',
    // owl-card (motion.css): lifts 1 px on hover (fine pointers), dips on press
    to && 'owl-card owl-hover-wink hover:border-line-strong hover:shadow-md focus-visible:ring-2 focus-visible:ring-focus',
    className,
  )
  // The owning product's colour (the parent's modules and ops wear the owl teal), theme aware.
  const style = productStyle(m.id)
  return to ? (
    <Link to={to} className={cls} style={style}>
      {body}
    </Link>
  ) : (
    <div className={cls} style={style}>
      {body}
    </div>
  )
}
