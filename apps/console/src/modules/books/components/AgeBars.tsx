import { Link } from 'react-router'
import type { AgeBucket } from '@owletly/sdk/modules/books'
import { Money, Tooltip, cn, formatMoney } from '@owletly/ui'
import { AGE_BUCKET, AGE_BUCKETS } from '../lib/labels'

/**
 * Receivables (or payables) by age as a one-series bar list: the bucket name, a bar in the books colour
 * from a shared baseline, and the exact amount in text at the tip. Each row links to the report rows of
 * that bucket. Bars are a magnitude encoding only; the amount is always written out.
 */
export function AgeBars({
  totals,
  total,
  currency = 'BDT',
  linkTo,
  className,
}: {
  totals: Partial<Record<AgeBucket, number>>
  total: number
  currency?: string
  /** Where a bucket row leads (null = not a link). */
  linkTo?: (bucket: AgeBucket) => string | null
  className?: string
}) {
  const max = Math.max(1, ...AGE_BUCKETS.map((b) => totals[b] ?? 0))
  return (
    <ul className={cn('flex flex-col gap-1', className)}>
      {AGE_BUCKETS.map((b) => {
        const v = totals[b] ?? 0
        const pct = total > 0 ? Math.round((v / total) * 1000) / 10 : 0
        const width = v > 0 ? Math.max(1.5, (v / max) * 100) : 0
        const to = linkTo?.(b) ?? null
        const body = (
          <>
            <span className="w-[5.5rem] shrink-0 text-sm text-fg-muted">{AGE_BUCKET[b]}</span>
            <span className="relative h-3 min-w-16 flex-1" aria-hidden="true">
              <span className="absolute inset-y-0 left-0 w-px bg-line-strong" />
              {width > 0 ? <span className="absolute inset-y-0 left-0 rounded-r-[4px] bg-product" style={{ width: `${width}%` }} /> : null}
            </span>
            <Money minor={v} currency={currency} className={cn('shrink-0 text-right text-sm sm:w-32', v === 0 ? 'text-fg-faint' : 'text-fg')} />
          </>
        )
        const tip = `${AGE_BUCKET[b]}: ${formatMoney(v, { currency })} (${pct}% of the total)`
        return (
          <li key={b}>
            {to ? (
              <Tooltip content={tip}>
                <Link
                  to={to}
                  aria-label={tip}
                  className="-mx-2 flex items-center gap-3 rounded-md px-2 py-1.5 outline-none transition-colors hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
                >
                  {body}
                </Link>
              </Tooltip>
            ) : (
              <div className="flex items-center gap-3 py-1.5" aria-label={tip}>
                {body}
              </div>
            )}
          </li>
        )
      })}
    </ul>
  )
}
