import { Bot } from 'lucide-react'
import { defineModule } from '../types'

/**
 * pilot — the owlKEEPER autopilot (public beta track C, ADR-0030; kb/architecture/modules/pilot.md). Its first page is
 * the owner policies (C3): what the autopilot may do per action and branch. The approvals inbox (C5) and the dry-run
 * log (C6) join it here. Screens use @owletly/sdk pilot.ts.
 */
export default defineModule({
  id: 'pilot',
  // owlKEEPER: inbox, CRM, sales, checkout links, games, then the autopilot
  order: 5,
  nav: [
    {
      to: '/pilot/policies',
      label: 'Autopilot',
      icon: Bot,
      keywords: ['autopilot', 'owner policies', 'dry run', 'approve', 'act', 'limits', 'quiet hours', 'অটোপাইলট'],
    },
  ],
  routes: [
    { path: 'pilot', lazy: () => import('./pages/Policies') },
    { path: 'pilot/policies', lazy: () => import('./pages/Policies') },
  ],
})
