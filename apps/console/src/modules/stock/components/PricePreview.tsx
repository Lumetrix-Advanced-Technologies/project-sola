import { useMemo } from 'react'
import { Link } from 'react-router'
import { CalendarDays, Info } from 'lucide-react'
import { Card, DateTime, Input, Skeleton, cn, formatDateTime, formatMoney } from '@owletly/ui'
import type { Category, PriceEvent, ProductDetail } from '@owletly/sdk/modules/stock'
import { useQuote } from '../lib/hooks'
import { ProblemNotice } from '../lib/problem'
import { EVENT_KIND } from '../lib/labels'
import { formatSeason, normalizeMonths } from '../lib/season'
import { dhakaDate, dhakaDayStart, dhakaMonth, monthStart } from '../lib/dates'
import { QuotePrice, RuleBadge, sentenceCase } from './QuoteBits'
import { YearTimeline, type TimelineBar } from './YearTimeline'

/**
 * Price events that can apply to a product's workspace price: its own, its template's, its category (and ancestors'),
 * store-wide. Promotions limited to branches (B7) are left out: the preview is the workspace quote, which never
 * includes them (the branch prices card is where a branch's price shows).
 */
export function eventsForProduct(events: PriceEvent[], p: Pick<ProductDetail, 'id' | 'parent_id' | 'category_id'>, categories: Map<string, Category>): PriceEvent[] {
  const cats = new Set<string>()
  let c = p.category_id ? categories.get(p.category_id) : undefined
  let guard = 0
  while (c && guard++ < 8) {
    cats.add(c.id)
    c = c.parent_id ? categories.get(c.parent_id) : undefined
  }
  if (p.category_id) cats.add(p.category_id)
  return events.filter(
    (e) =>
      !e.archived_at &&
      !e.branch_ids?.length &&
      (e.scope === 'all' ||
        (e.scope === 'product' && (e.product_id === p.id || (p.parent_id && e.product_id === p.parent_id))) ||
        (e.scope === 'category' && e.category_id && cats.has(e.category_id))),
  )
}

/** "10% off" / "fixed ৳1,290" (a fixed price in the event's own currency: "fixed A$45" for AUD, BUG-1024). */
export function eventDiscount(e: PriceEvent): string {
  if (e.percent_off_bps !== null && e.percent_off_bps !== undefined) return `${(e.percent_off_bps / 100).toLocaleString('en-US', { maximumFractionDigits: 2 })}% off`
  if (e.price_minor !== null && e.price_minor !== undefined) return `fixed ${formatMoney(e.price_minor, { currency: e.currency, fraction: 'auto' })}`
  return ''
}

/** Dates worth previewing: today, each upcoming event start, and the next season flips. */
function quickDates(events: PriceEvent[], months: number[], seasonal: boolean, now: Date) {
  const today = dhakaDate(now)
  const out: Array<{ date: string; label: string }> = [{ date: today, label: 'Today' }]
  for (const e of [...events].sort((a, b) => a.starts_at.localeCompare(b.starts_at))) {
    const d = dhakaDate(e.starts_at)
    if (d > today && !out.some((o) => o.date === d)) out.push({ date: d, label: e.name })
    if (out.length >= 5) break
  }
  if (seasonal && months.length && months.length < 12) {
    const set = new Set(months)
    let inSeason = set.has(dhakaMonth(now))
    for (let i = 1; i <= 12; i++) {
      const start = monthStart(now, i)
      const m = Number(start.slice(5, 7))
      if (set.has(m) !== inSeason) {
        out.push({ date: start, label: set.has(m) ? 'Season starts' : 'Season ends' })
        inSeason = set.has(m)
        if (out.filter((o) => o.label.startsWith('Season')).length >= 2) break
      }
    }
  }
  return out.sort((a, b) => a.date.localeCompare(b.date))
}

export interface PricePreviewProps {
  product: ProductDetail
  events: PriceEvent[]
  eventsLoading?: boolean
  date: string
  onDateChange: (date: string) => void
  /** Unsaved edits that change pricing (the quote only knows the saved product). */
  dirty?: boolean
}

/**
 * "What does this cost, and why" for any day of the coming year: the live quote from the server (rule + plain
 * explanation) beside the year with the product's season band and every price event that can apply to it.
 */
