import { useQueries } from '@tanstack/react-query'
import { CalendarClock, PackageSearch, Sparkle, Tag } from 'lucide-react'
import type { ConversationContext } from '@owletly/sdk/modules/closer'
import { stock, stockKeys, type Quote } from '@owletly/sdk/modules/stock'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, DateTime, Money, Skeleton, cn } from '@owletly/ui'
import { priceRuleLabel } from '../lib/labels'

interface Row {
  productId: string
  name: string
  code?: string
  qty?: number
  variant?: string
  quotedMinor?: number
  currency: string
  rule?: string
}

function rowsOf(ctx: ConversationContext | undefined): Row[] {
  if (!ctx) return []
  const out: Row[] = []
  for (const l of ctx.cart ?? []) {
    out.push({
      productId: l.product_id,
      name: l.name,
      code: l.code,
      qty: l.qty,
      variant: [l.size, l.color].filter(Boolean).join(', ') || undefined,
      quotedMinor: l.unit_price_minor,
      currency: l.currency ?? 'BDT',
      rule: l.rule,
    })
  }
  for (const c of ctx.candidates ?? []) {
    if (out.some((r) => r.productId === c.product_id)) continue
    out.push({ productId: c.product_id, name: c.name, code: c.code, quotedMinor: c.price_minor, currency: c.currency })
  }
  return out.slice(0, 4)
}

function RuleIcon({ rule }: { rule?: string }) {
  if (!rule || rule === 'base') return <Tag className="size-3.5" aria-hidden="true" />
  if (rule.startsWith('event:')) return <Sparkle className="size-3.5" aria-hidden="true" />
  return <CalendarClock className="size-3.5" aria-hidden="true" />
}

/**
 * The prices the agent quoted, next to the catalog's own explanation of each (season, event, pre-order).
 * The agent may only say what `Catalog.QuotePrice` returns, so these two always agree.
 */
export function QuotedFacts({ context }: { context: ConversationContext | undefined }) {
  const client = useOwletlyClient()
  const rows = rowsOf(context)
  const quotes = useQueries({
    queries: rows.map((r) => ({
      queryKey: stockKeys.quote(r.productId),
      queryFn: ({ signal }: { signal: AbortSignal }) => stock.quote(client, r.productId, undefined, { signal }),
      staleTime: 60_000,
    })),
  })
  if (rows.length === 0) {
    return (
      <div className="flex items-start gap-3 rounded-lg border border-dashed border-line-strong px-4 py-3.5 text-sm text-fg-muted">
        <PackageSearch className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
        <p>Ask about a product, by name or by its code. The agent answers with the catalog price for today: in-season, off-season, event or pre-order.</p>
      </div>
    )
  }
  return (
    <ul className="flex flex-col divide-y divide-line overflow-hidden rounded-lg border border-line bg-surface">
      {rows.map((r, i) => {
        const q = quotes[i]?.data as Quote | undefined
        const rule = r.rule ?? q?.rule
        const label = priceRuleLabel(rule)
        const price = r.quotedMinor ?? q?.price.minor
        const was = q && q.list_price.minor > (price ?? 0) ? q.list_price.minor : null
        return (
          <li key={r.productId} className="flex gap-3 px-4 py-3">
            <span className={cn('mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full', label?.seasonal ? 'bg-accent-soft text-accent-strong' : 'bg-fg/6 text-fg-muted')}>
              <RuleIcon rule={rule} />
            </span>
            <div className="min-w-0 flex-1">
              <p className="flex flex-wrap items-baseline gap-x-2 text-sm">
                <span className="font-medium text-fg">{r.name}</span>
                {r.code ? <span className="font-mono text-2xs text-fg-subtle">{r.code}</span> : null}
                {r.qty ? (
                  <span className="text-xs text-fg-muted">
                    {r.qty} in cart{r.variant ? `, ${r.variant}` : ''}
                  </span>
                ) : null}
              </p>
              {quotes[i]?.isPending ? (
                <Skeleton className="mt-1.5 h-3 w-40" />
              ) : (
                <p className="mt-0.5 text-xs text-fg-muted">
                  {q?.detail ? q.detail.charAt(0).toUpperCase() + q.detail.slice(1) : (label?.label ?? 'Catalog price')}
                  {q?.valid_until && label?.seasonal ? (
                    <>
                      , until <DateTime value={q.valid_until} format="date" />
                    </>
                  ) : null}
                </p>
              )}
              {label && label.seasonal ? (
                <Badge tone="accent" className="mt-1.5">
                  {label.label}
                </Badge>
              ) : null}
              {q && !q.available && !q.pre_order ? <Badge tone="degraded" className="ml-1 mt-1.5">Not sold now</Badge> : null}
            </div>
            <div className="shrink-0 text-right">
              {price !== undefined ? <Money fraction="auto" minor={price} currency={r.currency} className="text-md font-semibold text-fg" /> : <span className="text-fg-faint">—</span>}
              {was ? (
                <p className="text-2xs text-fg-subtle">
                  was <Money fraction="auto" minor={was} currency={r.currency} className="line-through" />
                </p>
              ) : null}
            </div>
          </li>
        )
      })}
    </ul>
  )
}
