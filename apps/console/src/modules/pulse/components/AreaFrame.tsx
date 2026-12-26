import type { CSSProperties, ReactNode } from 'react'
import { cn } from '@owletly/ui'
import { AreaFrame as Frame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
import { productStyle } from '../../../shell/productStyle'

type AreaProduct = 'pulse' | 'try'

/** pulse (Profit) lives in owlERP, try (Try-on) in owlXR (D-662). */
const AREA_FAMILY: Record<AreaProduct, 'erp' | 'xr'> = { pulse: 'erp', try: 'xr' }

/**
 * Product colour for an area, theme aware (shell/productStyle.ts).
 *
 *  --area-ink     text-safe accent (links, active tab, focus): the product's `-text` token, ≥ 4.6:1 on every surface
 *  --area-mark    the key chart series: the product's mark colour (master on light, on-dark variant on ink)
 *  --area-mark-2  the second series, a chart hue validated against the first for colour-blind separation
 */
export function areaStyle(product: AreaProduct): CSSProperties {
  return productStyle(AREA_FAMILY[product])
}

export const AREA_TOKENS: Record<AreaProduct, string> = {
  pulse: cn(
    '[--area-ink:var(--color-p-erp-text)] [--area-mark:var(--color-product)] [--area-mark-2:var(--color-chart-6)]',
    'dark:[--area-mark-2:color-mix(in_oklab,var(--color-chart-6)_75%,var(--color-fg))]',
  ),
  try: cn('[--area-ink:var(--color-p-xr-text)] [--area-mark:var(--color-product)] [--area-mark-2:var(--color-chart-2)]'),
}

export interface AreaFrameProps extends Omit<AreaPageProps, 'nav' | 'width'> {
  product: AreaProduct
  nav: AreaTab[]
  navLabel: string
  /** Query string carried by the tabs (the shared date range). */
  navSearch?: string
  /** A filter row directly under the tabs (scopes everything below it). */
  filters?: ReactNode
}

/** Page frame for every Profit (owlERP) and Try-on (owlXR) screen: product colour, header, area tabs, one filter row. */
export function AreaFrame({ product, nav, navLabel, navSearch, ...page }: AreaFrameProps) {
  const tabs = (
    <AreaTabs
      items={nav}
      label={navLabel}
      search={navSearch}
      ring="focus-visible:ring-[var(--area-ink)]"
      underline="border-[var(--area-ink)]"
      iconTone="text-[var(--area-ink)]"
    />
  )
  return <Frame style={areaStyle(product)} className={AREA_TOKENS[product]} tabs={tabs} {...page} />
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
