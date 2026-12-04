import { Money, cn, formatMoney } from '@owletly/ui'
import { moneySplit, pctText, type SplitPart } from '../lib/money'

const SWATCH: Record<SplitPart['key'], string> = {
  // accent-strong (not the dot orange) keeps the kept share ≥ 3:1 against cream (brand §4.6)
  net: 'bg-accent-strong',
  fees: 'bg-fg-faint',
  refunded: 'bg-degraded',
  disputeLost: 'bg-down',
}

const NOTE: Record<SplitPart['key'], string> = {
  net: 'Yours after fees and refunds',
  fees: 'Charged by the provider',
  refunded: 'Sent back to shoppers',
  disputeLost: 'Taken back by the shopper’s bank',
}

/**
 * Where the money shoppers paid went: one bar split into what the merchant kept, provider fees, refunds and lost
 * disputes, with every part named and amounted underneath (never colour alone).
 */
export function MoneySplit({
  currency,
  volume,
  net,
  fees,
  refunded,
  disputeLost,
  className,
}: {
  currency: string
  volume: number
  net: number
  fees: number
  refunded: number
  disputeLost: number
  className?: string
}) {
  const parts = moneySplit({ volume, net, fees, refunded, disputeLost })
  if (!parts.length) return null
  const fmt = (m: number) => formatMoney(m, { currency, fraction: 'auto' })
  const summary = parts.map((p) => `${p.label} ${fmt(p.minor)} (${pctText(p.share)})`).join(', ')
  return (
    <div className={className}>
      <div role="img" aria-label={`Of ${fmt(volume)} paid: ${summary}`} className="flex h-3 w-full gap-0.5 overflow-hidden rounded-full bg-sunken">
        {parts.map((p) => (
          <span
            key={p.key}
            className={cn('h-full first:rounded-l-full last:rounded-r-full', SWATCH[p.key])}
            // tiny shares stay visible as a sliver
            style={{ flexGrow: p.share, flexBasis: 0, minWidth: 4 }}
          />
        ))}
      </div>
      <dl className="mt-4 grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-4">
        {(['net', 'fees', 'refunded', 'disputeLost'] as const).map((key) => {
          const p = parts.find((x) => x.key === key)
          const minor = key === 'net' ? net : key === 'fees' ? fees : key === 'refunded' ? refunded : disputeLost
          const label = key === 'net' ? 'Kept' : key === 'fees' ? 'Provider fees' : key === 'refunded' ? 'Refunded' : 'Lost disputes'
          return (
            <div key={key} className="min-w-0">
              <dt className="flex items-center gap-1.5 text-sm text-fg-muted">
                <span aria-hidden="true" className={cn('size-2.5 shrink-0 rounded-[3px]', SWATCH[key], !p && 'opacity-40')} />
                {label}
              </dt>
              <dd className="mt-1">
                <Money minor={minor} currency={currency} fraction="auto" className="font-display text-lg font-medium text-fg" />
                <span className="ml-1.5 text-xs text-fg-subtle">{p ? pctText(p.share) : '0%'}</span>
                <p className="mt-0.5 text-xs text-fg-subtle">{NOTE[key]}</p>
              </dd>
            </div>
          )
        })}
      </dl>
    </div>
  )
}
