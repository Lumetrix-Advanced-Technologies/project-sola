import { Glasses } from 'lucide-react'
import { defineModule } from '../types'

/**
 * try — console pages for the "try" module. Owned by the try UI team: add routes and nav items
 * here; the shell picks them up. Keep `lazy` so this module stays out of the main bundle.
 */
export default defineModule({
  id: 'try',
  nav: [{ to: '/try', label: 'Try-on', icon: Glasses, keywords: ['ar', '3d', '360', 'viewer'] }],
  routes: [{ path: 'try', lazy: () => import('./pages/Overview') }],
})
