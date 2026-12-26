import type { CSSProperties } from 'react'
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
} from 'lucide-react'
import { AreaFrame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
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

const ITEMS: AreaTab[] = [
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

/**
 * Page frame for every stock screen: product colour, header, area tabs (the sidebar lists the main entries; every
 * screen is one tab away).
 */
export function StockPage({ nav = true, ...page }: AreaPageProps) {
  const tabs = nav ? (
    <AreaTabs items={ITEMS} label="Stock" ring="focus-visible:ring-[var(--stock-ink)]" underline="border-[var(--stock-season)]" iconTone="text-[var(--stock-ink)]" />
  ) : null
  return <AreaFrame style={STOCK_STYLE} className={STOCK_SERIES_CLASS} tabs={tabs} {...page} />
}
