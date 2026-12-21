import { useMemo } from 'react'
import { MonitorUp } from 'lucide-react'
import type { UseQueryResult } from '@tanstack/react-query'
import type { LiveClaim, LiveFeatured, LiveStats } from '@owletly/sdk/modules/live'
import { Button, EmptyState, Money, Tooltip, cn } from '@owletly/ui'
import type { FeaturedStock } from '../lib/queries'
import { qtyNumber } from '../lib/format'
import { StockMeter } from './bits'

interface Row {
  f: LiveFeatured
  heldQty: number
  heldCount: number
  orderedCount: number
  soldOutAsks: number
  priceAsks: number
}

function StockCell({ q, canStock, held }: { q: UseQueryResult<FeaturedStock> | undefined; canStock: boolean; held: number }) {
  if (!canStock) return <span className="text-xs text-fg-subtle">Stock hidden for your role</span>
  if (!q || q.isPending) return <span className="block h-4 w-20 animate-pulse rounded-sm bg-surface-2" aria-label="Loading stock" />
  if (q.isError) return <span className="text-xs text-fg-subtle">Stock unavailable</span>
  const s = q.data
  const out = s.available <= 0
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <p className="flex items-baseline gap-1.5 text-sm">
        <span className={cn('font-semibold tabular-nums', out ? 'text-down' : 'text-fg')}>{out ? 'Sold out' : s.available}</span>
        {!out ? <span className="text-xs text-fg-subtle">left</span> : null}
        {s.reserved > 0 ? <span className="ml-auto text-xs tabular-nums text-fg-muted">{s.reserved} held</span> : null}
      </p>
      <StockMeter available={s.available} reserved={Math.max(s.reserved, held)} onHand={s.onHand} />
    </div>
  )
}

/**
 * Every featured code with what is left to sell, what is held right now and what became orders. The product on
 * screen is marked; staff with the manage permission switch it here (code-less "nibo" and "dam koto?" refer to it).
 */
export function ProductsBoard({
  featured,
  currentCode,
  claims,
  stats,
  stock,
  canStock,
  canManage,
  live,
  ended = false,
  switching,
  onShow,
}: {
  featured: LiveFeatured[]
  currentCode: string
  claims: LiveClaim[]
  stats: LiveStats | null
  stock: UseQueryResult<FeaturedStock>[]
  canStock: boolean
  canManage: boolean
  live: boolean
  ended?: boolean
  switching: string | null
  onShow: (code: string) => void
}) {
  const rows = useMemo<Row[]>(() => {
    const sorted = [...featured].sort((a, b) => a.position - b.position)
    return sorted.map((f) => {
      const mine = claims.filter((c) => c.code === f.code)
      const locked = mine.filter((c) => c.status === 'locked')
      const top = stats?.top_products?.find((p) => p.code === f.code)
      return {
        f,
        heldQty: locked.reduce((s, c) => s + qtyNumber(c.qty), 0),
        heldCount: locked.length,
        orderedCount: Math.max(top?.ordered ?? 0, mine.filter((c) => c.status === 'ordered').length),
        soldOutAsks: top?.out_of_stock ?? 0,
        priceAsks: top?.price_asks ?? 0,
      }
    })
  }, [featured, claims, stats])

  if (!featured.length) {
    return <EmptyState size="sm" title="No products featured" description="Add the products you will show, with their codes, in the session setup." />
  }

  const stockById = new Map(featured.map((f, i) => [f.product_id, stock[i]]))
  return (
    <ul className="divide-y divide-line" aria-label="Featured products">
      {rows.map(({ f, heldQty, heldCount, orderedCount, soldOutAsks, priceAsks }) => {
        const onScreen = f.code === currentCode
        return (
          <li key={f.code} className={cn('grid grid-cols-[64px_minmax(0,1fr)] gap-x-3 gap-y-2 px-4 py-3', onScreen && 'bg-product-soft/70')}>
            <div className="flex flex-col items-start gap-1">
              <span className="font-mono text-[17px] font-semibold leading-6 tracking-tight text-fg">{f.code}</span>
              {onScreen ? (
                <span className="inline-flex items-center gap-1 text-2xs font-medium text-[var(--live-ink)]">
                  <MonitorUp className="size-3" aria-hidden="true" />
                  On screen
                </span>
              ) : canManage && live ? (
                <Tooltip content="Code-less comments like “nibo” and “dam koto?” will refer to this product">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="-ml-2 h-6 px-2 text-2xs"
                    loading={switching === f.code}
                    disabled={switching !== null}
                    onClick={() => onShow(f.code)}
                    aria-label={`Show ${f.code} on screen now`}
                  >
                    Show now
                  </Button>
                </Tooltip>
              ) : null}
            </div>
            <div className="flex min-w-0 flex-col gap-2">
              <div className="flex min-w-0 items-baseline gap-2">
                <p className="min-w-0 flex-1 truncate text-sm font-medium text-fg" title={f.name}>
                  {f.name}
                </p>
                {f.live_price_minor !== null ? (
                  <Money minor={f.live_price_minor} currency={f.currency} fraction="auto" className="shrink-0 text-sm text-fg" title="Live price (stream overlay)" />
                ) : (
                  <span className="shrink-0 text-xs text-fg-subtle">Catalog price</span>
                )}
              </div>
              {/* an ended session is a record: today's stock says nothing about it */}
              {ended ? null : <StockCell q={stockById.get(f.product_id)} canStock={canStock} held={heldQty} />}
              <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-fg-muted">
                <span>
                  <span className="font-medium tabular-nums text-fg">{heldCount}</span> held now
                </span>
                <span>
                  <span className="font-medium tabular-nums text-fg">{orderedCount}</span> ordered
                </span>
                {priceAsks ? <span>{priceAsks} price questions</span> : null}
                {soldOutAsks ? <span className="text-degraded">{soldOutAsks} missed (sold out)</span> : null}
                {f.max_per_customer ? <span className="text-fg-subtle">max {f.max_per_customer} per viewer</span> : null}
              </p>
            </div>
          </li>
        )
      })}
    </ul>
  )
}
