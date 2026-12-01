import { Activity, Funnel, Megaphone, Receipt, Share2 } from 'lucide-react'
import { defineModule } from '../types'

/**
 * pulse — sola pulse (ads and net realised profit). The sidebar lists one "Profit" entry; the area's own tabs
 * lead to campaigns, the funnel, channels and order economics. Every page is lazy so pulse stays out of the main
 * bundle, and the date range travels in the URL between tabs.
 */
export default defineModule({
  id: 'pulse',
  nav: [
    { to: '/pulse', label: 'Profit', icon: Activity, keywords: ['pulse', 'profit', 'net realised profit', 'nrp', 'ads', 'meta', 'attribution', 'roas', 'kpi', 'waterfall'] },
    { to: '/pulse/campaigns', label: 'Ad campaigns', icon: Megaphone, keywords: ['campaign', 'meta ads', 'facebook ads', 'true roas', 'cpa', 'ad spend'], paletteOnly: true },
    { to: '/pulse/funnel', label: 'Sales funnel', icon: Funnel, keywords: ['funnel', 'conversion', 'drop-off', 'carts', 'conversations'], paletteOnly: true },
    { to: '/pulse/channels', label: 'Channel breakdown', icon: Share2, keywords: ['channel', 'messenger', 'whatsapp', 'instagram', 'web', 'live'], paletteOnly: true },
    { to: '/pulse/orders', label: 'Order economics', icon: Receipt, keywords: ['order profit', 'unit economics', 'rto cost', 'courier fee', 'cogs'], paletteOnly: true },
  ],
  routes: [
    { path: 'pulse', lazy: () => import('./pages/Overview') },
    { path: 'pulse/campaigns', lazy: () => import('./pages/Campaigns') },
    { path: 'pulse/campaigns/:campaignId', lazy: () => import('./pages/Campaigns') },
    { path: 'pulse/funnel', lazy: () => import('./pages/Funnel') },
    { path: 'pulse/channels', lazy: () => import('./pages/Channels') },
    { path: 'pulse/orders', lazy: () => import('./pages/Orders') },
    { path: 'pulse/orders/:orderId', lazy: () => import('./pages/Orders') },
  ],
})
