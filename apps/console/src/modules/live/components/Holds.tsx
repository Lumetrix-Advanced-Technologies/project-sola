import { memo } from 'react'
import { Link } from 'react-router'
import { Undo2 } from 'lucide-react'
import type { LiveClaim } from '@owletly/sdk/modules/live'
import { CopyButton, EmptyState, IconButton, Money, Tooltip, cn } from '@owletly/ui'
import { CLAIM_STATUS, reasonLabel } from '../lib/labels'
import { clock, dhakaTime, holdProgress, qty } from '../lib/format'
import { Bn, HoldRing, StateBadge } from './bits'
import { useNow } from '../../../lib/hooks'

const HoldRow = memo(function HoldRow({
  claim: c,
  now,
  fresh,
  canManage,
  onRelease,
}: {
  claim: LiveClaim
  now: number
  fresh: boolean
  canManage: boolean
  onRelease: (c: LiveClaim) => void
}) {
  const { left, fraction } = holdProgress(c.created_at, c.expires_at, now)
  const label = left > 0 ? `${clock(left)} left` : 'Expiring'
  return (
    <li className={cn('flex items-center gap-3 px-4 py-2.5', fresh && 'live-arrive')}>
      <HoldRing fraction={fraction} label={label} />
      <div className="min-w-0 flex-1">
        <p className="flex min-w-0 items-baseline gap-1.5 text-sm">
          <span className="font-mono text-[12px] font-semibold text-fg">{c.code}</span>
          {c.variant_label ? <span className="truncate text-fg-muted">{c.variant_label}</span> : null}
          <span className="tabular-nums text-fg-muted">×{qty(c.qty)}</span>
          <Money minor={c.value_minor} currency={c.currency} fraction="auto" className="ml-auto text-fg" />
        </p>
        <p className="flex min-w-0 items-baseline gap-1.5 text-xs text-fg-subtle">
          <Bn className="truncate">{c.author_name || 'Viewer'}</Bn>
          {c.release_reason === 'partial' || c.release_reason === 'qty_capped' ? (
            <span title={`Asked for ${qty(c.requested_qty)}`}>, {reasonLabel(c.release_reason).toLowerCase()}</span>
          ) : null}
          <span className={cn('ml-auto shrink-0 tabular-nums', fraction <= 0.2 ? 'font-medium text-degraded' : 'text-fg-muted')}>{label}</span>
        </p>
      </div>
      {canManage ? (
        <div className="flex shrink-0 items-center">
          {c.checkout_url ? <CopyButton text={c.checkout_url} label="Copy checkout link" size="sm" /> : null}
          <Tooltip content="Release: the link stops working and the stock goes back on sale">
            <IconButton aria-label={`Release ${c.code} held for ${c.author_name}`} size="sm" onClick={() => onRelease(c)}>
              <Undo2 />
            </IconButton>
          </Tooltip>
        </div>
      ) : null}
    </li>
  )
})

function ClosedRow({ claim: c }: { claim: LiveClaim }) {
  const meta = CLAIM_STATUS[c.status]
  const at = c.ordered_at ?? c.expired_at ?? c.released_at ?? c.cancelled_at ?? c.updated_at
  return (
    <li className="flex items-center gap-3 px-4 py-2">
      <StateBadge meta={meta} className="w-[84px] justify-start" />
      <div className="min-w-0 flex-1 text-sm">
        <p className="flex items-baseline gap-1.5">
          <span className="font-mono text-[12px] font-semibold text-fg">{c.code}</span>
          <span className="tabular-nums text-fg-muted">×{qty(c.qty)}</span>
          <Bn className="truncate text-fg-muted">{c.author_name}</Bn>
        </p>
        <p className="text-xs text-fg-subtle">
          {c.status === 'ordered' && c.order_id ? (
            <Link to={`/sales/orders/${c.order_id}`} className="font-mono text-fg-muted hover:text-fg hover:underline">
              {c.order_number || 'Order'}
            </Link>
          ) : (
            reasonLabel(c.release_reason) || meta.label
          )}
          <span className="tabular-nums">, {dhakaTime(at)}</span>
        </p>
      </div>
      <Money minor={c.status === 'ordered' && c.order_total_minor ? c.order_total_minor : c.value_minor} currency={c.currency} fraction="auto" className={cn('text-sm', c.status === 'ordered' ? 'text-fg' : 'text-fg-subtle')} />
    </li>
  )
}

/** Holds ticking down (soonest first), then what became of the rest. */
export function HoldsList({
  claims,
  fresh,
  canManage,
  onRelease,
  running,
}: {
  claims: LiveClaim[]
  fresh: Set<string>
  canManage: boolean
  onRelease: (c: LiveClaim) => void
  /** Tick the timers (off for ended sessions). */
  running: boolean
}) {
  const now = useNow(1000, running)
  const locked = claims.filter((c) => c.status === 'locked').sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at))
  const closed = claims.filter((c) => c.status !== 'locked').slice(0, 40)
  return (
    <div className="owletly-scroll min-h-0 flex-1 overflow-y-auto">
      {locked.length ? (
        <ul className="divide-y divide-line" aria-label="Stock held now">
          {locked.map((c) => (
            <HoldRow key={c.id} claim={c} now={now} fresh={fresh.has(c.id)} canManage={canManage} onRelease={onRelease} />
          ))}
        </ul>
      ) : (
        <EmptyState size="sm" title="Nothing held right now" description="When a viewer comments a code, the held stock appears here with its timer." />
      )}
      {closed.length ? (
        <>
          <h3 className="sticky top-0 z-[1] border-y border-line bg-surface-2 px-4 py-1.5 font-sans text-xs font-medium text-fg-subtle">Closed holds</h3>
          <ul className="divide-y divide-line" aria-label="Closed holds">
            {closed.map((c) => (
              <ClosedRow key={c.id} claim={c} />
            ))}
          </ul>
        </>
      ) : null}
    </div>
  )
}
