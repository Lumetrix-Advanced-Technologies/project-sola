import { Radio } from 'lucide-react'
import { defineModule } from '../types'

/**
 * live — console pages for the "live" module. Owned by the live UI team: add routes and nav items
 * here; the shell picks them up. Keep `lazy` so this module stays out of the main bundle.
 */
export default defineModule({
  id: 'live',
  nav: [{ to: '/live', label: 'Live sessions', icon: Radio, keywords: ['facebook live', 'comments', 'stock lock'] }],
  routes: [{ path: 'live', lazy: () => import('./pages/Overview') }],
})
