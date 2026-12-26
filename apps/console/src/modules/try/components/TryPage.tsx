import type { ReactNode } from 'react'
import { BarChart3, Boxes, Link2 } from 'lucide-react'
import type { AreaTab } from '../../../shell/AreaFrame'
import { AreaFrame } from '../../pulse/components/AreaFrame'

const NAV: AreaTab[] = [
  { to: '/try', label: 'Products', icon: Boxes, match: (p) => p === '/try' || p === '/try/' || p.startsWith('/try/products') },
  { to: '/try/links', label: 'Share links', icon: Link2, match: (p) => p.startsWith('/try/links') },
  { to: '/try/analytics', label: 'Analytics', icon: BarChart3, match: (p) => p.startsWith('/try/analytics') },
]

/** Frame of every owlXR screen: violet accent, area tabs, one optional filter row. */
export function TryPage({
  title,
  description,
  actions,
  crumbs,
  meta,
  filters,
  children,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  filters?: ReactNode
  children: ReactNode
}) {
  return (
    <AreaFrame product="try" nav={NAV} navLabel="owlXR" title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} filters={filters}>
      {children}
    </AreaFrame>
  )
}