export function PricePreview({ product, events, eventsLoading, date, onDateChange, dirty }: PricePreviewProps) {
  const now = useMemo(() => new Date(), [])
  const today = dhakaDate(now)
  const at = date === today ? undefined : date
  const quote = useQuote(product.id, at)
  const months = normalizeMonths(product.active_months)
  const q = quote.data ?? (date === today ? product.quote : undefined)

  const bars: TimelineBar[] = events.map((e) => ({
    id: e.id,
    label: e.name,
    sub: [EVENT_KIND[e.kind].label, eventDiscount(e), e.scope === 'all' ? 'whole store' : e.scope === 'category' ? 'category' : 'this product'].filter(Boolean).join(', '),
    kind: e.kind,
    start: e.starts_at,
    end: e.ends_at,
    detail: (
      <>
        <span>{eventDiscount(e)}</span>
        {e.name_bn ? <span lang="bn">{e.name_bn}</span> : null}
        <span>Priority {e.priority}</span>
      </>
    ),
    onSelect: () => onDateChange(dhakaDate(e.starts_at)),
  }))

  const chips = quickDates(events, months, product.is_seasonal, now)

  return (
    <Card>
      <div className="grid gap-0 xl:grid-cols-[320px_minmax(0,1fr)]">
        <div className="flex flex-col gap-4 border-b border-line p-5 xl:border-b-0 xl:border-r">
          <div className="flex items-center justify-between gap-3">
            <h2 className="font-display text-md font-medium text-fg">{date === today ? 'Price now' : 'Price on'}</h2>
            <label className="relative">
              <span className="sr-only">Preview the price on a date (Dhaka)</span>
              <Input type="date" size="sm" value={date} onChange={(e) => e.target.value && onDateChange(e.target.value)} className="w-[9.5rem]" />
            </label>
          </div>
          <div aria-live="polite" className="flex min-h-[112px] flex-col gap-2">
            {quote.error ? (
              <ProblemNotice error={quote.error} compact onRetry={() => void quote.refetch()} />
            ) : !q || (quote.isFetching && !quote.data) ? (
              <>
                <Skeleton className="h-9 w-36" />
                <Skeleton className="h-5 w-28" />
                <Skeleton className="h-4 w-full" />
              </>
            ) : (
              <>
                <QuotePrice quote={q} size="lg" />
                <div className="flex flex-wrap items-center gap-2">
                  <RuleBadge quote={q} />
                  {!q.available ? <span className="text-xs text-fg-muted">Not sellable on this date</span> : null}
                </div>
                <p className="text-sm text-fg-muted">{sentenceCase(q.detail) || 'Regular price.'}</p>
                {q.valid_until ? (
                  <p className="text-xs text-fg-subtle">
                    This price holds until <DateTime value={q.valid_until} format="datetime" />.
                  </p>
                ) : null}
              </>
            )}
          </div>
          <div className="flex flex-col gap-1.5">
            <span className="flex items-center gap-1.5 text-xs text-fg-subtle">
              <CalendarDays className="size-3.5" aria-hidden="true" />
              See the price on
            </span>
            <div className="flex flex-wrap gap-1.5">
              {chips.map((c) => (
                <button
                  key={c.date + c.label}
                  type="button"
                  aria-pressed={c.date === date}
                  onClick={() => onDateChange(c.date)}
                  className={cn(
                    'rounded-md border px-2 py-1 text-left text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]',
                    c.date === date ? 'border-[var(--stock-ink)] bg-product-soft text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
                  )}
                >
                  <span className="block max-w-[11rem] truncate font-medium">{c.label}</span>
                  <span className="block text-2xs text-fg-subtle">{formatDateTime(dhakaDayStart(c.date), 'date')}</span>
                </button>
              ))}
            </div>
          </div>
          {dirty ? (
            <p className="flex gap-1.5 rounded-md bg-surface-2 px-2.5 py-2 text-xs text-fg-muted">
              <Info className="mt-px size-3.5 shrink-0" aria-hidden="true" />
              You have unsaved changes. The preview uses the saved product until you save.
            </p>
          ) : null}
        </div>
        <div className="min-w-0 p-5">
          <div className="mb-3 flex flex-wrap items-baseline justify-between gap-2">
            <h2 className="font-display text-md font-medium text-fg">The year ahead</h2>
            <p className="text-xs text-fg-subtle">Click a day to see its price. Dates are Dhaka time.</p>
          </div>
          {eventsLoading ? (
            <div className="flex flex-col gap-2">
              <Skeleton className="h-6 w-full" />
              <Skeleton className="h-8 w-full" />
              <Skeleton className="h-8 w-full" />
            </div>
          ) : (
            <YearTimeline
              bars={bars}
              seasonMonths={product.is_seasonal ? months : null}
              seasonLabel={
                <span className="flex flex-col">
                  <span>In season</span>
                  <span className="text-2xs font-normal text-fg-subtle">{formatSeason(months)}</span>
                </span>
              }
              previewDate={date}
              onPickDate={onDateChange}
              now={now}
            />
          )}
          {!eventsLoading && bars.length === 0 ? (
            <p className="mt-3 text-sm text-fg-subtle">
              No price event touches this product in the next 12 months.{' '}
              <Link to="/stock/price-events" className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                Plan one on Price events
              </Link>
              .
            </p>
          ) : null}
        </div>
      </div>
    </Card>
  )
}
