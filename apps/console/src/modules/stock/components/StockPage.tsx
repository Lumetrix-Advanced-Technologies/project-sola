import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import {
  ArrowLeftRight,
  Boxes,
  CalendarRange,
  ClipboardList,
  Lock,
  RefreshCcw,
  Shirt,
  Store,
  Truck,
  Warehouse as WarehouseIcon,
  type LucideIcon,
} from 'lucide-react'
import { PageContainer, PageHeader, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'

/**
 * Product colour for every stock screen. `--color-product` is re-declared because the theme variable is computed
 * on :root (setting only `--product` here would not reach the `*-product` utilities).
 *
 * `--stock-ink` is the text-safe olive in both themes (product mixed toward the text colour: 6.5:1 on cream,
 * 5.2:1 on the darkest dark surface). Series colours for charts are set by class (they change per theme):
 * festival = chart teal, flash = chart violet, season = stock olive; in dark they step up in OKLCH lightness.
 * Validated with the dataviz palette checker in both themes (CVD ΔE ≥ 16, contrast ≥ 3:1).
 */
export const STOCK_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('erp'),
  '--stock-ink': 'var(--color-p-erp-text)',
} as CSSProperties

export const STOCK_SERIES_CLASS =
  '[--stock-festival:var(--color-chart-2)] [--stock-flash:var(--color-chart-4)] [--stock-season:var(--color-p-stock)] ' +
  'dark:[--stock-festival:oklch(from_var(--color-chart-2)_calc(l_+_0.08)_c_h)] ' +
  'dark:[--stock-flash:oklch(from_var(--color-chart-4)_calc(l_+_0.1)_c_h)] ' +
  'dark:[--stock-season:oklch(from_var(--color-p-stock)_calc(l_+_0.1)_c_h)]'

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
}

const ITEMS: NavItem[] = [
  { to: '/stock/products', label: 'Products', icon: Shirt, match: (p) => p === '/stock' || p.startsWith('/stock/products') },
  { to: '/stock/price-events', label: 'Price events', icon: CalendarRange, match: (p) => p.startsWith('/stock/price-events') },
  { to: '/stock/inventory', label: 'Inventory', icon: Boxes, match: (p) => p.startsWith('/stock/inventory') },
  { to: '/stock/moves', label: 'Moves', icon: ArrowLeftRight, match: (p) => p.startsWith('/stock/moves') },
  { to: '/stock/transfers', label: 'Transfers', icon: Truck, match: (p) => p.startsWith('/stock/transfers') },
  { to: '/stock/reservations', label: 'Holds', icon: Lock, match: (p) => p.startsWith('/stock/reservations') },
  { to: '/stock/reorder-rules', label: 'Reorder rules', icon: RefreshCcw, match: (p) => p.startsWith('/stock/reorder-rules') },
  { to: '/stock/purchase-orders', label: 'Purchase orders', icon: ClipboardList, match: (p) => p.startsWith('/stock/purchase-orders') },
  { to: '/stock/warehouses', label: 'Warehouses', icon: WarehouseIcon, match: (p) => p.startsWith('/stock/warehouses') },
  { to: '/stock/branches', label: 'Branches', icon: Store, match: (p) => p.startsWith('/stock/branches') },
]

/** The stock area's tabs (the sidebar lists the main entries; every screen is one tab away). */
export function StockNav({ className }: { className?: string }) {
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
    <nav
      ref={ref}
      aria-label="Stock"
      className={cn('-mb-px flex min-w-0 gap-4 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)}
    >
      {ITEMS.map((it) => {
        const Icon = it.icon
        const active = it.match(pathname)
        return (
          <Link
            key={it.to}
            to={it.to}
            aria-current={active ? 'page' : undefined}
            className={cn(
              'flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-0.5 text-sm outline-none transition-colors duration-150',
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--stock-ink)]',
              active ? 'border-[var(--stock-season)] font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
            )}
          >
            <Icon className={cn('size-4', active && 'text-[var(--stock-ink)]')} aria-hidden="true" strokeWidth={1.75} />
            {it.label}
          </Link>
        )
      })}
    </nav>
  )
}

export interface StockPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

/**
 * Page frame for every stock screen: product colour, header, area tabs. Wide tables position their own scroller (DataTable does; hand-made tables add `relative`), so `sr-only` text stays
 * clipped by it on phones without a frame-wide `.owletly-scroll` rule, which used to pull Menu and picker popups into the flow (BUG-0717).
 */
export function StockPage({ title, description, actions, crumbs, meta, nav = true, width = 'wide', children }: StockPageProps) {
  return (
    <div style={STOCK_STYLE} className={cn('min-h-full', STOCK_SERIES_CLASS)}>
      <PageContainer width={width}>
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} className="pb-4">
          {nav ? <StockNav /> : null}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}
