import { Bot, History, Inbox } from 'lucide-react'
import { defineModule } from '../types'

/**
 * pilot — the owlKEEPER autopilot (public beta track C, ADR-0030; kb/architecture/modules/pilot.md). Its first page is
 * the owner policies (C3): what the autopilot may do per action and branch; then the approvals inbox (C5): what it asks
 * a person first, with the other queues that wait for one; then its activity (C4): what it proposed and what became of
 * it, with the dry run's shadow log above it (C6); the policies page carries the one-tap stop (C7). Screens use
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
      to: '/pilot/approvals',
      label: 'Approvals',
      icon: Inbox,
      keywords: ['approvals', 'approve', 'reject', 'autopilot asks', 'waiting for me', 'অনুমোদন'],
      paletteOnly: true,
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
    { path: 'pilot/approvals', lazy: () => import('./pages/Approvals') },
    { path: 'pilot/activity', lazy: () => import('./pages/Activity') },
  ],
})
