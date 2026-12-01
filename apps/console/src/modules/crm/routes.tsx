import { Contact, Funnel, GitMerge, Handshake, SquareKanban, ListTodo } from 'lucide-react'
import { defineModule } from '../types'

/**
 * crm — contacts (360° view, merge), the deal pipeline, tasks and segments. The sidebar shows one entry;
 * the other pages are tabs inside the area (and palette entries).
 */
export default defineModule({
  id: 'crm',
  order: 1,
  nav: [
    { to: '/crm', label: 'CRM', icon: Contact, keywords: ['crm', 'customers', 'contacts', 'phone', 'ltv'] },
    { to: '/crm/pipeline', label: 'Pipeline', icon: SquareKanban, keywords: ['kanban', 'deals', 'wholesale', 'b2b', 'stages'], paletteOnly: true },
    { to: '/crm/deals', label: 'Deals', icon: Handshake, keywords: ['deals', 'opportunities', 'won', 'lost'], paletteOnly: true },
    { to: '/crm/tasks', label: 'My tasks', icon: ListTodo, keywords: ['tasks', 'follow up', 'activities', 'calls', 'overdue'], paletteOnly: true },
    { to: '/crm/segments', label: 'Segments', icon: Funnel, keywords: ['segments', 'audience', 'campaign', 'rules', 'lapsed'], paletteOnly: true },
    { to: '/crm/merge', label: 'Merge duplicates', icon: GitMerge, keywords: ['merge', 'duplicates', 'dedupe'], paletteOnly: true },
  ],
  routes: [
    { path: 'crm', lazy: () => import('./pages/Contacts') },
    { path: 'crm/contacts/:contactId', lazy: () => import('./pages/ContactDetail') },
    { path: 'crm/merge', lazy: () => import('./pages/Merge') },
    { path: 'crm/pipeline', lazy: () => import('./pages/Pipeline') },
    { path: 'crm/deals', lazy: () => import('./pages/Deals') },
    { path: 'crm/tasks', lazy: () => import('./pages/Tasks') },
    { path: 'crm/segments', lazy: () => import('./pages/Segments') },
    { path: 'crm/segments/new', lazy: () => import('./pages/SegmentEditor') },
    { path: 'crm/segments/:segmentId', lazy: () => import('./pages/SegmentEditor') },
  ],
})
