import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import type { LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, PRODUCTS, cn } from '@sola/ui'

export interface AreaNavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
}

type AreaProduct = 'pulse' | 'try'

/**
 * Product colour for an area. `--color-product` is re-declared with `--product`: the theme variable resolves on
 * :root, so `--product` alone would not reach the `*-product` utilities.
 *
 *  --area-ink     text-safe accent (links, active tab, focus): ≥ 4.6:1 on every surface of the theme
 *  --area-mark    the key chart series (≥ 3:1 on every surface)
 *  --area-mark-2  the second series, validated against --area-mark for colour-blind separation
 *
 * Light pulse magenta passes as text at master strength (5.13:1 on sunken); on dark it is mixed toward the text
 * colour (≈ 5:1 on surface-2). Try violet is mixed slightly darker on light (master is 4.58:1 on sunken).
 */
export function areaStyle(product: AreaProduct): CSSProperties {
  const color = PRODUCTS[product].color
  return {
    '--product': color,
    '--color-product': color,
    '--color-product-soft': `color-mix(in oklab, ${color} 12%, transparent)`,
  } as CSSProperties
}

export const AREA_TOKENS: Record<AreaProduct, string> = {
  pulse: cn(
    '[--area-ink:var(--color-product)] [--area-mark:var(--color-product)] [--area-mark-2:var(--color-chart-6)]',
    'dark:[--area-ink:color-mix(in_oklab,var(--color-product)_65%,var(--color-fg))]',
    'dark:[--area-mark:color-mix(in_oklab,var(--color-product)_65%,var(--color-fg))]',
    'dark:[--area-mark-2:color-mix(in_oklab,var(--color-chart-6)_75%,var(--color-fg))]',
  ),
  try: cn(
    '[--area-ink:color-mix(in_oklab,var(--color-product)_85%,var(--color-fg))] [--area-mark:var(--color-product)] [--area-mark-2:var(--color-chart-2)]',
    'dark:[--area-ink:color-mix(in_oklab,var(--color-product)_70%,var(--color-fg))]',
    'dark:[--area-mark:color-mix(in_oklab,var(--color-product)_80%,var(--color-fg))]',
  ),
}

/** The area's own tabs (the sidebar lists one entry per product area). */
export function AreaNav({ items, label, search = '' }: { items: AreaNavItem[]; label: string; search?: string }) {
  const { pathname } = useLocation()
  const ref = useRef<HTMLElement>(null)
  // phones show three or four tabs at a time: keep the current one in view
  useEffect(() => {
    const nav = ref.current
    const active = nav?.querySelector<HTMLElement>('[aria-current="page"]')
    if (!nav || !active) return
    const left = active.offsetLeft - nav.offsetLeft
    if (left < nav.scrollLeft || left + active.offsetWidth > nav.scrollLeft + nav.clientWidth) nav.scrollLeft = Math.max(0, left - 16)
  }, [pathname])
  return (
    <nav ref={ref} aria-label={label} className="-mb-px flex min-w-0 gap-4 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
      {items.map((it) => {
        const Icon = it.icon
        const active = it.match(pathname)
        return (
          <Link
            key={it.to}
            to={`${it.to}${search}`}
            aria-current={active ? 'page' : undefined}
            className={cn(
              'flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-0.5 text-sm outline-none transition-colors duration-150',
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--area-ink)]',
              active ? 'border-[var(--area-ink)] font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
            )}
          >
            <Icon className={cn('size-4', active && 'text-[var(--area-ink)]')} aria-hidden="true" strokeWidth={1.75} />
            {it.label}
          </Link>
        )
      })}
    </nav>
  )
}

export interface AreaFrameProps {
  product: AreaProduct
  nav: AreaNavItem[]
  navLabel: string
  /** Query string carried by the tabs (the shared date range). */
  navSearch?: string
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  /** A filter row directly under the tabs (scopes everything below it). */
  filters?: ReactNode
  children: ReactNode
}

/**
 * Page frame for every pulse and try screen: product colour, header, area tabs, one filter row. Scroll containers
 * are positioned so `sr-only` text inside wide tables stays clipped by them instead of widening the page on phones.
 */
export function AreaFrame({ product, nav, navLabel, navSearch, title, description, actions, crumbs, meta, filters, children }: AreaFrameProps) {
  return (
    <div style={areaStyle(product)} className={cn('min-h-full [&_.sola-scroll]:relative', AREA_TOKENS[product])}>
      <PageContainer width="wide">
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} className="pb-4">
          <AreaNav items={nav} label={navLabel} search={navSearch} />
        </PageHeader>
        {filters ? <div className="-mt-1 mb-5 flex flex-wrap items-center gap-x-3 gap-y-2">{filters}</div> : null}
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}

/** A titled block inside a page: quieter than a Card header, for dense dashboards. */
export function Section({ title, description, actions, children, className, id }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string; id?: string }) {
  return (
    <section aria-labelledby={id} className={cn('min-w-0 rounded-lg border border-line bg-surface', className)}>
      <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2 px-4 pb-3 pt-4 sm:px-5">
        <div className="min-w-0">
          <h2 id={id} className="font-display text-md font-medium text-fg">
            {title}
          </h2>
          {description ? <p className="mt-0.5 max-w-[68ch] text-sm text-fg-muted">{description}</p> : null}
        </div>
        {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
      </header>
      <div className="px-4 pb-4 sm:px-5 sm:pb-5">{children}</div>
    </section>
  )
}
