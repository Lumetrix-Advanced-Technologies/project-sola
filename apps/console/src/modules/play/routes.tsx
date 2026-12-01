import { Gift } from 'lucide-react'
import { defineModule } from '../types'

/**
 * play — console pages for the "play" module. Owned by the play UI team: add routes and nav items
 * here; the shell picks them up. Keep `lazy` so this module stays out of the main bundle.
 */
export default defineModule({
  id: 'play',
  nav: [{ to: '/play', label: 'Games', icon: Gift, keywords: ['spin', 'scratch', 'voucher', 'gamification'] }],
  routes: [{ path: 'play', lazy: () => import('./pages/Overview') }],
})
