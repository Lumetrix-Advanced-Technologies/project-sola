import { Navigate } from 'react-router'
import { ArrowLeftRight, Boxes, CalendarRange, ClipboardList, Lock, PackagePlus, RefreshCcw, Shirt, Warehouse } from 'lucide-react'
import { defineModule } from '../types'

/**
 * stock — catalog (products, variants, live codes, Bangla names, seasons), festival price events, inventory by
 * warehouse, moves, holds, reorder rules, purchase orders and warehouses. The sidebar lists the three places
 * operators live in; everything else is an area tab and a palette entry.
 */
export default defineModule({
  id: 'stock',
  nav: [
    { to: '/stock/products', label: 'Products', icon: Shirt, keywords: ['catalog', 'catalogue', 'sku', 'variants', 'live code', 'season', 'price'] },
    { to: '/stock/inventory', label: 'Inventory', icon: Boxes, keywords: ['on hand', 'stock level', 'warehouse', 'low stock', 'available'] },
    { to: '/stock/purchase-orders', label: 'Purchasing', icon: ClipboardList, keywords: ['purchase order', 'po', 'supplier', 'vendor', 'receive'] },
    { to: '/stock/products/new', label: 'New product', icon: PackagePlus, keywords: ['add product', 'create product'], paletteOnly: true },
    { to: '/stock/price-events', label: 'Price events', icon: CalendarRange, keywords: ['eid', 'puja', 'boishakh', 'sale', 'discount', 'festival', 'flash'], paletteOnly: true },
    { to: '/stock/moves', label: 'Stock moves', icon: ArrowLeftRight, keywords: ['transfer', 'adjustment', 'count', 'write-off', 'history'], paletteOnly: true },
    { to: '/stock/reservations', label: 'Stock holds', icon: Lock, keywords: ['reservation', 'hold', 'live lock', 'release'], paletteOnly: true },
    { to: '/stock/reorder-rules', label: 'Reorder rules', icon: RefreshCcw, keywords: ['min max', 'replenish', 'restock'], paletteOnly: true },
    { to: '/stock/warehouses', label: 'Warehouses', icon: Warehouse, keywords: ['location', 'godown', 'hub'], paletteOnly: true },
  ],
  routes: [
    // the area root opens the catalog (sidebar entries are distinct paths so only one is ever active)
    { path: 'stock', element: <Navigate to="/stock/products" replace /> },
    { path: 'stock/products', lazy: () => import('./pages/Products') },
    { path: 'stock/products/new', lazy: () => import('./pages/ProductEdit') },
    { path: 'stock/products/:productId', lazy: () => import('./pages/ProductEdit') },
    { path: 'stock/price-events', lazy: () => import('./pages/PriceEvents') },
    { path: 'stock/inventory', lazy: () => import('./pages/Inventory') },
    { path: 'stock/moves', lazy: () => import('./pages/Moves') },
    { path: 'stock/reservations', lazy: () => import('./pages/Reservations') },
    { path: 'stock/reorder-rules', lazy: () => import('./pages/ReorderRules') },
    { path: 'stock/purchase-orders', lazy: () => import('./pages/PurchaseOrders') },
    { path: 'stock/purchase-orders/new', lazy: () => import('./pages/PurchaseOrderDetail') },
    { path: 'stock/purchase-orders/:poId', lazy: () => import('./pages/PurchaseOrderDetail') },
    { path: 'stock/warehouses', lazy: () => import('./pages/Warehouses') },
  ],
})
