import { ListChecks, Plus, Radio } from 'lucide-react'
import { defineModule } from '../types'

/**
 * live — Facebook / Instagram live selling: the sessions list, session setup (featured codes, hold timer, code
 * pattern, reply wording), the control room that follows a session over Server-Sent Events, and every hold across
 * sessions. One sidebar entry; the rest are tabs inside the area and reachable from the command palette.
 */
export default defineModule({
  id: 'live',
  nav: [
    { to: '/live', label: 'Live sessions', icon: Radio, keywords: ['facebook live', 'instagram live', 'comments', 'control room', 'stock lock'] },
    { to: '/live/new', label: 'New live session', icon: Plus, keywords: ['create live', 'go live', 'featured products'], paletteOnly: true },
    { to: '/live/claims', label: 'Held stock (live)', icon: ListChecks, keywords: ['claims', 'locks', 'holds', 'checkout link'], paletteOnly: true },
  ],
  routes: [
    { path: 'live', lazy: () => import('./pages/Sessions') },
    { path: 'live/new', lazy: () => import('./pages/SessionSetup') },
    { path: 'live/claims', lazy: () => import('./pages/Claims') },
    { path: 'live/sessions/:sessionId', lazy: () => import('./pages/ControlRoom') },
    { path: 'live/sessions/:sessionId/setup', lazy: () => import('./pages/SessionSetup') },
  ],
})
