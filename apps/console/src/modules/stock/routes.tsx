import { Navigate } from 'react-router'
import { ArrowLeftRight, Boxes, CalendarRange, ClipboardList, Lock, PackagePlus, RefreshCcw, Shirt, Store, Truck, Warehouse } from 'lucide-react'
import { defineModule } from '../types'

/**
 * stock — catalog (products, variants, live codes, Bangla names, seasons), festival price events, inventory by
 * warehouse, moves, branch transfers, holds, reorder rules, purchase orders, warehouses and branches. The sidebar lists one "Stock" entry (brand
 * §3.2: features keep their plain names inside owlERP); products, inventory and purchasing are the area's tabs and
 * palette entries.
 */
export default defineModule({
  id: 'stock',
  nav: [
    { to: '/stock', label: 'Stock', icon: Boxes, keywords: ['stock', 'catalog', 'inventory', 'products'] },
    { to: '/stock/products', label: 'Products', icon: Shirt, keywords: ['catalog', 'catalogue', 'sku', 'variants', 'live code', 'season', 'price'], paletteOnly: true },
    { to: '/stock/inventory', label: 'Inventory', icon: Boxes, keywords: ['on hand', 'stock level', 'warehouse', 'low stock', 'available'], paletteOnly: true },
    { to: '/stock/purchase-orders', label: 'Purchasing', icon: ClipboardList, keywords: ['purchase order', 'po', 'supplier', 'vendor', 'receive'], paletteOnly: true },
    { to: '/stock/products/new', label: 'New product', icon: PackagePlus, keywords: ['add product', 'create product'], paletteOnly: true },
    { to: '/stock/price-events', label: 'Price events', icon: CalendarRange, keywords: ['eid', 'puja', 'boishakh', 'sale', 'discount', 'festival', 'flash'], paletteOnly: true },
    { to: '/stock/moves', label: 'Stock moves', icon: ArrowLeftRight, keywords: ['transfer', 'adjustment', 'count', 'write-off', 'history'], paletteOnly: true },
    { to: '/stock/reservations', label: 'Stock holds', icon: Lock, keywords: ['reservation', 'hold', 'live lock', 'release'], paletteOnly: true },
    { to: '/stock/reorder-rules', label: 'Reorder rules', icon: RefreshCcw, keywords: ['min max', 'replenish', 'restock'], paletteOnly: true },
    { to: '/stock/warehouses', label: 'Warehouses', icon: Warehouse, keywords: ['location', 'godown', 'hub'], paletteOnly: true },
    { to: '/stock/branches', label: 'Branches', icon: Store, keywords: ['outlet', 'shop', 'store', 'office', 'branch'], paletteOnly: true },
    { to: '/stock/transfers', label: 'Branch transfers', icon: Truck, keywords: ['transfer', 'transit', 'send stock', 'receive', 'branch', 'outlet'], paletteOnly: true },
  ],
  routes: [
    // the area root opens the catalog; the one sidebar entry stays active on every stock page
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
    { path: 'stock/branches', lazy: () => import('./pages/Branches') },
    { path: 'stock/transfers', lazy: () => import('./pages/Transfers') },
  ],
})
