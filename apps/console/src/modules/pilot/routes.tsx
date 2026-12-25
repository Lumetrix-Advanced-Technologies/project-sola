import { Bot, History } from 'lucide-react'
import { defineModule } from '../types'

/**
 * pilot — the owlKEEPER autopilot (public beta track C, ADR-0030; kb/architecture/modules/pilot.md). Its first page is
 * the owner policies (C3): what the autopilot may do per action and branch; the second its activity (C4): what it
 * proposed and what became of it. The approvals inbox (C5) and the dry-run log (C6) join it here. Screens use
 * @owletly/sdk pilot.ts.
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
    {
      to: '/pilot/activity',
      label: 'Autopilot activity',
      icon: History,
      keywords: ['autopilot', 'proposals', 'activity', 'what the autopilot did', 'failed', 'খতিয়ান'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'pilot', lazy: () => import('./pages/Policies') },
    { path: 'pilot/policies', lazy: () => import('./pages/Policies') },
    { path: 'pilot/activity', lazy: () => import('./pages/Activity') },
  ],
})
