import { Blocks, MessagesSquare } from 'lucide-react'
import { defineModule } from '../types'

/**
 * connect — owletly connect, "Apps & channels" (ADR-0025): every store, marketplace, catalog and chat channel the
 * business sells on, run from one place (Shopify, WooCommerce, Daraz, Amazon, Whop, Google Merchant, Meta catalog,
 * AliExpress sourcing; Facebook, Instagram and WhatsApp into the owlKEEPER inbox). Part of the owletly parent family
 * (`productOf('connect')` is `platform`), so its sidebar entry sits with the workspace items.
 *
 * Return paths the API sends the owner back to after consent: `/apps` (commerce platforms, connect's default
 * `console_url`) and `/apps/channels` (Meta). Both render the home page, which finishes the round trip.
 */
export default defineModule({
  id: 'connect',
  order: -1,
  nav: [
    {
      to: '/apps',
      label: 'Apps & channels',
      icon: Blocks,
      keywords: ['Owletly connect', 'shopify', 'woocommerce', 'daraz', 'amazon', 'whop', 'google merchant', 'aliexpress', 'marketplace', 'integrations', 'sync', 'channels'],
    },
    {
      to: '/apps/meta',
      label: 'Facebook, Instagram & WhatsApp',
      icon: MessagesSquare,
      keywords: ['meta', 'facebook page', 'instagram', 'whatsapp', 'messenger', 'embedded signup', 'connect page'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'apps', lazy: () => import('./pages/Home') },
    { path: 'apps/channels', lazy: () => import('./pages/Home') },
    { path: 'apps/meta', lazy: () => import('./pages/MetaChannels') },
    { path: 'apps/connections/:connectionId', lazy: () => import('./pages/ConnectionDetail') },
  ],
})
