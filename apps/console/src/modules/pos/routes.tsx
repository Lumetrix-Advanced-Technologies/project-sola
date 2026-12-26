import { ScanBarcode, Store } from 'lucide-react'
import { defineModule } from '../types'

/**
 * pos — owlERP POS (public beta B3/B4). The point of sale is a full-screen app outside the console's frame (the /pos
 * route tree in src/pos/routes.tsx: a till is keyboard-first and works offline), so this module mounts no page inside
 * the shell: its sidebar and palette entries open the app.
 */
export default defineModule({
  id: 'pos',
  nav: [
    { to: '/pos', label: 'Point of sale', icon: ScanBarcode, keywords: ['pos', 'till', 'counter', 'register', 'cash', 'receipt', 'shop', 'outlet'] },
    { to: '/pos/setup', label: 'POS registers', icon: Store, keywords: ['register', 'till', 'bkash qr', 'receipt printer', 'allow negative'], paletteOnly: true },
  ],
  routes: [],
})
