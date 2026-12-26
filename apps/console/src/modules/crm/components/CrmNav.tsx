import type { ReactNode } from 'react'
import { Contact, Funnel, Handshake, ListTodo, SquareKanban } from 'lucide-react'
import { AreaNav, type AreaTab } from '../../../shell/AreaFrame'

const ITEMS: AreaTab[] = [
  { to: '/crm', label: 'Contacts', icon: Contact, match: (p) => p === '/crm' || p.startsWith('/crm/contacts') || p === '/crm/merge' },
  { to: '/crm/pipeline', label: 'Pipeline', icon: SquareKanban },
  { to: '/crm/deals', label: 'Deals', icon: Handshake },
  { to: '/crm/tasks', label: 'My tasks', icon: ListTodo },
  { to: '/crm/segments', label: 'Segments', icon: Funnel },
]

/** The CRM area's tabs (the sidebar lists one "CRM" entry). */
export function CrmNav({ aside }: { aside?: ReactNode }) {
  return <AreaNav items={ITEMS} label="CRM" aside={aside} />
}
