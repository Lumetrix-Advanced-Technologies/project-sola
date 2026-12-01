import { BarChart3, Glasses, Link2 } from 'lucide-react'
import { defineModule } from '../types'

/**
 * try — sola try (3D, 360° and AR try-on). The sidebar lists one entry; the area's tabs lead to share links and
 * analytics. Every page is lazy so the viewer code never reaches the main bundle.
 */
export default defineModule({
  id: 'try',
  nav: [
    { to: '/try', label: 'Try-on', icon: Glasses, keywords: ['ar', '3d', '360', 'viewer', 'glb', 'usdz', 'model', 'try on', 'assets'] },
    { to: '/try/links', label: 'Try-on links', icon: Link2, keywords: ['share link', 'try link', 'send ar link', 'revoke link'], paletteOnly: true },
    { to: '/try/analytics', label: 'Try-on analytics', icon: BarChart3, keywords: ['ar launches', 'views', 'cta rate', 'try conversion'], paletteOnly: true },
  ],
  routes: [
    { path: 'try', lazy: () => import('./pages/Overview') },
    { path: 'try/products/:productId', lazy: () => import('./pages/ProductDetail') },
    { path: 'try/links', lazy: () => import('./pages/Links') },
    { path: 'try/analytics', lazy: () => import('./pages/Analytics') },
  ],
})
