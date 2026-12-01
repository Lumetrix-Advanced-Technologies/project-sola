import { FilePlus, ListOrdered, ShoppingBag, Undo2 } from 'lucide-react'
import { defineModule } from '../types'

/**
 * sales — orders through the COD lifecycle, returns and the sales dashboard. The sidebar shows one entry;
 * orders and returns are tabs inside the area (and palette entries).
 */
export default defineModule({
  id: 'sales',
  order: 2,
  nav: [
    { to: '/sales', label: 'Sales', icon: ShoppingBag, keywords: ['sales', 'dashboard', 'gmv', 'orders today', 'delivery rate'] },
    { to: '/sales/orders', label: 'Orders', icon: ListOrdered, keywords: ['orders', 'cod', 'dispatch', 'courier', 'tracking', 'refused'], paletteOnly: true },
    { to: '/sales/orders/new', label: 'New order', icon: FilePlus, keywords: ['create order', 'manual order', 'quote', 'voucher'], paletteOnly: true },
    { to: '/sales/returns', label: 'Returns', icon: Undo2, keywords: ['returns', 'refund', 'rma', 'exchange'], paletteOnly: true },
  ],
  routes: [
    { path: 'sales', lazy: () => import('./pages/Dashboard') },
    { path: 'sales/orders', lazy: () => import('./pages/Orders') },
    { path: 'sales/orders/new', lazy: () => import('./pages/NewOrder') },
    { path: 'sales/orders/:orderId', lazy: () => import('./pages/OrderDetail') },
    { path: 'sales/returns', lazy: () => import('./pages/Returns') },
  ],
})
