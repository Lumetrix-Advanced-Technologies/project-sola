import type { ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { Funnel, LayoutDashboard, Megaphone, Receipt, Share2 } from 'lucide-react'
import type { AreaTab } from '../../../shell/AreaFrame'
import { AreaFrame } from './AreaFrame'
import { RangePicker } from './RangePicker'
import { rangeSearch, type RangeState } from '../lib/range'

const NAV: AreaTab[] = [
  { to: '/pulse', label: 'Profit', icon: LayoutDashboard, match: (p) => p === '/pulse' || p === '/pulse/' },
  { to: '/pulse/campaigns', label: 'Campaigns', icon: Megaphone, match: (p) => p.startsWith('/pulse/campaigns') },
  { to: '/pulse/funnel', label: 'Funnel', icon: Funnel, match: (p) => p.startsWith('/pulse/funnel') },
  { to: '/pulse/channels', label: 'Channels', icon: Share2, match: (p) => p.startsWith('/pulse/channels') },
  { to: '/pulse/orders', label: 'Order economics', icon: Receipt, match: (p) => p.startsWith('/pulse/orders') },
]

/** Frame of every pulse screen: magenta accent, area tabs, the shared date range as the only filter row. */
export function PulsePage({
  title,
  description,
  range,
  actions,
  filters,
  children,
}: {
  title: ReactNode
  description?: ReactNode
  range: RangeState
  actions?: ReactNode
  /** Extra filters, placed after the date range in the same row. */
  filters?: ReactNode
  children: ReactNode
}) {
  const [params] = useSearchParams()
  return (
    <AreaFrame
      product="pulse"
      nav={NAV}
      navLabel="Profit"
      navSearch={rangeSearch(params)}
      title={title}
      description={description}
      actions={actions}
      filters={
        <>
          <RangePicker state={range} />
          {filters}
        </>
      }
    >
      {children}
    </AreaFrame>
  )
}
