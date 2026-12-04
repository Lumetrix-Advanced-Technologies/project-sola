import type { CampaignStats, VoucherStats } from '@owletly/sdk/modules/play'
import { Money, cn } from '@owletly/ui'
import { bp, pct } from '../lib/format'

/**
 * What became of the vouchers won: one 100% bar split by state. States are status (used = ok), so each segment
 * carries its word and count in the legend below, never colour alone; segments are separated by a 2px surface gap.
 */
export function VoucherSplit({ v, currency }: { v: VoucherStats; currency: string }) {
  const parts = [
    { key: 'redeemed', label: 'Used', n: v.redeemed, cls: 'bg-ok' },
    { key: 'active', label: 'Unused', n: v.active, cls: 'bg-[var(--play-ink)]' },
    { key: 'expired', label: 'Expired', n: v.expired, cls: 'bg-fg-faint' },
    { key: 'voided', label: 'Cancelled', n: v.voided, cls: 'bg-line-strong' },
  ]
  const total = Math.max(1, v.issued)
  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-baseline justify-between gap-3">
        <p className="text-sm text-fg-muted">
          <span className="text-[22px] font-semibold text-fg">{bp(v.redemption_rate_bp, 0)}</span> of {v.issued} vouchers used
        </p>
        <p className="text-right text-xs text-fg-subtle">
          <Money minor={v.discount_minor} currency={currency} fraction="auto" className="text-sm font-medium text-fg" />
          <span className="block">given as discounts</span>
        </p>
      </div>
      {v.issued ? (
        <div className="flex h-2.5 w-full gap-0.5 overflow-hidden rounded-full" aria-hidden="true">
          {parts
            .filter((p) => p.n > 0)
            .map((p) => (
              <span key={p.key} className={cn('h-full first:rounded-l-full last:rounded-r-full', p.cls)} style={{ width: `${(p.n / total) * 100}%` }} title={`${p.label}: ${p.n}`} />
            ))}
        </div>
      ) : (
        <div className="h-2.5 w-full rounded-full bg-line" aria-hidden="true" />
      )}
      <ul className="grid grid-cols-2 gap-x-4 gap-y-1 text-xs sm:grid-cols-4">
        {parts.map((p) => (
          <li key={p.key} className="flex items-center gap-1.5 text-fg-muted">
            <span aria-hidden="true" className={cn('size-2 shrink-0 rounded-full', p.cls)} />
            {p.label}
            <span className="ml-auto font-medium tabular-nums text-fg sm:ml-0">{p.n}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** Links sent → opened → played: an ordered funnel, one hue, each step labelled with its count and share. */
export function LinkFunnel({ links }: { links: CampaignStats['links'] }) {
  const steps = [
    { label: 'Links sent', n: links.issued },
    { label: 'Opened', n: links.opened },
    { label: 'Played', n: links.played },
  ]
  const top = Math.max(1, links.issued)
  return (
    <ol className="flex flex-col gap-2.5">
      {steps.map((s, i) => (
        <li key={s.label} className="grid grid-cols-[88px_minmax(0,1fr)_88px] items-center gap-3 text-sm">
          <span className="text-fg-muted">{s.label}</span>
          <span className="relative h-2 rounded-full bg-line" aria-hidden="true">
            <span className="absolute inset-y-0 left-0 rounded-full bg-[var(--play-ink)]" style={{ width: `${(s.n / top) * 100}%`, opacity: 1 - i * 0.18 }} />
          </span>
          <span className="text-right tabular-nums text-fg">
            {s.n}
            {i > 0 && links.issued ? <span className="ml-1 text-xs text-fg-subtle">{pct(s.n / links.issued, 0)}</span> : null}
          </span>
        </li>
      ))}
    </ol>
  )
}
