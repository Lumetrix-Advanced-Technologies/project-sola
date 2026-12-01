import type { ReactNode } from 'react'
import { LayoutDashboard, ListOrdered, Undo2 } from 'lucide-react'
import { AreaNav, type AreaNavItem } from '../../crm/shared/ui'

const ITEMS: AreaNavItem[] = [
  { to: '/sales', label: 'Overview', icon: LayoutDashboard, match: (p) => p === '/sales' },
  { to: '/sales/orders', label: 'Orders', icon: ListOrdered },
  { to: '/sales/returns', label: 'Returns', icon: Undo2 },
]

/** The sales area's tabs (the sidebar lists one "Sales" entry). */
export function SalesNav({ aside }: { aside?: ReactNode }) {
  return <AreaNav items={ITEMS} label="Sales" aside={aside} />
}
